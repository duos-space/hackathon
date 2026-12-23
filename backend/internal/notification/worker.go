package notification

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"
)

type Worker struct {
	DB       *sql.DB
	Provider Provider
}

type Provider interface {
	Send(ctx context.Context, channel, phone, message string) Result
}

type Result struct {
	Status     string
	ProviderID string
}

type job struct {
	key, version                 int64
	channel, phone, code, status string
	deadline                     time.Time
}

// Run drains ready jobs and backs off when idle or the database is unavailable.
func (w Worker) Run(ctx context.Context) {
	for ctx.Err() == nil {
		worked, err := w.ProcessOne(ctx)
		if err != nil && ctx.Err() == nil {
			log.Print("Уведомления: сбой обработки очереди")
		}
		if !worked || err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

// ProcessOne commits the claim before crossing the network. The test API cannot
// look up a lost response, so an expired claim must never replay a POST.
func (w Worker) ProcessOne(ctx context.Context) (bool, error) {
	tx, err := w.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var j job
	var now time.Time
	err = tx.QueryRowContext(ctx, `SELECT d.notification_id,d.channel,d.version,d.status,
 COALESCE(n.demo_phone,''),n.event_type,n.deadline,UTC_TIMESTAMP(6)
 FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id
 WHERE d.due_at<=UTC_TIMESTAMP(6) AND n.active
 ORDER BY d.due_at,d.notification_id,d.channel LIMIT 1 FOR UPDATE SKIP LOCKED`).
		Scan(&j.key, &j.channel, &j.version, &j.status, &j.phone, &j.code, &j.deadline, &now)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if j.channel == "sms" && !now.Before(j.deadline) {
		// One durable contact task, independent of ticket issuance.
		_, err = tx.ExecContext(ctx, `UPDATE order_notifications SET manager_at=? WHERE id=? AND manager_at IS NULL`, now, j.key)
		if err != nil {
			return false, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET due_at=NULL,version=version+1,
 status=IF(status='created','failed',status) WHERE notification_id=? AND channel='sms'`, j.key)
		if err != nil {
			return false, err
		}
		return true, tx.Commit()
	}
	if j.status != "created" {
		// Lease expired after a crash. Wait for the SMS deadline without resending.
		_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET version=version+1,
 due_at=IF(channel='sms',?,NULL) WHERE notification_id=? AND channel=?`, j.deadline, j.key, j.channel)
		if err != nil {
			return false, err
		}
		return true, tx.Commit()
	}
	lease := now.Add(10 * time.Second)
	if j.channel == "sms" && lease.After(j.deadline) {
		lease = j.deadline
	}
	_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET status='unknown',version=version+1,
 due_at=? WHERE notification_id=? AND channel=?`, lease, j.key, j.channel)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	j.version++
	return true, w.dispatch(ctx, j)
}

func (w Worker) dispatch(ctx context.Context, j job) error {
	result := Result{Status: "failed"}
	t, ok := templates[j.code]
	if ok && t.urgent && mobile.MatchString(j.phone) && w.Provider != nil &&
		(j.channel == "call" || time.Now().Before(j.deadline)) {
		sendCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		result = w.Provider.Send(sendCtx, j.channel, j.phone, t.action+" до "+j.deadline.UTC().Format("02.01.2006 15:04:05 UTC"))
	}
	switch result.Status {
	case "accepted", "failed", "delivered", "unknown":
	default:
		result = Result{Status: "unknown"}
	}
	_, err := w.DB.ExecContext(ctx, `UPDATE notification_deliveries
 SET status=?, provider_id=NULLIF(?,''),version=version+1,
 due_at=IF(channel='sms' AND (?<>'delivered' OR UTC_TIMESTAMP(6)>=?),?,NULL)
 WHERE notification_id=? AND channel=? AND version=?`,
		result.Status, result.ProviderID, result.Status, j.deadline, j.deadline, j.key, j.channel, j.version)
	return err
}

// Confirm accepts only a verified final provider result for the matching attempt.
// A late confirmation updates history but does not erase a missed deadline.
func Confirm(ctx context.Context, db *sql.DB, key int64, channel string, r Result) error {
	if r.ProviderID == "" || (r.Status != "delivered" && r.Status != "failed") {
		return ErrInvalid
	}
	_, err := db.ExecContext(ctx, `UPDATE notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id
 SET d.status=?,d.version=d.version+1,
 d.due_at=IF(d.channel='sms' AND n.manager_at IS NULL AND (?<>'delivered' OR UTC_TIMESTAMP(6)>=n.deadline),n.deadline,NULL)
 WHERE n.active AND d.notification_id=? AND d.channel=? AND d.provider_id=? AND d.status IN ('accepted','unknown')`,
		r.Status, r.Status, key, channel, r.ProviderID)
	return err
}

type Task struct {
	ID                            int64
	OrderID, RecipientID, EventID string
	Deadline                      time.Time
	CallStatus                    string
}

// Tasks is the internal inbox for authorized support staff.
func Tasks(ctx context.Context, db *sql.DB) ([]Task, error) {
	rows, err := db.QueryContext(ctx, `SELECT n.id,n.order_id,n.recipient_id,n.event_id,n.deadline,COALESCE(d.status,'')
 FROM order_notifications n LEFT JOIN notification_deliveries d ON d.notification_id=n.id AND d.channel='call'
 WHERE n.active AND n.manager_at IS NOT NULL ORDER BY n.manager_at,n.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []Task{}
	for rows.Next() {
		var t Task
		if err = rows.Scan(&t.ID, &t.OrderID, &t.RecipientID, &t.EventID, &t.Deadline, &t.CallStatus); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// RequestCall is invoked only after the staff action has passed view and edit checks.
func RequestCall(ctx context.Context, tx *sql.Tx, key int64) error {
	var phone string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(demo_phone,'') FROM order_notifications
 WHERE id=? AND manager_at IS NOT NULL AND active FOR UPDATE`, key).Scan(&phone)
	if err != nil {
		return err
	}
	if !mobile.MatchString(phone) {
		return ErrInvalid
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notification_deliveries (notification_id,channel,status,due_at)
 VALUES (?,'call','created',UTC_TIMESTAMP(6)) ON DUPLICATE KEY UPDATE version=version`, key)
	return err
}

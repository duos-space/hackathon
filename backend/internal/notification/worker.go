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

func (w Worker) ProcessOne(ctx context.Context) (bool, error) {
	j, err := w.claim(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if j == nil {
		return true, nil
	}
	return true, w.dispatch(ctx, *j)
}

// claim возвращает sql.ErrNoRows для пустой очереди и nil без ошибки,
// если задание обработано в транзакции и запрос к провайдеру не нужен.
func (w Worker) claim(ctx context.Context) (*job, error) {
	tx, err := w.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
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
	if err != nil {
		return nil, err
	}
	if j.channel == "sms" && !now.Before(j.deadline) {
		// One durable contact task, independent of ticket issuance.
		_, err = tx.ExecContext(ctx, `UPDATE order_notifications SET manager_at=? WHERE id=? AND manager_at IS NULL`, now, j.key)
		if err != nil {
			return nil, err
		}
		// Задача менеджеру не отменяет уже начатую попытку отправки.
		_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET due_at=NULL,
			status=IF(status='created','failed',status) WHERE notification_id=? AND channel='sms'`, j.key)
		if err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	if j.status != "created" {
		// Запрос уже мог уйти. Даже при неизвестном результате не повторяем POST.
		_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET version=version+1,
 due_at=IF(channel='sms',?,NULL) WHERE notification_id=? AND channel=?`, j.deadline, j.key, j.channel)
		if err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	lease := now.Add(10 * time.Second)
	if j.channel == "sms" && lease.After(j.deadline) {
		lease = j.deadline
	}
	// До последней проверки сохраняем created. После сбоя новый обработчик
	// сможет заново закрепить задание, а прежняя версия потеряет силу.
	_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET version=version+1,
		due_at=? WHERE notification_id=? AND channel=?`, lease, j.key, j.channel)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	j.version++
	return &j, nil
}

func (w Worker) dispatch(ctx context.Context, j job) error {
	// Последняя проверка перед POST. Только один обработчик может начать
	// отправку с этой версией. Сетевой вызов выполняется без блокировки БД.
	start, err := w.DB.ExecContext(ctx, `UPDATE notification_deliveries d
		JOIN order_notifications n ON n.id=d.notification_id
		SET d.status='unknown', d.version=d.version+1, d.due_at=IF(d.channel='sms',n.deadline,NULL)
		WHERE d.notification_id=? AND d.channel=? AND d.version=? AND d.status='created'
			AND d.due_at>UTC_TIMESTAMP(6) AND n.active AND n.demo_phone=? AND n.event_type=?
			AND ((d.channel='sms' AND n.manager_at IS NULL AND n.deadline=? AND n.deadline>UTC_TIMESTAMP(6))
				OR (d.channel='call' AND n.manager_at IS NOT NULL))`,
		j.key, j.channel, j.version, j.phone, j.code, j.deadline)
	if err != nil {
		return err
	}
	if count, err := start.RowsAffected(); err != nil || count == 0 {
		return err
	}
	j.version++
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
	// До срока только подтвержденная доставка снимает проверку. После
	// эскалации оставляем due_at пустым и сохраняем поздний ответ и SID.
	_, err = w.DB.ExecContext(ctx, `UPDATE notification_deliveries d
		JOIN order_notifications n ON n.id=d.notification_id
		SET d.status=?, d.provider_id=NULLIF(?,''), d.version=d.version+1,
			d.due_at=IF(?='delivered' AND UTC_TIMESTAMP(6)<n.deadline,NULL,d.due_at)
		WHERE d.notification_id=? AND d.channel=? AND d.version=? AND n.active AND d.status='unknown'`,
		result.Status, result.ProviderID, result.Status, j.key, j.channel, j.version)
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

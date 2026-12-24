package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/notification"
)

const (
	attemptTimeout = 5 * time.Second
	maxRetry       = 5
)

type Issuer interface {
	IssueService(context.Context, model.Trip, string, string, string, string, string) (string, error)
}

type Issuance struct {
	Accounts
	Supplier Issuer
}

type issueJob struct {
	id, order, service, phase string
	version, generation       uint64
	attempt                   int
	runAt, deadline           time.Time
	snapshot                  *checkout.Snapshot
}

// Только время расписания может быть демонстрационным. Переносим остаток
// до отправления на реальные часы очереди, не продлевая резерв поставщика.
func issueDeadline(t model.Trip, now, schedule time.Time) time.Time {
	if len(t.Segments) == 0 {
		return now
	}
	deadline := t.ExpiresAt
	for _, leg := range t.Segments {
		if departure := now.Add(leg.Departure.Sub(schedule)); departure.Before(deadline) {
			deadline = departure
		}
	}
	return deadline
}

// Только в транзакции успешного решения BeforeIssue. Сумма и резервы
// проверены для всех строк. При откате платежа нет видимых заданий.
func enqueueIssuance(ctx context.Context, tx *sql.Tx, s checkout.Snapshot, deadline time.Time) error {
	t := s.Trip
	for _, line := range t.Quote.Lines {
		_, err := tx.ExecContext(ctx, `INSERT INTO issuance_jobs
   (id,order_id,service_id,quote_version,run_at,deadline) VALUES (?,?,?,?,UTC_TIMESTAMP(6),?)`,
			newID(), t.OrderID, line.ServiceID, t.Quote.Version, deadline.UTC())
		if err != nil {
			return err
		}
	}
	return nil
}

// attempt - предстоящий повтор. Остаток первой задержки уже заложен в runAt.
func (j issueJob) urgent(now time.Time) bool {
	end := now
	if j.runAt.After(now) {
		end = j.runAt
	}
	for n := j.attempt; n <= maxRetry; n++ {
		if n > j.attempt {
			end = end.Add(time.Second << (n - 1))
		}
		end = end.Add(attemptTimeout)
	}
	return !end.Before(j.deadline)
}

func (q Issuance) Run(ctx context.Context) {
	for ctx.Err() == nil {
		step, cancel := context.WithTimeout(ctx, 9*time.Second)
		worked, err := q.ProcessOne(step)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Print("Очередь выписки временно недоступна")
		}
		if worked && err == nil {
			continue
		}
		delay := 200 * time.Millisecond
		if err != nil {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

const jobFields = `SELECT id,order_id,service_id,quote_version,phase,generation,attempt,run_at,deadline FROM issuance_jobs `

func (j *issueJob) scan(row *sql.Row) error {
	return row.Scan(&j.id, &j.order, &j.service, &j.version, &j.phase, &j.generation, &j.attempt, &j.runAt, &j.deadline)
}

func (j *issueJob) load(ctx context.Context, tx *sql.Tx) error {
	s, err := latestSnapshot(ctx, tx, j.order, false)
	if err != nil {
		return err
	}
	if s == nil || s.Trip.Quote.Version != j.version || s.BookingID == "" {
		return model.ErrQuoteChanged
	}
	j.snapshot = s
	return nil
}

func (j *issueJob) lease(ctx context.Context, tx *sql.Tx, phase string) error {
	j.generation++
	_, err := tx.ExecContext(ctx, `UPDATE issuance_jobs SET phase=?,generation=?,lease_until=UTC_TIMESTAMP(6)+INTERVAL 7 SECOND WHERE id=?`, phase, j.generation, j.id)
	return err
}

// Не держим блокировки на время HTTP. После потери аренды результат
// может записать только новое поколение задания.
func (q Issuance) ProcessOne(ctx context.Context) (bool, error) {
	tx, err := q.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var j issueJob
	// Раздельные диапазоны не требуют сортировки с блокировкой всей очереди.
	err = j.scan(tx.QueryRowContext(ctx, jobFields+`FORCE INDEX (recovery)
        WHERE phase='running' AND lease_until<=UTC_TIMESTAMP(6)
        ORDER BY lease_until,id LIMIT 1 FOR UPDATE SKIP LOCKED`))
	if errors.Is(err, sql.ErrNoRows) {
		err = j.scan(tx.QueryRowContext(ctx, jobFields+`FORCE INDEX (ready)
            WHERE phase='ready' AND run_at<=UTC_TIMESTAMP(6)
            ORDER BY run_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`))
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT s.status IN ('issuing','waiting') AND t.order_status IN ('issuing','partial')
 FROM services s JOIN account_trips t USING(order_id) WHERE s.order_id=? AND s.service_id=?`, j.order, j.service).Scan(&active)
	if err != nil {
		return false, err
	}
	if active {
		err = j.load(ctx, tx)
		if errors.Is(err, model.ErrQuoteChanged) {
			active = false
		} else if err != nil {
			return false, err
		}
	}
	if !active {
		if _, err = tx.ExecContext(ctx, "UPDATE issuance_jobs SET phase='stopped',lease_until=NULL WHERE id=?", j.id); err != nil {
			return false, err
		}
		return true, tx.Commit()
	}
	if err = j.lease(ctx, tx, "running"); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	mode := j.mode(time.Now().UTC())
	ticket, result := q.contact(ctx, j, mode, fmt.Sprintf("remind-%s-%d", j.id, j.attempt))
	return true, q.finish(ctx, j, ticket, result, mode == "check")
}

// После обрыва первая попытка также требует сверки. В режиме check
// смотрим результат по ключу, без напоминания и новой выписки.
func (j issueJob) mode(now time.Time) string {
	if !now.Before(j.deadline) {
		return "check"
	}
	if j.attempt == 0 && j.phase != "running" {
		return "first"
	}
	if j.urgent(now) {
		return "check"
	}
	return "retry"
}

type issuedService struct {
	number   string
	used     int
	consumed bool
}

func (q Issuance) contact(ctx context.Context, j issueJob, mode, reminder string) (issuedService, string) {
	if q.Supplier == nil {
		return issuedService{}, "unknown"
	}
	// Сверять прежнюю операцию можно и после отправления. Для команд
	// с напоминанием или выпиской ограничиваем всю цепочку запросов.
	deadline := time.Now().Add(attemptTimeout)
	if mode != "check" && j.deadline.Before(deadline) {
		deadline = j.deadline
	}
	attempt, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	number, err := q.Supplier.IssueService(attempt, j.snapshot.Trip, j.snapshot.BookingID, j.service, j.id, reminder, mode)
	if err == nil && number != "" && len(number) <= 64 {
		return issuedService{number: number}, "confirmed"
	}
	var full *inventory.FullUse
	if errors.As(err, &full) && full.Number != "" && len(full.Number) <= 64 {
		ticket := issuedService{number: full.Number, consumed: true}
		if j.service != "hotel" {
			ticket.used = len(j.snapshot.Trip.Segments)
		}
		return ticket, "confirmed"
	}
	var partial *inventory.PartialUse
	if errors.As(err, &partial) && j.service != "hotel" && partial.Used > 0 && partial.Used < len(j.snapshot.Trip.Segments) &&
		partial.Number != "" && len(partial.Number) <= 64 {
		return issuedService{number: partial.Number, used: partial.Used}, "confirmed"
	}
	if errors.Is(err, inventory.ErrUnissuedReleased) {
		return issuedService{}, "released"
	}
	if errors.Is(err, inventory.ErrNotIssued) {
		return issuedService{}, "failed"
	}
	return issuedService{}, "unknown"
}

func (j issueJob) lockResult(ctx context.Context, tx *sql.Tx, phase string) (bool, error) {
	var state, status, actual string
	var gen uint64
	err := tx.QueryRowContext(ctx, "SELECT order_status FROM account_trips WHERE order_id=? FOR UPDATE", j.order).Scan(&state)
	if err != nil {
		return false, err
	}
	err = tx.QueryRowContext(ctx, "SELECT status FROM services WHERE order_id=? AND service_id=? FOR UPDATE", j.order, j.service).Scan(&status)
	if err != nil {
		return false, err
	}
	err = tx.QueryRowContext(ctx, "SELECT phase,generation FROM issuance_jobs WHERE id=? FOR UPDATE", j.id).Scan(&actual, &gen)
	if err != nil || actual != phase || gen != j.generation {
		return false, err
	}
	if (state != "issuing" && state != "partial") || (status != "issuing" && status != "waiting") {
		_, err = tx.ExecContext(ctx, "UPDATE issuance_jobs SET phase='stopped',lease_until=NULL WHERE id=?", j.id)
		return false, err
	}
	return true, nil
}

func (q Issuance) finish(ctx context.Context, j issueJob, ticket issuedService, result string, stop bool) error {
	tx, err := q.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ok, err := j.lockResult(ctx, tx, "running")
	if err != nil {
		return err
	}
	if !ok {
		return tx.Commit()
	}
	if result == "released" {
		if err = j.cancelUnissued(ctx, tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if j.attempt == 0 || !stop || result == "confirmed" || j.phase == "running" {
		_, err = tx.ExecContext(ctx, `INSERT INTO issuance_attempts (job_id,attempt,occurred_at,result) VALUES (?,?,?,?)`, j.id, j.attempt, now, result)
		if err != nil {
			return err
		}
	}
	if result == "confirmed" {
		err = j.confirm(ctx, tx, ticket)
	} else {
		err = j.wait(ctx, tx, now, stop)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (j issueJob) wait(ctx context.Context, tx *sql.Tx, now time.Time, stop bool) error {
	_, err := tx.ExecContext(ctx, "UPDATE services SET status='waiting' WHERE order_id=? AND service_id=?", j.order, j.service)
	if err != nil {
		return err
	}
	if j.attempt == 0 {
		if err = j.notify(ctx, tx, "waiting", now); err != nil {
			return err
		}
	}
	if !stop && j.attempt < maxRetry {
		j.runAt = now.Add(time.Second << j.attempt)
		j.attempt++
		if !j.urgent(now) {
			_, err = tx.ExecContext(ctx, `UPDATE issuance_jobs SET phase='ready',attempt=?,run_at=?,lease_until=NULL WHERE id=?`, j.attempt, j.runAt, j.id)
			return err
		}
	}
	id := newID()
	if _, err = tx.ExecContext(ctx, "INSERT INTO manager_case_assignments (case_id) VALUES (?)", id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE issuance_jobs SET phase='manual',case_id=?,opened_at=?,lease_until=NULL WHERE id=?`, id, now, j.id)
	if err != nil {
		return err
	}
	return j.notify(ctx, tx, "support", now)
}

func (j issueJob) confirm(ctx context.Context, tx *sql.Tx, ticket issuedService) error {
	status := "issued"
	query := "UPDATE tickets SET ticket_number=? WHERE order_id=? AND service_id=?"
	if j.service == "hotel" {
		status = "booked"
		query = "UPDATE hotel_stays SET booking_number=? WHERE order_id=? AND service_id=?"
	}
	if ticket.consumed {
		status = "used"
	}
	r, err := tx.ExecContext(ctx, query, ticket.number, j.order, j.service)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return model.ErrInvalidState
	}
	if j.service != "hotel" {
		if _, err = tx.ExecContext(ctx, `UPDATE ticket_segments SET status=IF(status='used' OR position<=?,'used','issued')
 WHERE order_id=? AND service_id=?`, ticket.used, j.order, j.service); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE services SET status=? WHERE order_id=? AND service_id=?", status, j.order, j.service); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE issuance_jobs SET phase='done',confirmed_at=UTC_TIMESTAMP(6),lease_until=NULL WHERE id=?", j.id); err != nil {
		return err
	}
	if err = j.notify(ctx, tx, "issued", time.Now().UTC()); err != nil {
		return err
	}
	if j.phase == "manual" {
		if err = j.notify(ctx, tx, "resolve", time.Now().UTC()); err != nil {
			return err
		}
	}
	return updateServiceSummary(ctx, tx, j.order)
}

func (j issueJob) notify(ctx context.Context, tx *sql.Tx, kind string, now time.Time) error {
	var owner string
	if err := tx.QueryRowContext(ctx, "SELECT account_id FROM account_trips WHERE order_id=?", j.order).Scan(&owner); err != nil {
		return err
	}
	e := notification.Event{OrderID: j.order, RecipientID: owner, OccurredAt: now, Type: kind, EventID: j.order + "-" + j.service + "-" + kind}
	switch kind {
	case "issued":
		e.EventID = j.order + "-issued"
	case "waiting":
		e.ServiceID = j.service
	case "resolve":
		return notification.Resolve(ctx, tx, j.order, owner, j.order+"-"+j.service+"-reply_required")
	case "reply_required":
		e.Phone = j.snapshot.Contact(owner)
		e.Verified = e.Phone != ""
		e.Deadline = j.deadline
		if !e.Verified || !now.Before(j.deadline) {
			return model.ErrActionUnavailable
		}
		return notification.ManagerCall(ctx, tx, e)
	}
	return notification.Record(ctx, tx, e)
}

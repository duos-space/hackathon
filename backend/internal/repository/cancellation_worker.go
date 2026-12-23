package repository

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

type Cancellations struct {
	DB       *sql.DB
	Supplier interface {
		CancelService(context.Context, model.Trip, string, string) error
	}
}

func (q Cancellations) Run(ctx context.Context) {
	for ctx.Err() == nil {
		step, cancel := context.WithTimeout(ctx, 8*time.Second)
		worked, err := q.ProcessOne(step)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Print("Не удалось сверить отмену услуги, повтор запланирован")
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// Остановленное задание выписки и статус cancelling образуют очередь отмен.
// run_at ограничивает частоту повторов и позволяет продолжить после сбоя.
func (q Cancellations) ProcessOne(ctx context.Context) (bool, error) {
	tx, err := q.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var j issueJob
	err = j.scan(tx.QueryRowContext(ctx, jobFields+`FORCE INDEX (ready) WHERE phase='stopped' AND run_at<=UTC_TIMESTAMP(6)
 AND EXISTS (SELECT 1 FROM services s WHERE s.order_id=issuance_jobs.order_id
 AND s.service_id=issuance_jobs.service_id AND s.status='cancelling')
 ORDER BY run_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	loadErr := j.load(ctx, tx)
	if _, err = tx.ExecContext(ctx, "UPDATE issuance_jobs SET run_at=UTC_TIMESTAMP(6)+INTERVAL 10 SECOND WHERE id=?", j.id); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}

	if loadErr != nil {
		return true, loadErr
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = q.Supplier.CancelService(check, j.snapshot.Trip, j.snapshot.BookingID, j.service)
	cancel()
	if err != nil && !errors.Is(err, model.ErrActionUnavailable) {
		return true, err
	}
	return true, q.finish(ctx, j, err)
}

func (q Cancellations) finish(ctx context.Context, j issueJob, result error) error {
	tx, err := q.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var o order
	o.OrderID = j.order
	o.Snapshot = *j.snapshot
	if err = tx.QueryRowContext(ctx, "SELECT order_status FROM account_trips WHERE order_id=? FOR UPDATE", j.order).Scan(&o.OrderStatus); err != nil {
		return err
	}
	p := Profile{ctx: ctx, tx: tx}
	payment, err := p.cancellationPayment(o)
	if err != nil {
		return err
	}
	var active bool
	if err = tx.QueryRowContext(ctx, `SELECT s.status='cancelling' AND j.phase='stopped' AND j.generation=?
 FROM services s JOIN issuance_jobs j USING(order_id,service_id)
 WHERE s.order_id=? AND s.service_id=? AND j.id=? FOR UPDATE`, j.generation, j.order, j.service, j.id).Scan(&active); err != nil || !active {
		return err
	}

	// Поставщик мог зафиксировать использование раньше отмены.
	status, eventStatus := "used", "used"
	var partial *inventory.PartialUse
	switch {
	case errors.As(result, &partial):
		// Отказ в отмене не отзывает действующие участки. Восстанавливаем
		// номер и после потери первоначального ответа выписки.
		var number string
		if err = tx.QueryRowContext(ctx, "SELECT COALESCE(ticket_number,'') FROM tickets WHERE order_id=? AND service_id=? FOR UPDATE", j.order, j.service).Scan(&number); err != nil {
			return err
		}
		if number != "" && number != partial.Number {
			return model.ErrInvalidState
		}
		if _, err = tx.ExecContext(ctx, "UPDATE tickets SET ticket_number=? WHERE order_id=? AND service_id=?", partial.Number, j.order, j.service); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE ticket_segments SET status=IF(position<=?,'used','issued')
    WHERE order_id=? AND service_id=?`, partial.Used, j.order, j.service); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE issuance_jobs SET phase='done',confirmed_at=COALESCE(confirmed_at,UTC_TIMESTAMP(6)) WHERE id=?`, j.id); err != nil {
			return err
		}
		status, eventStatus = "issued", "partially_used"
	case result == nil:
		status, eventStatus = "cancelled", "cancelled"
		if _, err = tx.ExecContext(ctx, "UPDATE ticket_segments SET status='cancelled' WHERE order_id=? AND service_id=?", j.order, j.service); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE tickets SET ticket_number=NULL WHERE order_id=? AND service_id=?", j.order, j.service); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE hotel_stays SET booking_number=NULL WHERE order_id=? AND service_id=?", j.order, j.service); err != nil {
			return err
		}
	default:
		if _, err = tx.ExecContext(ctx, "UPDATE ticket_segments SET status='used' WHERE order_id=? AND service_id=?", j.order, j.service); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE services SET status=? WHERE order_id=? AND service_id=?", status, j.order, j.service); err != nil {
		return err
	}
	if err = updateServiceSummary(ctx, tx, j.order); err != nil {
		return err
	}
	if err = cancellationEvent(ctx, tx, payment, j.id, eventStatus); err != nil {
		return err
	}
	if result == nil {
		if err = QueueRefund(ctx, tx, payment, []string{j.service}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Снятие всего комплекта подтверждено под блокировкой у симулятора.
// lockResult уже проверил поколение и заблокировал заказ. Одно решение
// отзывает все аренды и создает возврат только для еще не учтенных строк.
func (j issueJob) cancelUnissued(ctx context.Context, tx *sql.Tx) error {
	p := Profile{ctx: ctx, tx: tx}
	o := order{Snapshot: *j.snapshot}
	o.OrderID = j.order
	id, err := p.cancellationPayment(o)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT service_id,case_id IS NOT NULL,confirmed_at IS NOT NULL FROM issuance_jobs WHERE order_id=? AND quote_version=? FOR UPDATE`, j.order, j.version)
	if err != nil {
		return err
	}
	defer rows.Close()
	var manual []string
	count := 0
	for rows.Next() {
		var service string
		var hasCase, confirmed bool
		if err = rows.Scan(&service, &hasCase, &confirmed); err != nil {
			return err
		}
		if confirmed {
			return model.ErrInvalidState
		}
		if hasCase {
			manual = append(manual, service)
		}
		count++
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if count != len(o.Trip.Quote.Lines) {
		return model.ErrInvalidState
	}
	for _, service := range manual {
		job := issueJob{order: j.order, service: service}
		if err = job.notify(ctx, tx, "resolve", time.Now().UTC()); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE issuance_jobs SET phase='stopped',generation=generation+1,lease_until=NULL WHERE order_id=?`, j.order); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE checkout_holds SET state='released' WHERE order_id=? AND booking_id=?", j.order, o.BookingID); err != nil {
		return err
	}
	for _, query := range []string{
		"UPDATE ticket_segments SET status='cancelled' WHERE order_id=?",
		"UPDATE services SET status='cancelled' WHERE order_id=?",
	} {
		if _, err = tx.ExecContext(ctx, query, j.order); err != nil {
			return err
		}
	}
	if err = setOrderStatus(ctx, tx, j.order, "cancelled"); err != nil {
		return err
	}
	return refundUnissued(ctx, tx, id)
}

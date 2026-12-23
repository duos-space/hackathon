package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/payments"
)

type Cancellation struct {
	OrderID    string
	Version    uint64
	ServiceIDs []string
}

func (in Cancellation) Validate() error {
	if in.Version == 0 || in.Version > 1<<53-1 || len(in.ServiceIDs) == 0 {
		return model.ErrInvalidInput
	}
	seen := map[string]bool{}
	for _, id := range in.ServiceIDs {
		if id == "" || len(id) > 64 || strings.TrimSpace(id) != id || seen[id] {
			return model.ErrInvalidInput
		}
		seen[id] = true
	}
	return nil
}

// CancelServices фиксирует весь набор или откатывает его целиком. В журнал
// команд попадает только ID, чтобы повтор не вернул устаревшие документы.
func (p Profile) CancelServices(key string, in Cancellation) (any, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	o, err := p.loadOrder(in.OrderID)
	if err != nil {
		return nil, err
	}
	_, err = p.Once(key, in, func() (any, error) {
		if o.Trip.Quote.Version != in.Version {
			return nil, model.ErrQuoteChanged
		}
		switch o.OrderStatus {
		case "issuing", "partial", "complete", "cancelling", "cancelled":
		default:
			return nil, model.ErrActionUnavailable
		}
		payment, err := p.cancellationPayment(o)
		if err != nil {
			return nil, err
		}
		for _, id := range in.ServiceIDs {
			if err = p.stopIssue(o, payment, id); err != nil {
				return nil, err
			}
		}
		return in.OrderID, updateServiceSummary(p.ctx, p.tx, in.OrderID)
	})
	if err != nil {
		return nil, err
	}
	return p.Order(in.OrderID)
}

func (p Profile) cancellationPayment(o order) (string, error) {
	var payment string
	err := p.tx.QueryRowContext(p.ctx, `SELECT payment_id FROM payments
 WHERE order_id=? AND quote_version=? AND amount_kopecks=? AND verified_at IS NOT NULL
 AND provider_id<>'' AND status IN ('confirmed','refund_pending','partially_refunded','refunded')
 FOR UPDATE`, o.OrderID, o.Trip.Quote.Version, o.Trip.Quote.TotalKopecks).Scan(&payment)
	if errors.Is(err, sql.ErrNoRows) {
		return "", model.ErrActionUnavailable
	}
	return payment, err
}

func (p Profile) stopIssue(o order, payment, id string) error {
	var status string
	err := p.tx.QueryRowContext(p.ctx, `SELECT status FROM services WHERE order_id=? AND service_id=? FOR UPDATE`, o.OrderID, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return model.ErrInvalidInput
	}
	if err != nil {
		return err
	}
	switch status {
	case "cancelling", "cancelled":
		return nil
	case "issuing", "waiting", "issued", "booked":
	default:
		return model.ErrActionUnavailable
	}
	if o.Session.State.Stage != "revealed" && id == "ticket-"+o.Trip.Slots[0].ID {
		return model.ErrActionUnavailable
	}
	var used bool
	if err = p.tx.QueryRowContext(p.ctx, `SELECT EXISTS(SELECT 1 FROM ticket_segments
 WHERE order_id=? AND service_id=? AND status='used' FOR UPDATE)`, o.OrderID, id).Scan(&used); err != nil {
		return err
	}
	if used {
		return model.ErrActionUnavailable
	}

	// Меняем поколение даже при активной аренде. Поздний ответ не может
	// воскресить билет, а состояние у поставщика проверит обработчик отмены.
	var hasCase bool
	job := issueJob{order: o.OrderID, service: id}
	if err = p.tx.QueryRowContext(p.ctx, `SELECT id,case_id IS NOT NULL FROM issuance_jobs
 WHERE order_id=? AND service_id=? AND quote_version=? FOR UPDATE`, o.OrderID, id, o.Trip.Quote.Version).Scan(&job.id, &hasCase); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.ErrActionUnavailable
		}
		return err
	}
	if _, err = p.tx.ExecContext(p.ctx, `UPDATE issuance_jobs SET phase='stopped',generation=generation+1,
 lease_until=NULL,run_at=UTC_TIMESTAMP(6) WHERE id=?`, job.id); err != nil {
		return err
	}
	if _, err = p.tx.ExecContext(p.ctx, "UPDATE services SET status='cancelling' WHERE order_id=? AND service_id=?", o.OrderID, id); err != nil {
		return err
	}
	if hasCase {
		if err = job.notify(p.ctx, p.tx, "resolve", time.Now().UTC()); err != nil {
			return err
		}
	}
	return cancellationEvent(p.ctx, p.tx, payment, job.id, "cancelling")
}

func cancellationEvent(ctx context.Context, tx *sql.Tx, payment, job, status string) error {
	return event(ctx, tx, operation{payment: payment, Operation: payments.Operation{Key: job}}, "cancellation", status, "open_order")
}

// Ожидающие соседи должны остаться доступны работнику выписки.
func updateServiceSummary(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE account_trips SET order_status=(
 SELECT CASE WHEN MIN(status='cancelled') THEN 'cancelled'
 WHEN MIN(status IN ('cancelled','cancelling')) THEN 'cancelling'
 WHEN MIN(status IN ('issued','booked','used','cancelled')) THEN 'complete'
 ELSE 'partial' END FROM services WHERE order_id=?) WHERE order_id=?`, id, id)
	return err
}

// Строка поездки уже заблокирована. Отмененная услуга исключается из
// проверки только если она не является обязательным билетом игры.
func checkStartServices(ctx context.Context, tx *sql.Tx, tripID string) error {
	var id, status string
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(order_id,''),COALESCE(order_status,'') FROM account_trips WHERE id=? FOR UPDATE", tripID).Scan(&id, &status); err != nil {
		return err
	}
	if id == "" {
		return nil
	}
	if status != "complete" {
		return model.ErrActionUnavailable
	}
	snapshot, err := latestSnapshot(ctx, tx, id, true)
	if err != nil {
		return err
	}
	if snapshot == nil {
		return model.ErrInvalidState
	}
	t := snapshot.Trip
	var count int
	var ready bool
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MIN(
 (s.status='cancelled' AND s.service_id<>?) OR
 (j.phase='done' AND j.confirmed_at IS NOT NULL AND
 ((s.status='issued' AND COALESCE(b.ticket_number,'')<>'') OR (s.status='booked' AND COALESCE(h.booking_number,'')<>'')))
 ),FALSE)
 FROM services s JOIN issuance_jobs j USING(order_id,service_id)
 LEFT JOIN tickets b USING(order_id,service_id)
 LEFT JOIN hotel_stays h USING(order_id,service_id)
 WHERE s.order_id=? AND j.quote_version=? FOR SHARE`, "ticket-"+t.Slots[0].ID, id, t.Quote.Version).Scan(&count, &ready)
	if err != nil {
		return err
	}
	if !ready || count != len(t.Quote.Lines) {
		return model.ErrActionUnavailable
	}
	return nil
}

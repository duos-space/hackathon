package repository

import (
	"context"
	"errors"
	"log"
	"time"
)

// Отбор ограничен, порядок по сроку не дает зависшей операции блокировать очередь.
func (b Billing) ReconcilePayments(ctx context.Context) error {
	if b.Provider == nil {
		return nil
	}
	rows, err := b.DB.QueryContext(ctx, `SELECT payment_id,FALSE,next_check FROM payments WHERE next_check<=UTC_TIMESTAMP(6)
 AND status IN ('checking','pending','confirmed')
 UNION ALL SELECT refund_id,TRUE,next_check FROM payment_refunds WHERE next_check<=UTC_TIMESTAMP(6)
 ORDER BY next_check LIMIT 16`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type job struct {
		key    string
		refund bool
	}
	var batch []job
	for rows.Next() {
		var j job
		var due time.Time
		if err = rows.Scan(&j.key, &j.refund, &due); err != nil {
			return err
		}
		batch = append(batch, j)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	failures := b.recoverReleases(ctx)
	for _, j := range batch {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		step, cancel := context.WithTimeout(ctx, 12*time.Second)
		failures = errors.Join(failures, b.sync(step, j.key, j.refund))
		cancel()
	}
	return failures
}

func (b Billing) Run(ctx context.Context, wake <-chan struct{}) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		if err := b.ReconcilePayments(ctx); err != nil && ctx.Err() == nil {
			log.Print("Есть незавершенные сверки платежей")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-wake:
		}
	}
}

// При остановке сразу после решения об отмене у платежа уже нет next_check.
// Доставляем в поддержку незавершенные снятия независимо от очереди провайдера.
func (b Billing) recoverReleases(ctx context.Context) error {
	rows, err := b.DB.QueryContext(ctx, `SELECT DISTINCT p.payment_id,p.order_id FROM checkout_holds h
 JOIN payments p USING(order_id)
 WHERE h.state='releasing' AND p.status IN ('failed','refund_pending','refunded')
 AND NOT EXISTS(SELECT 1 FROM payment_events e WHERE e.payment_id=p.payment_id AND e.status='release_unknown')
 LIMIT 16`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ops []operation
	for rows.Next() {
		var op operation
		if err = rows.Scan(&op.payment, &op.OrderID); err != nil {
			return err
		}
		op.Key = op.payment
		ops = append(ops, op)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, op := range ops {
		if err = b.checkRelease(ctx, op); err != nil {
			return err
		}
	}
	return nil
}

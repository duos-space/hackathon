package repository

import (
	"context"
	"database/sql"
	"slices"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/payments"
)

// QueueRefund вызывается в транзакции отмены. nil означает все услуги.
// Сумма всегда берется из оплаченной версии, включая доли сборов и скидок.
func QueueRefund(ctx context.Context, tx *sql.Tx, id string, ids []string) error {
	var paid int64
	var order string
	var version uint64
	if err := tx.QueryRowContext(ctx, `SELECT order_id,quote_version,amount_kopecks FROM payments
 WHERE payment_id=? AND status IN ('confirmed','refund_pending','partially_refunded','refunded')
 AND verified_at IS NOT NULL AND provider_id IS NOT NULL FOR UPDATE`, id).Scan(&order, &version, &paid); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT f.service_id,f.total_kopecks,l.refund_id IS NOT NULL
 FROM fare_lines f LEFT JOIN refund_lines l ON l.payment_id=? AND l.service_id=f.service_id
 WHERE f.order_id=? AND f.quote_version=? ORDER BY f.service_id FOR SHARE`, id, order, version)
	if err != nil {
		return err
	}
	defer rows.Close()
	var total, amount int64
	var lines []string
	count := 0
	for rows.Next() {
		var service string
		var value int64
		var used bool
		if err = rows.Scan(&service, &value, &used); err != nil {
			return err
		}
		if value < 0 || value > paid-total {
			return model.ErrInvalidState
		}
		total += value
		if ids == nil || slices.Contains(ids, service) {
			count++
			if !used {
				amount += value
				lines = append(lines, service)
			}
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if total != paid || count == 0 || ids != nil && count != len(ids) {
		return model.ErrInvalidInput
	}
	if amount == 0 {
		return nil
	}
	key := newID()
	if _, err = tx.ExecContext(ctx, `INSERT INTO payment_refunds(payment_id,refund_id,amount_kopecks) VALUES(?,?,?)`, id, key, amount); err != nil {
		return err
	}
	for _, service := range lines {
		// Возврат отзывает аренду в той же транзакции. Поздний ответ
		// исполнителя не может вернуть услугу в обработку.
		if _, err = tx.ExecContext(ctx, `UPDATE issuance_jobs SET phase='stopped',generation=generation+1,lease_until=NULL
        WHERE order_id=? AND quote_version=? AND service_id=? AND phase IN ('ready','running','manual')`, order, version, service); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO refund_lines(payment_id,refund_id,service_id) VALUES(?,?,?)", id, key, service); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE payments SET status='refund_pending' WHERE payment_id=?", id); err != nil {
		return err
	}
	return event(ctx, tx, operation{payment: id, Operation: payments.Operation{Key: key}}, "refund", "refund_pending", "open_order")
}

func (b Billing) saveRefund(ctx context.Context, op operation, r payments.Result) error {
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var paid int64
	if err = tx.QueryRowContext(ctx, "SELECT amount_kopecks FROM payments WHERE payment_id=? FOR UPDATE", op.payment).Scan(&paid); err != nil {
		return err
	}
	status := "checking"
	switch r.Status {
	case "succeeded":
		status = "confirmed"
	case "canceled":
		status = "failed"
	case "pending":
		status = "pending"
	}
	res, err := tx.ExecContext(ctx, `UPDATE payment_refunds SET provider_id=COALESCE(provider_id,NULLIF(?,'')),status=?,
 next_check=IF(? IN ('confirmed','failed'),NULL,UTC_TIMESTAMP(6)+INTERVAL 5 SECOND)
 WHERE refund_id=? AND status IN ('checking','pending') AND (provider_id IS NULL OR provider_id=? OR ?='')`, r.ID, status, status, op.Key, r.ID, r.ID)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return e
	}
	if status == "confirmed" {
		var refunded int64
		var outstanding bool
		if err = tx.QueryRowContext(ctx, `SELECT SUM(IF(status='confirmed',amount_kopecks,0)),MAX(status<>'confirmed')
 FROM payment_refunds WHERE payment_id=?`, op.payment).Scan(&refunded, &outstanding); err != nil {
			return err
		}
		if refunded > paid {
			return model.ErrInvalidState
		}
		state := "partially_refunded"
		if outstanding {
			state = "refund_pending"
		} else if refunded == paid {
			state = "refunded"
		}
		if _, err = tx.ExecContext(ctx, "UPDATE payments SET status=? WHERE payment_id=?", state, op.payment); err != nil {
			return err
		}
		if err = event(ctx, tx, op, "refund", "confirmed", "open_order"); err != nil {
			return err
		}
	} else if r.Status != "checking" && (status != "pending" || op.expired) {
		if err = event(ctx, tx, op, "support", "refund_unconfirmed", "open_order"); err != nil {
			return err
		}
	}
	if status == "confirmed" || status == "failed" {
		// Меняем назначение только для исполнителя, запросившего сверку.
		// При повторном отказе обращение снова доступно в общей очереди.
		if _, err = tx.ExecContext(ctx, `UPDATE manager_case_assignments m
 JOIN payment_events e ON e.event_id=m.case_id
 JOIN manager_operations a ON a.actor_id=m.manager_id
 AND a.response->>'$.caseId'=e.event_id AND a.response->>'$.refund.refundId'=e.operation_id
 SET m.closed_at=IF(?='confirmed',UTC_TIMESTAMP(6),NULL),
 m.manager_id=IF(?='failed',NULL,m.manager_id)
 WHERE e.kind='support' AND e.payment_id=? AND e.operation_id=? AND m.closed_at IS NULL`, status, status, op.payment, op.Key); err != nil {
			return err
		}
	}
	return tx.Commit()
}

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

type PaymentCase struct {
	ID       string    `json:"caseId"`
	Order    string    `json:"orderId"`
	Reason   string    `json:"reason"`
	Time     time.Time `json:"occurredAt"`
	Status   string    `json:"status"`
	Resolved bool      `json:"resolved"`
	Mine     bool      `json:"mine"`
}

type PaymentCases = model.Page[PaymentCase]

// Сверка привязана к конкретной операции и версии брони. Новый платеж
// по тому же заказу и возвраты других услуг не закрывают обращение.
const paymentCaseFields = `SELECT e.event_id,p.order_id,e.status,e.occurred_at,
 COALESCE(m.manager_id,''),m.closed_at IS NOT NULL,e.operation_id=p.payment_id,
 IF(p.provider_id<>'' AND (p.status='failed' OR p.verified_at IS NOT NULL),p.status,''),
 IF(r.provider_id<>'',r.status,''),COALESCE(h.state,'')
 FROM payment_events e
 JOIN manager_case_assignments m ON m.case_id=e.event_id
 JOIN payments p ON p.payment_id=e.payment_id
 LEFT JOIN payment_refunds r ON r.payment_id=p.payment_id AND r.refund_id=e.operation_id
 LEFT JOIN checkout_versions v ON v.order_id=p.order_id AND v.quote_version=p.quote_version
 LEFT JOIN checkout_holds h ON h.order_id=p.order_id AND h.booking_id=v.snapshot->>'$.BookingID'
 WHERE e.kind='support' `

func paymentResolved(reason string, paymentOperation bool, payment, refund, hold string) bool {
	switch reason {
	case "release_unknown":
		return paymentOperation && hold == "released"
	case "refund_unconfirmed", "unknown_operation":
		if !paymentOperation {
			return refund == "confirmed"
		}
		if reason != "unknown_operation" {
			return false
		}
	case "payment_unconfirmed":
		if !paymentOperation {
			return false
		}
	default:
		return false
	}
	switch payment {
	case "confirmed", "failed", "refund_pending", "partially_refunded", "refunded":
		return true
	}
	return false
}

func (item *PaymentCase) scan(row interface{ Scan(...any) error }, actor string) error {
	var manager, payment, refund, hold string
	var closed, paymentOp bool
	if err := row.Scan(&item.ID, &item.Order, &item.Reason, &item.Time, &manager, &closed, &paymentOp, &payment, &refund, &hold); err != nil {
		return err
	}
	item.Mine = manager == actor
	item.Resolved = paymentResolved(item.Reason, paymentOp, payment, refund, hold)
	switch {
	case closed:
		item.Status = "closed"
	case manager != "":
		item.Status = "in_progress"
	default:
		item.Status = "open"
	}
	return nil
}

func (a Accounts) PaymentCases(ctx context.Context, token [32]byte, cursor string) (PaymentCases, error) {
	page := PaymentCases{Items: []PaymentCase{}}
	err := a.WithStaffAccess(ctx, token, "view", func(tx *sql.Tx, actor *model.AccountSession) error {
		if cursor != "" && !validManagerID(cursor) {
			return model.ErrInvalidInput
		}
		const size = 50
		rows, err := tx.QueryContext(ctx, paymentCaseFields+"AND e.event_id>? ORDER BY e.event_id LIMIT ?", cursor, size+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(page.Items) == size {
				page.Next = page.Items[size-1].ID
				break
			}
			var item PaymentCase
			if err := item.scan(rows, actor.AccountID); err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		return rows.Err()
	})
	return page, err
}

func (item *PaymentCase) apply(action string) error {
	switch {
	case action == "claim" && item.Status == "open":
		item.Mine, item.Status = true, "in_progress"
	case action == "close" && item.Status == "in_progress" && item.Mine && item.Resolved:
		item.Status = "closed"
	default:
		return model.ErrActionUnavailable
	}
	return nil
}

func (a Accounts) HandlePaymentCase(ctx context.Context, token [32]byte, key, id, action string) (PaymentCase, error) {
	var item PaymentCase
	if !validManagerID(id) || key == "" || (action != "claim" && action != "close") {
		return item, model.ErrInvalidInput
	}
	err := a.WithStaffAccess(ctx, token, "edit", func(tx *sql.Tx, actor *model.AccountSession) error {
		change := struct{ PaymentCaseID, Action string }{id, action}
		op, saved, err := managerOperation(ctx, tx, actor.AccountID, key, change)
		if err != nil {
			return err
		}
		if saved != nil {
			return json.Unmarshal(saved, &item)
		}
		row := tx.QueryRowContext(ctx, paymentCaseFields+"AND e.event_id=? FOR UPDATE OF m", id)
		if err = item.scan(row, actor.AccountID); errors.Is(err, sql.ErrNoRows) {
			return model.ErrActionUnavailable
		}
		if err != nil {
			return err
		}
		if err = item.apply(action); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE manager_case_assignments SET manager_id=?, refund_by_assignee=FALSE,
 closed_at=IF(?='close', UTC_TIMESTAMP(6), NULL) WHERE case_id=?`, actor.AccountID, action, id); err != nil {
			return err
		}
		return op.save(ctx, tx, item)
	})
	return item, err
}

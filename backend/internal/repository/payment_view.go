package repository

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
)

type refundView struct {
	ID         string   `json:"refundId"`
	PaymentID  string   `json:"paymentId"`
	ServiceIDs []string `json:"serviceIds"`
	Amount     int64    `json:"amountKopecks"`
	Status     string   `json:"status"`
}

func (p Profile) paymentView(o order, history []checkout.Event) (any, error) {
	var payment Payment
	err := scanPayment(p.tx.QueryRowContext(p.ctx, paymentFields+` WHERE order_id=?
 ORDER BY active_order IS NOT NULL DESC,created_at DESC LIMIT 1 FOR SHARE`, o.OrderID), &payment)
	if errors.Is(err, sql.ErrNoRows) {
		return p.issuanceView(o, history)
	}
	if err != nil {
		return nil, err
	}
	var paid, refunded int64
	if payment.Status != "failed" && payment.Status != "pending" && payment.Status != "checking" {
		paid = payment.Amount
		// При смене версии до выписки показываем исходные оплаченные позиции.
		if payment.Version != o.Trip.Quote.Version {
			var raw []byte
			if err = p.tx.QueryRowContext(p.ctx, "SELECT snapshot FROM checkout_versions WHERE order_id=? AND quote_version=?", o.OrderID, payment.Version).Scan(&raw); err != nil {
				return nil, err
			}
			var original checkout.Snapshot
			if err = json.Unmarshal(raw, &original); err != nil {
				return nil, err
			}
			o.Snapshot = original
		}
	}
	view, err := p.issuanceView(o, history)
	if err != nil {
		return nil, err
	}
	history = view["history"].([]checkout.Event)
	if o.OrderStatus == "cancelled" {
		var releasing bool
		if err = p.tx.QueryRowContext(p.ctx, "SELECT EXISTS(SELECT 1 FROM checkout_holds WHERE order_id=? AND state='releasing')", o.OrderID).Scan(&releasing); err != nil {
			return nil, err
		}
		if releasing {
			for _, s := range view["services"].([]map[string]any) {
				s["reservation"] = map[string]any{"status": "releasing"}
			}
		}
	}
	view["payment"] = payment
	if payment.Status != "failed" {
		view["acceptedVersion"] = payment.Version
	}
	rows, err := p.tx.QueryContext(p.ctx, `SELECT r.refund_id,r.amount_kopecks,r.status,l.service_id
 FROM payment_refunds r JOIN refund_lines l USING(payment_id,refund_id) WHERE r.payment_id=?
 ORDER BY r.created_at,r.refund_id,l.service_id`, payment.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refunds := []refundView{}
	for rows.Next() {
		r := refundView{PaymentID: payment.ID}
		var service string
		if err = rows.Scan(&r.ID, &r.Amount, &r.Status, &service); err != nil {
			return nil, err
		}
		if len(refunds) == 0 || refunds[len(refunds)-1].ID != r.ID {
			refunds = append(refunds, r)
			if r.Status == "confirmed" {
				refunded += r.Amount
			}
		}
		last := &refunds[len(refunds)-1]
		last.ServiceIDs = append(last.ServiceIDs, service)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	view["refunds"], view["paidKopecks"], view["refundedKopecks"], view["balanceKopecks"] = refunds, paid, refunded, paid-refunded
	events, err := p.tx.QueryContext(p.ctx, `SELECT event_id,kind,e.status,action,occurred_at,COALESCE(j.service_id,'') FROM payment_events e
 JOIN payments p USING(payment_id)
 LEFT JOIN issuance_jobs j ON e.kind='cancellation' AND j.id=e.operation_id AND j.order_id=p.order_id
 WHERE p.order_id=? ORDER BY occurred_at,event_id`, o.OrderID)
	if err != nil {
		return nil, err
	}
	defer events.Close()
	notes := view["notifications"].([]map[string]any)
	for events.Next() {
		var id, kind, status, action, service string
		var at time.Time
		if err = events.Scan(&id, &kind, &status, &action, &at, &service); err != nil {
			return nil, err
		}
		label := paymentLabel(kind, status)
		if action == "new_search" {
			action = "Подобрать поездку заново"
		} else {
			action = "Проверить заказ"
		}
		notes = append(notes, map[string]any{"eventId": id, "kind": kind, "status": label, "action": action, "occurredAt": at, "urgent": false, "deliveries": []any{}})
		if service == "" {
			status = kind + "_" + status
		}
		history = append(history, checkout.Event{Status: status, Time: at, ServiceID: service})
	}
	// Последней могла завершиться отмена ожидающей услуги.
	for i, e := range history {
		if e.Status == "complete" {
			for _, done := range history {
				if done.Status == "cancelled" && done.Time.After(history[i].Time) {
					history[i].Time = done.Time
				}
			}
		}
	}
	slices.SortStableFunc(history, func(a, b checkout.Event) int { return a.Time.Compare(b.Time) })
	slices.SortStableFunc(notes, func(a, b map[string]any) int { return a["occurredAt"].(time.Time).Compare(b["occurredAt"].(time.Time)) })
	view["notifications"], view["history"] = notes, history
	return view, events.Err()
}

func paymentLabel(kind, status string) string {
	switch status {
	case "confirmed":
		if kind == "refund" {
			return "Возврат подтвержден"
		}
		return "Оплачено"
	case "failed":
		return "Оплата отклонена"
	case "cancelling":
		return "Отмена в обработке"
	case "cancelled":
		return "Услуга отменена"
	case "used":
		return "Услуга уже использована, отмена недоступна"
	case "reservation_changed":
		return "Оформление отменено. Срок брони истек или условия изменились"
	case "refund_pending":
		return "Возврат в обработке"
	case "release_unknown":
		return "Поддержка проверяет снятие брони"
	case "refund_unconfirmed":
		return "Поддержка проверяет возврат"
	default:
		return "Поддержка проверяет операцию"
	}
}

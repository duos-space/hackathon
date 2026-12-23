package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/notification"
)

type refundView struct {
	ID         string   `json:"refundId"`
	PaymentID  string   `json:"paymentId"`
	ServiceIDs []string `json:"serviceIds"`
	Amount     int64    `json:"amountKopecks"`
	Status     string   `json:"status"`
}

// Только для владельца после завершения транзакции чтения заказа.
func (b Billing) withPaymentURL(ctx context.Context, token [32]byte, view map[string]any) (map[string]any, error) {
	if payment, ok := view["payment"].(Payment); ok {
		id, _ := view["orderId"].(string)
		if err := b.addPaymentURL(ctx, token, id, &payment); err != nil {
			return nil, err
		}
		view["payment"] = payment
	}
	return view, nil
}

func (p Profile) paymentView(o order, history []checkout.Event) (map[string]any, error) {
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
	}
	// До решения по операции показываем именно согласованные позиции.
	if payment.Status != "failed" && payment.Version != o.Trip.Quote.Version {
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
	view, err := p.issuanceView(o, history)
	if err != nil {
		return nil, err
	}
	history = view["history"].([]checkout.Event)
	// Старый отказ остается в истории. Обновленная бронь ожидает
	// согласования уже другой версии, у которой еще нет платежа.
	if payment.Status != "failed" || payment.Version == o.Trip.Quote.Version {
		view["payment"] = payment
	}
	if payment.Status != "failed" {
		view["acceptedVersion"] = payment.Version
		if paid > 0 {
			view["canCancel"] = o.BookingID != "" && payment.cancellable && (o.OrderStatus == "issuing" || o.OrderStatus == "partial" || o.OrderStatus == "complete")
		}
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
	events, err := p.tx.QueryContext(p.ctx, `SELECT kind,e.status,occurred_at,COALESCE(j.service_id,'') FROM payment_events e
 JOIN payments p USING(payment_id)
 LEFT JOIN issuance_jobs j ON e.kind='cancellation' AND j.id=e.operation_id AND j.order_id=p.order_id
 WHERE p.order_id=? ORDER BY occurred_at,event_id`, o.OrderID)
	if err != nil {
		return nil, err
	}
	defer events.Close()

	for events.Next() {
		var kind, status, service string
		var at time.Time
		if err = events.Scan(&kind, &status, &at, &service); err != nil {
			return nil, err
		}
		if service == "" {
			status = kind + "_" + status
		}
		history = append(history, checkout.Event{Status: status, Time: at, ServiceID: service})
	}
	if err = events.Err(); err != nil {
		return nil, err
	}
	notes, ok := view["notifications"].([]notification.Notification)
	if !ok {
		notes, err = notification.History(p.ctx, p.tx, o.OrderID, p.owner)
		if err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(history, func(a, b checkout.Event) int {
		if n := a.Time.Compare(b.Time); n != 0 {
			return n
		}
		// При совпадении меток итог заказа идет после завершения услуги.
		if a.Status == "complete" && b.Status != "complete" {
			return 1
		}
		if b.Status == "complete" && a.Status != "complete" {
			return -1
		}
		return 0
	})
	if ready, err := p.fixtureReady(o); err != nil {
		return nil, err
	} else if ready && view["gameSegmentId"] != "" {
		view["readiness"] = checkout.Readiness{CanStart: true, Boarding: "event", Reasons: []string{}}
	}
	view["notifications"], view["history"] = notes, history
	return view, nil
}

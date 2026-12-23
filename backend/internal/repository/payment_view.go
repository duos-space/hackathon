package repository

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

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
	notes, loaded := view["notifications"].([]notification.Notification)
	if !loaded {
		notes, err = notification.History(p.ctx, p.tx, o.OrderID, p.owner)
	}
	if err != nil {
		return nil, err
	}
	for _, note := range notes {
		// В автономной репетиции посадку открывает сохраненное событие.
		if note.Kind == "boarding" && o.Session.State.Stage == "revealed" && o.OrderStatus == "complete" &&
			payment.Status == "confirmed" && payment.Version == o.Trip.Quote.Version && payment.Amount == o.Trip.Quote.TotalKopecks && view["gameSegmentId"] != "" {
			view["readiness"] = map[string]any{"canStart": true, "boarding": "event", "reasons": []string{}}
		}
		// После отмены активный состав выписки больше не загружается.
		if o.OrderStatus == "cancelled" && note.Kind == "waiting" && note.ServiceID != "" {
			history = append(history, checkout.Event{Status: "waiting", ServiceID: note.ServiceID, Time: note.OccurredAt})
			continue
		}
		// Уведомления выписки не заменяют последнюю запись статуса заказа.
		if strings.HasPrefix(note.EventID, o.OrderID+"-") {
			continue
		}
		history = append(history, checkout.Event{Status: note.Status, Time: note.OccurredAt})
	}
	slices.SortStableFunc(history, func(a, b checkout.Event) int { return a.Time.Compare(b.Time) })
	view["notifications"], view["history"] = notes, history
	return view, nil
}

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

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

// ReadOrder завершает транзакцию владельца до сетевой проверки формы.
// Повтор согласования возвращает заказ по тем же правилам, что и GET.
func (b Billing) ReadOrder(ctx context.Context, token [32]byte, read func(Profile) (map[string]any, error)) (map[string]any, error) {
	var view map[string]any
	err := b.WithProfile(ctx, token, func(p Profile) error {
		var err error
		view, err = read(p)
		return err
	})
	if err != nil {
		return nil, err
	}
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
		state, err := p.serviceState(o)
		if err != nil {
			return nil, err
		}
		return o.View(o.ID, o.OrderStatus, history, state), nil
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
	state, err := p.serviceState(o)
	if err != nil {
		return nil, err
	}
	view := o.View(o.ID, o.OrderStatus, history, state)
	// Предыдущий отказ остается в истории, но не относится к новому расчету.
	if payment.Status != "failed" || payment.Version == o.Trip.Quote.Version {
		view["payment"] = payment
	}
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
	notes, err := notification.History(p.ctx, p.tx, o.OrderID, p.owner)
	if err != nil {
		return nil, err
	}
	for _, note := range notes {
		history = append(history, checkout.Event{Status: note.Status, Time: note.OccurredAt})
	}
	slices.SortStableFunc(history, func(a, b checkout.Event) int { return a.Time.Compare(b.Time) })
	view["notifications"], view["history"] = notes, history
	return view, nil
}

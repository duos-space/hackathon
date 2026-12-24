package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/notification"
	"github.com/duos-space/hackathon/backend/internal/payments"
)

type Billing struct {
	Checkout
	Provider payments.Provider
}

type Payment struct {
	cancellable bool
	ID          string `json:"paymentId"`
	Version     uint64 `json:"quoteVersion"`
	Amount      int64  `json:"amountKopecks"`
	Currency    string `json:"currency"`
	Status      string `json:"status"`
	URL         string `json:"checkoutUrl,omitempty"`
}

func intent(ctx context.Context, tx *sql.Tx, s checkout.Snapshot) (any, error) {
	id := newID()
	_, err := tx.ExecContext(ctx, `INSERT INTO payments(payment_id,order_id,quote_version,amount_kopecks,creation_attempted)
 VALUES(?,?,?,?,FALSE)`, id, s.Trip.OrderID, s.Trip.Quote.Version, s.Trip.Quote.TotalKopecks)
	return id, err
}

// В журнал команд попадает только неизменяемый ID. При повторе показываем
// актуальный статус, не сохраняя ссылку на форму в истории запросов.
func (b Billing) Start(ctx context.Context, token [32]byte, key, id string, a checkout.Approval) (Payment, error) {
	var create PaymentIntent
	if b.Provider != nil {
		create = intent
	}
	raw, err := b.Approve(ctx, token, key, id, a, create)
	if err != nil {
		return Payment{}, err
	}
	var paymentID string
	data, ok := raw.(json.RawMessage)
	if !ok || json.Unmarshal(data, &paymentID) != nil || !validProfileID(paymentID) {
		return Payment{}, model.ErrInvalidState
	}
	if b.Provider != nil {
		step, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = b.sync(step, paymentID, false)
		cancel()
		if err != nil {
			log.Print("Сверка оплаты будет повторена")
		}
	}
	var result Payment
	err = b.WithProfile(ctx, token, func(p Profile) error {
		if _, e := p.loadOrder(id); e != nil {
			return e
		}
		return scanPayment(p.tx.QueryRowContext(ctx, paymentFields+" WHERE payment_id=? AND order_id=?", paymentID, id), &result)
	})
	if err == nil {
		err = b.addPaymentURL(ctx, token, id, &result)
	}
	return result, err
}

const currentReservation = `NOT EXISTS(SELECT 1 FROM quotes q WHERE q.order_id=payments.order_id AND q.quote_version>payments.quote_version)
 AND EXISTS(SELECT 1 FROM checkout_holds h JOIN checkout_versions v USING(order_id)
 WHERE v.order_id=payments.order_id AND v.quote_version=payments.quote_version
 AND h.booking_id=v.snapshot->>'$.BookingID' AND h.state='held' AND h.deadline>UTC_TIMESTAMP(6))`

// Снимки внутри транзакций никогда не содержат ссылку на форму.
// Добавляем ее только после отдельной сверки поставщика перед ответом.
const paymentFields = `SELECT payment_id,quote_version,amount_kopecks,status,(` + cancellablePayment + `) FROM payments`

func scanPayment(row *sql.Row, p *Payment) error {
	p.Currency = "RUB"
	return row.Scan(&p.ID, &p.Version, &p.Amount, &p.Status, &p.cancellable)
}

func (b Billing) addPaymentURL(ctx context.Context, token [32]byte, id string, payment *Payment) error {
	if payment.Status != "pending" || b.Provider == nil {
		return nil
	}
	approval := checkout.Approval{Version: payment.Version, Total: payment.Amount, Currency: payment.Currency}
	// Срок фоновой сверки магазина не определяет актуальность брони.
	o, err := b.verifyPayment(ctx, id, approval)
	if err != nil {
		return nil
	}
	return b.WithProfile(ctx, token, func(p Profile) error {
		current, err := p.loadOrder(id)
		if err != nil {
			return err
		}
		if err := p.checkHolds(current, o, approval); err != nil {
			if errors.Is(err, model.ErrQuoteChanged) {
				return nil
			}
			return err
		}
		err = p.tx.QueryRowContext(ctx, `SELECT COALESCE(checkout_url,'') FROM payments
 WHERE order_id=? AND payment_id=? AND quote_version=? AND status='pending' AND provider_id IS NOT NULL FOR SHARE`,
			id, payment.ID, payment.Version).Scan(&payment.URL)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
}

type operation struct {
	payments.Operation
	payment           string
	verified, expired bool
}

// Блокировка на время сетевого вызова заменена короткой арендой. После
// остановки процесса работу продолжит другой экземпляр с тем же ключом.
func (b Billing) sync(ctx context.Context, key string, refund bool) error {
	query := `UPDATE payments SET next_check=UTC_TIMESTAMP(6)+INTERVAL 20 SECOND
 WHERE payment_id=? AND next_check<=UTC_TIMESTAMP(6) AND status IN ('checking','pending','confirmed')`
	read := `SELECT payment_id,order_id,quote_version,amount_kopecks,COALESCE(provider_id,''),'',
 verified_at IS NOT NULL,created_at<=UTC_TIMESTAMP(6)-INTERVAL 23 HOUR FROM payments WHERE payment_id=?`
	if refund {
		query = `UPDATE payment_refunds SET next_check=UTC_TIMESTAMP(6)+INTERVAL 20 SECOND
 WHERE refund_id=? AND next_check<=UTC_TIMESTAMP(6) AND status IN ('checking','pending')`
		read = `SELECT p.payment_id,p.order_id,p.quote_version,r.amount_kopecks,COALESCE(r.provider_id,''),p.provider_id,
 FALSE,r.created_at<=UTC_TIMESTAMP(6)-INTERVAL 23 HOUR FROM payment_refunds r JOIN payments p USING(payment_id)
 WHERE r.refund_id=? AND p.verified_at IS NOT NULL`
	}
	res, err := b.DB.ExecContext(ctx, query, key)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n == 0 {
		return e
	}
	var op operation
	op.Key = key
	if err = b.DB.QueryRowContext(ctx, read, key).Scan(&op.payment, &op.OrderID, &op.Version, &op.Amount, &op.ProviderID, &op.PaymentID, &op.verified, &op.expired); err != nil {
		return err
	}
	if op.verified {
		return b.decide(ctx, op)
	}
	if !refund && op.ProviderID == "" {
		return b.createOrRecover(ctx, op)
	}
	if op.expired && op.ProviderID == "" {
		return b.transfer(ctx, op, "unknown_operation")
	}
	result, syncErr := b.Provider.Sync(ctx, op.Operation)
	if syncErr != nil || result.ID == "" || op.ProviderID != "" && result.ID != op.ProviderID {
		result = payments.Result{}
	}
	if refund {
		return b.saveRefund(ctx, op, result)
	}
	// Найденная у провайдера операция может все еще ожидать оплату,
	// хотя у поставщика уже нет мест. Не возвращаем даже сохраненную ссылку.
	if result.Status == "pending" && b.checkReservation(ctx, op) != nil {
		result = payments.Result{ID: result.ID, Status: "checking"}
	}
	return b.savePayment(ctx, op, result)
}

func (b Billing) checkReservation(ctx context.Context, op operation) error {
	approval := checkout.Approval{Version: op.Version, Total: op.Amount, Currency: "RUB"}
	o, err := b.verifyPayment(ctx, op.OrderID, approval)
	if err != nil {
		return err
	}
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, current, err := b.payingOrder(ctx, tx, op.OrderID)
	if err != nil {
		return err
	}
	return p.checkHolds(current, o, approval)
}

func (p Profile) checkHolds(current, o order, approval checkout.Approval) error {
	if current.OrderStatus != "paying" || current.BookingID != o.BookingID || !current.Matches(approval) {
		return model.ErrQuoteChanged
	}
	now := time.Now()
	if !now.Before(issueDeadline(current.Trip, now, p.games.now())) {
		return model.ErrQuoteChanged
	}
	return p.lockHolds(current)
}

// До POST фиксируем попытку отдельно от намерения. После перезапуска
// отказ повторного запроса уже не доказывает отсутствие первого платежа.
func (b Billing) createOrRecover(ctx context.Context, op operation) error {
	var attempted, current bool
	var created time.Time
	err := b.DB.QueryRowContext(ctx, `SELECT creation_attempted,created_at,`+currentReservation+`
 FROM payments WHERE payment_id=? AND provider_id IS NULL AND status='checking'`, op.Key).Scan(&attempted, &created, &current)
	if err != nil {
		return err
	}
	if !attempted && (!current || op.expired) {
		return b.savePayment(ctx, op, payments.Result{Status: "canceled"})
	}
	if op.expired {
		return b.transfer(ctx, op, "unknown_operation")
	}
	var check error
	if current {
		check = b.checkReservation(ctx, op)
	}
	if !attempted && check != nil {
		if errors.Is(check, model.ErrQuoteChanged) {
			return b.savePayment(ctx, op, payments.Result{Status: "canceled"})
		}
		// Магазин еще не вызывали. Оставляем creation_attempted=FALSE и
		// повторяем проверку после истечения текущей аренды задания.
		return nil
	}
	if !current || check != nil {
		// Повтор POST мог бы впервые создать платеж по недействительной брони.
		// Из списка берем только ID для последующего прямого GET.
		id, err := b.Provider.FindPayment(ctx, op.Operation, created)
		if err != nil || id == "" {
			_, err = b.DB.ExecContext(ctx, `UPDATE payments SET next_check=UTC_TIMESTAMP(6)+INTERVAL 5 MINUTE
 WHERE payment_id=? AND provider_id IS NULL AND status='checking' AND next_check IS NOT NULL`, op.Key)
			return err
		}
		return b.savePayment(ctx, op, payments.Result{ID: id, Status: "checking"})
	}
	if !attempted {
		res, err := b.DB.ExecContext(ctx, `UPDATE payments SET creation_attempted=TRUE
 WHERE payment_id=? AND creation_attempted=FALSE AND provider_id IS NULL AND status='checking' AND `+currentReservation, op.Key)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return err
		}
	}
	result, err := b.Provider.Sync(ctx, op.Operation)
	if !attempted && errors.Is(err, payments.ErrCreationRejected) {
		result = payments.Result{Status: "canceled"}
	} else if err != nil || result.ID == "" {
		result = payments.Result{}
	}
	return b.savePayment(ctx, op, result)
}

func (b Billing) savePayment(ctx context.Context, op operation, r payments.Result) error {
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	if err = tx.QueryRowContext(ctx, "SELECT order_status FROM account_trips WHERE order_id=? FOR UPDATE", op.OrderID).Scan(&state); err != nil {
		return err
	}
	if state != "paying" {
		return nil
	}
	status := "checking"
	switch r.Status {
	case "pending":
		status = "pending"
	case "succeeded":
		status = "confirmed"
	case "canceled":
		status = "failed"
	}
	res, err := tx.ExecContext(ctx, `UPDATE payments SET provider_id=COALESCE(provider_id,NULLIF(?,'')),
 checkout_url=IF(? IN ('pending','checking'),COALESCE(NULLIF(?,''),checkout_url),NULL),status=?,
 verified_at=IF(?='confirmed',UTC_TIMESTAMP(6),NULL),
 next_check=IF(?='failed',NULL,UTC_TIMESTAMP(6)+INTERVAL 5 SECOND)
 WHERE payment_id=? AND status IN ('pending','checking') AND (provider_id IS NULL OR provider_id=? OR ?='')`,
		r.ID, status, r.URL, status, status, status, op.Key, r.ID, r.ID)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return e
	}
	if status == "failed" {
		if err = dropHolds(ctx, tx, op.OrderID); err != nil {
			return err
		}
	}
	if op.expired && (status == "checking" || status == "pending") {
		if err = event(ctx, tx, op, "support", "payment_unconfirmed", "open_order"); err != nil {
			return err
		}
	}
	if status == "failed" || status == "confirmed" {
		if err = event(ctx, tx, op, "payment", status, "open_order"); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if status == "confirmed" {
		return b.decide(ctx, op)
	}
	if status == "failed" {
		return b.releaseOrRefer(ctx, op)
	}
	return nil
}

func (b Billing) decide(ctx context.Context, op operation) error {
	paid := checkout.Approval{Version: op.Version, Total: op.Amount, Currency: "RUB"}
	err := b.BeforeIssue(ctx, op.OrderID, paid, func(tx *sql.Tx, s checkout.Snapshot, issue bool) error {
		res, e := tx.ExecContext(ctx, `UPDATE payments SET next_check=NULL WHERE payment_id=? AND order_id=? AND status='confirmed' AND verified_at IS NOT NULL AND next_check IS NOT NULL`, op.Key, op.OrderID)
		if e != nil {
			return e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return model.ErrInvalidState
		}
		if issue {
			return nil
		}
		return refundUnissued(ctx, tx, op.payment)
	})
	if errors.Is(err, model.ErrQuoteChanged) {
		// BeforeIssue уже попытался освободить резерв. Сбой или перезапуск
		// восстанавливается также фоновой проверкой незавершенных снятий.
		return b.checkRelease(ctx, op)
	}
	return err
}

func refundUnissued(ctx context.Context, tx *sql.Tx, payment string) error {
	op := operation{payment: payment, Operation: payments.Operation{Key: payment}}
	if err := event(ctx, tx, op, "cancellation", "reservation_changed", "new_search"); err != nil {
		return err
	}
	return QueueRefund(ctx, tx, payment, nil)
}

func (b Billing) releaseOrRefer(ctx context.Context, op operation) error {
	if b.Supplier != nil && b.release(ctx, op.OrderID) == nil {
		return nil
	}
	return b.checkRelease(ctx, op)
}

// После отказа владелец может повторно забронировать тот же заказ.
// Поддержка получает обращение только по брони конкретного платежа.
const releasingPayment = ` FROM payments p
 JOIN checkout_versions v USING(order_id,quote_version)
 JOIN checkout_holds h ON h.order_id=p.order_id AND h.booking_id=v.snapshot->>'$.BookingID'
 WHERE h.state='releasing' AND p.status IN ('failed','refund_pending','refunded')`

func (b Billing) checkRelease(ctx context.Context, op operation) error {
	var pending bool
	if err := b.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 "+releasingPayment+" AND p.payment_id=?)", op.payment).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return b.transfer(ctx, op, "release_unknown")
	}
	return nil
}

func event(ctx context.Context, tx *sql.Tx, op operation, kind, status, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO payment_events(event_id,payment_id,operation_id,kind,status,action)
 VALUES(?,?,?,?,?,?) ON DUPLICATE KEY UPDATE event_id=event_id`, newID(), op.payment, op.Key, kind, status, action)
	if err != nil {
		return err
	}
	var message notification.Event
	err = tx.QueryRowContext(ctx, `SELECT t.order_id,t.account_id,e.event_id,e.occurred_at
 FROM payment_events e JOIN payments p USING(payment_id) JOIN account_trips t USING(order_id)
 WHERE e.operation_id=? AND e.kind=? AND e.status=?`, op.Key, kind, status).Scan(&message.OrderID, &message.RecipientID, &message.EventID, &message.OccurredAt)
	if err != nil {
		return err
	}
	message.Type = status
	switch {
	case kind == "payment" && status == "confirmed":
		message.Type = "paid"
	case kind == "payment" && status == "failed":
		message.Type = "payment_failed"
	case kind == "refund" && status == "confirmed":
		message.Type = "refunded"
	}
	if err = notification.Record(ctx, tx, message); err != nil || kind != "support" {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO manager_case_assignments(case_id)
 SELECT event_id FROM payment_events WHERE operation_id=? AND kind='support' AND status=?
 ON DUPLICATE KEY UPDATE case_id=case_id`, op.Key, status)
	return err
}

func (b Billing) transfer(ctx context.Context, op operation, status string) error {
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Не создаем второе обращение по тому же возврату при остановке повторов.
	reason := status
	if op.PaymentID != "" && status == "unknown_operation" {
		reason = "refund_unconfirmed"
	}
	if err = event(ctx, tx, op, "support", reason, "open_order"); err != nil {
		return err
	}
	if status == "unknown_operation" {
		q := "UPDATE payments SET next_check=NULL WHERE payment_id=? AND provider_id IS NULL"
		if op.PaymentID != "" {
			q = "UPDATE payment_refunds SET next_check=NULL WHERE refund_id=? AND provider_id IS NULL"
		}
		if _, err = tx.ExecContext(ctx, q, op.Key); err != nil {
			return err
		}
	}
	return tx.Commit()
}

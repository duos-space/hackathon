package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/notification"
	"github.com/duos-space/hackathon/backend/internal/payments"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

// Для матрицы платежей нужен уже авторизованный владелец. Регистрация
// через HTTP отдельно проверяется в TestMySQLAccounts и TestMySQLCheckout.
func paymentOwner(t *testing.T, db *sql.DB, guest [32]byte, games repository.Sessions) (model.AccountSession, *http.Cookie) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var account model.AccountSession
	account.AccountID, err = (repository.Accounts{}).CreateAccount(ctx, tx, rand.Text(), []byte("disabled"), "user")
	if err != nil {
		t.Fatal(err)
	}
	account.TripID, err = games.Bind(ctx, tx, guest, 2, account.AccountID, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	var random [32]byte
	rand.Read(random[:])
	value := base64.RawURLEncoding.EncodeToString(random[:])
	hash := sha256.Sum256([]byte(value))
	if _, err = tx.ExecContext(ctx, `INSERT INTO account_sessions(token_hash,account_id,trip_id,offline_binding,expires_at,idle_expires_at)
 VALUES(?,?,?,LOWER(HEX(RANDOM_BYTES(16))),UTC_TIMESTAMP(6)+INTERVAL 1 HOUR,UTC_TIMESTAMP(6)+INTERVAL 1 HOUR)`, hash[:], account.AccountID, account.TripID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return account, &http.Cookie{Name: "account_session", Value: value}
}

type testProvider struct {
	mu     sync.Mutex
	status string
	calls  []payments.Operation
}

func (p *testProvider) Sync(_ context.Context, op payments.Operation) (payments.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, op)
	if p.status == "" {
		return payments.Result{}, errors.New("ответ потерян")
	}
	r := payments.Result{ID: "test-" + op.Key, Status: p.status}
	if p.status == "pending" && op.PaymentID == "" && op.ProviderID == "" {
		r.URL = "https://payments.example.invalid/demo"
	}
	return r, nil
}

func TestMySQLPayments(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL")
	}
	for _, outcome := range []string{"issue", "failed", "late", "changed", "changed-at-issue", "incomplete", "version", "unknown", "window"} {
		t.Run(outcome, func(t *testing.T) { checkCheckout(t, "payment-"+outcome) })
	}
}

type paidOrder struct {
	Status                                       string
	Payment                                      repository.Payment
	PaidKopecks, RefundedKopecks, BalanceKopecks int64
	AcceptedVersion                              uint64
	Refunds                                      []struct {
		AmountKopecks     int64
		Status, PaymentID string
		ServiceIDs        []string
	}
	Services []struct {
		Status      string
		Reservation struct{ Status string }
	}
	Notifications []notification.Notification
	History       []checkout.Event
	Quote         checkout.Quote
}

func checkPayment(t *testing.T, b repository.Billing, provider *testProvider, holds *testHolds, token [32]byte, id string, total int64, outcome string, request func(string, string, string, string, int, any), refresh func(int, string, int), replayAgreement func()) {
	t.Helper()
	ctx := t.Context()
	db := b.DB
	path := "/orders/" + id
	defer func() {
		for _, q := range []string{
			"DELETE FROM order_notifications WHERE order_id=?",
			"DELETE a FROM manager_case_assignments a JOIN payment_events e ON e.event_id=a.case_id JOIN payments p USING(payment_id) WHERE p.order_id=?",
			"DELETE e FROM payment_events e JOIN payments p USING(payment_id) WHERE p.order_id=?",
			"DELETE l FROM refund_lines l JOIN payments p USING(payment_id) WHERE p.order_id=?",
			"DELETE r FROM payment_refunds r JOIN payments p USING(payment_id) WHERE p.order_id=?",
			"DELETE FROM payments WHERE order_id=?",
		} {
			if _, err := db.Exec(q, id); err != nil {
				t.Error(err)
			}
		}
	}()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	read := func() paidOrder { t.Helper(); var o paidOrder; request("GET", path, "", "", 200, &o); return o }
	advance := func() {
		t.Helper()
		exec("UPDATE payments SET next_check=UTC_TIMESTAMP(6) WHERE order_id=? AND next_check IS NOT NULL", id)
		exec("UPDATE payment_refunds r JOIN payments p USING(payment_id) SET r.next_check=UTC_TIMESTAMP(6) WHERE p.order_id=? AND r.next_check IS NOT NULL", id)
		err := b.ReconcilePayments(ctx)
		if holds.scenario == "unknown" {
			if !errors.Is(err, inventory.ErrUnavailable) {
				t.Fatal("не обнаружена потеря ответа", err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	body := fmt.Sprintf(`{"quoteVersion":2,"totalKopecks":%d,"currency":"RUB"}`, total)
	request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":2,"totalKopecks":%d,"currency":"RUB"}`, total+1), "wrong", 409, nil)
	if outcome == "payment-issue" {
		var group sync.WaitGroup
		for range 2 {
			group.Go(func() {
				_, err := b.Start(ctx, token, "pay", id, checkout.Approval{Version: 2, Total: total, Currency: "RUB"})
				if err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
	}
	var first repository.Payment
	request("POST", path+"/payments", body, "pay", 200, &first)
	if first.Status != "checking" || first.ID == "" || len(provider.calls) != 1 || provider.calls[0].Key != first.ID || provider.calls[0].Amount != total {
		t.Fatal("потеря ответа или дубли", first, len(provider.calls))
	}
	request("POST", path+"/payments", body, "second", 409, nil)
	request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":2,"totalKopecks":%d,"currency":"RUB"}`, total+1), "pay", 409, nil)
	if outcome == "payment-window" {
		exec("UPDATE payments SET created_at=UTC_TIMESTAMP(6)-INTERVAL 24 HOUR WHERE order_id=?", id)
		advance()
		advance()
		if len(provider.calls) != 1 || len(read().Notifications) != 1 {
			t.Fatal("повтор вне окна идемпотентности")
		}
		return
	}
	request("POST", "/payments/notifications", `{"type":"notification","event":"unknown"}`, "", 422, nil)
	provider.status = "pending"
	advance()
	for range 2 {
		request("POST", "/payments/notifications", `{"type":"notification","event":"payment.succeeded","object":{"paid":true}}`, "", 200, nil)
	}
	if o := read(); o.Payment.URL == "" || o.PaidKopecks != 0 || o.Status != "paying" || provider.calls[1].Key != first.ID {
		t.Fatal("уведомление подтвердило оплату", o)
	}
	if outcome == "payment-failed" {
		exec("UPDATE payments SET created_at=UTC_TIMESTAMP(6)-INTERVAL 24 HOUR WHERE order_id=?", id)
		provider.status = ""
		advance()
		if p := read().Payment; p.Status != "checking" || p.URL != "" {
			t.Fatal("ссылка во время сверки")
		}
		provider.status = "pending"
		advance()
		if read().Payment.URL == "" || len(read().Notifications) != 1 {
			t.Fatal("форма не восстановлена")
		}
	}
	provider.status = "succeeded"
	switch outcome {
	case "payment-failed":
		provider.status = "canceled"
	case "payment-late":
		exec("UPDATE checkout_holds SET deadline=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE order_id=? AND state='held'", id)
	case "payment-changed":
		holds.scenario = "fee"
	case "payment-unknown":
		holds.scenario = "unknown"
	case "payment-version":
		exec(`INSERT INTO quotes (order_id,quote_version,supplier_version,currency,total_kopecks,valid_until)
 SELECT order_id,3,supplier_version,currency,total_kopecks,valid_until FROM quotes WHERE order_id=? AND quote_version=2`, id)
		exec(`INSERT INTO checkout_versions(order_id,quote_version,snapshot)
 SELECT order_id,3,JSON_SET(snapshot,'$.Trip.Quote.version',3) FROM checkout_versions WHERE order_id=? AND quote_version=2`, id)
		if read().Payment.URL != "" {
			t.Fatal("ссылка на оплату старой версии")
		}
	}
	advance()
	o := read()
	if outcome == "payment-failed" {
		if o.Payment.Status != "failed" || o.PaidKopecks != 0 || o.Status != "draft" || holds.held {
			t.Fatal("неверный отказ", o)
		}
		// Снятие другой брони этого заказа не относится к старому отказу.
		exec(`INSERT INTO checkout_holds(booking_id,order_id,state,deadline)
 VALUES(REPLACE(UUID(),'-',''),?,'releasing',UTC_TIMESTAMP(6))`, id)
		advance()
		if len(o.Notifications) != 2 || len(read().Notifications) != len(o.Notifications) {
			t.Fatal("лишнее обращение по другой брони")
		}
		request("POST", path+"/payments", body, "old-version", 409, nil)
		refresh(2, "refresh-after-failure", 200)
		updated := read()
		if updated.Status != "reserved" || updated.Quote.Version != 3 || updated.Payment.Status != "failed" || updated.AcceptedVersion != 0 {
			t.Fatal("после отказа не получена новая версия", updated)
		}
		provider.status = "pending"
		var next repository.Payment
		request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":3,"totalKopecks":%d,"currency":"RUB"}`, updated.Quote.TotalKopecks), "pay-new", 200, &next)
		current := read()
		if next.ID == "" || next.ID == first.ID || next.Status != "pending" || current.AcceptedVersion != 3 || current.Payment.ID != next.ID || len(current.Notifications) != 2 || current.Notifications[1].Status != "Оплата отклонена" {
			t.Fatal("не удалось повторить оплату с сохранением истории", current)
		}
		return
	}
	if outcome == "payment-unknown" {
		if o.Status != "paying" || o.Payment.Status != "confirmed" {
			t.Fatal("не дождались сверки", o)
		}
		holds.scenario = "price"
		advance()
		o = read()
	}
	if o.PaidKopecks != total || o.BalanceKopecks != total || o.AcceptedVersion != 2 || o.Payment.URL != "" || len(provider.calls) != 3 || provider.calls[2].ProviderID != "test-"+first.ID {
		t.Fatal("суммы или повтор", o)
	}
	if outcome == "payment-issue" || outcome == "payment-unknown" {
		advance()
		if o.Status != "issuing" || o.Services[0].Status != "issuing" || o.Payment.Status != "confirmed" || len(provider.calls) != 3 || len(o.Notifications) != 1 || o.Notifications[0].Status != "Оплачено" {
			t.Fatal("выписка", o)
		}
		if outcome == "payment-unknown" {
			checkJobCount(t, db, id, 4)
			queue := repository.Issuance{Accounts: b.Accounts, Supplier: holds}
			for range 4 {
				if done, err := queue.ProcessOne(ctx); !done || err != nil {
					t.Fatal("выписка после подтверждения", err)
				}
			}
			current := read()
			if current.Status != "partial" || current.Payment.Status != "confirmed" || current.PaidKopecks != total || current.BalanceKopecks != total {
				t.Fatal("при выписке потерян платеж")
			}
			counts := map[string]int{}
			for _, n := range current.Notifications {
				counts[n.Kind]++
			}
			if len(current.Notifications) != 3 || counts["payment"] != 1 || counts["issue"] != 1 || counts["waiting"] != 1 {
				t.Fatal("история заказа", counts)
			}
			return
		}
		refund := func(ids []string) {
			tx, err := db.BeginTx(ctx, &sql.TxOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err = repository.QueueRefund(ctx, tx, first.ID, ids); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
		refund([]string{"hotel"})
		refund([]string{"hotel"})
		advance()
		partial := read()
		if partial.Payment.Status != "partially_refunded" || len(partial.Refunds) != 1 || partial.BalanceKopecks <= 0 || partial.BalanceKopecks >= total {
			t.Fatal("частичный возврат", partial)
		}
		refund(nil)
		refund(nil)
		advance()
		full := read()
		queue := repository.Issuance{Accounts: b.Accounts, Supplier: holds}
		if worked, e := queue.ProcessOne(ctx); e != nil || worked {
			t.Fatal("выписка после возврата", e)
		}
		if full.Payment.Status != "refunded" || full.BalanceKopecks != 0 || len(full.Refunds) != 2 || full.RefundedKopecks != total {
			t.Fatal("остаток", full)
		}
		replayAgreement()
		return
	}
	if outcome == "payment-changed-at-issue" || outcome == "payment-incomplete" {
		checkJobCount(t, db, id, 4)
		holds.scenario = "changed-at-issue"
		queue := repository.Issuance{Accounts: b.Accounts, Supplier: holds}
		var waiting time.Time
		if outcome == "payment-incomplete" {
			exec("UPDATE issuance_jobs SET run_at=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE order_id=? AND service_id='hotel'", id)
			legs := holds.Services[0].Segments
			original := legs[1]
			legs[1] = legs[0]
			if done, err := queue.ProcessOne(ctx); !done || err != nil {
				t.Fatal("сверка неполного ответа", err)
			}
			legs[1] = original
			current := read()
			if current.Status != "issuing" || current.Payment.Status != "confirmed" || len(current.Refunds) != 0 || !holds.held {
				t.Fatal("возврат при неполном ответе", current)
			}
			var result string
			if err := db.QueryRow("SELECT result FROM issuance_attempts a JOIN issuance_jobs j ON j.id=a.job_id WHERE j.order_id=? AND j.service_id='hotel' AND j.phase='ready'", id).Scan(&result); err != nil || result != "unknown" {
				t.Fatal("не назначена сверка", result, err)
			}
			waiting = checkWaiting(t, current)
		}
		if done, err := queue.ProcessOne(ctx); !done || err != nil {
			t.Fatal("отмена до первой выписки", err)
		}
		if done, err := queue.ProcessOne(ctx); done || err != nil {
			t.Fatal("остались активные задания после отмены", err)
		}
		o = read()
		if !waiting.IsZero() && !checkWaiting(t, o).Equal(waiting) {
			t.Fatal("время ожидания изменилось после отмены")
		}
	} else {
		checkJobCount(t, db, id, 0)
	}
	if o.Status != "cancelled" || o.Services[0].Status != "cancelled" || holds.held || o.Payment.Status != "refund_pending" || len(o.Refunds) != 1 || o.Refunds[0].AmountKopecks != total || len(o.Refunds[0].ServiceIDs) != 4 {
		t.Fatal("компенсация", o)
	}
	if outcome == "payment-late" {
		// Перезапуск после фиксации отмены до попытки освобождения.
		exec("UPDATE checkout_holds SET state='releasing' WHERE order_id=? AND state='released' LIMIT 1", id)
	}
	provider.status = ""
	advance()
	advance()
	pending := read()
	wantEvents := 4
	if outcome == "payment-incomplete" {
		wantEvents++
	}
	if outcome == "payment-late" {
		wantEvents++
	}
	if pending.RefundedKopecks != 0 || len(pending.Notifications) != wantEvents || pending.Payment.Status != "refund_pending" {
		t.Fatal("передача поддержке", pending)
	}
	var finishCase func()
	if outcome == "payment-changed" {
		finishCase = checkRefundCase(t, db, id, request)
	}
	provider.status = "succeeded"
	advance()
	advance()
	if finishCase != nil {
		finishCase()
	}
	final := read()
	if len(provider.calls) != 6 || provider.calls[3].Key != provider.calls[5].Key || provider.calls[5].PaymentID != "test-"+first.ID || final.RefundedKopecks != total || final.BalanceKopecks != 0 || final.Payment.Status != "refunded" || len(final.Refunds) != 1 {
		t.Fatal("дубли или потеря возврата", final)
	}
}

func checkWaiting(t *testing.T, o paidOrder) time.Time {
	t.Helper()
	var history, note []time.Time
	for _, e := range o.History {
		if e.Status == "waiting" && e.ServiceID == "hotel" {
			history = append(history, e.Time)
		}
	}
	for _, n := range o.Notifications {
		if n.Kind == "waiting" && n.ServiceID == "hotel" {
			note = append(note, n.OccurredAt)
		}
	}
	if len(history) != 1 || len(note) != 1 || history[0].IsZero() || !history[0].Equal(note[0]) {
		t.Fatal("ожидание отеля в истории и уведомлениях", history, note)
	}
	return history[0]
}

func checkRefundCase(t *testing.T, db *sql.DB, order string, request func(string, string, string, string, int, any)) func() {
	t.Helper()
	const path = "/staff/payment-cases"
	var actor string
	if err := db.QueryRow("SELECT account_id FROM account_trips WHERE order_id=?", order).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	setRole := func(role string, permissions string) {
		t.Helper()
		if _, err := db.Exec("UPDATE accounts SET role=?,permissions=? WHERE id=?", role, permissions, actor); err != nil {
			t.Fatal(err)
		}
	}
	request("GET", path, "", "", 403, nil)
	setRole("manager", `["view"]`)
	var page repository.PaymentCases
	request("GET", path, "", "", 200, &page)
	var item repository.PaymentCase
	for _, v := range page.Items {
		if v.Order == order {
			item = v
		}
	}
	if item.ID == "" || item.Reason != "refund_unconfirmed" || item.Status != "open" || item.Mine || item.Resolved || item.Time.IsZero() {
		t.Fatal("обращение по неподтвержденному возврату", item)
	}
	actions := path + "/" + item.ID + "/actions"
	const claim = `{"action":"claim"}`
	const closeCase = `{"action":"close"}`
	request("POST", actions, claim, "take", 403, nil)
	setRole("manager", `["view","edit"]`)
	for range 2 {
		var claimed repository.PaymentCase
		request("POST", actions, claim, "take", 200, &claimed)
		if claimed.Status != "in_progress" || !claimed.Mine || claimed.Resolved {
			t.Fatal("повтор взятия обращения", claimed)
		}
	}
	request("POST", actions, closeCase, "take", 409, nil)
	request("POST", actions, closeCase, "early", 409, nil)
	return func() {
		var closed repository.PaymentCase
		request("POST", actions, closeCase, "finish", 200, &closed)
		if closed.ID != item.ID || closed.Status != "closed" || !closed.Resolved || !closed.Mine {
			t.Fatal("закрытие после сверки", closed)
		}
		setRole("user", "[]")
	}
}

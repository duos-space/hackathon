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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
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
	mu      sync.Mutex
	status  string
	calls   []payments.Operation
	lookups int
}

func (p *testProvider) FindPayment(_ context.Context, op payments.Operation, created time.Time) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lookups++
	if created.IsZero() || op.ProviderID != "" || op.PaymentID != "" || p.status == "" {
		return "", errors.New("платеж не найден")
	}
	return "test-" + op.Key, nil
}

func (p *testProvider) Sync(_ context.Context, op payments.Operation) (payments.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, op)
	if p.status == "rejected" {
		return payments.Result{}, payments.ErrCreationRejected
	}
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
	for _, outcome := range []string{
		"demo", "departed", "departure-pending", "retry", "issue", "failed", "release", "late", "changed", "version", "unknown", "window",
		"rejected", "retry-rejected", "expired", "superseded", "lost-hold", "lost-supplier", "different-fare", "refund-window", "unsent",
		"unsent-lost", "unsent-unknown", "unsent-fare", "pending-lost", "pending-unknown", "staff",
	} {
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
	Notifications []struct{ Kind, Status string }
}

func checkPayment(t *testing.T, api http.Handler, b repository.Billing, provider *testProvider, holds *testHolds, token [32]byte, id string, total int64, outcome string, request func(string, string, string, string, int, any), replayAgreement func()) {
	t.Helper()
	ctx := t.Context()
	db := b.DB
	path := "/orders/" + id
	defer func() {
		for _, q := range []string{
			"DELETE d FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id WHERE n.order_id=?",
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
		if holds.scenario == "unknown" && outcome == "payment-unknown" {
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
	if outcome == "payment-departed" {
		holds.schedule = holds.Services[0].Segments[0].Departure
		request("POST", path+"/payments", body, "pay", 409, nil)
		if len(provider.calls) != 0 || holds.held || read().Payment.ID != "" {
			t.Fatal("платеж или бронь после отправления")
		}
		checkJobCount(t, db, id, 0)
		return
	}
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
	if strings.HasPrefix(outcome, "payment-unsent") {
		// Остановка после фиксации согласия, до первого запроса к магазину.
		_, err := b.Approve(ctx, token, "pay", id, checkout.Approval{Version: 2, Total: total, Currency: "RUB"}, func(ctx context.Context, tx *sql.Tx, s checkout.Snapshot) (any, error) {
			_, err := tx.ExecContext(ctx, `INSERT INTO payments(payment_id,order_id,quote_version,amount_kopecks,creation_attempted)
 VALUES(LOWER(HEX(RANDOM_BYTES(16))),?,?,?,FALSE)`, id, s.Trip.Quote.Version, total)
			return id, err
		})
		if err != nil {
			t.Fatal(err)
		}
		provider.status = "pending"
		switch outcome {
		case "payment-unsent-lost":
			holds.held = false
		case "payment-unsent-fare":
			holds.scenario = "fee"
		case "payment-unsent-unknown":
			previous := holds.scenario
			holds.scenario = "unknown"
			advance()
			var attempted bool
			if err := db.QueryRowContext(ctx, "SELECT creation_attempted FROM payments WHERE order_id=?", id).Scan(&attempted); err != nil {
				t.Fatal(err)
			}
			if o := read(); attempted || !holds.held || o.Status != "paying" || o.Payment.Status != "checking" ||
				o.Payment.URL != "" || len(provider.calls) != 0 || provider.lookups != 0 {
				t.Fatal("неизвестная бронь до первой отправки", o.Status, o.Payment.Status, attempted)
			}
			holds.scenario = previous
			advance()
			if o := read(); o.Payment.URL == "" || len(provider.calls) != 1 || provider.lookups != 0 {
				t.Fatal("оплата не возобновилась после сверки", o.Status, o.Payment.Status, len(provider.calls), provider.lookups)
			}
			return
		default:
			exec("UPDATE checkout_holds SET deadline=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE booking_id=?", holds.ID)
		}
		advance()
		if o := read(); o.Status != "draft" || o.Payment.Status != "failed" || o.Payment.URL != "" ||
			len(provider.calls) != 0 || provider.lookups != 0 || holds.held {
			t.Fatal("первичный запрос без брони", o.Status, o.Payment.Status, len(provider.calls))
		}
		return
	}
	if outcome == "payment-staff" {
		provider.status = "pending"
		var first repository.Payment
		request("POST", path+"/payments", body, "pay", 200, &first)
		if first.Status != "pending" || first.URL == "" {
			t.Fatal("нет ссылки для владельца")
		}
		manager := rand.Text()
		var raw [32]byte
		rand.Read(raw[:])
		cookie := base64.RawURLEncoding.EncodeToString(raw[:])
		hash := sha256.Sum256([]byte(cookie))
		exec("INSERT INTO accounts(id,login,password_hash,role,permissions) VALUES (?,?,?,'manager',JSON_ARRAY('view'))", manager, manager, []byte{1})
		defer exec("DELETE FROM accounts WHERE id=?", manager)
		exec(`INSERT INTO account_sessions(token_hash,account_id,offline_binding,expires_at,idle_expires_at)
 VALUES(?,?,?,UTC_TIMESTAMP(6)+INTERVAL 1 HOUR,UTC_TIMESTAMP(6)+INTERVAL 1 HOUR)`, hash[:], manager, rand.Text())
		defer exec("DELETE FROM account_sessions WHERE account_id=?", manager)
		get := staffReader(t, api, cookie)
		want := first
		want.URL = ""
		for _, protected := range []bool{false, true} {
			if protected {
				exec("UPDATE accounts SET permissions=JSON_ARRAY('view','protected') WHERE id=?", manager)
			}
			var card struct {
				Payment    repository.Payment
				Passengers []checkout.Passenger
				Consents   []checkout.ConsentRecord
				Documents  []checkout.Document
			}
			response := get(path, 200, &card)
			if card.Payment != want || strings.Contains(response, `"checkoutUrl"`) {
				t.Fatalf("protected=%t: нужен текущий платеж без ссылки, статус %q", protected, card.Payment.Status)
			}
			if !protected && (len(card.Documents) != 0 || len(card.Consents) != 0 || len(card.Passengers) == 0 || card.Passengers[0].DisplayName != "Пассажир №1") {
				t.Fatal("нет маскирования данных пассажиров")
			}
			if protected && len(card.Consents) == 0 {
				t.Fatal("не применилось право protected")
			}
		}
		if read().Payment != first || len(provider.calls) != 1 {
			t.Fatal("после просмотра менеджером платеж владельца изменился")
		}
		return
	}
	if outcome == "payment-pending-lost" || outcome == "payment-pending-unknown" {
		provider.status = "pending"
		var first, replay repository.Payment
		request("POST", path+"/payments", body, "pay", 200, &first)
		if first.URL == "" || first.Status != "pending" || read().Payment.URL != first.URL {
			t.Fatal("для действующей брони нет формы")
		}
		if outcome == "payment-pending-lost" {
			holds.held = false
		} else {
			holds.scenario = "unknown"
		}
		// Не сдвигаем next_check. Клиент запрашивает форму до фоновой сверки.
		request("POST", path+"/payments", body, "pay", 200, &replay)
		current := read().Payment
		replayAgreement()
		if first.ID != replay.ID || first.ID != current.ID || replay.URL != "" || current.URL != "" ||
			len(provider.calls) != 1 || provider.lookups != 0 {
			t.Fatal("устаревшая форма", replay.URL != "", current.URL != "", len(provider.calls))
		}
		advance()
		if len(provider.calls) != 2 || provider.calls[1].ProviderID != "test-"+first.ID || read().Payment.URL != "" {
			t.Fatal("не продолжена сверка по ID")
		}
		return
	}
	if outcome == "payment-rejected" {
		provider.status = "rejected"
		request("POST", path+"/payments", body, "pay", 200, nil)
		advance()
		request("POST", path+"/payments", body, "pay", 200, nil)
		if o := read(); o.Status != "draft" || o.Payment.Status != "failed" || len(provider.calls) != 1 || holds.held || len(o.Notifications) != 1 {
			t.Fatal("явный отказ при создании", o.Status, o.Payment.Status, len(provider.calls))
		}
		replayAgreement()
		if o := read(); o.Payment.ID != "" || len(o.Notifications) != 1 || o.Notifications[0].Status != "Оплата отклонена" {
			t.Fatal("старый отказ в новом расчете или потеря истории", o)
		}
		provider.status = "pending"
		nextBody := fmt.Sprintf(`{"quoteVersion":3,"totalKopecks":%d,"currency":"RUB"}`, total)
		request("POST", path+"/payments", nextBody, "pay-again", 200, nil)
		pending := read().Payment
		if pending.Status != "pending" || pending.Version != 3 || pending.URL == "" || len(provider.calls) != 2 ||
			provider.calls[0].Key == provider.calls[1].Key || provider.calls[1].Key != pending.ID {
			t.Fatal("повторная оплата", pending.Status)
		}
		provider.status = "succeeded"
		advance()
		var replay repository.Payment
		request("POST", path+"/payments", nextBody, "pay-again", 200, &replay)
		advance()
		if len(provider.calls) != 3 || provider.calls[2].ProviderID != "test-"+pending.ID ||
			replay.ID != pending.ID || replay.Status != "confirmed" {
			t.Fatal("повтор после подтверждения должен вернуть тот же платеж без нового создания")
		}
		if o := read(); o.Status != "issuing" || o.AcceptedVersion != 3 || o.PaidKopecks != total ||
			o.Payment.ID != pending.ID || len(o.Notifications) != 2 {
			t.Fatal("ожидались один отказ и одна оплата новой версии", o.Status, o.PaidKopecks, len(o.Notifications))
		}
		return
	}
	var first repository.Payment
	request("POST", path+"/payments", body, "pay", 200, &first)
	if first.Status != "checking" || first.ID == "" || len(provider.calls) != 1 || provider.calls[0].Key != first.ID || provider.calls[0].Amount != total {
		t.Fatal("потеря ответа или дубли", first, len(provider.calls))
	}
	request("POST", path+"/payments", body, "second", 409, nil)
	request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":2,"totalKopecks":%d,"currency":"RUB"}`, total+1), "pay", 409, nil)
	if outcome == "payment-lost-hold" || outcome == "payment-lost-supplier" || outcome == "payment-different-fare" {
		switch outcome {
		case "payment-lost-hold":
			holds.held = false
		case "payment-lost-supplier":
			holds.scenario = "unknown"
		case "payment-different-fare":
			holds.scenario = "fee"
		}
		provider.status = "pending"
		advance()
		if o := read(); len(provider.calls) != 1 || provider.lookups != 1 || o.Payment.URL != "" || o.Payment.Status != "checking" {
			t.Fatal("создание после потери брони", len(provider.calls), provider.lookups, o.Payment.Status)
		}
		advance()
		if o := read(); len(provider.calls) != 2 || provider.calls[1].ProviderID != "test-"+first.ID || o.Payment.URL != "" || o.Payment.Status != "checking" {
			t.Fatal("ссылка без подтверждения поставщика", o.Payment.Status)
		}
		if holds.scenario == "unknown" {
			holds.held = false
			holds.scenario = ""
		}
		provider.status = "succeeded"
		advance()
		if o := read(); o.Status != "cancelled" || len(o.Refunds) != 1 || o.Refunds[0].AmountKopecks != total {
			t.Fatal("поздняя оплата после потери брони", o)
		}
		return
	}
	if outcome == "payment-retry-rejected" {
		provider.status = "rejected"
		advance()
		if o := read(); o.Status != "paying" || o.Payment.Status != "checking" || !holds.held || len(provider.calls) != 2 {
			t.Fatal("отказ при повторе не исключает предыдущую оплату", o)
		}
		return
	}
	replaceQuote := func() {
		exec(`INSERT INTO quotes (order_id,quote_version,supplier_version,currency,total_kopecks,valid_until)
 SELECT order_id,3,supplier_version,currency,total_kopecks,valid_until FROM quotes WHERE order_id=? AND quote_version=2`, id)
		exec(`INSERT INTO checkout_versions(order_id,quote_version,snapshot)
 SELECT order_id,3,JSON_SET(snapshot,'$.Trip.Quote.version',3) FROM checkout_versions WHERE order_id=? AND quote_version=2`, id)
	}
	if outcome == "payment-expired" || outcome == "payment-superseded" {
		if outcome == "payment-expired" {
			exec("UPDATE checkout_holds SET deadline=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE booking_id=?", holds.ID)
		} else {
			replaceQuote()
		}
		advance()
		if o := read(); len(provider.calls) != 1 || provider.lookups != 1 || o.Payment.Status != "checking" || o.Payment.URL != "" {
			t.Fatal("повторное создание при просрочке", len(provider.calls), provider.lookups, o.Payment.Status)
		}
		provider.status = "succeeded"
		advance()
		if o := read(); len(provider.calls) != 1 || o.PaidKopecks != 0 {
			t.Fatal("поиск заменил проверку по ID")
		}
		advance()
		if o := read(); len(provider.calls) != 2 || provider.calls[1].ProviderID != "test-"+first.ID || o.Status != "cancelled" || len(o.Refunds) != 1 || o.Refunds[0].AmountKopecks != total {
			t.Fatal("не восстановлен поздний платеж", o)
		}
		return
	}
	if outcome == "payment-window" {
		exec("UPDATE payments SET created_at=UTC_TIMESTAMP(6)-INTERVAL 24 HOUR WHERE order_id=?", id)
		advance()
		advance()
		if len(provider.calls) != 1 || len(read().Notifications) != 1 {
			t.Fatal("повтор вне окна идемпотентности")
		}
		checkPaymentCases(t, b, id, request)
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
	if outcome == "payment-departure-pending" {
		holds.schedule = holds.Services[0].Segments[0].Departure
		var replay repository.Payment
		request("POST", path+"/payments", body, "pay", 200, &replay)
		if read().Payment.URL != "" || replay.URL != "" {
			t.Fatal("после отправления доступна форма оплаты")
		}
	}
	provider.status = "succeeded"
	switch outcome {
	case "payment-failed", "payment-retry":
		provider.status = "canceled"
	case "payment-release":
		provider.status = "canceled"
		holds.scenario = "lost"
	case "payment-late":
		exec("UPDATE checkout_holds SET deadline=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE order_id=? AND state='held'", id)
	case "payment-changed", "payment-refund-window":
		holds.scenario = "fee"
	case "payment-unknown":
		holds.scenario = "unknown"
	case "payment-version":
		replaceQuote()
		if read().Payment.URL != "" {
			t.Fatal("ссылка на оплату старой версии")
		}
	}
	advance()
	o := read()
	if outcome == "payment-release" {
		checkRelease := func(order paidOrder, want string) {
			t.Helper()
			if order.Status != "draft" || order.Payment.Status != "failed" || len(order.Services) != 4 {
				t.Fatal("отказ в оплате", order)
			}
			for _, service := range order.Services {
				if service.Reservation.Status != want {
					t.Fatalf("состояние брони %q вместо %q", service.Reservation.Status, want)
				}
			}
		}
		if !holds.held {
			t.Fatal("поставщик не сохранил бронь при сбое снятия")
		}
		checkRelease(o, "releasing")
		holds.scenario = ""
		if err := b.Checkout.Reconcile(ctx); err != nil || holds.held {
			t.Fatal("повторное снятие брони", err)
		}
		checkRelease(read(), "released")
		return
	}
	if outcome == "payment-retry" {
		if o.Payment.Status != "failed" || o.Status != "draft" {
			t.Fatal("нет черновика после отказа")
		}
		replayAgreement()
		var current struct {
			paidOrder
			Quote   checkout.Quote
			History []checkout.Event
		}
		request("GET", path, "", "", 200, &current)
		failed := false
		for _, e := range current.History {
			if e.Status == "payment_failed" {
				failed = true
			}
		}
		if current.Status != "reserved" || current.Quote.Version != 3 || current.Payment.ID != "" || !failed {
			t.Fatal("старая оплата блокирует новую версию или потерян отказ", current.Status, current.Payment.Status, failed)
		}
		provider.status = "pending"
		var retry repository.Payment
		request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":3,"totalKopecks":%d,"currency":"RUB"}`, current.Quote.TotalKopecks), "retry", 200, &retry)
		if retry.ID == "" || retry.ID == first.ID || retry.Status != "pending" || retry.URL == "" {
			t.Fatal("не открыта новая оплата")
		}
		provider.status = "succeeded"
		advance()
		if result := read(); result.Payment.ID != retry.ID || result.Payment.Status != "confirmed" || result.Status != "issuing" {
			t.Fatal("не подтверждена повторная оплата")
		}
		return
	}
	if outcome == "payment-failed" {
		if o.Payment.Status != "failed" || o.PaidKopecks != 0 || o.Status != "draft" || holds.held {
			t.Fatal("неверный отказ", o)
		}
		// Снятие другой брони этого заказа не относится к старому отказу.
		exec(`INSERT INTO checkout_holds(booking_id,order_id,state,deadline)
 VALUES(REPLACE(UUID(),'-',''),?,'releasing',UTC_TIMESTAMP(6))`, id)
		advance()
		current := read()
		if current.Services[0].Reservation.Status != "released" || len(o.Notifications) != 2 || len(current.Notifications) != len(o.Notifications) {
			t.Fatal("лишнее обращение по другой брони")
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
	if outcome == "payment-demo" {
		// Время показа меняет только расписание. Задания должны выполняться
		// сразу с исходным сроком резерва и без изменений в очереди через SQL.
		holds.direct = true
		q := repository.Issuance{Accounts: b.Accounts, Supplier: holds}
		for range 4 {
			if worked, err := q.ProcessOne(ctx); err != nil || !worked {
				t.Fatal("выписка на показе", err)
			}
		}
		var current cancellationOrder
		request("GET", path, "", "", 200, &current)
		if current.Status != "complete" || !current.Readiness.CanStart || current.Readiness.Boarding != "schedule" || len(holds.issued) != 4 {
			t.Fatal("новый заказ не готов к посадке", current.Status, current.Readiness, len(holds.issued))
		}
		checkPrepaidResume(t, request, holds, current.TripID, id)
		return
	}
	if strings.HasPrefix(outcome, "payment-cancel") {
		checkCancellation(t, b, provider, holds, token, id, outcome, request, advance)
		return
	}
	if outcome == "payment-issue" || outcome == "payment-unknown" {
		advance()
		if o.Status != "issuing" || o.Services[0].Status != "issuing" || o.Services[0].Reservation.Status != "held" || o.Payment.Status != "confirmed" || len(provider.calls) != 3 || len(o.Notifications) != 1 || o.Notifications[0].Status != "Оплачено" {
			t.Fatal("выписка", o)
		}
		if outcome == "payment-unknown" {
			checkJobCount(t, db, id, 4)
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
	checkJobCount(t, db, id, 0)
	if o.Status != "cancelled" || o.Services[0].Status != "cancelled" || holds.held || o.Payment.Status != "refund_pending" || len(o.Refunds) != 1 || o.Refunds[0].AmountKopecks != total || len(o.Refunds[0].ServiceIDs) != 4 {
		t.Fatal("компенсация", o)
	}
	if outcome == "payment-late" {
		// Перезапуск после фиксации отмены до попытки освобождения.
		exec("UPDATE checkout_holds SET state='releasing' WHERE order_id=? AND booking_id=? AND state='released'", id, holds.ID)
		if read().Services[0].Reservation.Status != "releasing" {
			t.Fatal("не показано незавершенное снятие брони при отмене")
		}
	}
	provider.status = ""
	advance()
	advance()
	pending := read()
	wantEvents := 4
	if outcome == "payment-late" {
		wantEvents++
	}
	if pending.RefundedKopecks != 0 || len(pending.Notifications) != wantEvents || pending.Payment.Status != "refund_pending" {
		t.Fatal("передача поддержке", pending)
	}
	if outcome == "payment-refund-window" {
		exec("UPDATE payment_refunds SET created_at=UTC_TIMESTAMP(6)-INTERVAL 24 HOUR WHERE payment_id=?", first.ID)
		advance()
		advance()
		var cases int
		if err := db.QueryRow(`SELECT COUNT(*) FROM manager_case_assignments m JOIN payment_events e ON e.event_id=m.case_id
 JOIN payment_refunds r ON r.refund_id=e.operation_id WHERE r.payment_id=? AND r.next_check IS NULL`, first.ID).Scan(&cases); err != nil {
			t.Fatal(err)
		}
		if cases != 1 || len(read().Notifications) != wantEvents || len(provider.calls) != 5 {
			t.Fatal("повтор обращения по возврату", cases, len(provider.calls))
		}
		return
	}
	provider.status = "succeeded"
	advance()
	advance()
	final := read()
	if len(provider.calls) != 6 || provider.calls[3].Key != provider.calls[5].Key || provider.calls[5].PaymentID != "test-"+first.ID || final.RefundedKopecks != total || final.BalanceKopecks != 0 || final.Payment.Status != "refunded" || len(final.Refunds) != 1 {
		t.Fatal("дубли или потеря возврата", final)
	}
}

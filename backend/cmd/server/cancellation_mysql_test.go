package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/pricing"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

func applyTestDiscounts(o *inventory.Option) {
	o.Adjustments = []pricing.Adjustment{
		{ID: "child", Kind: "discount", ServiceID: "ticket-slot-3", AmountKopecks: *o.Child, Recipient: "Демо"},
		{ID: "group", Kind: "discount", AmountKopecks: 2037, Recipient: "Демо"},
	}
}

func applyGameDiscount(o *inventory.Option) {
	applyTestDiscounts(o)
	o.Adjustments[0].ID = "promo"
	o.Adjustments[0].ServiceID = "ticket-slot-1"
	o.Adjustments[0].AmountKopecks = *o.Adult
}

func TestMySQLCancellation(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL")
	}
	for _, scenario := range []string{
		"payment-cancel", "payment-cancel-all", "payment-cancel-late",
		"payment-cancel-manual", "payment-cancel-zero-first", "payment-cancel-zero-last",
		"payment-cancel-card", "payment-cancel-reissued", "payment-cancel-exchanged",
		"payment-cancel-segment", "payment-cancel-recovered", "payment-cancel-repriced",
		"payment-cancel-issued", "payment-cancel-lost", "payment-cancel-unknown",
		"payment-cancel-declined", "payment-cancel-reassigned", "payment-cancel-usedcase", "payment-cancel-free-game",
	} {
		t.Run(scenario, func(t *testing.T) { checkCheckout(t, scenario) })
	}
}

type cancellationProbe struct {
	*testHolds
	fail      bool
	used      string
	cancelled map[string]int
}

func (p *cancellationProbe) CancelService(_ context.Context, trip model.Trip, booking, id string) error {
	if booking != p.ID || trip.RouteID != p.RouteID {
		return model.ErrInvalidState
	}
	if p.used == id {
		return model.ErrActionUnavailable
	}
	if p.fail {
		return inventory.ErrUnavailable
	}
	p.cancelled[id]++
	return nil
}

type cancellationOrder struct {
	CanCancel bool
	paidOrder
	Quote                 checkout.Quote
	TripID, GameServiceID string
	Services              []cancellationService
	Documents             []checkout.Document
	Readiness             struct {
		CanStart bool
		Boarding string
		Reasons  []string
	}
	History []checkout.Event
}

type cancellationService struct {
	ServiceID, Status, Verification string
	Details                         struct {
		TicketNumber, BookingNumber string
		Segments                    []struct{ Status string }
	}
}

func checkCancellation(t *testing.T, b repository.Billing, provider *testProvider, h *testHolds, token [32]byte, id, outcome string, request func(string, string, string, string, int, any), advance func()) {
	t.Helper()
	ctx := t.Context()
	path := "/orders/" + id
	read := func() cancellationOrder {
		t.Helper()
		var out cancellationOrder
		request("GET", path, "", "", 200, &out)
		return out
	}
	cancel := func(key string, want int, ids ...string) cancellationOrder {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"quoteVersion": 2, "serviceIds": ids})
		var out cancellationOrder
		request("POST", path+"/cancellations", string(raw), key, want, &out)
		return out
	}
	probe := &cancellationProbe{testHolds: h, cancelled: map[string]int{}}
	worker := repository.Cancellations{DB: b.DB, Supplier: probe}
	run := func() {
		t.Helper()
		if ok, err := worker.ProcessOne(ctx); err != nil || !ok {
			t.Fatal("отмена", ok, err)
		}
	}
	initial := read()
	game := initial.GameServiceID
	request("POST", path+"/cancellations", `{"quoteVersion":1,"serviceIds":["hotel"]}`, "old", 409, nil)
	cancel("unknown", 422, "hotel", "unknown")
	if read().Status != "issuing" {
		t.Fatal("частично записан неверный запрос")
	}
	q := repository.Issuance{Accounts: b.Accounts, Supplier: h}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := b.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	lost := outcome == "payment-cancel-issued" || outcome == "payment-cancel-lost" || outcome == "payment-cancel-unknown"
	if outcome == "payment-cancel-repriced" || lost {
		var gameAmount int64
		if lost {
			// До первой выписки отменены все услуги, кроме игрового билета.
			// За 40 секунд до срока на полный цикл повторов уже нет времени.
			for _, line := range initial.Quote.Lines {
				if line.ServiceID == game {
					gameAmount = line.TotalKopecks
					continue
				}
				cancel(line.ServiceID, 200, line.ServiceID)
				run()
			}
			advance()
			if before := read(); before.BalanceKopecks != gameAmount || len(before.Refunds) != 3 {
				t.Fatal("ожидался остаток за игровой билет")
			}
			exec("UPDATE issuance_jobs SET deadline=UTC_TIMESTAMP(6)+INTERVAL 40 SECOND WHERE order_id=? AND service_id=?", id, game)
		}
		// Поставщик меняет версию и снимает комплект до первой выписки.
		for i := range h.Services {
			s := &h.Services[i]
			s.Status = "cancelled"
			for n := range s.Segments {
				s.Segments[n].Status = "cancelled"
			}
		}
		if outcome == "payment-cancel-issued" {
			checkRecoveredIssue(t, q, h, id, gameAmount, request)
			return
		}
		var posts, gets atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" {
				posts.Add(1)
				if lost {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(409)
				fmt.Fprint(w, `{"code":"quote_changed"}`)
				return
			}
			gets.Add(1)
			if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/operations/"+h.ID) {
				t.Error("сверка не по ключу брони")
			}
			if outcome == "payment-cancel-unknown" {
				w.WriteHeader(503)
				return
			}
			json.NewEncoder(w).Encode(h.Booking)
		}))
		defer server.Close()
		remote, err := inventory.NewReservations(server.URL, strings.Repeat("x", 32))
		if err != nil {
			t.Fatal(err)
		}
		q.Supplier = remote
		if ok, err := q.ProcessOne(ctx); err != nil || !ok {
			t.Fatal("не сверена версия", err)
		}
		if ok, err := q.ProcessOne(ctx); err != nil || ok {
			t.Fatal("осталась выписка после смены версии", err)
		}
		if posts.Load() != 1 || gets.Load() != 1 {
			t.Fatal("ожидалась одна выписка и одна сверка", posts.Load(), gets.Load())
		}
		current := read()
		if outcome == "payment-cancel-unknown" {
			var manual int
			err := b.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM issuance_jobs WHERE order_id=? AND service_id=? AND phase='manual' AND case_id IS NOT NULL", id, game).Scan(&manual)
			if err != nil || manual != 1 || current.Status != "partial" || current.BalanceKopecks != gameAmount || len(current.Refunds) != 3 {
				t.Fatal("неизвестный результат требует ручной сверки без нового возврата", err)
			}
			return
		}
		if current.Status != "cancelled" || current.Payment.Status != "refund_pending" {
			t.Fatal("нет возврата после смены версии")
		}
		if lost {
			if len(current.Refunds) != 4 || current.Refunds[3].AmountKopecks != gameAmount || !slices.Equal(current.Refunds[3].ServiceIDs, []string{game}) {
				t.Fatal("ожидался возврат только за игровой билет")
			}
		} else if len(current.Refunds) != 1 || current.Refunds[0].AmountKopecks != initial.PaidKopecks || len(current.Refunds[0].ServiceIDs) != 4 {
			t.Fatal("нет полного возврата после смены версии")
		}
		advance()
		advance()
		final := read()
		if final.BalanceKopecks != 0 || final.Payment.Status != "refunded" || len(provider.calls) != 3+len(current.Refunds) {
			t.Fatal("ошибка подтверждения полного возврата")
		}
		return
	}
	if outcome == "payment-cancel-recovered" || outcome == "payment-cancel-reissued" {
		// До получения ответа на повторный запрос билет могли использовать или обменять.
		if outcome == "payment-cancel-recovered" {
			h.partialOnRetry = "ticket-slot-2"
		}
		exec("UPDATE issuance_jobs SET run_at=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE order_id=? AND service_id=?", id, "ticket-slot-2")
		step, abort := context.WithCancel(ctx)
		defer abort()
		h.crash = abort
		if ok, err := q.ProcessOne(step); !ok || !errors.Is(err, context.Canceled) {
			t.Fatal("не воспроизведен обрыв выписки", ok, err)
		}
		if outcome == "payment-cancel-reissued" {
			if err := h.issueOriginal(1, 2); err != nil {
				t.Fatal(err)
			}
		}
		exec("UPDATE issuance_jobs SET lease_until=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE order_id=? AND phase='running'", id)
	}
	if outcome == "payment-cancel-late" {
		// Поставщик уже выписал билет, ответ еще в пути.
		exec("UPDATE issuance_jobs SET run_at=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE order_id=? AND service_id=?", id, game)
		h.crash = func() { cancel("late", 200, game) }
	}
	for range 4 {
		if ok, err := q.ProcessOne(ctx); err != nil || !ok {
			t.Fatal("выписка", ok, err)
		}
	}
	if outcome == "payment-cancel-late" {
		if h.issued[game] == "" {
			t.Fatal("не смоделирована поздняя выписка")
		}
		for _, s := range read().Services {
			if s.ServiceID == game && (s.Status != "cancelling" || s.Details.TicketNumber != "") {
				t.Fatal("поздний успех восстановил билет")
			}
		}
		run()
		current := cancel("late", 200, game)
		if probe.cancelled[game] != 1 || len(current.Refunds) != 1 || current.Refunds[0].ServiceIDs[0] != game {
			t.Fatal("нет однократной компенсации")
		}
		// Поставщик сообщил об использовании другой услуги раньше сервера.
		probe.used = "hotel"
		cancel("used", 200, "hotel")
		run()
		cancel("again", 409, "hotel")
		if len(read().Refunds) != 1 {
			t.Fatal("возврат использованной услуги")
		}
		return
	}
	if outcome == "payment-cancel-reissued" {
		var number string
		if err := b.DB.QueryRowContext(ctx, "SELECT ticket_number FROM tickets WHERE order_id=? AND service_id='ticket-slot-2'", id).Scan(&number); err != nil || number != h.Services[1].Number {
			t.Fatal("не восстановлена вторая версия билета", err)
		}
		for _, version := range []int{1, 3, 3, 2} {
			if err := h.issueOriginal(1, version); err != nil {
				t.Fatal(err)
			}
			current := read()
			want := "invalid"
			if version == 3 {
				want = "valid"
				number = h.Services[1].Number
			}
			index := slices.IndexFunc(current.Services, func(s cancellationService) bool { return s.ServiceID == "ticket-slot-2" })
			if index < 0 || current.Services[index].Verification != want || current.Services[index].Details.TicketNumber != number {
				t.Fatalf("версия %d, ожидались проверка %s и сохранение подтвержденного номера", version, want)
			}
		}
		return
	}
	if outcome == "payment-cancel-card" {
		h.Services[0].Documents[0].Content = "поврежденный оригинал"
		h.schedule = h.Services[0].Segments[0].Departure.Add(-20 * time.Minute)
		checkCard := func(view cancellationOrder) []string {
			t.Helper()
			invalid := false
			for _, s := range view.Services {
				if s.ServiceID == game {
					invalid = s.Verification == "invalid"
				}
			}
			var docs []string
			for _, d := range view.Documents {
				if d.ServiceID == game {
					t.Error("выдан недействительный оригинал")
				}
				if d.ServiceID != "hotel" {
					docs = append(docs, d.ID)
				}
			}
			if !invalid || len(docs) == 0 {
				t.Error("потеряны результат проверки или оригиналы соседних билетов")
			}
			return docs
		}
		before := checkCard(read())
		for range 2 {
			if got := checkCard(cancel("hotel", 200, "hotel")); !slices.Equal(before, got) {
				t.Error("после команды изменились оригиналы соседних билетов")
			}
		}
		if !slices.Equal(before, checkCard(read())) {
			t.Fatal("чтение изменило оригиналы")
		}
		return
	}
	if outcome == "payment-cancel-segment" || outcome == "payment-cancel-recovered" || outcome == "payment-cancel-exchanged" {
		ticket := &h.Booking.Services[1]
		if outcome == "payment-cancel-exchanged" {
			read() // Сохраняем оригинал первой версии до обмена.
			if err := h.issueOriginal(1, 2); err != nil {
				t.Fatal(err)
			}
		}
		event := time.Now().UTC()
		ticket.Segments[0].BoardingAt = &event
		ticket.Status = "issued"
		ticket.Segments[0].Status = "used"
		ticket.Segments[1].Status = "issued"
		if outcome != "payment-cancel-recovered" {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("лишний запрос отмены использованного билета")
				}
				json.NewEncoder(w).Encode(h.Booking)
			}))
			defer server.Close()
			remote, err := inventory.NewReservations(server.URL, strings.Repeat("x", 32))
			if err != nil {
				t.Fatal(err)
			}
			worker.Supplier = remote
			cancel("attempt", 200, "ticket-slot-2")
			run()
		}
		order := read()
		for _, s := range order.Services {
			if s.ServiceID == "ticket-slot-2" {
				if s.Status != "issued" || len(s.Details.Segments) != 2 || s.Details.Segments[0].Status != "used" || s.Details.Segments[1].Status != "issued" || s.Details.TicketNumber != ticket.Number || len(order.Refunds) != 0 {
					t.Fatal("потерян обратный сегмент")
				}
				cancel("used-again", 409, "ticket-slot-2")
				return
			}
		}
		t.Fatal("нет билета")
	}
	if outcome == "payment-cancel-declined" || outcome == "payment-cancel-reassigned" {
		if !read().CanCancel {
			t.Error("внешняя бронь не допускает отмену")
		}
		checkRefundCase(t, b, provider, id, request, advance, cancel, run, outcome == "payment-cancel-reassigned")
		return
	}
	if outcome == "payment-cancel-manual" || outcome == "payment-cancel-usedcase" {
		for range 5 {
			exec("UPDATE issuance_jobs SET run_at=UTC_TIMESTAMP(6) WHERE order_id=? AND service_id='hotel'", id)
			if ok, err := q.ProcessOne(ctx); !ok || err != nil {
				t.Fatal("повтор выписки", err)
			}
		}
		var caseID, actor string
		if err := b.DB.QueryRow("SELECT j.case_id,t.account_id FROM issuance_jobs j JOIN account_trips t USING(order_id) WHERE j.order_id=? AND j.service_id='hotel'", id).Scan(&caseID, &actor); err != nil {
			t.Fatal(err)
		}
		command := func(action, key string, code int) {
			t.Helper()
			exec("UPDATE accounts SET role='manager',permissions=JSON_ARRAY('view','edit') WHERE id=?", actor)
			request("POST", "/staff/cases/"+caseID+"/actions", fmt.Sprintf(`{"action":%q}`, action), key, code, nil)
			exec("UPDATE accounts SET role='user',permissions=JSON_ARRAY() WHERE id=?", actor)
		}
		if outcome == "payment-cancel-usedcase" {
			probe.used = "hotel"
			cancel("manual", 200, "hotel")
			run()
			command("clarify", "clarify-used", 409)
			command("call", "call-used", 409)
			command("close", "close-used", 200)
			command("close", "close-used", 200)
			if len(read().Refunds) != 0 {
				t.Fatal("возврат использованной услуги")
			}
			return
		}
		command("call", "contact", 200)
		cancel("manual", 200, "hotel")
		var active int
		if err := b.DB.QueryRow("SELECT COUNT(*) FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id WHERE n.order_id=? AND n.active AND d.channel='call'", id).Scan(&active); err != nil || active != 0 {
			t.Fatal("остался активный звонок", active, err)
		}
		run()
		command("close", "before-refund", 409)
		advance()
		command("close", "after-refund", 200)
		return
	}
	var revision struct{ Revision uint64 }
	request("GET", "/adventure", "", "", 200, &revision)
	position := func() model.Session {
		t.Helper()
		saved, _, err := (repository.Positions{DB: b.DB}).Load(ctx, token, initial.TripID)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	start := func(code int) {
		t.Helper()
		request("POST", "/adventure/start", fmt.Sprintf(`{"revision":%d}`, revision.Revision), "", code, nil)
	}
	if outcome == "payment-cancel-free-game" {
		for _, line := range initial.Quote.Lines {
			if line.ServiceID == game {
				if line.TotalKopecks != 0 {
					t.Fatal("ожидался бесплатный игровой билет")
				}
				continue
			}
			cancel(line.ServiceID, 200, line.ServiceID)
			run()
		}
		advance()
		now := time.Now().UTC()
		h.Services[0].Segments[0].BoardingAt = &now
		current := read()
		if current.Payment.Status != "refunded" || current.BalanceKopecks != 0 || !current.Readiness.CanStart {
			t.Fatal("недоступен бесплатный игровой билет", current.Payment.Status, current.Readiness)
		}
		start(200)
		return
	}
	if strings.Contains(outcome, "-zero-") {
		lines := slices.Clone(initial.Quote.Lines)
		if lines[len(lines)-1].TotalKopecks != 0 {
			t.Fatal("нет нулевой строки")
		}
		if strings.HasSuffix(outcome, "first") {
			slices.Reverse(lines)
		}
		var total int64
		for _, line := range lines {
			calls := len(provider.calls)
			cancel(line.ServiceID, 200, line.ServiceID)
			run()
			cancel(line.ServiceID, 200, line.ServiceID)
			total += line.TotalKopecks
			pending := read()
			var reserved int64
			for _, r := range pending.Refunds {
				reserved += r.AmountKopecks
			}
			if reserved != total || reserved > initial.PaidKopecks {
				t.Fatal("сумма всех возвратов", reserved, total)
			}
			advance()
			current := read()
			if line.TotalKopecks > 0 {
				calls++
			}
			if current.Quote.ValidUntil != nil {
				t.Fatal("сохранился срок уже оплаченного резерва")
			}
			if len(provider.calls) != calls || current.RefundedKopecks != total || !reflect.DeepEqual(current.Quote.Quote, initial.Quote.Quote) {
				t.Fatal("перерасчет или лишний возврат", line.ServiceID)
			}
		}
		final := read()
		if final.BalanceKopecks != 0 || final.Status != "cancelled" || final.Payment.Status != "refunded" || len(final.Refunds) != 3 {
			t.Fatal("неверный итог возврата")
		}
		return
	}
	pending := cancel("hotel", 200, "hotel")
	if pending.Status != "partial" || len(pending.Refunds) != 0 {
		t.Fatal("ранний возврат")
	}
	cancel("hotel", 409, game)
	start(409)
	probe.fail = true
	if ok, err := worker.ProcessOne(ctx); !ok || !errors.Is(err, inventory.ErrUnavailable) {
		t.Fatal("неизвестная отмена", err)
	}
	if len(read().Refunds) != 0 {
		t.Fatal("возврат до подтверждения")
	}
	if _, err := b.DB.Exec("UPDATE issuance_jobs SET run_at=UTC_TIMESTAMP(6) WHERE order_id=? AND service_id='hotel'", id); err != nil {
		t.Fatal(err)
	}
	if worked, err := q.ProcessOne(ctx); err != nil || worked {
		t.Fatal("повтор выписки", err)
	}
	probe.fail = false
	run()
	after := cancel("hotel", 200, "hotel")
	cancel("another", 200, "hotel")
	if after.Status != "complete" || after.Payment.Status != "refund_pending" || len(after.Refunds) != 1 || after.RefundedKopecks != 0 || after.BalanceKopecks != initial.PaidKopecks {
		t.Fatal("промежуточный статус", after.Status, after.Payment.Status)
	}
	for _, s := range after.Services {
		if s.ServiceID == "hotel" {
			if s.Status != "cancelled" || s.Verification != "invalid" || s.Details.BookingNumber != "" {
				t.Fatal("осталась бронь")
			}
		} else if s.Status != "issued" || s.Details.TicketNumber == "" {
			t.Fatal("потерян билет")
		}
	}
	provider.status = ""
	advance()
	provider.status = "succeeded"
	advance()
	partial := read()
	var sequence []string
	for _, event := range partial.History {
		if event.ServiceID == "hotel" && event.Status == "cancelling" {
			sequence = []string{"cancelling"}
		}
		if len(sequence) > 0 && (event.ServiceID == "hotel" && event.Status == "cancelled" || event.ServiceID == "" && event.Status == "complete") {
			sequence = append(sequence, event.Status)
		}
	}
	if !slices.Equal(sequence, []string{"cancelling", "cancelled", "complete"}) {
		t.Fatal("порядок отмены отеля", sequence)
	}
	if provider.calls[3].Key != provider.calls[4].Key || provider.calls[4].PaymentID != "test-"+initial.Payment.ID || len(partial.Refunds) != 1 || partial.Payment.Status != "partially_refunded" || partial.RefundedKopecks != initial.Quote.Lines[0].TotalKopecks {
		t.Fatal("повтор возврата")
	}
	if outcome == "payment-cancel" {
		if partial.Readiness.CanStart || !slices.Contains(partial.Readiness.Reasons, "boarding_closed") {
			t.Fatal("посадка до сигнала", partial.Readiness)
		}
		start(409)
		now := time.Now().UTC()
		// Фактическое событие может наступить позже времени деморасписания.
		if !h.schedule.Before(now) {
			h.schedule = now.Add(-time.Hour)
		}
		h.Services[0].Segments[0].BoardingAt = &now
		ready := read()
		if !slices.ContainsFunc(ready.Documents, func(d checkout.Document) bool { return d.ServiceID == game && d.Kind == "receipt" }) {
			t.Fatal("при посадке исчезла квитанция игрового билета")
		}
		if !ready.Readiness.CanStart || ready.Readiness.Boarding != "event" || len(ready.Readiness.Reasons) != 0 {
			t.Fatal("не учтен сигнал посадки", ready.Readiness)
		}
		h.scenario = "unknown"
		if unavailable := read(); unavailable.Readiness.CanStart || !slices.Contains(unavailable.Readiness.Reasons, "verification_failed") {
			t.Fatal("готовность без сверки")
		}
		start(409)
		h.scenario = ""
		h.Services[0].Segments[0].Status = "cancelled"
		start(409)
		h.Services[0].Segments[0].Status = "issued"
		start(200)
		if active := read(); active.Readiness.CanStart || !slices.Contains(active.Readiness.Reasons, "already_started") {
			t.Fatal("повторный старт", active.Readiness)
		}
		cancel("after-start", 409, game)
		// После отмены отеля первый шаг доступен владельцу при переподключении.
		request("POST", "/adventure/advance", fmt.Sprintf(`{"revision":%d}`, revision.Revision+1), "", 200, nil)
		saved := position()
		if saved.Revision != revision.Revision+2 || saved.State.Position != 1 || len(saved.State.Steps) != 1 ||
			saved.State.Steps[0].Revision != saved.Revision || saved.State.Steps[0].OccurredAt.IsZero() {
			t.Fatal("потерян первый шаг после отмены отеля")
		}
		return
	}
	var ids []string
	for _, s := range partial.Services {
		if s.ServiceID != "hotel" {
			ids = append(ids, s.ServiceID)
		}
	}
	agree := func() cancellationOrder {
		var view cancellationOrder
		request("POST", "/trips/"+initial.TripID+"/orders", fmt.Sprintf(`{"revision":%d,"routeVersion":%q,"mode":"checkout"}`, revision.Revision, b.Game.Catalog.CurrentVersion()), "check-ticket", 200, &view)
		return view
	}
	now := time.Now().UTC()
	h.Services[0].Segments[0].BoardingAt = &now
	before := agree()
	if before.Status != "complete" || !before.Readiness.CanStart {
		t.Fatal("нет допуска до отмены билета")
	}
	var original string
	for _, doc := range before.Documents {
		if doc.ServiceID == game {
			original = fmt.Sprintf("%s/documents/%s/versions/%d", path, doc.ID, doc.Version)
			break
		}
	}
	if original == "" {
		t.Fatal("нет оригинала игрового билета до отмены")
	}
	var file string
	request("GET", original, "", "", 200, &file)
	// Пока сервер ждет поставщика, владелец успешно отменяет игровой билет.
	// Ответ по прежней брони больше не должен разрешать старт.
	h.beforeLookup = func() { cancel("ticket", 200, game) }
	start(409)
	if h.beforeLookup != nil {
		t.Fatal("при старте не выполнена повторная сверка")
	}
	request("GET", original, "", "", 403, nil)
	run()
	var active int
	if err := b.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM boarding_documents WHERE order_id=? AND service_id=? AND revoked_at IS NULL", id, game).Scan(&active); err != nil || active != 0 {
		t.Fatal("после отмены остался действующий оригинал", active, err)
	}
	request("GET", original, "", "", 403, nil)
	start(409)
	current := agree()
	saved := position()
	if saved.Revision != revision.Revision || saved.State.Stage != "revealed" || saved.State.Position != 0 || len(saved.State.Steps) != 0 {
		t.Fatal("после отмены игрового билета изменилось состояние поездки")
	}
	if len(current.Readiness.Reasons) == 0 || current.Readiness.Reasons[0] != "game_ticket_invalid" {
		t.Fatal("нет причины блокировки старта")
	}
	for _, s := range current.Services {
		if s.ServiceID == game && (s.Status != "cancelled" || s.Details.TicketNumber != "" || s.Details.Segments[0].Status != "cancelled") {
			t.Fatal("остался игровой билет")
		}
	}
	// Два разных ключа одновременно отменяют один и тот же набор.
	var group sync.WaitGroup
	for i := range 2 {
		group.Go(func() {
			err := b.WithProfile(ctx, token, func(p repository.Profile) error {
				return p.CancelServices(fmt.Sprint("all-", i), repository.Cancellation{OrderID: id, Version: 2, ServiceIDs: ids})
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if read().Status != "cancelling" {
		t.Fatal("не видна полная отмена")
	}
	run()
	run()
	if ok, err := worker.ProcessOne(ctx); ok || err != nil {
		t.Fatal("повтор отмены", err)
	}
	advance()
	final := read()
	var transitions []string
	for _, event := range final.History {
		if event.ServiceID == "" && (event.Status == "issuing" || event.Status == "cancelling" || event.Status == "cancelled") {
			transitions = append(transitions, event.Status)
		}
	}
	if !slices.Equal(transitions, []string{"issuing", "cancelling", "cancelled"}) {
		t.Fatal("потеря или повтор переходов заказа", transitions)
	}
	if final.Status != "cancelled" || final.Payment.Status != "refunded" || final.BalanceKopecks != 0 || final.RefundedKopecks != initial.PaidKopecks || len(final.Refunds) != 4 {
		t.Fatal("итог отмены", final.Status, final.Payment.Status, final.BalanceKopecks)
	}
	for _, line := range initial.Quote.Lines {
		if probe.cancelled[line.ServiceID] != 1 {
			t.Fatal("число отмен", line.ServiceID)
		}
		for _, r := range final.Refunds {
			if r.ServiceIDs[0] == line.ServiceID && r.AmountKopecks != line.TotalKopecks {
				t.Fatal("изменена сумма строки")
			}
		}
	}
	start(409)
}

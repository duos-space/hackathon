package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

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

func TestMySQLCancellation(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL")
	}
	for _, scenario := range []string{"payment-cancel", "payment-cancel-all", "payment-cancel-late", "payment-cancel-manual", "payment-cancel-zero-first", "payment-cancel-zero-last"} {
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
	paidOrder
	Quote                 checkout.Quote
	TripID, GameServiceID string
	Services              []struct {
		ServiceID, Status, Verification string
		Details                         struct {
			TicketNumber, BookingNumber string
			Segments                    []struct{ Status string }
		}
	}
	Readiness struct{ Reasons []string }
	History   []checkout.Event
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
	exec("UPDATE issuance_jobs SET deadline=UTC_TIMESTAMP(6)+INTERVAL 5 MINUTE WHERE order_id=?", id)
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
	if outcome == "payment-cancel-manual" {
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
	start := func(code int) {
		t.Helper()
		request("POST", "/adventure/start", fmt.Sprintf(`{"revision":%d}`, revision.Revision), "", code, nil)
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
	if provider.calls[3].Key != provider.calls[4].Key || provider.calls[4].PaymentID != "test-"+initial.Payment.ID || len(partial.Refunds) != 1 || partial.Payment.Status != "partially_refunded" || partial.RefundedKopecks != initial.Quote.Lines[0].TotalKopecks {
		t.Fatal("повтор возврата")
	}
	if outcome == "payment-cancel" {
		start(200)
		cancel("after-start", 409, game)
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
	if agree().Status != "complete" {
		t.Fatal("нет снимка до отмены билета")
	}
	cancel("ticket", 200, game)
	run()
	start(409)
	current := agree()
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
				_, err := p.CancelServices(fmt.Sprint("all-", i), repository.Cancellation{OrderID: id, Version: 2, ServiceIDs: ids})
				return err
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

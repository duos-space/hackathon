package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

const demoTime = "2026-12-26T07:40:00+03:00"

func TestScheduleClock(t *testing.T) {
	before := time.Now()
	clock, err := scheduleClock("")
	if err != nil || clock().Before(before) || clock().After(time.Now()) {
		t.Fatal("ожидались реальные часы", err)
	}
	if _, err := scheduleClock("2026-12-24 07:40"); err == nil {
		t.Fatal("время без зоны принято")
	}
	fixed, err := scheduleClock(demoTime)
	if err != nil || fixed().Format(time.RFC3339) != demoTime {
		t.Fatal("демовремя", err)
	}
}

type testHolds struct {
	schedule   time.Time
	discounted bool
	freeGame   bool
	inventory.Booking
	issuanceProbe
	scenario      string
	beforeReserve func()
	beforeLookup  func()
	held          bool
	delayRelease  bool
	calls         int
}

func (h *testHolds) source(ctx context.Context, id string) ([]inventory.Option, error) {
	options, err := inventory.Demo(ctx, id)
	if err != nil || len(options) == 0 {
		return options, err
	}
	o := &options[0]
	if h.discounted {
		applyTestDiscounts(o)
	}
	if h.held || h.scenario == "seat" {
		o.Segments[1].Adult = []string{}
	}
	if h.held {
		o.Nights[0].Available = false
	}
	if h.scenario == "fee" {
		o.Tariff = "Новый тариф"
	}
	if h.scenario == "price" {
		*o.Adult += 100
	}
	if h.freeGame {
		applyGameDiscount(o)
	}
	return options, nil
}

func (h *testHolds) Reserve(_ context.Context, id string, t model.Trip) (inventory.Booking, error) {
	h.calls++
	if h.beforeReserve != nil {
		f := h.beforeReserve
		h.beforeReserve = nil
		f()
	}
	if h.held {
		return inventory.Booking{}, model.ErrQuoteChanged
	}
	h.held = true
	b := inventory.Booking{Demo: true, ID: id, RouteID: t.RouteID, Version: t.SupplierVersion, ExpiresAt: time.Now().Add(5 * time.Minute)}
	hotel := inventory.ReservedService{ID: "hotel", Property: t.Hotel, Access: "voucher", Status: "reserved", Price: new(int64)}
	for i, slot := range t.Slots {
		passenger := fmt.Sprint("a", i+1)
		hotel.Guests = append(hotel.Guests, passenger)
		ticket := inventory.ReservedService{ID: "ticket-" + passenger, Passenger: passenger, Carrier: "Демо-перевозчик", Access: t.Access, Status: "reserved"}
		for _, f := range t.Quote.Lines {
			if f.ServiceID == "ticket-"+slot.ID {
				ticket.Price = &f.BaseKopecks
			}
		}
		for _, l := range t.Segments {
			leg := inventory.Leg{ID: l.ID, From: l.From, To: l.To, Number: l.Number, Departure: l.Departure, Arrival: l.Arrival}
			ticket.Segments = append(ticket.Segments, inventory.ReservedSegment{Leg: leg, Seat: l.Seats[slot.ID], Status: "reserved"})
		}
		if t.Access == "early" {
			early := t.Segments[0].Departure.Add(-30 * time.Minute)
			ticket.RequiredAt = &early
		}
		b.Services = append(b.Services, ticket)
	}
	for _, n := range t.Nights {
		*hotel.Price += n.RateKopecks
		hotel.Nights = append(hotel.Nights, inventory.ReservedNight{Room: t.Room, Date: n.Date, Price: &n.RateKopecks})
	}
	b.Services = append(b.Services, hotel)
	h.Booking = b
	switch h.scenario {
	case "incomplete":
		b.Services = b.Services[:1]
	case "expired":
		b.ExpiresAt = time.Now()
	case "lost":
		return inventory.Booking{}, inventory.ErrUnavailable
	}
	return b, nil
}
func (h *testHolds) Release(_ context.Context, route, id string, slots []model.Slot) error {
	if len(slots) != 3 || slots[0].Child || slots[1].Child || !slots[2].Child {
		return model.ErrInvalidState
	}
	if h.scenario == "lost" || h.delayRelease {
		return inventory.ErrUnavailable
	}
	if h.ID == id && route == h.RouteID {
		h.held = false
	}
	return nil
}
func (h *testHolds) Lookup(_ context.Context, route, id string) (inventory.Booking, error) {
	if f := h.beforeLookup; f != nil {
		h.beforeLookup = nil
		f()
	}
	if h.scenario == "unknown" {
		return inventory.Booking{}, inventory.ErrUnavailable
	}
	if !h.held || id != h.ID || route != h.RouteID {
		return inventory.Booking{}, model.ErrQuoteChanged
	}
	return h.Booking, nil
}

func TestMySQLCheckout(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна тестовая MySQL")
	}
	for _, outcome := range []string{"issue", "boarding", "expired", "cancelled", "guest"} {
		t.Run(outcome, func(t *testing.T) { checkCheckout(t, outcome) })
	}
}

func checkCheckout(t *testing.T, outcome string) {
	ctx := t.Context()
	db, _ := testDatabase(t)
	versions := bundledCatalog(t)
	holds := &testHolds{discounted: strings.Contains(outcome, "-zero-"), freeGame: outcome == "payment-cancel-free-game"}
	demo, err := scheduleClock(demoTime)
	if err != nil {
		t.Fatal(err)
	}
	holds.schedule = demo()
	clock := func() time.Time { return holds.schedule }
	api, _, _ := billingRoutesAt(db, versions, holds.source, config.DefaultLimits(), holds, nil, nil, clock)
	var cookies []*http.Cookie
	var gen string
	var active model.AccountSession
	request := func(method, path, body, key string, want int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, "https://test.local/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Origin", "https://test.local")
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		if method == "POST" && strings.HasPrefix(path, "/staff/cases/") {
			r.Header.Set("X-Expected-Session-Binding", active.OfflineBinding)
		}
		if gen != "" {
			r.Header.Set("X-Adventure-Generation", gen)
		}
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: %d вместо %d", method, path, w.Code, want)
		}
		if file, ok := out.(*string); ok {
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || w.Header().Get("Content-Disposition") != `attachment; filename="document.txt"` {
				t.Fatal("небезопасное имя или тип оригинала")
			}
			*file = w.Body.String()
		} else if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		if method == "GET" && path == "/adventure" && len(cookies) > 0 && w.Header().Get("X-Adventure-Session-Created") == "true" {
			cookies = append(cookies, replacementCookie(t, w))
		} else {
			cookies = append(cookies, w.Result().Cookies()...)
		}
		if g := w.Header().Get("X-Adventure-Generation"); g != "" {
			gen = g
		}
	}
	request("GET", "/adventure", "", "", 200, nil)
	hash := sha256.Sum256([]byte(cookies[0].Value))
	var account model.AccountSession
	var order struct {
		OrderID, Status string
		Quote           checkout.Quote
		Passengers      []checkout.Passenger
		Consents        []checkout.ConsentRecord
	}
	defer func() {
		cleanup := func(q string, arg any) {
			if _, err := db.Exec(q, arg); err != nil {
				t.Error(err)
			}
		}
		cleanup("DELETE d FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id WHERE n.order_id=?", order.OrderID)
		cleanup("DELETE FROM order_notifications WHERE order_id=?", order.OrderID)
		cleanup("DELETE a FROM issuance_actions a JOIN issuance_jobs j USING(case_id) WHERE j.order_id=?", order.OrderID)
		cleanup("DELETE m FROM manager_case_assignments m JOIN issuance_jobs j USING(case_id) WHERE j.order_id=?", order.OrderID)
		cleanup("DELETE a FROM issuance_attempts a JOIN issuance_jobs j ON j.id=a.job_id WHERE j.order_id=?", order.OrderID)
		cleanup("DELETE FROM issuance_jobs WHERE order_id=?", order.OrderID)
		cleanup("DELETE FROM account_trips WHERE account_id=?", account.AccountID)
		for _, table := range []string{"boarding_cases", "boarding_documents", "boarding_checks", "checkout_events", "checkout_holds", "checkout_versions", "passengers", "fee_allocations", "discount_allocations", "fees", "discounts", "fare_lines", "room_nights", "hotel_stays", "ticket_segments", "tickets", "service_slots", "rail_segments", "flight_segments", "segments", "order_slots", "services", "quotes", "orders"} {
			cleanup("DELETE FROM "+table+" WHERE order_id=?", order.OrderID)
		}
		cleanup("DELETE FROM manager_operations WHERE actor_id=?", account.AccountID)
		cleanup("DELETE FROM profile_operations WHERE owner_id=?", account.AccountID)
		cleanup("DELETE FROM travellers WHERE owner_id=?", account.AccountID)
		cleanup("DELETE FROM account_sessions WHERE account_id=?", account.AccountID)
		cleanup("DELETE FROM accounts WHERE id=?", account.AccountID)
		cleanup("DELETE FROM adventures WHERE session_hash=?", hash[:])
	}()
	raw, err := os.ReadFile("../docs/api/fixtures/search.json")
	if err != nil {
		t.Fatal(err)
	}
	var offers service.View
	request("PUT", "/adventure/search", string(raw), "", 200, &offers)
	request("GET", "/adventure/itinerary?revision=1", "", "", 409, nil)
	request("POST", "/adventure/reveal", fmt.Sprintf(`{"revision":1,"offerId":%q}`, offers.Offers[0].ID), "", 200, nil)
	request("GET", "/adventure/itinerary?revision=1", "", "", 409, nil)
	request("POST", "/adventure/start", `{"revision":2}`, "", 409, nil)
	var plan service.DemoItinerary
	request("GET", "/adventure/itinerary?revision=2", "", "", 200, &plan)
	if len(plan.Legs) != 2 || plan.CheckIn == "" || plan.CheckOut == "" || plan.Hotel == "" || plan.Total == 0 || plan.Cancellation == "" {
		t.Fatal("неполный маршрут")
	}
	name, password := rand.Text(), rand.Text()
	if strings.HasPrefix(outcome, "payment-") {
		var sessionCookie *http.Cookie
		account, sessionCookie = paymentOwner(t, db, hash, repository.Sessions{DB: db, ValidState: (service.Adventure{Catalog: versions, Inventory: holds.source}).ValidState})
		cookies = append(cookies, sessionCookie)
		request("GET", "/session", "", "", 200, &active)
	} else {
		request("POST", "/accounts", fmt.Sprintf(`{"login":%q,"password":%q,"guestRevision":2}`, name, password), "", 200, &account)
	}
	var trip service.TripView
	path := "/trips/" + account.TripID
	request("GET", path, "", "", 200, &trip)
	agree := fmt.Sprintf(`{"revision":2,"routeVersion":%q,"mode":"checkout"}`, trip.Version)
	request("POST", path+"/orders", agree, "draft", 200, &order)
	id := order.OrderID
	request("POST", path+"/orders", agree, "again", 200, &order)
	if id == "" || id != order.OrderID || order.Status != "draft" || order.Quote.TotalKopecks != plan.Total || len(order.Consents) != 0 {
		t.Fatal("черновик")
	}
	path = "/orders/" + id
	request("GET", path, "", "", 200, &order)
	token := sha256.Sum256([]byte(cookies[1].Value))
	acct := cookies[1]
	cookies = cookies[:1]
	request("GET", path, "", "", 401, nil)
	cookies = append(cookies, acct)
	var inputs []checkout.Consent
	for i := 1; i <= 3; i++ {
		var person model.Traveller
		request("POST", "/travellers", fmt.Sprintf(`{"demoProfileId":"profile-%d"}`, i), fmt.Sprint(i), 200, &person)
		authority := "representative"
		if i == 1 {
			authority = "self"
		}
		inputs = append(inputs, checkout.Consent{TravellerID: person.ID, DemoProfileID: person.ProfileID, Accepted: true, Authority: authority, PolicyVersion: 1})
	}
	refresh := func(v int, key string, want int) {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"quoteVersion": v, "consents": inputs})
		var out any
		if want == 200 {
			out = &order
		}
		request("POST", path+"/refresh", string(data), key, want, out)
	}
	inputs[1].Accepted = false
	refresh(1, "bad", 422)
	inputs[1].Accepted = true
	inputs[0].DemoProfileID = "profile-2"
	refresh(1, "stale", 409)
	inputs[0].DemoProfileID = "profile-1"
	if holds.calls != 0 {
		t.Fatal("бронь до согласия")
	}
	game := service.Adventure{Catalog: versions, Inventory: holds.source}
	c := repository.Checkout{Accounts: repository.Accounts{DB: db, Games: repository.Sessions{DB: db, ValidState: game.ValidState, BoardingTime: clock}}, Game: game, Supplier: holds}
	issued := outcome == "issue" || outcome == "boarding"
	if issued {
		checkLateReservation(t, c, token, repository.Refresh{OrderID: id, Version: 1, Consents: inputs})
	}
	checkState := func(status, service, hold string, wantHistory string) {
		t.Helper()
		var detail struct {
			Status   string
			History  []checkout.Event
			Services []struct {
				ServiceID, Status string
				Reservation       struct {
					Status    string
					ExpiresAt *time.Time
				}
				Details struct{ Segments []struct{ Status string } }
			}
		}
		request("GET", path, "", "", 200, &detail)
		var events []string
		for _, e := range detail.History {
			events = append(events, e.Status)
			if e.Time.IsZero() {
				t.Fatal("нет времени события")
			}
		}
		if detail.Status != status || strings.Join(events, ",") != wantHistory {
			t.Errorf("статус %s, история %v, ожидалось %s", detail.Status, events, wantHistory)
		}
		if len(detail.Services) != 4 {
			t.Fatal("неполный заказ")
		}
		segment := service
		if service == "issuing" {
			segment = "reserved"
		}
		for _, item := range detail.Services {
			if item.Status != service || item.Reservation.Status != hold || (item.Reservation.ExpiresAt != nil) != (hold == "held") {
				t.Errorf("%s: услуга %s, резерв %s, ожидались %s и %s", item.ServiceID, item.Status, item.Reservation.Status, service, hold)
			}
			if item.ServiceID != "hotel" && len(item.Details.Segments) != 2 {
				t.Fatal("неполный билет")
			}
			for _, leg := range item.Details.Segments {
				if leg.Status != segment {
					t.Errorf("сегмент %s вместо %s", leg.Status, segment)
				}
			}
		}
	}
	for _, tc := range []struct {
		name string
		code int
	}{{"seat", 409}, {"expired", 409}, {"incomplete", 503}, {"lost", 503}} {
		holds.scenario = tc.name
		refresh(1, tc.name, tc.code)
		holds.scenario = ""
		if err = c.Reconcile(ctx); err != nil || holds.held {
			t.Fatal(tc.name, err)
		}
	}
	holds.beforeReserve = func() {
		refresh(1, "concurrent", 409)
		request("POST", "/adventure/restart", `{"revision":2}`, "", 200, nil)
		if err := c.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}
	refresh(1, "reset", 409)
	if holds.held {
		t.Fatal("сброс оставил бронь")
	}
	request("POST", "/trips/"+account.TripID+"/resume", fmt.Sprintf(`{"revision":3,"expectedAccountId":%q}`, account.AccountID), "resume", 200, nil)
	holds.scenario = "price"
	refresh(1, "refresh", 200)
	tripPath := "/trips/" + account.TripID
	request("GET", tripPath, "", "", 200, &trip)
	var latest service.DemoItinerary
	request("GET", "/adventure/itinerary?revision=4", "", "", 200, &latest)
	if trip.Itinerary.Total != order.Quote.TotalKopecks || latest.Total != order.Quote.TotalKopecks {
		t.Errorf("расходятся суммы поездки %d, маршрута %d и заказа %d", trip.Itinerary.Total, latest.Total, order.Quote.TotalKopecks)
	}
	if issued {
		oldGen := gen
		request("DELETE", "/session", "", "", 204, nil)
		cookies = cookies[:1]
		gen = ""
		request("POST", "/session", fmt.Sprintf(`{"login":%q,"password":%q}`, name, password), "", 200, nil)
		token = sha256.Sum256([]byte(cookies[1].Value))
		gen = oldGen
		request("POST", "/session", fmt.Sprintf(`{"login":%q,"password":%q,"guestRevision":4}`, name, password), "", 409, nil)
		request("POST", "/adventure/restart", `{"revision":4}`, "", 401, nil)
		request("GET", path, "", "", 200, &order)
		if order.Status != "reserved" || !holds.held {
			t.Fatal("старая вкладка сняла бронь")
		}
		request("GET", "/adventure", "", "", 200, nil)
		if gen == oldGen || len(cookies) != 3 {
			t.Fatal("повторный вход восстановил старую игру")
		}
		cookies = cookies[1:]
		fresh := sha256.Sum256([]byte(cookies[1].Value))
		defer db.Exec("DELETE FROM adventures WHERE session_hash=?", fresh[:])
		var resumed service.TripView
		request("POST", tripPath+"/resume", fmt.Sprintf(`{"revision":0,"expectedAccountId":%q}`, account.AccountID), "after-login", 200, &resumed)
		request("GET", "/session", "", "", 200, &active)
		if active.TripID != account.TripID || active.AccountID != account.AccountID {
			t.Fatal("не восстановлена поездка текущего входа")
		}
		if resumed.Itinerary.Total != order.Quote.TotalKopecks || resumed.OrderID != id {
			t.Fatal("восстановлены старые условия")
		}
	}
	calls := holds.calls
	refresh(1, "refresh", 200)
	refresh(2, "refresh", 409)
	refresh(1, "stale-quote", 409)
	increase := int64(200)
	if holds.freeGame {
		increase = 100
	} // Скидка покрывает изменение цены первого билета.
	if order.Status != "reserved" || order.Quote.Version != 2 || order.Quote.TotalKopecks != plan.Total+increase || order.Quote.ValidUntil == nil ||
		len(order.Consents) != 3 || len(order.Passengers) != 3 || len(order.Quote.Changes) < 2 || calls != holds.calls {
		t.Fatal("версия и согласия")
	}
	request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":1,"totalKopecks":%d,"currency":"RUB"}`, plan.Total), "pay", 409, nil)
	body := fmt.Sprintf(`{"quoteVersion":2,"totalKopecks":%d,"currency":"RUB"}`, order.Quote.TotalKopecks)
	if strings.HasPrefix(outcome, "payment-") {
		provider := &testProvider{}
		var b repository.Billing
		if strings.HasPrefix(outcome, "payment-cancel") {
			holds.schedule = holds.Services[0].Segments[0].Departure.Add(-time.Hour)
		}
		api, b, _ = billingRoutesAt(db, versions, holds.source, config.DefaultLimits(), holds, provider, make(chan struct{}, 1), clock)
		checkPayment(t, api, b, provider, holds, token, id, order.Quote.TotalKopecks, outcome, request, refresh, func() {
			if outcome == "payment-retry" || outcome == "payment-rejected" {
				refresh(2, "retry-reserve", 200)
				if order.Status != "reserved" || order.Quote.Version != 3 {
					t.Fatal("не обновили заказ после отказа")
				}
				return
			}
			want := "refunded"
			if strings.HasPrefix(outcome, "payment-pending-") {
				want = "pending"
			}
			var current paidOrder
			request("POST", tripPath+"/orders", agree, "draft", 200, &current)
			if current.Payment.Status != want || current.Payment.URL != "" {
				t.Fatal("повтор согласования вернул устаревший снимок")
			}
		})
		return
	}
	request("POST", path+"/payments", body, "pay", 503, nil)
	if !holds.held {
		t.Fatal("собственные места исключены")
	}
	holds.scenario = "fee"
	request("POST", path+"/payments", body, "pay", 409, nil)
	if holds.held {
		t.Fatal("изменение условий не освободило бронь")
	}
	holds.scenario = ""
	refresh(2, "next", 200)
	refresh(1, "refresh", 200)
	if order.Quote.Version != 2 {
		t.Fatal("повтор вернул другую версию")
	}
	inputs[2].Accepted = false
	refresh(3, "refused", 422)
	if holds.held {
		t.Fatal("отзыв согласия оставил резерв")
	}
	const withdrawn = "draft,reserved,draft,reserved,draft"
	checkState("draft", "draft", "released", withdrawn)
	request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":3,"totalKopecks":%d,"currency":"RUB"}`, plan.Total), "rejected", 409, nil)
	inputs[2].Accepted = true
	refresh(3, "confirmed", 200)
	approved := checkout.Approval{Version: 4, Total: order.Quote.TotalKopecks, Currency: "RUB"}
	payments := 0
	for range 2 {
		_, err = c.Approve(ctx, token, "pay", id, approved, func(context.Context, *sql.Tx, checkout.Snapshot) (any, error) { payments++; return "intent", nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	if payments != 1 {
		t.Fatal("повторная оплата")
	}
	const paying = withdrawn + ",reserved,paying"
	checkState("paying", "reserved", "held", paying)
	decisions := 0
	record := func(tx *sql.Tx, s checkout.Snapshot, issue bool) error {
		if issue != issued || s.BookingID != holds.ID {
			t.Fatal("некорректное решение")
		}
		decisions++
		return nil
	}
	if err = c.BeforeIssue(ctx, id, approved, func(*sql.Tx, checkout.Snapshot, bool) error { return model.ErrInvalidState }); !errors.Is(err, model.ErrInvalidState) {
		t.Fatal("ошибка фиксации платежа", err)
	}
	checkJobCount(t, db, id, 0)
	holds.scenario = "unknown"
	if err = c.BeforeIssue(ctx, id, approved, record); !errors.Is(err, inventory.ErrUnavailable) || decisions != 0 {
		t.Fatal("неизвестный статус", err)
	}
	holds.scenario = ""
	if issued {
		failed := errors.New("не удалось записать решение")
		err = c.BeforeIssue(ctx, id, approved, func(*sql.Tx, checkout.Snapshot, bool) error { return failed })
		if !errors.Is(err, failed) {
			t.Fatal("сбой записи решения", err)
		}
		checkState("paying", "reserved", "held", paying)
	}
	if !issued {
		switch outcome {
		case "guest":
			holds.Services[len(holds.Services)-1].Guests[2] = "a4"
		case "expired":
			holds.ExpiresAt = time.Now()
		default:
			holds.Services[1].Status = "cancelled"
			holds.delayRelease = true
		}
		if err = c.BeforeIssue(ctx, id, approved, record); !errors.Is(err, model.ErrQuoteChanged) || decisions != 1 || holds.held != holds.delayRelease {
			t.Fatal("не снят остаток", err)
		}
		if holds.delayRelease {
			checkState("cancelled", "cancelled", "releasing", paying+",cancelled")
			holds.delayRelease = false
			if err = c.Reconcile(ctx); err != nil || holds.held {
				t.Fatal("повтор снятия", err)
			}
		}
	} else if err = c.BeforeIssue(ctx, id, approved, record); err != nil || decisions != 1 {
		t.Fatal("решение о выписке", err)
	}
	if err = c.BeforeIssue(ctx, id, approved, record); !errors.Is(err, model.ErrQuoteChanged) || decisions != 1 {
		t.Fatal("повтор выписки", err)
	}
	if issued {
		checkState("issuing", "issuing", "held", paying+",issuing")
		checkJobCount(t, db, id, 4)
		if outcome == "boarding" {
			checkBoarding(t, db, c, holds, id, request, &holds.schedule, api, approved.Total)
		} else {
			checkIssuance(t, db, holds, id, account.AccountID, request, func(path string) {
				t.Helper()
				// У новой cookie достаточно прав, но карточка открыта до повторного входа.
				current := active.OfflineBinding
				if account.OfflineBinding == "" || account.OfflineBinding == current {
					t.Fatal("нужны разные привязки входа")
				}
				active.OfflineBinding = account.OfflineBinding
				var problem struct{ Code string }
				request("POST", path, `{"action":"issue"}`, "manual", 409, &problem)
				active.OfflineBinding = current
				if problem.Code != "revision_conflict" {
					t.Fatal("не отклонена команда от прежней сессии", problem.Code)
				}
			})
		}
	} else {
		checkJobCount(t, db, id, 0)
		checkState("cancelled", "cancelled", "released", paying+",cancelled")
	}
}

func checkLateReservation(t *testing.T, c repository.Checkout, token [32]byte, in repository.Refresh) {
	t.Helper()
	var mu sync.Mutex
	var booking inventory.Booking
	visible := false
	reads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cmd struct{ Action, BookingID, ServiceID string }
		if r.Method == "POST" && json.NewDecoder(r.Body).Decode(&cmd) != nil {
			t.Error("неверная команда")
			return
		}
		key := path.Base(r.URL.Path)
		mu.Lock()
		if cmd.Action == "reserve" {
			booking = inventory.Booking{Demo: true, ID: key, RouteID: strings.Split(r.URL.Path, "/")[3]}
			for _, id := range []string{"ticket-a1", "ticket-a2", "ticket-a3", "hotel"} {
				booking.Services = append(booking.Services, inventory.ReservedService{ID: id, Status: "reserved"})
			}
			mu.Unlock()
			// Поставщик обрабатывает запрос дольше тайм-аута клиента.
			select {
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
			}
			return
		}
		defer mu.Unlock()
		if r.Method == "GET" {
			if key != booking.ID {
				t.Error("изменился ключ сверки")
			}
			reads++
			if !visible {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"code":"not_found"}`)
				return
			}
		} else {
			if cmd.Action != "cancel" || cmd.BookingID != booking.ID {
				t.Error("неверная отмена")
			}
			for i, s := range booking.Services {
				if s.ID == cmd.ServiceID {
					booking.Services[i].Status = "cancelled"
				}
			}
		}
		json.NewEncoder(w).Encode(booking)
	}))
	defer server.Close()
	client, err := inventory.NewReservations(server.URL, strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	c.Supplier = client
	ctx := t.Context()
	if _, err = c.Refresh(ctx, token, "late", in); !errors.Is(err, inventory.ErrUnavailable) {
		t.Fatal(err)
	}
	mu.Lock()
	visible = true
	id, early := booking.ID, reads
	mu.Unlock()
	if id == "" || early == 0 {
		t.Fatal("нет первой сверки")
	}
	var waiting bool
	if err = c.DB.QueryRowContext(ctx, "SELECT state<>'released' FROM checkout_holds WHERE booking_id=?", id).Scan(&waiting); err != nil || !waiting {
		t.Fatal("ранний 404 завершил снятие", err)
	}
	if _, err = c.DB.ExecContext(ctx, "UPDATE checkout_holds SET deadline=UTC_TIMESTAMP(6) WHERE booking_id=?", id); err != nil {
		t.Fatal(err)
	}
	if err = c.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	var state string
	if err = c.DB.QueryRowContext(ctx, "SELECT state FROM checkout_holds WHERE booking_id=?", id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if state != "released" || reads <= early {
		t.Fatalf("после раннего 404 состояние %s, чтений %d", state, reads)
	}
	for _, s := range booking.Services {
		if s.Status != "cancelled" {
			t.Error("остался резерв", s.ID)
		}
	}
}

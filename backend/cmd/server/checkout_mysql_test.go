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
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

type testHolds struct {
	inventory.Booking
	issuanceProbe
	years         int
	scenario      string
	beforeReserve func()
	held          bool
	calls         int
}

func (h *testHolds) source(ctx context.Context, id string) ([]inventory.Option, error) {
	options, err := inventory.Demo(ctx, id)
	if err != nil || len(options) == 0 {
		return options, err
	}
	o := &options[0]
	for i := range o.Segments {
		l := &o.Segments[i]
		l.Departure = l.Departure.AddDate(h.years, 0, 0)
		l.Arrival = l.Arrival.AddDate(h.years, 0, 0)
	}
	for i := range o.Nights {
		d, err := time.Parse(time.DateOnly, o.Nights[i].Date)
		if err != nil {
			return nil, err
		}
		o.Nights[i].Date = d.AddDate(h.years, 0, 0).Format(time.DateOnly)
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
	if h.scenario == "lost" {
		return inventory.ErrUnavailable
	}
	if h.ID == id && route == h.RouteID {
		h.held = false
	}
	return nil
}
func (h *testHolds) Lookup(_ context.Context, route, id string) (inventory.Booking, error) {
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
	for _, outcome := range []string{"issue", "expired", "cancelled", "guest", "departed"} {
		t.Run(outcome, func(t *testing.T) { checkCheckout(t, outcome) })
	}
}

func checkCheckout(t *testing.T, outcome string) {
	ctx := t.Context()
	db, _ := testDatabase(t)
	versions := bundledCatalog(t)
	// Тесты оплаты должны работать и после демо. Сдвигаем вместе
	// анкету, каталог и поставщика, сохраняя настоящие сроки очереди.
	year := time.Now().Year() + 1
	if outcome == "departed" {
		year -= 2
	}
	holds := &testHolds{years: year - 2026}
	date := func(s string) string { return strings.ReplaceAll(s, "2026-12-", fmt.Sprintf("%d-12-", year)) }
	data, e := os.ReadFile("internal/catalog/data/" + versions.CurrentVersion() + ".json")
	if e != nil {
		t.Fatal(e)
	}
	var set testdata.Dataset
	if err := json.Unmarshal([]byte(date(string(data))), &set); err != nil {
		t.Fatal(err)
	}
	versions, e = catalog.Load(testdata.Files(t, set), os.DirFS("../frontend/public"))
	if e != nil {
		t.Fatal(e)
	}
	api := routesWithLimits(db, versions, holds.source, config.DefaultLimits(), holds)
	var cookies []*http.Cookie
	var gen string
	request := func(method, path, body, key string, want int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, "https://test.local/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Origin", "https://test.local")
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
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
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		cookies = append(cookies, w.Result().Cookies()...)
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
		for _, table := range []string{"checkout_holds", "checkout_versions", "passengers", "fee_allocations", "discount_allocations", "fees", "discounts", "fare_lines", "room_nights", "hotel_stays", "ticket_segments", "tickets", "service_slots", "rail_segments", "flight_segments", "segments", "order_slots", "services", "quotes", "orders"} {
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
	request("PUT", "/adventure/search", date(string(raw)), "", 200, &offers)
	request("GET", "/adventure/itinerary?revision=1", "", "", 409, nil)
	request("POST", "/adventure/reveal", fmt.Sprintf(`{"revision":1,"offerId":%q}`, offers.Offers[0].ID), "", 200, nil)
	request("GET", "/adventure/itinerary?revision=1", "", "", 409, nil)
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
	c := repository.Checkout{Accounts: repository.Accounts{DB: db, Games: repository.Sessions{DB: db, ValidState: game.ValidState}}, Game: game, Supplier: holds}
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
	var resumed model.AccountSession
	request("GET", "/session", "", "", 200, &resumed)
	if resumed.TripID != account.TripID {
		t.Fatal("сессия потеряла поездку после восстановления")
	}
	request("GET", "/adventure/itinerary?revision=4", "", "", 200, &latest)
	if trip.Itinerary.Total != order.Quote.TotalKopecks || latest.Total != order.Quote.TotalKopecks {
		t.Errorf("расходятся суммы поездки %d, маршрута %d и заказа %d", trip.Itinerary.Total, latest.Total, order.Quote.TotalKopecks)
	}
	if outcome == "issue" {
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
		if resumed.Itinerary.Total != order.Quote.TotalKopecks || resumed.OrderID != id {
			t.Fatal("восстановлены старые условия")
		}
	}
	calls := holds.calls
	refresh(1, "refresh", 200)
	refresh(2, "refresh", 409)
	refresh(1, "stale-quote", 409)
	if outcome == "departed" {
		if order.Quote.ValidUntil != nil {
			t.Fatal("после отправления оплата доступна")
		}
		request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":2,"totalKopecks":%d,"currency":"RUB"}`, order.Quote.TotalKopecks), "departed", 409, nil)
		if holds.held {
			t.Fatal("резерв после отправления не освобожден")
		}
		return
	}
	if order.Status != "reserved" || order.Quote.Version != 2 || order.Quote.TotalKopecks != plan.Total+200 || order.Quote.ValidUntil == nil ||
		len(order.Consents) != 3 || len(order.Passengers) != 3 || len(order.Quote.Changes) < 2 || calls != holds.calls {
		t.Fatal("версия и согласия")
	}
	request("POST", path+"/payments", fmt.Sprintf(`{"quoteVersion":1,"totalKopecks":%d,"currency":"RUB"}`, plan.Total), "pay", 409, nil)
	body := fmt.Sprintf(`{"quoteVersion":2,"totalKopecks":%d,"currency":"RUB"}`, order.Quote.TotalKopecks)
	if strings.HasPrefix(outcome, "payment-") {
		provider := &testProvider{}
		var b repository.Billing
		api, b = billingRoutes(db, versions, holds.source, config.DefaultLimits(), holds, provider, make(chan struct{}, 1))
		checkPayment(t, b, provider, holds, token, id, order.Quote.TotalKopecks, outcome, request, refresh, func() {
			if outcome != "payment-issue" {
				return
			}
			var current paidOrder
			request("POST", tripPath+"/orders", agree, "draft", 200, &current)
			if current.Payment.Status != "refunded" || current.Payment.URL != "" {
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
	decisions := 0
	record := func(tx *sql.Tx, s checkout.Snapshot, issue bool) error {
		if issue != (outcome == "issue") || s.BookingID != holds.ID {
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
	if outcome != "issue" {
		switch outcome {
		case "guest":
			holds.Services[len(holds.Services)-1].Guests[2] = "a4"
		case "expired":
			holds.ExpiresAt = time.Now()
		default:
			holds.Services[1].Status = "cancelled"
		}
		if err = c.BeforeIssue(ctx, id, approved, record); !errors.Is(err, model.ErrQuoteChanged) || decisions != 1 || holds.held {
			t.Fatal("не снят остаток", err)
		}
	} else if err = c.BeforeIssue(ctx, id, approved, record); err != nil || decisions != 1 {
		t.Fatal("решение о выписке", err)
	}
	if err = c.BeforeIssue(ctx, id, approved, record); !errors.Is(err, model.ErrQuoteChanged) || decisions != 1 {
		t.Fatal("повтор выписки", err)
	}
	request("GET", path, "", "", 200, &order)
	if outcome == "issue" {
		checkJobCount(t, db, id, 4)
		checkIssuance(t, db, holds, id, account.AccountID, request)
	} else {
		checkJobCount(t, db, id, 0)
	}
	if outcome != "issue" && order.Status != "cancelled" {
		t.Fatal("заказ остался в оплате")
	}
}

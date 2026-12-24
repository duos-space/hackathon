package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/inventory"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestMySQLProfile(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна отдельная MySQL с миграциями")
	}
	db, _ := testDatabase(t)
	ctx := t.Context()
	versions := bundledCatalog(t)
	holds := &testHolds{}
	var now time.Time
	h, _, _ := billingRoutesAt(db, versions, inventory.Demo, config.DefaultLimits(), holds, nil, nil, func() time.Time { return now })
	game := service.Adventure{Catalog: versions}
	store := repository.Accounts{DB: db, Games: repository.Sessions{DB: db, ValidState: game.ValidState}}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	removeOrder := func(orderID string) {
		exec("DELETE d FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id WHERE n.order_id=?", orderID)
		exec("DELETE FROM account_trips WHERE order_id=?", orderID)
		for _, table := range []string{"boarding_cases", "boarding_documents", "boarding_checks", "order_notifications", "payments", "issuance_jobs", "checkout_events", "checkout_holds", "checkout_versions", "passengers", "fee_allocations", "discount_allocations", "fees", "discounts", "fare_lines", "room_nights", "hotel_stays", "ticket_segments", "tickets", "service_slots", "rail_segments", "flight_segments", "segments", "order_slots", "services", "quotes", "orders"} {
			exec("DELETE FROM "+table+" WHERE order_id=?", orderID)
		}
	}
	var orderID string
	defer func() { removeOrder(orderID) }()
	type client struct {
		account, guest *http.Cookie
		id, gen        string
	}
	request := func(c client, verb, path, body, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(verb, "https://test.local/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Origin", "https://test.local")
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		if c.gen != "" {
			r.Header.Set("X-Adventure-Generation", c.gen)
		}
		for _, cookie := range []*http.Cookie{c.account, c.guest} {
			if cookie != nil {
				r.AddCookie(cookie)
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: получен %d, ожидался %d", verb, path, w.Code, want)
		}
		return w
	}
	read := func(w *httptest.ResponseRecorder, v any) {
		t.Helper()
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			t.Fatal(err)
		}
	}
	credentials := func() string { return fmt.Sprintf(`{"login":%q,"password":%q}`, rand.Text(), rand.Text()) }
	register := func(body string) client {
		w := request(client{}, "POST", "/accounts", body, "", 200)
		var session model.AccountSession
		read(w, &session)
		id := session.AccountID
		t.Cleanup(func() {
			exec("DELETE FROM profile_operations WHERE owner_id=?", id)
			exec("DELETE FROM travellers WHERE owner_id=?", id)
			exec("DELETE FROM account_trips WHERE account_id=?", id)
			exec("DELETE FROM account_sessions WHERE account_id=?", id)
			exec("DELETE FROM accounts WHERE id=?", id)
		})
		return client{id: id, account: w.Result().Cookies()[0]}
	}
	newGame := func(c client) client {
		w := request(client{account: c.account}, "GET", "/adventure", "", "", 200)
		c.guest = w.Result().Cookies()[0]
		c.gen = w.Header().Get("X-Adventure-Generation")
		hash := sha256.Sum256([]byte(c.guest.Value))
		t.Cleanup(func() { exec("DELETE FROM adventures WHERE session_hash=?", hash[:]) })
		return c
	}
	login := credentials()
	one, two := newGame(register(login)), register(credentials())
	request(client{guest: one.guest}, "GET", "/travellers", "", "", 401)
	request(one, "GET", "/checkout", "", "", 200)
	request(one, "POST", "/travellers", `{"demoProfileId":"other"}`, "x", 422)
	request(one, "POST", "/travellers", `{"demoProfileId":"profile-1","owner":"other"}`, "x", 422)
	input := func(n int) string { return fmt.Sprintf(`{"demoProfileId":"profile-%d"}`, n) }
	var group []model.PassengerSelection
	for i := range 22 {
		var item model.Traveller
		key := fmt.Sprint(i)
		read(request(one, "POST", "/travellers", input(i%3+1), key, 200), &item)
		if i < 3 {
			group = append(group, model.PassengerSelection{PassengerID: fmt.Sprint("slot-", i+1), TravellerID: item.ID, ProfileID: item.ProfileID})
		}
	}
	// Две доставки одного намерения не создают две строки.
	parallel := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			r := httptest.NewRequest("POST", "https://test.local/api/v1/travellers", strings.NewReader(input(3)))
			r.Header.Set("Origin", "https://test.local")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Idempotency-Key", "concurrent")
			r.AddCookie(two.account)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			parallel <- w
		}()
	}
	var first, duplicate model.Traveller
	read(<-parallel, &first)
	read(<-parallel, &duplicate)
	if first.ID == "" || duplicate.ID != first.ID {
		t.Fatal("конкурирующие добавления")
	}
	request(two, "DELETE", "/travellers/"+first.ID, "", "cleanup", 204)
	var repeat model.Traveller
	read(request(one, "POST", "/travellers", input(1), "0", 200), &repeat)
	if repeat.ID != group[0].TravellerID {
		t.Fatal("повтор создал новую запись")
	}
	request(one, "POST", "/travellers", input(2), "0", 409)
	var page model.Page[model.Traveller]
	read(request(one, "GET", "/travellers", "", "", 200), &page)
	if len(page.Items) != 20 || page.Next == "" {
		t.Fatal("нет следующей страницы")
	}
	request(two, "GET", "/travellers?cursor="+page.Next, "", "", 422)
	request(one, "GET", "/trips?period=past&cursor="+page.Next, "", "", 422)
	var last model.Page[model.Traveller]
	read(request(one, "GET", "/travellers?cursor="+page.Next, "", "", 200), &last)
	if len(last.Items) != 2 || last.Next != "" || page.Items[19].ID >= last.Items[0].ID {
		t.Fatal("граница страниц")
	}
	record := "/travellers/" + group[0].TravellerID
	request(two, "DELETE", record, "", "remove", 403)
	request(two, "PUT", record, input(2), "edit", 403)
	var empty model.Page[model.Traveller]
	read(request(two, "GET", "/travellers", "", "", 200), &empty)
	if len(empty.Items) != 0 {
		t.Fatal("чужой список")
	}
	selection := func(id string, rev int) string { return fmt.Sprintf(`{"revision":%d,"expectedAccountId":%q}`, rev, id) }
	raw, err := os.ReadFile("../docs/api/fixtures/search.json")
	if err != nil {
		t.Fatal(err)
	}
	var offers service.View
	read(request(one, "PUT", "/adventure/search", string(raw), "", 200), &offers)
	request(one, "POST", "/trips", selection(one.id, 1), "early", 409)
	list := func(c client, period string) []service.TripSummary {
		var page model.Page[service.TripSummary]
		read(request(c, "GET", "/trips?period="+period, "", "", 200), &page)
		return page.Items
	}
	if len(list(one, "current")) != 0 {
		t.Fatal("город раскрыт до выбора")
	}
	request(one, "POST", "/adventure/reveal", fmt.Sprintf(`{"revision":1,"offerId":%q}`, offers.Offers[0].ID), "", 200)
	bind := selection(one.id, 2)
	stale := one
	stale.gen = "wrong"
	request(stale, "POST", "/trips", bind, "bind", 409)
	request(one, "POST", "/trips", selection(two.id, 2), "bind", 409)
	request(one, "POST", "/trips", selection(one.id, 1), "bind", 409)
	request(one, "GET", "/trips?period=current&period=past", "", "", 422)
	var trip service.TripView
	read(request(one, "POST", "/trips", bind, "bind", 200), &trip)
	path := "/trips/" + trip.ID
	secondLogin := one
	secondLogin.account = request(client{}, "POST", "/session", login, "", 200).Result().Cookies()[0]
	request(secondLogin, "POST", "/trips", bind, "bind", 409)
	request(secondLogin, "POST", "/trips", bind, "other-key", 409)
	request(secondLogin, "POST", "/adventure/start", `{"revision":2}`, "", 401)
	var again service.TripView
	read(request(one, "POST", "/trips", bind, "again", 200), &again)
	if again.ID != trip.ID || len(list(one, "current")) != 1 || len(list(two, "current")) != 0 {
		t.Fatal("нарушена привязка")
	}
	request(two, "GET", path, "", "", 403)
	request(one, "POST", "/trips", selection(two.id, 2), "bind", 409)
	request(stale, "POST", "/trips", bind, "bind", 409)
	request(one, "POST", "/trips", selection(one.id, 1), "bind", 409)
	request(two, "GET", "/trips/"+strings.Repeat("0", 32), "", "", 403)
	request(client{guest: one.guest}, "GET", path, "", "", 401)
	other := newGame(two)
	request(other, "POST", path+"/resume", selection(two.id, 0), "resume", 403)
	token := sha256.Sum256([]byte(one.account.Value))
	profile := func(fn func(repository.Profile) error) error { return store.WithProfile(ctx, token, fn) }
	var draft struct{ OrderID string }
	read(request(one, "POST", path+"/orders", fmt.Sprintf(`{"revision":2,"routeVersion":%q,"mode":"checkout"}`, trip.Version), "order", 200), &draft)
	orderID = draft.OrderID
	save := func(g []model.PassengerSelection) error {
		return profile(func(p repository.Profile) error { return p.SnapshotPassengers(trip.ID, orderID, g) })
	}
	if err := save([]model.PassengerSelection{group[0], group[0], group[2]}); !errors.Is(err, model.ErrInvalidInput) {
		t.Fatal("дубликат пассажира", err)
	}
	if err := save(group[:2]); !errors.Is(err, model.ErrInvalidInput) {
		t.Fatal("не проверен размер группы", err)
	}
	second := "/travellers/" + group[1].TravellerID
	request(one, "PUT", second, input(1), "changed", 200)
	if err := save(group); !errors.Is(err, model.ErrRevisionConflict) {
		t.Fatal("устаревший профиль", err)
	}
	request(one, "PUT", second, input(2), "back", 200)
	if err := save(group); err != nil {
		t.Fatal(err)
	}
	if err := save(group); !errors.Is(err, model.ErrActionUnavailable) {
		t.Fatal("повторное оформление", err)
	}
	request(one, "PUT", record, input(2), "replace", 200)
	request(one, "DELETE", record, "", "delete", 204)
	request(one, "DELETE", record, "", "delete", 204)
	var name string
	if err := db.QueryRowContext(ctx, `SELECT display_name FROM passengers JOIN tickets USING(order_id,slot_id)
 WHERE order_id=? AND traveller_id=?`, orderID, group[0].TravellerID).Scan(&name); err != nil || name != "Пассажир 1" {
		t.Fatal("изменился пассажир билета", err)
	}
	command := func(c client, action string, rev, want int) {
		t.Helper()
		request(c, "POST", "/adventure/"+action, fmt.Sprintf(`{"revision":%d}`, rev), "", want)
	}
	t.Run("game-demo с существующим заказом", func(t *testing.T) {
		t.Setenv("ADVENTURE_MODE", "game-demo")
		regular := h
		defer func() { h = regular }()
		h, _, _ = billingRoutesAt(db, versions, inventory.Demo, config.DefaultLimits(), nil, nil, nil, func() time.Time { return now })
		command(one, "back", 2, 409)
		command(one, "start", 2, 409)
		var state service.View
		read(request(one, "GET", "/adventure", "", "", 200), &state)
		if state.Stage != "revealed" || state.Revision != 2 {
			t.Fatal("отказ изменил поездку")
		}
	})
	command(one, "start", 2, 409)
	exec("UPDATE account_trips SET order_status='complete' WHERE id=?", trip.ID)
	command(one, "start", 2, 409)
	exec(`UPDATE services SET status=IF(service_id='hotel','booked','issued') WHERE order_id=?`, orderID)
	exec(`INSERT INTO issuance_jobs(id,order_id,service_id,quote_version,phase,run_at,deadline,confirmed_at)
 SELECT HEX(RANDOM_BYTES(16)),order_id,service_id,1,'done',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6),UTC_TIMESTAMP(6)
 FROM services WHERE order_id=?`, orderID)
	// В профиле проверяем границу посадки по расписанию без события.
	var rawSnapshot []byte
	if err := db.QueryRow("SELECT snapshot FROM checkout_versions WHERE order_id=?", orderID).Scan(&rawSnapshot); err != nil {
		t.Fatal(err)
	}
	var snapshot checkout.Snapshot
	if err := json.Unmarshal(rawSnapshot, &snapshot); err != nil {
		t.Fatal(err)
	}
	travellers := map[string]string{}
	var inputs []checkout.Consent
	for i, member := range group {
		authority := "representative"
		if i == 0 {
			authority = "self"
		}
		travellers[member.TravellerID] = member.ProfileID
		inputs = append(inputs, checkout.Consent{TravellerID: member.TravellerID, DemoProfileID: member.ProfileID, Accepted: true, Authority: authority, PolicyVersion: 1})
	}
	snapshot.Passengers, snapshot.Consents, err = checkout.ValidateConsents(one.id, travellers, snapshot.Trip.Slots, inputs, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snapshot.BookingID = orderID
	if _, err := holds.Reserve(ctx, snapshot.BookingID, snapshot.Trip); err != nil {
		t.Fatal(err)
	}
	snapshot.Trip.ExpiresAt = holds.ExpiresAt
	exec("INSERT INTO checkout_holds(booking_id,order_id,state,deadline) VALUES (?,?,'held',?)", snapshot.BookingID, orderID, holds.ExpiresAt)
	for i := range holds.Services {
		if err := holds.issueOriginal(i, 1); err != nil {
			t.Fatal(err)
		}
		line := holds.Services[i]
		if line.ID == "hotel" {
			exec("UPDATE hotel_stays SET booking_number=? WHERE order_id=?", line.Number, orderID)
		} else {
			exec("UPDATE tickets SET ticket_number=? WHERE order_id=? AND service_id=?", line.Number, orderID, "ticket-"+snapshot.Trip.Slots[i].ID)
		}
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE checkout_versions SET snapshot=? WHERE order_id=?", data, orderID)
	exec("INSERT INTO boarding_checks(order_id,quote_version) VALUES(?,1)", orderID)
	for _, leg := range snapshot.Trip.Segments {
		if leg.Kind == "rail" {
			now = leg.Departure.Add(-20 * time.Minute)
			break
		}
	}
	if len(holds.Booking.VerifiedServices(snapshot.Trip, snapshot.BookingID, now)) != len(holds.Services) {
		t.Fatal("поставщик не подтверждает комплект для профиля")
	}
	command(one, "start", 2, 409)
	exec(`INSERT INTO payments(payment_id,order_id,quote_version,amount_kopecks,provider_id,status,verified_at,next_check)
 VALUES(?,?,1,?,?,'confirmed',UTC_TIMESTAMP(6),NULL)`, orderID, orderID, snapshot.Trip.Quote.TotalKopecks, "test-"+orderID)
	now = now.Add(-time.Second)
	command(one, "start", 2, 409)
	now = now.Add(time.Second)
	var ready cancellationOrder
	read(request(one, "GET", "/orders/"+orderID, "", "", 200), &ready)
	if !ready.Readiness.CanStart || ready.Readiness.Boarding != "schedule" {
		t.Fatal("посадка по расписанию", ready.Readiness)
	}
	command(one, "start", 2, 200)
	command(one, "advance", 3, 200)
	command(one, "restart", 4, 200)
	read(request(one, "GET", path, "", "", 200), &again)
	if again.OrderID != orderID || again.Adventure.Position != 1 || again.Adventure.Route.Points[1].Task != nil {
		t.Fatal("потеря заказа или утечка задания")
	}
	// Проверяем смену периода по статусу независимо от финала игры.
	exec("UPDATE account_trips SET order_status='cancelled' WHERE id=?", trip.ID)
	past := list(one, "past")
	if len(past) != 1 || past[0].OrderStatus != "cancelled" || len(list(one, "current")) != 0 {
		t.Fatal("отмена не отражена в истории")
	}
	request(one, "POST", path+"/resume", selection(one.id, 5), "cancelled", 409)
	exec("UPDATE account_trips SET order_status='complete' WHERE id=?", trip.ID)
	request(one, "POST", path+"/resume", selection(one.id, 5), "r1", 200)
	resumed := newGame(secondLogin)
	sessionTrip := func(c client) string {
		var s model.AccountSession
		read(request(c, "GET", "/session", "", "", 200), &s)
		return s.TripID
	}
	exec("UPDATE account_trips SET order_status='cancelled' WHERE id=?", trip.ID)
	request(resumed, "POST", path+"/resume", selection(one.id, 0), "r2", 409)
	if sessionTrip(one) != trip.ID || sessionTrip(resumed) != "" {
		t.Fatal("отказ при переносе изменил привязку")
	}
	exec("UPDATE account_trips SET order_status='complete' WHERE id=?", trip.ID)
	for range 2 {
		read(request(resumed, "POST", path+"/resume", selection(one.id, 0), "r2", 200), &again)
	}
	if sessionTrip(one) != "" || sessionTrip(resumed) != trip.ID || again.OrderID != orderID || again.Adventure.Position != 1 {
		t.Fatal("неверная привязка сессии или потерян прогресс при переносе")
	}
	command(one, "advance", 6, 401)
	wrongPair := resumed
	wrongPair.account = one.account
	command(wrongPair, "advance", int(again.Adventure.Revision), 401)
	request(wrongPair, "POST", path+"/resume", selection(one.id, 0), "r2", 409)
	abandoned := request(client{guest: one.guest}, "GET", "/adventure", "", "", 200)
	var fresh service.View
	read(abandoned, &fresh)
	if fresh.Stage != "form" || fresh.Route != nil || abandoned.Header().Get("X-Adventure-Session-Created") != "true" {
		t.Fatal("прежний браузер получил личную игру")
	}
	newHash := sha256.Sum256([]byte(replacementCookie(t, abandoned).Value))
	t.Cleanup(func() { exec("DELETE FROM adventures WHERE session_hash=?", newHash[:]) })
	rev := int(again.Adventure.Revision)
	for range 4 {
		command(resumed, "advance", rev, 200)
		rev++
	}
	command(resumed, "finish", rev, 200)
	if len(list(resumed, "current")) != 0 || len(list(resumed, "past")) != 1 {
		t.Fatal("неверный период")
	}
	var finished service.TripView
	read(request(resumed, "GET", path, "", "", 200), &finished)
	if finished.Sequence != 5 || finished.Adventure.Summary == nil || finished.Adventure.Summary.CompletedCount != 0 || len(finished.Adventure.Passport) != 0 {
		t.Fatal("добавлены награды за пропуски")
	}
	// На первом устройстве можно выбрать другой город и создать новый заказ.
	next := client{id: one.id, account: one.account, guest: replacementCookie(t, abandoned), gen: abandoned.Header().Get("X-Adventure-Generation")}
	read(request(next, "PUT", "/adventure/search", string(raw), "", 200), &offers)
	if len(offers.Offers) < 2 {
		t.Fatal("для проверки нужен еще один город")
	}
	request(next, "POST", "/adventure/reveal", fmt.Sprintf(`{"revision":1,"offerId":%q}`, offers.Offers[1].ID), "", 200)
	var freshTrip service.TripView
	read(request(next, "POST", "/trips", bind, "new-trip", 200), &freshTrip)
	var newDraft struct{ OrderID, Status string }
	agree := fmt.Sprintf(`{"revision":2,"routeVersion":%q,"mode":"checkout"}`, freshTrip.Version)
	read(request(next, "POST", "/trips/"+freshTrip.ID+"/orders", agree, "new-order", 200), &newDraft)
	defer removeOrder(newDraft.OrderID)
	if newDraft.OrderID == "" || newDraft.OrderID == orderID || newDraft.Status != "draft" || freshTrip.Adventure.Route.Destination == trip.Adventure.Route.Destination ||
		sessionTrip(next) != freshTrip.ID || sessionTrip(resumed) != trip.ID {
		t.Fatal("новое оформление затронуло перенесенную поездку")
	}
	resumedToken := sha256.Sum256([]byte(resumed.account.Value))
	exec("DELETE FROM account_sessions WHERE token_hash=?", resumedToken[:])
	request(resumed, "GET", path, "", "", 401)
	request(resumed, "POST", path+"/resume", selection(one.id, 0), "r2", 401)

	loginLegacy := credentials()
	// До появления расчета сохранялись только выбранный маршрут и прогресс.
	legacy := newGame(register(loginLegacy))
	hash := sha256.Sum256([]byte(legacy.guest.Value))
	exec(`UPDATE adventures SET revision=2,state=JSON_OBJECT('stage','revealed','position',0,'routeId','rail-south') WHERE session_hash=?`, hash[:])
	bound := request(legacy, "POST", "/session", strings.TrimSuffix(loginLegacy, "}")+`,"guestRevision":2}`, "", 200)
	var owner model.AccountSession
	read(bound, &owner)
	legacy.account = bound.Result().Cookies()[0]
	command(legacy, "start", 2, 200)
	command(legacy, "advance", 3, 200)
	command(legacy, "restart", 4, 200)
	if trips := list(legacy, "current"); owner.TripID == "" || len(trips) != 1 || trips[0].ID != owner.TripID {
		t.Fatal("после сброса потеряна старая поездка")
	}
	legacyPath := "/trips/" + owner.TripID
	checkLegacy := func(w *httptest.ResponseRecorder) {
		t.Helper()
		var snapshot service.TripView
		read(w, &snapshot)
		if snapshot.ID != owner.TripID || !snapshot.GameOnly || snapshot.OrderID != "" || snapshot.Sequence != 1 || snapshot.Adventure.Position != 1 ||
			len(snapshot.Map.Points) != 5 || snapshot.Map.Points[0].PointID != "t1" ||
			snapshot.Adventure.Route == nil || len(snapshot.Adventure.Route.Points) != 5 ||
			snapshot.Adventure.Route.Points[0].Task == nil || snapshot.Adventure.Route.Points[1].Task != nil ||
			strings.Contains(w.Body.String(), `"itinerary":`) {
			t.Fatal("изменился маршрут, прогресс или состав данных старой поездки")
		}
	}
	checkLegacy(request(legacy, "GET", legacyPath, "", "", 200))
	checkLegacy(request(legacy, "POST", legacyPath+"/resume", selection(legacy.id, 5), "legacy", 200))
	// В версии профиля до оформления сохраненный ответ не содержал gameOnly.
	legacyKey := sha256.Sum256([]byte("legacy"))
	exec("UPDATE profile_operations SET response=JSON_REMOVE(response, '$.gameOnly') WHERE owner_id=? AND key_hash=?", legacy.id, legacyKey[:])
	checkLegacy(request(legacy, "POST", legacyPath+"/resume", selection(legacy.id, 5), "legacy", 200))
	var restored service.View
	read(request(legacy, "GET", "/adventure", "", "", 200), &restored)
	if restored.Stage != "travelling" || restored.Position != 1 {
		t.Fatal("прогресс старой поездки не восстановлен")
	}
	var answered service.View
	read(request(legacy, "POST", "/adventure/answer",
		fmt.Sprintf(`{"revision":%d,"pointId":"t1","answerIds":["b"]}`, restored.Revision), "", 200), &answered)
	if len(answered.Passport) != 1 || answered.Passport[0].PointID != "t1" {
		t.Fatal("нет награды за ответ")
	}
	checkPassport := func(period string) {
		t.Helper()
		items := list(legacy, period)
		if len(items) != 1 || items[0].ID != owner.TripID || len(items[0].Passport) != 1 ||
			items[0].Passport[0] != answered.Passport[0] || len(list(two, period)) != 0 {
			t.Fatal("в списке поездок потеряна открытка или видна чужая поездка")
		}
	}
	checkPassport("current")
	rev = int(answered.Revision)
	for range 4 {
		command(legacy, "advance", rev, 200)
		rev++
	}
	command(legacy, "finish", rev, 200)
	checkPassport("past")
	exec("UPDATE accounts SET role='manager',permissions=JSON_ARRAY('view') WHERE id=?", two.id)
	request(two, "GET", "/trips?period=past", "", "", 403)
	staff := request(two, "GET", "/staff/trips?period=past", "", "", 200).Body.String()
	if !strings.Contains(staff, owner.TripID) || strings.Contains(staff, `"passport"`) {
		t.Fatal("служебный список должен показывать поездку без коллекции владельца")
	}
}

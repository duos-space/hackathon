package repository

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/pricing"
	"github.com/go-sql-driver/mysql"
)

// TC-11. Два билета на одни и те же сегменты, общий номер и две ночи.
// Все записи остаются в тестовой транзакции.
func TestMySQLOrder(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с миграциями заказов")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	connector, err := mysql.NewConnector(cfg.MySQL)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	q, err := pricing.Calculate(map[string]int64{"ticket-slot-1": 100, "ticket-slot-3": 100, "hotel": 100},
		[]pricing.Adjustment{
			{ID: "tax", Kind: "tax", ServiceID: "hotel", AmountKopecks: 10, Recipient: "Отель", Included: true},
			{ID: "s", Kind: "supplier_fee", AmountKopecks: 7, Recipient: "Поставщик"},
			{ID: "d", Kind: "discount", AmountKopecks: 5, Recipient: "Туту"},
		})
	if err != nil {
		t.Fatal(err)
	}
	var key [32]byte
	rand.Read(key[:])
	id := hex.EncodeToString(key[:16])
	start := time.Date(2026, 12, 24, 8, 0, 0, 0, time.FixedZone("Europe/Moscow", 3*3600))
	segment := func(number, kind, from, to string, hour int) model.Segment {
		departure := start.Add(time.Duration(hour) * time.Hour)
		return model.Segment{ID: number, Kind: kind, Number: number, From: from, To: to,
			Seats: map[string]string{"slot-1": "1", "slot-3": "2"}, Departure: departure, Arrival: departure.Add(time.Hour)}
	}
	trip := model.Trip{
		OrderID: id, RouteID: "test-route", OfferID: "test-offer", SupplierVersion: 3,
		Cancellation: "Без штрафа", ExpiresAt: start.Add(-time.Hour), Quote: q,
		Slots: []model.Slot{{ID: "slot-1"}, {ID: "slot-3", Child: true}},
		Segments: []model.Segment{
			segment("1", "flight", "А", "Б", 0), segment("2", "flight", "Б", "В", 2), segment("3", "rail", "В", "А", 48),
		},
		Hotel: "Демо-отель", Room: "101",
		Nights: []model.Night{{Date: "2026-12-24", RateKopecks: 40}, {Date: "2026-12-25", RateKopecks: 60}},
	}
	// Полностью покрытый скидкой заказ с согласованными строками и долями.
	free := trip
	free.Quote = pricing.Quote{Version: 1, Currency: "RUB", Adjustments: []pricing.Adjustment{{
		ID: "sale", Kind: "discount", Recipient: "Туту", AmountKopecks: 300,
	}}}
	for _, line := range q.Lines {
		line.TotalKopecks = 0
		free.Quote.Lines = append(free.Quote.Lines, line)
		sale := &free.Quote.Adjustments[0]
		sale.Shares = append(sale.Shares, pricing.Share{ServiceID: line.ServiceID, AmountKopecks: line.BaseKopecks})
	}
	if err := CreateOrder(ctx, tx, key, "demo-v1", free); err != model.ErrInvalidState {
		t.Fatalf("нулевой заказ: %v", err)
	}
	trip.Quote.TotalKopecks++
	if err := CreateOrder(ctx, tx, key, "demo-v1", trip); err != model.ErrInvalidState {
		t.Fatal("принята сумма, не совпадающая со строками")
	}
	trip.Quote.TotalKopecks--
	if err := CreateOrder(ctx, tx, key, "demo-v1", trip); err != nil {
		t.Fatal(err)
	}
	check := func(query string, want int) {
		t.Helper()
		var got int
		if err := tx.QueryRowContext(ctx, query, id).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: получено %d вместо %d, ошибка %v", query, got, want, err)
		}
	}
	check("SELECT COUNT(*) FROM passengers WHERE order_id = ?", 0)
	check("SELECT COUNT(*) FROM order_slots WHERE order_id = ?", 2)
	check("SELECT COUNT(*) FROM order_slots WHERE order_id = ? AND category = 'child'", 1)
	check("SELECT COUNT(*) FROM service_slots WHERE order_id = ? AND service_id = 'hotel'", 2)
	check("SELECT COUNT(*) FROM tickets WHERE order_id = ?", 2)
	check("SELECT COUNT(*) FROM ticket_segments WHERE order_id = ?", 6)
	check("SELECT COUNT(*) FROM flight_segments WHERE order_id = ?", 2)
	check("SELECT COUNT(*) FROM rail_segments WHERE order_id = ?", 1)
	check("SELECT COUNT(*) FROM segments WHERE order_id = ? AND from_zone = '+03:00' AND HOUR(departure_utc) = 5", 2)
	check("SELECT SUM(rate_kopecks) FROM room_nights WHERE order_id = ?", 100)
	check("SELECT SUM(base_kopecks) FROM fare_lines WHERE order_id = ?", 300)
	check("SELECT amount_kopecks FROM fees WHERE order_id = ? AND included AND service_id = 'hotel'", 10)
	check("SELECT amount_kopecks FROM fees WHERE order_id = ? AND NOT included AND service_id IS NULL", 7)
	check("SELECT total_kopecks FROM quotes WHERE order_id = ? AND quote_version = 1 AND supplier_version = 3", 302)
	shares := func() {
		t.Helper()
		check("SELECT SUM(total_kopecks) FROM fare_lines WHERE order_id = ? AND quote_version=1", 302)
		check("SELECT SUM(amount_kopecks) FROM fee_allocations WHERE order_id = ? AND quote_version=1", 7)
		check("SELECT SUM(amount_kopecks) FROM discount_allocations WHERE order_id = ? AND quote_version=1", 5)
		check("SELECT amount_kopecks FROM fee_allocations WHERE order_id = ? AND quote_version=1 AND service_id = 'hotel'", 3)
		check("SELECT amount_kopecks FROM discount_allocations WHERE order_id = ? AND quote_version=1 AND service_id = 'hotel'", 2)
	}
	shares()

	// На этапе выбора взрослого можно назначить второй профиль первому месту.
	// Идентификаторы исходных услуг, суммы и доли от этого не меняются.
	const bind = `INSERT INTO passengers
		(order_id, passenger_id, slot_id, traveller_id, demo_profile_id) VALUES (?, ?, ?, ?, ?)`
	if _, err := tx.ExecContext(ctx, bind, id, "p1", "slot-1", "t2", "a2"); err != nil {
		t.Fatal(err)
	}
	check(`SELECT COUNT(*) FROM tickets JOIN passengers USING (order_id, slot_id)
		WHERE order_id = ? AND service_id = 'ticket-slot-1' AND demo_profile_id = 'a2'`, 1)
	check(`SELECT COUNT(*) FROM service_slots JOIN passengers USING (order_id, slot_id)
		WHERE order_id = ? AND service_id = 'hotel' AND demo_profile_id = 'a2'`, 1)
	for _, tc := range []struct {
		slot, traveller, profile string
		code                     uint16
	}{
		{"slot-1", "t1", "a1", 1062}, // место уже занято
		{"slot-2", "t1", "a1", 1452}, // места нет в составе заказа
		{"slot-3", "t2", "a3", 1062}, // повтор записи путешественника
		{"slot-3", "t3", "a2", 1062}, // повтор одного профиля под другой записью
	} {
		_, err := tx.ExecContext(ctx, bind, id, "p2", tc.slot, tc.traveller, tc.profile)
		var mysqlErr *mysql.MySQLError
		if !errors.As(err, &mysqlErr) || mysqlErr.Number != tc.code {
			t.Fatalf("ожидалась ошибка MySQL %d для %s, получено %v", tc.code, tc.slot, err)
		}
	}
	if _, err := tx.ExecContext(ctx, bind, id, "p2", "slot-3", "t3", "a3"); err != nil {
		t.Fatal(err)
	}
	check("SELECT COUNT(*) FROM passengers WHERE order_id = ?", 2)
	shares()

	free.Quote.Version = 2
	if err := AppendQuote(ctx, tx, free); err != model.ErrInvalidState {
		t.Fatalf("нулевой итог при обновлении: %v", err)
	}
	check("SELECT COUNT(*) FROM quotes WHERE order_id=?", 1)
	next := trip
	next.SupplierVersion++
	next.Nights = append([]model.Night(nil), trip.Nights...)
	next.Nights[0].RateKopecks++
	next.Quote, err = next.CalculateQuote(2, map[string]int64{"ticket-slot-1": 100, "ticket-slot-3": 100}, q.Adjustments)
	if err != nil || !next.ValidQuote() {
		t.Fatal("не принята новая версия", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*model.Trip)
	}{
		{"номер отеля", func(v *model.Trip) { v.Room = "102" }},
		{"номер рейса", func(v *model.Trip) { v.Segments[0].Number = "Демо-2" }},
		{"номер поезда", func(v *model.Trip) { v.Segments[2].Number = "Демо-3" }},
		{"тип транспорта", func(v *model.Trip) { v.Segments[1].Kind = "rail" }},
		{"код сегмента", func(v *model.Trip) { v.Segments[1].ID = "другой" }},
		{"пересадка", func(v *model.Trip) { v.Segments[0].To, v.Segments[1].From = "Г", "Г" }},
		{"отправление", func(v *model.Trip) { v.Segments[0].Departure = start.Add(time.Minute) }},
		{"прибытие", func(v *model.Trip) { v.Segments[2].Arrival = v.Segments[2].Arrival.Add(time.Microsecond) }},
		{"часовой пояс", func(v *model.Trip) { v.Segments[0].Departure = start.UTC() }},
		{"порядок", func(v *model.Trip) { v.Segments[0], v.Segments[1] = v.Segments[1], v.Segments[0] }},
		{"нет сегмента", func(v *model.Trip) { v.Segments = v.Segments[:2] }},
		{"лишний сегмент", func(v *model.Trip) { v.Segments = append(v.Segments, segment("4", "rail", "А", "Б", 50)) }},
		{"место другого пассажира", func(v *model.Trip) { v.Segments[1].Seats["slot-3"] = "3" }},
		{"нет места", func(v *model.Trip) { delete(v.Segments[1].Seats, "slot-1") }},
		{"лишнее место", func(v *model.Trip) { v.Segments[1].Seats["slot-2"] = "3" }},
		{"категория", func(v *model.Trip) { v.Slots[1].Child = false }},
	} {
		changed := next
		changed.Slots = slices.Clone(next.Slots)
		changed.Segments = slices.Clone(next.Segments)
		for i := range changed.Segments {
			changed.Segments[i].Seats = maps.Clone(next.Segments[i].Seats)
		}
		tc.change(&changed)
		if err := AppendQuote(ctx, tx, changed); err != model.ErrInvalidState {
			t.Fatalf("подмена при пересчете (%s): %v", tc.name, err)
		}
	}
	check("SELECT COUNT(*) FROM quotes WHERE order_id=?", 1)
	check("SELECT SUM(rate_kopecks) FROM room_nights WHERE order_id=?", 100)
	shares()
	if err := AppendQuote(ctx, tx, next); err != nil {
		t.Fatal(err)
	}
	if err := AppendQuote(ctx, tx, next); err != model.ErrQuoteChanged {
		t.Fatalf("повтор версии: %v", err)
	}
	next.Quote.Version = 4
	if err := AppendQuote(ctx, tx, next); err != model.ErrQuoteChanged {
		t.Fatalf("пропуск версии: %v", err)
	}
	check("SELECT COUNT(*) FROM quotes WHERE order_id=?", 2)
	check("SELECT total_kopecks FROM quotes WHERE order_id=? AND quote_version=2", 303)
	check("SELECT SUM(rate_kopecks) FROM room_nights WHERE order_id=? AND quote_version=2", 101)
	check("SELECT SUM(rate_kopecks) FROM room_nights WHERE order_id=? AND quote_version=1", 100)
	shares()

	if _, err := tx.ExecContext(ctx, "UPDATE services SET status = 'cancelled' WHERE order_id = ? AND service_id = 'hotel'", id); err != nil {
		t.Fatal(err)
	}
	check("SELECT COUNT(*) FROM services WHERE order_id = ? AND status = 'cancelled'", 1)
	next.Quote.Version = 3
	if err := AppendQuote(ctx, tx, next); err != model.ErrInvalidState {
		t.Fatalf("пересчет после отмены: %v", err)
	}
	check("SELECT COUNT(*) FROM quotes WHERE order_id=?", 2)
	shares()
	if err := CreateOrder(ctx, tx, key, "demo-v1", trip); err == nil {
		t.Fatal("повторно создан заказ с тем же идентификатором")
	}
}

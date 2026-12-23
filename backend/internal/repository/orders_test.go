package repository

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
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

	q, err := pricing.Calculate(map[string]int64{"ticket-a1": 100, "ticket-a3": 100, "hotel": 100},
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
			Seats: map[string]string{"a1": "1", "a3": "2"}, Departure: departure, Arrival: departure.Add(time.Hour)}
	}
	trip := model.Trip{
		OrderID: id, RouteID: "test-route", OfferID: "test-offer", SupplierVersion: 3,
		Cancellation: "Без штрафа", ExpiresAt: start.Add(-time.Hour), Quote: q,
		Passengers: []model.Passenger{{ID: "a1"}, {ID: "a3", Child: true}},
		Segments: []model.Segment{
			segment("1", "flight", "А", "Б", 0), segment("2", "flight", "Б", "В", 2), segment("3", "rail", "В", "А", 48),
		},
		Hotel: "Демо-отель", Room: "101",
		Nights: []model.Night{{Date: "2026-12-24", RateKopecks: 40}, {Date: "2026-12-25", RateKopecks: 60}},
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
	check("SELECT COUNT(*) FROM passengers WHERE order_id = ? AND category = 'child'", 1)
	check("SELECT COUNT(*) FROM service_passengers WHERE order_id = ? AND service_id = 'hotel'", 2)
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
		check("SELECT SUM(total_kopecks) FROM fare_lines WHERE order_id = ?", 302)
		check("SELECT SUM(amount_kopecks) FROM fee_allocations WHERE order_id = ?", 7)
		check("SELECT SUM(amount_kopecks) FROM discount_allocations WHERE order_id = ?", 5)
		check("SELECT amount_kopecks FROM fee_allocations WHERE order_id = ? AND service_id = 'hotel'", 3)
		check("SELECT amount_kopecks FROM discount_allocations WHERE order_id = ? AND service_id = 'hotel'", 2)
	}
	shares()
	if _, err := tx.ExecContext(ctx, "UPDATE services SET status = 'cancelled' WHERE order_id = ? AND service_id = 'hotel'", id); err != nil {
		t.Fatal(err)
	}
	check("SELECT COUNT(*) FROM services WHERE order_id = ? AND status = 'cancelled'", 1)
	shares()
	if err := CreateOrder(ctx, tx, key, "demo-v1", trip); err == nil {
		t.Fatal("повторно создан заказ с тем же идентификатором")
	}
}

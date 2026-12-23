package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// CreateOrder записывает согласованный состав и первую версию в транзакции оформления.
// Места группы связывают билеты и отель. Профили пассажиров выбираются отдельно.
func CreateOrder(ctx context.Context, tx *sql.Tx, key [32]byte, catalogVersion string, trip model.Trip) error {
	if trip.Quote.Version != 1 || trip.OrderID == "" || catalogVersion == "" || trip.SupplierVersion == 0 || trip.ExpiresAt.IsZero() || !trip.ValidQuote() || len(trip.Segments) < 2 {
		return model.ErrInvalidState
	}
	insert := orderWriter(ctx, tx, trip.OrderID)
	if err := insert(`INSERT INTO orders (order_id, session_hash, catalog_version, route_id, offer_id)
		VALUES (?, ?, ?, ?, ?)`, key[:], catalogVersion, trip.RouteID, trip.OfferID); err != nil {
		return err
	}
	for _, slot := range trip.Slots {
		category := "adult"
		if slot.Child {
			category = "child"
		}
		if err := insert(`INSERT INTO order_slots (order_id, slot_id, category) VALUES (?, ?, ?)`, slot.ID, category); err != nil {
			return err
		}
	}
	for _, line := range trip.Quote.Lines {
		if err := insert(`INSERT INTO services (order_id, service_id, supplier, cancellation_terms)
			VALUES (?, ?, 'simulator', ?)`, line.ServiceID, trip.Cancellation); err != nil {
			return err
		}
	}
	if err := saveTickets(insert, trip); err != nil {
		return err
	}
	if len(trip.Nights) > 0 {
		if err := saveHotel(insert, trip); err != nil {
			return err
		}
	}
	return saveQuote(insert, trip)
}

// Первый параметр каждого запроса - идентификатор заказа.
type orderInsert func(query string, args ...any) error

func orderWriter(ctx context.Context, tx *sql.Tx, id string) orderInsert {
	return func(query string, args ...any) error {
		_, err := tx.ExecContext(ctx, query, append([]any{id}, args...)...)
		return err
	}
}

// AppendQuote фиксирует следующую цену того же комплекта. Вызывающая сторона
// откатывает всю транзакцию при ошибке, включая конфликт двух обновлений.
func AppendQuote(ctx context.Context, tx *sql.Tx, trip model.Trip) error {
	if trip.Quote.Version < 2 || trip.SupplierVersion == 0 || trip.ExpiresAt.IsZero() || !trip.ValidQuote() {
		return model.ErrInvalidState
	}
	var orderID string
	if err := tx.QueryRowContext(ctx, `SELECT order_id FROM orders WHERE order_id=? AND route_id=? AND offer_id=? FOR UPDATE`,
		trip.OrderID, trip.RouteID, trip.OfferID).Scan(&orderID); err != nil {
		return err
	}
	// Строка заказа сериализует обновления. Для неизменяемых данных FOR SHARE
	// читает актуальные строки, даже если транзакция уже читала старый снимок.
	var latest uint64
	if err := tx.QueryRowContext(ctx, `SELECT quote_version FROM quotes WHERE order_id=? ORDER BY quote_version DESC LIMIT 1 FOR SHARE`, orderID).Scan(&latest); err != nil {
		return err
	}
	if latest+1 != trip.Quote.Version {
		return model.ErrQuoteChanged
	}
	// Состав услуг зафиксирован. Повторный расчет допустим только до оформления.
	rows, err := tx.QueryContext(ctx, `SELECT service_id, status FROM services
		WHERE order_id=? ORDER BY service_id FOR UPDATE`, orderID)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			return err
		}
		if status != "draft" || count >= len(trip.Quote.Lines) || trip.Quote.Lines[count].ServiceID != id {
			return model.ErrInvalidState
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(trip.Quote.Lines) {
		return model.ErrInvalidState
	}
	if err := checkTransport(ctx, tx, trip); err != nil {
		return err
	}
	var first, last time.Time
	var room, hotel string
	if err := tx.QueryRowContext(ctx, `SELECT h.check_in, h.check_out, h.property_name, n.room
		FROM hotel_stays h JOIN room_nights n USING (order_id, service_id)
		WHERE h.order_id=? AND h.service_id='hotel' AND n.quote_version=? AND n.night_date=h.check_in
		FOR SHARE`, orderID, latest).Scan(&first, &last, &hotel, &room); err != nil {
		return err
	}
	if hotel != trip.Hotel || room != trip.Room || !first.AddDate(0, 0, len(trip.Nights)).Equal(last) {
		return model.ErrInvalidState
	}
	for i, n := range trip.Nights {
		if n.Date != first.AddDate(0, 0, i).Format(time.DateOnly) {
			return model.ErrInvalidState
		}
	}
	return saveQuote(orderWriter(ctx, tx, orderID), trip)
}

// На каждом участке поездки должно быть ровно одно место для каждого билета.
// Уникальность позиции внутри билета обеспечивает ключ ticket_segments.
func checkTransport(ctx context.Context, tx *sql.Tx, trip model.Trip) error {
	if len(trip.Segments) < 2 {
		return model.ErrInvalidState
	}
	children := make(map[string]bool, len(trip.Slots))
	for _, slot := range trip.Slots {
		children[slot.ID] = slot.Child
	}
	rows, err := tx.QueryContext(ctx, `SELECT t.service_id, t.slot_id, o.category, ts.position, ts.seat,
		s.segment_id, s.transport, s.origin, s.destination, s.departure_utc, s.arrival_utc, s.from_zone, s.to_zone,
		COALESCE(f.flight_number, r.train_number, '')
		FROM tickets t
		JOIN order_slots o USING (order_id, slot_id)
		JOIN ticket_segments ts USING (order_id, service_id)
		JOIN segments s USING (order_id, segment_id)
		LEFT JOIN flight_segments f USING (order_id, segment_id)
		LEFT JOIN rail_segments r USING (order_id, segment_id)
		WHERE t.order_id=? FOR SHARE`, trip.OrderID)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var service, slot, category, seat, fromZone, toZone string
		var position int
		var stored model.Segment
		if err := rows.Scan(&service, &slot, &category, &position, &seat,
			&stored.ID, &stored.Kind, &stored.From, &stored.To, &stored.Departure, &stored.Arrival,
			&fromZone, &toZone, &stored.Number); err != nil {
			return err
		}
		child, ok := children[slot]
		if !ok || child != (category == "child") || service != "ticket-"+slot || position < 1 || position > len(trip.Segments) {
			return model.ErrInvalidState
		}
		s := trip.Segments[position-1]
		if s.ID != stored.ID || s.Kind != stored.Kind || s.From != stored.From || s.To != stored.To ||
			stored.Number == "" || s.Number != stored.Number ||
			!segmentTime(s.Departure).Equal(stored.Departure) || !segmentTime(s.Arrival).Equal(stored.Arrival) ||
			s.Departure.Format("-07:00") != fromZone || s.Arrival.Format("-07:00") != toZone ||
			len(s.Seats) != len(trip.Slots) || s.Seats[slot] != seat {
			return model.ErrInvalidState
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(trip.Slots)*len(trip.Segments) {
		return model.ErrInvalidState
	}
	return nil
}

// В segments время хранится в UTC с точностью DATETIME(6).
func segmentTime(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

const addSlot = `INSERT INTO service_slots (order_id, service_id, slot_id) VALUES (?, ?, ?)`

func saveTickets(insert orderInsert, trip model.Trip) error {
	for _, slot := range trip.Slots {
		service := "ticket-" + slot.ID
		if err := insert(addSlot, service, slot.ID); err != nil {
			return err
		}
		if err := insert(`INSERT INTO tickets (order_id, service_id, slot_id, carrier)
			VALUES (?, ?, ?, 'Демо-перевозчик')`, service, slot.ID); err != nil {
			return err
		}
	}
	for i, s := range trip.Segments {
		if err := insert(`INSERT INTO segments (order_id, segment_id, transport, origin, destination,
			departure_utc, arrival_utc, from_zone, to_zone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			s.ID, s.Kind, s.From, s.To, segmentTime(s.Departure), segmentTime(s.Arrival),
			s.Departure.Format("-07:00"), s.Arrival.Format("-07:00")); err != nil {
			return err
		}
		var query string
		switch s.Kind {
		case "rail":
			query = `INSERT INTO rail_segments (order_id, segment_id, train_number) VALUES (?, ?, ?)`
		case "flight":
			query = `INSERT INTO flight_segments (order_id, segment_id, flight_number) VALUES (?, ?, ?)`
		default:
			return model.ErrInvalidState
		}
		if err := insert(query, s.ID, s.Number); err != nil {
			return err
		}
		for _, slot := range trip.Slots {
			if err := insert(`INSERT INTO ticket_segments (order_id, service_id, segment_id, position, seat)
				VALUES (?, ?, ?, ?, ?)`, "ticket-"+slot.ID, s.ID, i+1, s.Seats[slot.ID]); err != nil {
				return err
			}
		}
	}
	return nil
}

func saveHotel(insert orderInsert, trip model.Trip) error {
	for _, slot := range trip.Slots {
		if err := insert(addSlot, "hotel", slot.ID); err != nil {
			return err
		}
	}
	last, err := time.Parse(time.DateOnly, trip.Nights[len(trip.Nights)-1].Date)
	if err != nil {
		return model.ErrInvalidState
	}
	if err := insert(`INSERT INTO hotel_stays (order_id, service_id, property_name, check_in, check_out)
		VALUES (?, 'hotel', ?, ?, ?)`, trip.Hotel, trip.Nights[0].Date, last.AddDate(0, 0, 1)); err != nil {
		return err
	}
	return nil
}

// Вставляем готовые доли, не пересчитывая их при изменении статуса услуги.
func saveQuote(insert orderInsert, trip model.Trip) error {
	q := trip.Quote
	if err := insert(`INSERT INTO quotes (order_id, quote_version, supplier_version, currency, total_kopecks, valid_until)
		VALUES (?, ?, ?, ?, ?, ?)`, q.Version, trip.SupplierVersion, q.Currency, q.TotalKopecks, trip.ExpiresAt.UTC()); err != nil {
		return err
	}
	for _, n := range trip.Nights {
		if err := insert(`INSERT INTO room_nights (order_id, service_id, room, night_date, rate_kopecks, quote_version)
			VALUES (?, 'hotel', ?, ?, ?, ?)`, trip.Room, n.Date, n.RateKopecks, q.Version); err != nil {
			return err
		}
	}
	tariff := trip.Tariff
	if tariff == "" {
		tariff = "Демо"
	}
	for _, l := range q.Lines {
		if err := insert(`INSERT INTO fare_lines (order_id, quote_version, service_id, tariff, base_kopecks, total_kopecks)
			VALUES (?, ?, ?, ?, ?, ?)`, q.Version, l.ServiceID, tariff, l.BaseKopecks, l.TotalKopecks); err != nil {
			return err
		}
	}
	for _, a := range q.Adjustments {
		service := sql.NullString{String: a.ServiceID, Valid: a.ServiceID != ""}
		var allocation string
		if a.Kind == "discount" {
			if err := insert(`INSERT INTO discounts (order_id, quote_version, discount_id, service_id, recipient, amount_kopecks)
				VALUES (?, ?, ?, ?, ?, ?)`, q.Version, a.ID, service, a.Recipient, a.AmountKopecks); err != nil {
				return err
			}
			allocation = `INSERT INTO discount_allocations (order_id, quote_version, discount_id, service_id, amount_kopecks)
				VALUES (?, ?, ?, ?, ?)`
		} else {
			if err := insert(`INSERT INTO fees (order_id, quote_version, fee_id, service_id, recipient, amount_kopecks, kind, included)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, q.Version, a.ID, service, a.Recipient, a.AmountKopecks, a.Kind, a.Included); err != nil {
				return err
			}
			allocation = `INSERT INTO fee_allocations (order_id, quote_version, fee_id, service_id, amount_kopecks)
				VALUES (?, ?, ?, ?, ?)`
		}
		for _, share := range a.Shares {
			if err := insert(allocation, q.Version, a.ID, share.ServiceID, share.AmountKopecks); err != nil {
				return err
			}
		}
	}
	return nil
}

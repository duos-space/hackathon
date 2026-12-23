package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/pricing"
)

// CreateOrder записывает согласованный состав и первую версию в транзакции оформления.
// До резервирования у услуг нет ни номера документа, ни срока брони.
func CreateOrder(ctx context.Context, tx *sql.Tx, key [32]byte, catalogVersion string, trip model.Trip) error {
	if trip.OrderID == "" || catalogVersion == "" || trip.SupplierVersion == 0 || trip.ExpiresAt.IsZero() || !trip.ValidQuote() || len(trip.Segments) < 2 {
		return model.ErrInvalidState
	}
	insert := func(query string, args ...any) error {
		_, err := tx.ExecContext(ctx, query, append([]any{trip.OrderID}, args...)...)
		return err
	}
	if err := insert(`INSERT INTO orders (order_id, session_hash, catalog_version, route_id, offer_id)
		VALUES (?, ?, ?, ?, ?)`, key[:], catalogVersion, trip.RouteID, trip.OfferID); err != nil {
		return err
	}
	for _, p := range trip.Passengers {
		category := "adult"
		if p.Child {
			category = "child"
		}
		if err := insert(`INSERT INTO passengers (order_id, passenger_id, category) VALUES (?, ?, ?)`, p.ID, category); err != nil {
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
	return saveQuote(insert, trip.Quote, trip.SupplierVersion, trip.ExpiresAt)
}

// Первый параметр каждого запроса - идентификатор заказа.
type orderInsert func(query string, args ...any) error

const addPassenger = `INSERT INTO service_passengers (order_id, service_id, passenger_id) VALUES (?, ?, ?)`

func saveTickets(insert orderInsert, trip model.Trip) error {
	for _, p := range trip.Passengers {
		service := "ticket-" + p.ID
		if err := insert(addPassenger, service, p.ID); err != nil {
			return err
		}
		if err := insert(`INSERT INTO tickets (order_id, service_id, passenger_id, carrier)
			VALUES (?, ?, ?, 'Демо-перевозчик')`, service, p.ID); err != nil {
			return err
		}
	}
	for i, s := range trip.Segments {
		if err := insert(`INSERT INTO segments (order_id, segment_id, transport, origin, destination,
			departure_utc, arrival_utc, from_zone, to_zone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			s.ID, s.Kind, s.From, s.To, s.Departure.UTC(), s.Arrival.UTC(),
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
		for _, p := range trip.Passengers {
			if err := insert(`INSERT INTO ticket_segments (order_id, service_id, segment_id, position, seat)
				VALUES (?, ?, ?, ?, ?)`, "ticket-"+p.ID, s.ID, i+1, s.Seats[p.ID]); err != nil {
				return err
			}
		}
	}
	return nil
}

func saveHotel(insert orderInsert, trip model.Trip) error {
	for _, p := range trip.Passengers {
		if err := insert(addPassenger, "hotel", p.ID); err != nil {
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
	for _, n := range trip.Nights {
		if err := insert(`INSERT INTO room_nights (order_id, service_id, room, night_date, rate_kopecks)
			VALUES (?, 'hotel', ?, ?, ?)`, trip.Room, n.Date, n.RateKopecks); err != nil {
			return err
		}
	}
	return nil
}

// Вставляем готовые доли, не пересчитывая их при изменении статуса услуги.
func saveQuote(insert orderInsert, q pricing.Quote, supplierVersion uint64, expiresAt time.Time) error {
	if err := insert(`INSERT INTO quotes (order_id, quote_version, supplier_version, currency, total_kopecks, valid_until)
		VALUES (?, ?, ?, ?, ?, ?)`, q.Version, supplierVersion, q.Currency, q.TotalKopecks, expiresAt.UTC()); err != nil {
		return err
	}
	for _, l := range q.Lines {
		if err := insert(`INSERT INTO fare_lines (order_id, quote_version, service_id, tariff, base_kopecks, total_kopecks)
			VALUES (?, ?, ?, 'Демо', ?, ?)`, q.Version, l.ServiceID, l.BaseKopecks, l.TotalKopecks); err != nil {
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

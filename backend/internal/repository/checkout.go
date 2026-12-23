package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

type Agreement struct {
	TripID, RouteVersion, Mode string
	Revision                   uint64
}

var ErrDemoMissing = errors.New("нет подходящего предоплаченного заказа")

// Сохраняем снимок ответа и результат сверки в одной транзакции.
// Во время запроса поставщику не удерживаем блокировки. После него заново
// проверяем сессию, ключ, ревизию и принадлежность заказа.
func (c Checkout) Agree(ctx context.Context, token [32]byte, key string, in Agreement) (any, error) {
	if in.Mode != "checkout" && in.Mode != "prepaid" || in.RouteVersion == "" {
		return nil, model.ErrInvalidInput
	}
	var result json.RawMessage
	var q *probe
	for lookups := 0; ; lookups++ {
		var next *probe
		err := c.WithProfile(ctx, token, func(p Profile) error {
			replay, err := p.Once(key, in, nil)
			if err != nil || replay != nil {
				result = replay
				return err
			}
			t, err := p.agreementTrip(in)
			if err != nil {
				return err
			}
			if t.OrderID == "" {
				if q != nil {
					return model.ErrRevisionConflict
				}
				result, err = p.Once(key, in, func() (any, error) { return p.newOrder(t) })
				return err
			}
			o, err := p.loadOrder(t.OrderID)
			if err != nil {
				return err
			}
			if q != nil && !q.matches(o) {
				return model.ErrRevisionConflict
			}
			current, err := p.prepare(o)
			if err != nil {
				return err
			}
			if current != nil && (q == nil || current.generation != q.generation) {
				next = current
				return nil
			}
			result, err = p.Once(key, in, func() (any, error) {
				if q == nil {
					return p.orderView(o)
				}
				check, err := p.inspect(o, q)
				if err != nil {
					return nil, err
				}
				return p.checkedView(o, check)
			})
			return err
		})
		if err != nil {
			return nil, err
		}
		if next == nil {
			return result, nil
		}
		if lookups >= 2 {
			return nil, inventory.ErrUnavailable
		}
		next.lookup(ctx, c.Supplier)
		q = next
	}
}

func (p Profile) agreementTrip(in Agreement) (model.SavedTrip, error) {
	t, err := p.Trip(in.TripID)
	if err != nil {
		return t, err
	}
	if t.Session.Revision != in.Revision {
		return t, model.ErrRevisionConflict
	}
	if t.Session.CatalogVersion != in.RouteVersion {
		return t, model.ErrQuoteChanged
	}
	if t.Session.State.Stage != "revealed" || t.Session.State.Chosen == nil {
		return t, model.ErrActionUnavailable
	}
	if in.Mode == "prepaid" {
		return t, ErrDemoMissing
	}
	return t, nil
}

func (p Profile) newOrder(t model.SavedTrip) (any, error) {
	id := newID()
	if err := p.CreateDraft(t.ID, id, t.Session.Revision); err != nil {
		return nil, err
	}
	trip := *t.Session.State.Chosen.Envelopes[0].Trip
	trip.OrderID = id
	draft := checkout.Snapshot{Trip: trip, Passengers: []checkout.Passenger{}, Consents: []checkout.ConsentRecord{}, Changes: []string{}}
	if err := p.appendSnapshot(draft); err != nil {
		return nil, err
	}
	return p.Order(id)
}

func (p Profile) appendSnapshot(s checkout.Snapshot) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = p.tx.ExecContext(p.ctx, "INSERT INTO checkout_versions (order_id,quote_version,snapshot) VALUES (?,?,?)", s.Trip.OrderID, s.Trip.Quote.Version, data)
	return err
}

type order struct {
	model.SavedTrip
	checkout.Snapshot
}

func (p Profile) loadOrder(id string) (order, error) {
	var o order
	if !validProfileID(id) {
		return o, model.ErrForbidden
	}
	t, err := p.scanTrip(p.tx.QueryRowContext(p.ctx, tripFields+"AND order_id=? FOR UPDATE", p.owner, id))
	if err != nil {
		return o, err
	}
	o.SavedTrip = t
	snapshot, err := latestSnapshot(p.ctx, p.tx, id, true)
	if err != nil {
		return o, err
	}
	if snapshot == nil {
		return o, model.ErrInvalidState
	}
	o.Snapshot = *snapshot
	return o, nil
}

func latestSnapshot(ctx context.Context, tx *sql.Tx, id string, lock bool) (*checkout.Snapshot, error) {
	var snapshot checkout.Snapshot
	var raw []byte
	var version uint64
	var total int64
	query := `SELECT q.quote_version,q.total_kopecks,v.snapshot FROM quotes q
 LEFT JOIN checkout_versions v USING(order_id,quote_version)
 WHERE q.order_id=? ORDER BY q.quote_version DESC LIMIT 1`
	if lock {
		query += " FOR SHARE"
	}
	err := tx.QueryRowContext(ctx, query, id).Scan(&version, &total, &raw)
	if err != nil {
		return nil, err
	}
	// У черновиков, созданных до checkout_versions, есть только исходный расчет.
	if version == 1 && raw == nil {
		return nil, nil
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return nil, model.ErrInvalidState
	}
	t := snapshot.Trip
	if t.OrderID != id || t.Quote.Version != version || t.Quote.TotalKopecks != total || !t.ValidQuote() || len(t.Segments) < 2 || len(t.Slots) == 0 {
		return nil, model.ErrInvalidState
	}
	return &snapshot, nil
}

func (p Profile) Order(id string) (any, error) {
	o, err := p.loadOrder(id)
	if err != nil {
		return nil, err
	}
	return p.orderView(o)
}

func (p Profile) orderView(o order) (map[string]any, error) {
	id := o.OrderID
	rows, err := p.tx.QueryContext(p.ctx, "SELECT quote_version,created_at FROM checkout_versions WHERE order_id=? ORDER BY quote_version", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []checkout.Event
	for rows.Next() {
		var v uint64
		event := checkout.Event{Status: "reserved"}
		if err = rows.Scan(&v, &event.Time); err != nil {
			return nil, err
		}
		if v == 1 {
			event.Status = "draft"
		}
		history = append(history, event)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return o.View(o.ID, o.OrderStatus, history), nil
}

func (p Profile) validateGroup(o order, consents []checkout.Consent) (checkout.Snapshot, error) {
	var s checkout.Snapshot
	pairs := map[string]string{}
	if len(consents) == len(o.Trip.Slots) {
		for _, c := range consents {
			current, err := p.profileForUpdate(c.TravellerID)
			if errors.Is(err, model.ErrForbidden) {
				return s, model.ErrRevisionConflict
			}
			if err != nil {
				return s, err
			}
			pairs[c.TravellerID] = current
		}
	}
	var err error
	s.Passengers, s.Consents, err = checkout.ValidateConsents(p.owner, pairs, o.Trip.Slots, consents, time.Now())
	return s, err
}

func (p Profile) saveGroup(tripID string, s checkout.Snapshot) error {
	// Снимки всех прошлых версий остаются в checkout_versions.
	if _, err := p.tx.ExecContext(p.ctx, "DELETE FROM passengers WHERE order_id=?", s.Trip.OrderID); err != nil {
		return err
	}
	var group []model.PassengerSelection
	for _, c := range s.Consents {
		group = append(group, model.PassengerSelection{PassengerID: c.PassengerID, TravellerID: c.TravellerID, ProfileID: c.DemoProfileID})
	}
	return p.SnapshotPassengers(tripID, s.Trip.OrderID, group)
}

func changeStatus(ctx context.Context, tx *sql.Tx, id, status string, until any, terms string) error {
	_, err := tx.ExecContext(ctx, "UPDATE account_trips SET order_status=? WHERE order_id=?", status, id)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE services SET status=?,reservation_expires_at=?,cancellation_terms=? WHERE order_id=?", status, until, terms, id)
	return err
}

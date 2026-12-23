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

// URL формы и финансовые статусы всегда перечитываем. Результат сверки
// можно повторить без сети до смены поколения или состояния услуг.
type orderRef struct {
	OrderID  string            `json:"orderId"`
	Boarding *boardingSnapshot `json:"boarding,omitempty"`
}

type boardingSnapshot struct {
	Generation uint64
	Revision   uint64
	Readiness  checkout.Readiness
	Documents  []checkout.Document
	Services   []json.RawMessage
}

func (c Checkout) Agree(ctx context.Context, token [32]byte, key string, in Agreement) (any, error) {
	var q *probe
	for lookups := 0; ; lookups++ {
		var result any
		var next *probe
		err := c.WithProfile(ctx, token, func(p Profile) error {
			var err error
			result, next, err = p.agree(key, in, q)
			return err
		})
		if err != nil || next == nil {
			return result, err
		}
		if lookups >= 2 {
			return nil, inventory.ErrUnavailable
		}
		next.lookup(ctx, c.Supplier)
		q = next
	}
}

// Agree используется в транзакции автономного подбора без сети.
func (p Profile) Agree(key string, in Agreement) (any, error) {
	result, next, err := p.agree(key, in, nil)
	if next != nil {
		return nil, inventory.ErrUnavailable
	}
	return result, err
}

// Пока нужен запрос к поставщику, не записываем ключ. После сетевого
// вызова повторяем проверку доступа, ключа, ревизии и поколения сверки.
func (p Profile) agree(key string, in Agreement, q *probe) (any, *probe, error) {
	if in.Mode != "checkout" && in.Mode != "prepaid" || in.RouteVersion == "" {
		return nil, nil, model.ErrInvalidInput
	}
	replay, err := p.Once(key, in, nil)
	if err != nil {
		return nil, nil, err
	}
	if replay != nil {
		result, err := p.replayAgreement(in, replay)
		return result, nil, err
	}
	t, err := p.Trip(in.TripID)
	if err != nil {
		return nil, nil, err
	}
	if t.Session.Revision != in.Revision {
		return nil, nil, model.ErrRevisionConflict
	}
	if t.Session.CatalogVersion != in.RouteVersion {
		if in.Mode == "prepaid" {
			return nil, nil, ErrDemoMissing
		}
		return nil, nil, model.ErrQuoteChanged
	}
	if t.Session.State.Stage != "revealed" || t.Session.State.Chosen == nil {
		return nil, nil, model.ErrActionUnavailable
	}
	if in.Mode == "prepaid" {
		raw, err := p.Once(key, in, func() (any, error) { return p.prepaid(t) })
		if err != nil {
			return nil, nil, err
		}
		var ref orderRef
		if json.Unmarshal(raw, &ref) != nil {
			return nil, nil, model.ErrInvalidState
		}
		result, err := p.Order(ref.OrderID)
		return result, nil, err
	}
	if t.OrderID == "" {
		if q != nil {
			return nil, nil, model.ErrRevisionConflict
		}
		t.OrderID, err = p.newOrder(t)
		if err != nil {
			return nil, nil, err
		}
	}
	o, err := p.loadOrder(t.OrderID)
	if err != nil {
		return nil, nil, err
	}
	if q != nil && !q.matches(o) {
		return nil, nil, model.ErrRevisionConflict
	}
	current, err := p.prepare(o)
	if err != nil {
		return nil, nil, err
	}
	if current != nil && (q == nil || q.generation != current.generation) {
		return nil, current, nil
	}
	ref := orderRef{OrderID: o.OrderID}
	var view map[string]any
	if q == nil {
		view, err = p.orderView(o)
	} else {
		view, ref.Boarding, err = p.agreeChecked(o, q)
	}
	if err != nil {
		return nil, nil, err
	}
	_, err = p.Once(key, in, func() (any, error) { return ref, nil })
	return view, nil, err
}

func (p Profile) newOrder(t model.SavedTrip) (string, error) {
	id := newID()
	if err := p.CreateDraft(t.ID, id, t.Session.Revision); err != nil {
		return "", err
	}
	if err := appendEvent(p.ctx, p.tx, id, "draft"); err != nil {
		return "", err
	}
	trip := *t.Session.State.Chosen.Envelopes[0].Trip
	trip.OrderID = id
	draft := checkout.Snapshot{Trip: trip, Passengers: []checkout.Passenger{}, Consents: []checkout.ConsentRecord{}, Changes: []string{}}
	if err := p.appendSnapshot(draft); err != nil {
		return "", err
	}
	return id, nil
}

func (p Profile) agreeChecked(o order, q *probe) (map[string]any, *boardingSnapshot, error) {
	check, err := p.inspect(o, q)
	if err != nil {
		return nil, nil, err
	}
	view, err := p.checkedView(o, check)
	if err != nil {
		return nil, nil, err
	}
	snapshot := boardingSnapshot{Generation: q.generation + 1, Revision: o.Session.Revision, Readiness: check.Readiness, Documents: check.Documents}
	for _, item := range view["services"].([]map[string]any) {
		data, err := json.Marshal(item)
		if err != nil {
			return nil, nil, err
		}
		snapshot.Services = append(snapshot.Services, data)
	}
	return view, &snapshot, nil
}

func (p Profile) replayAgreement(in Agreement, raw json.RawMessage) (any, error) {
	var ref orderRef
	// У ранее записанных команд orderId есть в полном снимке заказа.
	if json.Unmarshal(raw, &ref) != nil || !validProfileID(ref.OrderID) {
		return nil, model.ErrInvalidState
	}
	if in.Mode == "prepaid" {
		t, err := p.Trip(in.TripID)
		if err != nil {
			return nil, err
		}
		if t.Session.State.Chosen == nil || t.Session.CatalogVersion != in.RouteVersion || t.OrderID != "" && t.OrderID != ref.OrderID {
			return nil, ErrDemoMissing
		}
		t.OrderID = ref.OrderID
		if _, err = p.prepaid(t); err != nil {
			return nil, err
		}
	}
	o, err := p.loadOrder(ref.OrderID)
	if err != nil {
		return nil, err
	}
	view, err := p.orderView(o)
	if err != nil {
		return nil, err
	}
	if b := ref.Boarding; b != nil && b.Revision == o.Session.Revision {
		current, err := p.prepare(o)
		if err != nil {
			return nil, err
		}
		services := view["services"].([]map[string]any)
		if current != nil && current.generation == b.Generation && len(b.Services) == len(services) {
			for i, raw := range b.Services {
				var item struct{ ServiceID, Status string }
				if json.Unmarshal(raw, &item) != nil || services[i]["serviceId"] != item.ServiceID || services[i]["status"] != item.Status {
					return view, nil
				}
			}
			view["services"], view["readiness"], view["documents"] = b.Services, b.Readiness, b.Documents
		}
	}
	return view, nil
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
	rows, err := p.tx.QueryContext(p.ctx, "SELECT status,occurred_at FROM checkout_events WHERE order_id=? ORDER BY event_id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []checkout.Event
	for rows.Next() {
		var event checkout.Event
		if err = rows.Scan(&event.Status, &event.Time); err != nil {
			return nil, err
		}
		history = append(history, event)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return p.paymentView(o, history)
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

func appendEvent(ctx context.Context, tx *sql.Tx, id, status string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO checkout_events(order_id,status) VALUES(?,?)", id, status)
	return err
}

// Блокировка поездки сохраняется до записи события и результата команды.
func setOrderStatus(ctx context.Context, tx *sql.Tx, id, status string) error {
	result, err := tx.ExecContext(ctx, "UPDATE account_trips SET order_status=? WHERE order_id=? AND order_status<>?", status, id, status)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	return appendEvent(ctx, tx, id, status)
}

func changeStatus(ctx context.Context, tx *sql.Tx, id, status string, until any, terms string) error {
	if err := setOrderStatus(ctx, tx, id, status); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE services s LEFT JOIN ticket_segments t USING(order_id,service_id)
 SET s.status=?,t.status=?,s.reservation_expires_at=?,s.cancellation_terms=COALESCE(NULLIF(?,''),s.cancellation_terms)
 WHERE s.order_id=?`, status, status, until, terms, id)
	return err
}

// У нескольких попыток одного заказа разные ключи. Статус резерва
// относится только к ключу, записанному в снимке выбранной версии.
func (p Profile) serviceState(o order) (checkout.ServiceState, error) {
	state := checkout.ServiceState{Reservation: "pending", Services: map[string]string{}, Segments: map[string]map[string]string{}}
	if o.BookingID != "" {
		err := p.tx.QueryRowContext(p.ctx, "SELECT state,deadline FROM checkout_holds WHERE order_id=? AND booking_id=?", o.OrderID, o.BookingID).Scan(&state.Reservation, &state.Deadline)
		if err != nil {
			return state, err
		}
	}
	rows, err := p.tx.QueryContext(p.ctx, `SELECT s.service_id,s.status,t.segment_id,t.status
 FROM services s LEFT JOIN ticket_segments t USING(order_id,service_id) WHERE s.order_id=?`, o.OrderID)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, status string
		var segment, leg sql.NullString
		if err = rows.Scan(&id, &status, &segment, &leg); err != nil {
			return state, err
		}
		state.Services[id] = status
		if segment.Valid {
			if state.Segments[id] == nil {
				state.Segments[id] = map[string]string{}
			}
			state.Segments[id][segment.String] = leg.String
		}
	}
	if err = rows.Err(); err != nil {
		return state, err
	}
	for _, line := range o.Trip.Quote.Lines {
		if state.Services[line.ServiceID] == "" {
			return state, model.ErrInvalidState
		}
		if line.ServiceID != "hotel" {
			for _, l := range o.Trip.Segments {
				if state.Segments[line.ServiceID][l.ID] == "" {
					return state, model.ErrInvalidState
				}
			}
		}
	}
	return state, nil
}

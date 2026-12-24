package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

const tripSelect = `SELECT id, revision, schema_version, catalog_version, state,
 COALESCE(order_id,''), COALESCE(order_status,''), updated_at FROM account_trips WHERE `

const tripFields = tripSelect + `account_id=? `

func (p Profile) scanTrip(row interface{ Scan(...any) error }) (model.SavedTrip, error) {
	var trip model.SavedTrip
	var schema uint16
	var raw []byte
	var updated time.Time
	s := &trip.Session
	err := row.Scan(&trip.ID, &s.Revision, &schema, &s.CatalogVersion, &raw, &trip.OrderID, &trip.OrderStatus, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return trip, model.ErrForbidden
	}
	if err != nil {
		return trip, err
	}
	s.State, err = model.DecodeStateAtRevision(raw, s.Revision)
	if err != nil || schema != schemaVersion || s.State.RouteID == "" || !p.games.ValidState(s.CatalogVersion, s.State) {
		return trip, model.ErrInvalidState
	}
	trip.UpdatedAt = updated.UTC().Format(time.RFC3339Nano)
	return trip, nil
}

func (p Profile) Trip(id string) (model.SavedTrip, error) {
	if !validProfileID(id) {
		return model.SavedTrip{}, model.ErrForbidden
	}
	return p.scanTrip(p.tx.QueryRowContext(p.ctx, tripFields+"AND id=? FOR UPDATE", p.owner, id))
}

// Подставляем условия только при чтении. Снимок раскрытия остается неизменным.
func hydrateItinerary(ctx context.Context, tx *sql.Tx, t model.SavedTrip) (model.SavedTrip, error) {
	if t.OrderID == "" {
		return t, nil
	}
	snapshot, err := latestSnapshot(ctx, tx, t.OrderID, false)
	if err != nil {
		return t, err
	}
	c := t.Session.State.Chosen
	if c == nil {
		return t, model.ErrInvalidState
	}
	if snapshot != nil {
		trip := snapshot.Trip
		if trip.RouteID != t.Session.State.RouteID || trip.OfferID != c.Envelopes[0].Trip.OfferID {
			return t, model.ErrInvalidState
		}
		t.CurrentTrip = &trip
	}
	return t, nil
}

func (p Profile) TripView(id string, game service.Adventure) (service.TripView, error) {
	t, err := p.Trip(id)
	if err != nil {
		return service.TripView{}, err
	}
	t, err = hydrateItinerary(p.ctx, p.tx, t)
	if err != nil {
		return service.TripView{}, err
	}
	return game.TripSnapshot(t)
}

func (p Profile) Trips(period, cursor string, game service.Adventure) (model.Page[service.TripSummary], error) {
	return p.tripPage(period, cursor, game, false, "")
}

// Для общего списка используем сессию сотрудника только для привязки курсора.
// Профиль владельца не передается обработчику служебного запроса.
func (a Accounts) StaffTrips(ctx context.Context, token [32]byte, period, cursor, orderID string, game service.Adventure) (page model.Page[service.TripSummary], err error) {
	err = a.WithStaffAccess(ctx, token, "view", func(tx *sql.Tx, s *model.AccountSession) error {
		p := Profile{ctx: ctx, tx: tx, owner: s.AccountID, games: a.Games}
		var e error
		page, e = p.tripPage(period, cursor, game, true, orderID)
		if e == nil && !s.Active(time.Now()) {
			return model.ErrLoginRequired
		}
		return e
	})
	if err != nil {
		return model.Page[service.TripSummary]{}, err
	}
	return page, nil
}

func (a Accounts) ReadTripView(ctx context.Context, token [32]byte, id string, game service.Adventure) (service.TripView, error) {
	var view service.TripView
	_, err := a.WithSession(ctx, token, func(tx *sql.Tx, s *model.AccountSession) error {
		owner := s.AccountID
		if s.Role != "user" {
			if !Allowed(*s, "view") || !validProfileID(id) {
				return model.ErrForbidden
			}
			err := tx.QueryRowContext(ctx, "SELECT account_id FROM account_trips WHERE id=? FOR UPDATE", id).Scan(&owner)
			if errors.Is(err, sql.ErrNoRows) {
				return model.ErrForbidden
			}
			if err != nil {
				return err
			}
		}
		p := Profile{ctx: ctx, tx: tx, owner: owner, games: a.Games}
		var e error
		view, e = p.TripView(id, game)
		if e == nil && !s.Active(time.Now()) {
			return model.ErrLoginRequired
		}
		return e
	})
	if err != nil {
		return service.TripView{}, err
	}
	return view, nil
}

func (p Profile) tripPage(period, cursor string, game service.Adventure, staff bool, orderID string) (model.Page[service.TripSummary], error) {
	page := model.Page[service.TripSummary]{Items: []service.TripSummary{}}
	if period != "current" && period != "past" {
		return page, model.ErrInvalidInput
	}
	scope, query, args := period, tripFields+"AND ", []any{p.owner}
	if staff {
		scope = "staff/" + period + "/" + orderID
		query = tripSelect
		args = nil
		if orderID != "" {
			query += "order_id=? AND "
			args = append(args, orderID)
		}
	}
	after, err := p.after(scope, cursor)
	if err != nil {
		return page, err
	}
	args = append(args, period == "past", after, profilePageSize+1)
	rows, err := p.tx.QueryContext(p.ctx, query+"past=? AND id>? ORDER BY id LIMIT ?", args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == profilePageSize {
			page.Next = p.cursor(scope, page.Items[profilePageSize-1].ID)
			break
		}
		t, err := p.scanTrip(rows)
		if err != nil {
			return page, err
		}
		view, err := game.View(t.Session)
		if err != nil {
			return page, err
		}
		item := service.TripSummary{
			ID: t.ID, Destination: view.Route.Destination, Stage: view.Stage,
			OrderID: t.OrderID, OrderStatus: t.OrderStatus,
		}
		if !staff {
			item.Passport = view.Passport
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}

type SelectionRequest struct {
	TripID, ExpectedAccountID, Generation string
	Revision                              uint64
}

// Поколение передает обработчик только при совпадении с текущей cookie.
// Сверяем владельца и существование игры даже при повторе успешной команды.
func (p Profile) SelectTrip(key string, guest [32]byte, in SelectionRequest, game service.Adventure) (json.RawMessage, error) {
	current, err := p.games.scan(p.tx.QueryRowContext(p.ctx, selectSession+" FOR UPDATE", guest[:]))
	if err != nil {
		return nil, err
	}
	if in.ExpectedAccountID != p.owner || in.Generation == "" {
		return nil, model.ErrRevisionConflict
	}
	var owner, bound string
	err = p.tx.QueryRowContext(p.ctx, "SELECT account_id,id FROM account_trips WHERE session_hash=? FOR UPDATE", guest[:]).Scan(&owner, &bound)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if owner != "" && owner != p.owner {
		return nil, model.ErrForbidden
	}
	// В том числе при повторе нельзя использовать cookie игры с другим входом владельца.
	if bound != "" {
		if err := requireTripSession(p.ctx, p.tx, p.token, p.owner, bound); err != nil {
			if errors.Is(err, model.ErrSessionRequired) {
				return nil, model.ErrRevisionConflict
			}
			return nil, err
		}
	}
	response, err := p.Once(key, in, func() (any, error) {
		if current.Revision != in.Revision {
			return nil, model.ErrRevisionConflict
		}
		id := in.TripID
		if id == "" {
			id, err = p.games.Bind(p.ctx, p.tx, guest, in.Revision, p.owner, p.token)
		} else {
			err = p.resume(guest, current.Revision, id)
		}
		if err != nil {
			return nil, err
		}
		// Перенос игры и разрешение команд в текущем входе атомарны.
		if _, err = p.tx.ExecContext(p.ctx, "UPDATE account_sessions SET trip_id=? WHERE token_hash=? AND account_id=?", id, p.token[:], p.owner); err != nil {
			return nil, err
		}
		return p.TripView(id, game)
	})
	if err != nil {
		return nil, err
	}
	// Ответы старой версии профиля могли сохраниться без признака gameOnly.
	// Дополняем исходный снимок, не повторяя перенос и не меняя ревизию.
	var fields map[string]json.RawMessage
	if json.Unmarshal(response, &fields) != nil || fields["tripId"] == nil {
		return nil, model.ErrInvalidState
	}
	if fields["itinerary"] == nil && fields["orderId"] == nil && fields["gameOnly"] == nil {
		fields["gameOnly"] = json.RawMessage("true")
		return json.Marshal(fields)
	}
	return response, nil
}

// Удаляем прежнюю игровую строку до переноса. Иначе она снова стала бы
// гостевой и позволила бы прочитать личный прогресс по одной старой cookie.
func (p Profile) resume(guest [32]byte, revision uint64, id string) error {
	if !validProfileID(id) {
		return model.ErrForbidden
	}
	// Снимаем доступ других входов до смены гостевой cookie. Ошибка откатит обе привязки.
	if _, err := p.tx.ExecContext(p.ctx, `UPDATE account_sessions SET trip_id=NULL
 WHERE account_id=? AND trip_id=? AND token_hash<>?`, p.owner, id, p.token[:]); err != nil {
		return err
	}
	// Подобно игровой команде блокируем прежнюю игру до строки поездки.
	// Владельца сериализует WithProfile. Параллельный restart может лишь
	// освободить привязку, что повторно проверяет DELETE по session_hash.
	var previous []byte
	err := p.tx.QueryRowContext(p.ctx, "SELECT session_hash FROM account_trips WHERE id=? AND account_id=?", id, p.owner).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		return model.ErrForbidden
	}
	if err != nil {
		return err
	}
	if len(previous) != 0 {
		var locked int
		err = p.tx.QueryRowContext(p.ctx, "SELECT 1 FROM adventures WHERE session_hash=? FOR UPDATE", previous).Scan(&locked)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	t, err := p.Trip(id)
	if err != nil {
		return err
	}
	if t.OrderStatus == "cancelled" {
		return model.ErrActionUnavailable
	}
	next := max(revision, t.Session.Revision) + 1
	if next == 0 || next > 1<<53-1 {
		return model.ErrRevisionConflict
	}
	if _, err = p.tx.ExecContext(p.ctx, `DELETE a FROM adventures a JOIN account_trips t ON t.session_hash=a.session_hash
 WHERE t.id=? AND t.account_id=? AND a.session_hash<>?`, id, p.owner, guest[:]); err != nil {
		return err
	}
	if _, err = p.tx.ExecContext(p.ctx, `UPDATE account_trips SET session_hash=NULL
 WHERE session_hash=? AND account_id=?`, guest[:], p.owner); err != nil {
		return err
	}
	if _, err = p.tx.ExecContext(p.ctx, `UPDATE adventures a JOIN account_trips t ON t.id=? AND t.account_id=?
 SET a.catalog_version=t.catalog_version,a.schema_version=t.schema_version,a.state=t.state,a.revision=?
 WHERE a.session_hash=?`, id, p.owner, next, guest[:]); err != nil {
		return err
	}
	_, err = p.tx.ExecContext(p.ctx, "UPDATE account_trips SET session_hash=?,revision=? WHERE id=? AND account_id=?", guest[:], next, id, p.owner)
	return err
}

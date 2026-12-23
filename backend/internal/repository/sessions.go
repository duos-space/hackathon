package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
)

const schemaVersion = 1

type Sessions struct {
	BoardingTime   func() time.Time
	Supplier       checkout.Supplier
	DB             *sql.DB
	CatalogVersion string
	ValidState     func(string, model.State) bool
}

func (s Sessions) Create(ctx context.Context, key [32]byte) (model.Session, error) {
	session := model.Session{CatalogVersion: s.CatalogVersion, State: model.InitialState()}
	if s.CatalogVersion == "" || !s.ValidState(session.CatalogVersion, session.State) {
		return model.Session{}, model.ErrInvalidState
	}
	data, err := json.Marshal(session.State)
	if err != nil {
		return model.Session{}, err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO adventures
		(session_hash, schema_version, catalog_version, state) VALUES (?, ?, ?, ?)`,
		key[:], schemaVersion, s.CatalogVersion, data)
	return session, err
}

const selectSession = `SELECT revision, schema_version, catalog_version, state
	FROM adventures WHERE session_hash = ?`

func (s Sessions) Read(ctx context.Context, key, token [32]byte) (model.Session, error) {
	return s.read(ctx, s.DB, key, token)
}

type rowReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s Sessions) read(ctx context.Context, db rowReader, key, token [32]byte) (model.Session, error) {
	return s.scan(db.QueryRowContext(ctx, selectSession+` AND (
		NOT EXISTS (SELECT 1 FROM account_trips WHERE session_hash=adventures.session_hash)
		OR EXISTS (SELECT 1 FROM account_trips t JOIN account_sessions a
			ON a.account_id=t.account_id AND a.trip_id=t.id
			WHERE t.session_hash=adventures.session_hash AND a.token_hash=?
			AND a.expires_at>UTC_TIMESTAMP(6) AND a.idle_expires_at>UTC_TIMESTAMP(6)))`, key[:], token[:]))
}

// Читаем привязку, игру и версию расчета из одного снимка MySQL.
func (s Sessions) ReadTrip(ctx context.Context, key, token [32]byte) (t model.SavedTrip, err error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return t, err
	}
	defer tx.Rollback()
	t.Session, err = s.read(ctx, tx, key, token)
	if err != nil {
		return t, err
	}
	err = tx.QueryRowContext(ctx, "SELECT COALESCE(order_id,'') FROM account_trips WHERE session_hash=?", key[:]).Scan(&t.OrderID)
	if errors.Is(err, sql.ErrNoRows) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	return hydrateItinerary(ctx, tx, t)
}

func (s Sessions) scan(row *sql.Row) (model.Session, error) {
	var session model.Session
	var schema uint16
	var data []byte
	err := row.Scan(&session.Revision, &schema, &session.CatalogVersion, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Session{}, model.ErrSessionRequired
	}
	if err != nil {
		return model.Session{}, err
	}
	if schema != schemaVersion || session.CatalogVersion == "" {
		return model.Session{}, model.ErrInvalidState
	}
	session.State, err = model.DecodeState(data)
	if err != nil || !s.ValidState(session.CatalogVersion, session.State) {
		return model.Session{}, model.ErrInvalidState
	}
	return session, nil
}

func (s Sessions) Change(ctx context.Context, key, token [32]byte, revision uint64, apply model.Command) (model.Session, error) {
	return s.change(ctx, key, token, revision, apply, nil, false)
}

func (s Sessions) change(ctx context.Context, key, token [32]byte, revision uint64, apply model.Command, q *probe, retried bool) (model.Session, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return model.Session{}, err
	}
	defer tx.Rollback()

	// Как при переносе поездки, берем блокировку токена до блокировки игры.
	// Для гостя отсутствие входа допустимо. Принадлежность и сроки проверяются
	// после чтения актуальной привязки.
	if token != ([32]byte{}) {
		var locked int
		err = tx.QueryRowContext(ctx, "SELECT 1 FROM account_sessions WHERE token_hash=? FOR UPDATE", token[:]).Scan(&locked)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return model.Session{}, err
		}
	}
	session, err := s.scan(tx.QueryRowContext(ctx, selectSession+" FOR UPDATE", key[:]))
	if err != nil {
		return model.Session{}, err
	}
	tripID, err := lockedTrip(ctx, tx, key, token)
	if err != nil {
		return model.Session{}, err
	}
	if session.Revision != revision {
		return model.Session{}, model.ErrRevisionConflict
	}
	if revision == math.MaxUint64 {
		return model.Session{}, model.ErrInvalidState
	}
	next, err := apply(session)
	if err != nil {
		return model.Session{}, err
	}
	if !s.ValidState(session.CatalogVersion, next) {
		return model.Session{}, model.ErrInvalidState
	}
	// В гостевой игре без поставщика и в старых сессиях без расчета
	// сохраняем контракт игры 0.4.0. Для оформления нужны обе сессии.
	if session.State.Stage == "revealed" && next.Stage == "travelling" && session.State.Chosen != nil && (tripID != "" || s.Supplier != nil || q != nil) {
		if tripID == "" {
			return model.Session{}, model.ErrActionUnavailable
		}
		var id, owner string
		if err = tx.QueryRowContext(ctx, "SELECT COALESCE(order_id,''),account_id FROM account_trips WHERE id=? FOR UPDATE", tripID).Scan(&id, &owner); err != nil {
			return model.Session{}, err
		}
		if !validProfileID(id) {
			return model.Session{}, model.ErrActionUnavailable
		}
		p := Profile{ctx: ctx, tx: tx, owner: owner, games: s}
		o, err := p.loadOrder(id)
		if errors.Is(err, model.ErrInvalidState) {
			return model.Session{}, model.ErrActionUnavailable
		}
		if err != nil {
			return model.Session{}, err
		}
		if o.ID != tripID || o.Session.Revision != revision || o.Trip.RouteID != session.State.RouteID || o.Trip.OfferID != session.State.Chosen.Envelopes[0].Trip.OfferID {
			return model.Session{}, model.ErrActionUnavailable
		}
		var check checkout.Inspection
		if q != nil {
			check, err = p.inspect(o, q)
			if err != nil && !errors.Is(err, model.ErrRevisionConflict) {
				return model.Session{}, err
			}
		}
		if q == nil || errors.Is(err, model.ErrRevisionConflict) {
			// Чтение заказа или фоновая проверка могут сменить поколение.
			// Повторяем сверку один раз и только для той же брони.
			if retried || q != nil && !q.matches(o) {
				return model.Session{}, model.ErrActionUnavailable
			}
			nextProbe, err := p.prepare(o)
			if err != nil {
				return model.Session{}, err
			}
			if nextProbe == nil {
				return model.Session{}, model.ErrActionUnavailable
			}
			tx.Rollback()
			nextProbe.lookup(ctx, s.Supplier)
			return s.change(ctx, key, token, revision, apply, nextProbe, q != nil)
		}
		if !check.Readiness.CanStart {
			if err = tx.Commit(); err != nil {
				return model.Session{}, err
			}
			return model.Session{}, model.ErrActionUnavailable
		}
	}
	data, err := json.Marshal(next)
	if err != nil {
		return model.Session{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE adventures SET state = ?, revision = revision + 1
		WHERE session_hash = ? AND revision = ?`, data, key[:], revision)
	if err != nil {
		return model.Session{}, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return model.Session{}, err
	}
	if n != 1 {
		return model.Session{}, model.ErrRevisionConflict
	}
	if tripID != "" {
		if next.Stage == "form" {
			// Не освобождаем pending до завершения POST. При потере процесса
			// сверка обработает его после истечения срока операции.
			_, err = tx.ExecContext(ctx, `UPDATE checkout_holds h JOIN account_trips t USING(order_id)
 SET h.state='aborted' WHERE t.id=? AND h.state='pending'`, tripID)
			if err != nil {
				return model.Session{}, err
			}
			_, err = tx.ExecContext(ctx, `UPDATE account_trips t JOIN checkout_holds h USING(order_id) JOIN services s USING(order_id)
 SET h.state='releasing', t.order_status='draft', s.status='draft',s.reservation_expires_at=NULL
 WHERE t.id=? AND t.order_status IN ('draft','reserved') AND h.state='held'`, tripID)
			if err != nil {
				return model.Session{}, err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE account_sessions SET trip_id=NULL WHERE token_hash=? AND trip_id=?", token[:], tripID); err != nil {
				return model.Session{}, err
			}
			_, err = tx.ExecContext(ctx, "UPDATE account_trips SET session_hash=NULL WHERE id=?", tripID)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE account_trips SET revision=?,state=? WHERE id=?", revision+1, data, tripID)
		}
		if err != nil {
			return model.Session{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return model.Session{}, err
	}
	session.Revision++
	session.State = next
	return session, nil
}

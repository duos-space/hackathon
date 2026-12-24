package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
)

const schemaVersion = 1

const insertSession = `INSERT INTO adventures
		(session_hash, schema_version, catalog_version, state) VALUES (?, ?, ?, ?)`

type Sessions struct {
	GameDemo       bool
	BoardingTime   func() time.Time
	Supplier       checkout.Supplier
	DB             *sql.DB
	CatalogVersion string
	SearchVersion  func(string) string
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
	_, err = s.DB.ExecContext(ctx, insertSession,
		key[:], schemaVersion, s.CatalogVersion, data)
	return session, err
}

// При записи сначала блокируем игру, привязку проверяем отдельно в lockedTrip.
const selectSession = `SELECT revision, schema_version, catalog_version, state, '' AS trip_id
	FROM adventures WHERE session_hash = ?`

func (s Sessions) Read(ctx context.Context, key, token [32]byte) (model.Session, error) {
	return s.read(ctx, s.DB, key, token)
}

type rowReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s Sessions) read(ctx context.Context, db rowReader, key, token [32]byte) (model.Session, error) {
	// Уникальный session_hash связывает игру максимум с одной поездкой.
	// ID, состояние и доступ должны относиться к одному снимку.
	return s.scan(db.QueryRowContext(ctx, `SELECT g.revision, g.schema_version, g.catalog_version, g.state, COALESCE(t.id, '')
		FROM adventures g LEFT JOIN account_trips t ON t.session_hash=g.session_hash
		WHERE g.session_hash=? AND (t.id IS NULL OR EXISTS (
			SELECT 1 FROM account_sessions a
			WHERE a.account_id=t.account_id AND a.trip_id=t.id AND a.token_hash=?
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
	err := row.Scan(&session.Revision, &schema, &session.CatalogVersion, &data, &session.TripID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Session{}, model.ErrSessionRequired
	}
	if err != nil {
		return model.Session{}, err
	}
	if schema != schemaVersion || session.CatalogVersion == "" {
		return model.Session{}, model.ErrInvalidState
	}
	session.State, err = model.DecodeStateAtRevision(data, session.Revision)
	if err != nil || !s.ValidState(session.CatalogVersion, session.State) {
		return model.Session{}, model.ErrInvalidState
	}
	// При чтении не меняем строку и ревизию. Неактуальные конверты
	// нельзя раскрыть даже из вкладки, открытой до смены расписания.
	if s.SearchVersion != nil && (session.State.Stage == "form" || session.State.Stage == "offers") {
		if version := s.SearchVersion(session.CatalogVersion); version != session.CatalogVersion {
			session.CatalogVersion = version
			if selected := session.State.Selection; selected != nil {
				session.State.Selection = &model.Selection{Search: selected.Search, WithQuotes: true, Envelopes: []model.Envelope{}}
			}
			if !s.ValidState(version, session.State) {
				return model.Session{}, model.ErrInvalidState
			}
		}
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

	if err := lockSessionToken(ctx, tx, token); err != nil {
		return model.Session{}, err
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
	if session.Revision >= model.MaxRevision {
		return model.Session{}, model.ErrInvalidState
	}
	next, err := apply(session)
	if err != nil {
		return model.Session{}, err
	}
	// При перезапуске старая поездка остается в account_trips со своей версией.
	// При возврате без исходной выдачи поиск уже выполнен по новому расписанию.
	researched := next.Stage == "offers" && session.State.Stage == "revealed" && session.State.PreviousOffers == nil
	if (next.Stage == "form" || researched) && s.SearchVersion != nil {
		session.CatalogVersion = s.SearchVersion(session.CatalogVersion)
	}
	if !s.ValidState(session.CatalogVersion, next) {
		return model.Session{}, model.ErrInvalidState
	}
	// Игра без поставщика не создает оплату и не меняет заказ. В game-demo
	// сохраняем и личную игру, только пока у нее нет заказа.
	starting := session.State.Stage == "revealed" && next.Stage == "travelling" && session.State.Chosen != nil
	gameOnly := tripID == ""
	if starting && s.GameDemo && tripID != "" && s.Supplier == nil && q == nil {
		err = tx.QueryRowContext(ctx, "SELECT order_id IS NULL FROM account_trips WHERE id=? FOR UPDATE", tripID).Scan(&gameOnly)
		if err != nil {
			return model.Session{}, err
		}
	}
	if starting && (!gameOnly || s.Supplier != nil || q != nil) {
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
				check.Readiness.CanStart, err = p.fixtureReady(o)
				if err != nil {
					return model.Session{}, err
				}
			} else {
				tx.Rollback()
				nextProbe.lookup(ctx, s.Supplier)
				return s.change(ctx, key, token, revision, apply, nextProbe, q != nil)
			}
		}
		if !check.Readiness.CanStart {
			if err = tx.Commit(); err != nil {
				return model.Session{}, err
			}
			return model.Session{}, model.ErrActionUnavailable
		}
	}
	// Снимок и журнал фиксируются одной командой, включая копию у владельца.
	if session.State.Stage == "travelling" && next.Position == session.State.Position+1 {
		next.Steps = append(session.State.Steps, model.Step{Revision: revision + 1, OccurredAt: time.Now().UTC()})
	}
	data, err := json.Marshal(next)
	if err != nil {
		return model.Session{}, err
	}
	if err := updateSession(ctx, tx, key, revision, session.CatalogVersion, data); err != nil {
		return model.Session{}, err
	}
	returning := session.State.Stage == "revealed" && next.Stage == "offers"
	if tripID != "" {
		if returning {
			var hasOrder bool
			if err := tx.QueryRowContext(ctx, "SELECT order_id IS NOT NULL FROM account_trips WHERE id=? FOR UPDATE", tripID).Scan(&hasOrder); err != nil {
				return model.Session{}, err
			}
			if hasOrder {
				return model.Session{}, model.ErrActionUnavailable
			}
		}
		if next.Stage == "form" || returning {
			// Не освобождаем pending до завершения POST. При потере процесса
			// сверка обработает его после истечения срока операции.
			_, err = tx.ExecContext(ctx, `UPDATE checkout_holds h JOIN account_trips t USING(order_id)
 SET h.state='aborted' WHERE t.id=? AND h.state='pending'`, tripID)
			if err != nil {
				return model.Session{}, err
			}
			var orderID string
			err = tx.QueryRowContext(ctx, "SELECT order_id FROM account_trips WHERE id=? AND order_status='reserved' FOR UPDATE", tripID).Scan(&orderID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return model.Session{}, err
			}
			if orderID != "" {
				if err = dropHolds(ctx, tx, orderID); err != nil {
					return model.Session{}, err
				}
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
	if next.Stage != "form" && !returning {
		session.TripID = tripID
	}
	return session, nil
}

func updateSession(ctx context.Context, tx *sql.Tx, key [32]byte, revision uint64, catalogVersion string, data []byte) error {
	result, err := tx.ExecContext(ctx, `UPDATE adventures SET state = ?, catalog_version = ?, revision = revision + 1
		WHERE session_hash = ? AND revision = ?`, data, catalogVersion, key[:], revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return model.ErrRevisionConflict
	}
	return nil
}

// CheckSessionWrites проверяет права на те же столбцы, что и игровые команды.
// Случайный ключ и обычный INSERT исключают изменение существующей сессии.
func CheckSessionWrites(ctx context.Context, db *sql.DB, catalogVersion string) error {
	var key [32]byte
	rand.Read(key[:])
	data, err := json.Marshal(model.InitialState())
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, insertSession, key[:], schemaVersion, catalogVersion, data); err != nil {
		return err
	}
	if err := updateSession(ctx, tx, key, 0, catalogVersion, data); err != nil {
		return err
	}
	return tx.Rollback()
}

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"

	"github.com/duos-space/hackathon/backend/internal/model"
)

const schemaVersion = 1

type Sessions struct {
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
	// При перезапуске старая поездка остается в account_trips со своей версией.
	if next.Stage == "form" && s.SearchVersion != nil {
		session.CatalogVersion = s.SearchVersion(session.CatalogVersion)
	}
	if !s.ValidState(session.CatalogVersion, next) {
		return model.Session{}, model.ErrInvalidState
	}
	data, err := json.Marshal(next)
	if err != nil {
		return model.Session{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE adventures SET state = ?, catalog_version = ?, revision = revision + 1
		WHERE session_hash = ? AND revision = ?`, data, session.CatalogVersion, key[:], revision)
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
		if session.State.Stage == "revealed" && next.Stage == "travelling" {
			var blocked bool
			if err = tx.QueryRowContext(ctx, "SELECT order_id IS NOT NULL AND order_status <> 'complete' FROM account_trips WHERE id=? FOR UPDATE", tripID).Scan(&blocked); err != nil {
				return model.Session{}, err
			}
			if blocked {
				return model.Session{}, model.ErrActionUnavailable
			}
		}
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

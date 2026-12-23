package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"math"

	"github.com/duos-space/hackathon/backend/internal/model"
)

const schemaVersion = 1

const insertSession = `INSERT INTO adventures
		(session_hash, schema_version, catalog_version, state) VALUES (?, ?, ?, ?)`

type Sessions struct {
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
	_, err = s.DB.ExecContext(ctx, insertSession,
		key[:], schemaVersion, s.CatalogVersion, data)
	return session, err
}

const selectSession = `SELECT revision, schema_version, catalog_version, state
	FROM adventures WHERE session_hash = ?`

func (s Sessions) Read(ctx context.Context, key [32]byte) (model.Session, error) {
	return s.scan(s.DB.QueryRowContext(ctx, selectSession, key[:]))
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

func (s Sessions) Change(ctx context.Context, key [32]byte, revision uint64, apply model.Command) (model.Session, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return model.Session{}, err
	}
	defer tx.Rollback()

	session, err := s.scan(tx.QueryRowContext(ctx, selectSession+" FOR UPDATE", key[:]))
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
	data, err := json.Marshal(next)
	if err != nil {
		return model.Session{}, err
	}
	if err := updateSession(ctx, tx, key, revision, data); err != nil {
		return model.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Session{}, err
	}
	session.Revision++
	session.State = next
	return session, nil
}

func updateSession(ctx context.Context, tx *sql.Tx, key [32]byte, revision uint64, data []byte) error {
	result, err := tx.ExecContext(ctx, `UPDATE adventures SET state = ?, revision = revision + 1
		WHERE session_hash = ? AND revision = ?`, data, key[:], revision)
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
	if err := updateSession(ctx, tx, key, 0, data); err != nil {
		return err
	}
	return tx.Rollback()
}

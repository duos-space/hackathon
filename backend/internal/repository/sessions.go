package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

const schemaVersion = 1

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
	_, err = s.DB.ExecContext(ctx, `INSERT INTO adventures
		(session_hash, schema_version, catalog_version, state) VALUES (?, ?, ?, ?)`,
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
	// Снимок и журнал фиксируются одной командой, включая копию у владельца.
	if session.State.Stage == "travelling" && next.Position == session.State.Position+1 {
		next.Steps = append(session.State.Steps, model.Step{Revision: revision + 1, OccurredAt: time.Now().UTC()})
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
	if err := tx.Commit(); err != nil {
		return model.Session{}, err
	}
	session.Revision++
	session.State = next
	return session, nil
}

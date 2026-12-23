package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// Bind и Change сериализуются на одной строке adventures. Уникальный ключ
// дополнительно запрещает создание двух поездок из одного выбора.
func (s Sessions) Bind(ctx context.Context, tx *sql.Tx, key [32]byte, revision uint64, accountID string) (string, error) {
	game, err := s.scan(tx.QueryRowContext(ctx, selectSession+" FOR UPDATE", key[:]))
	if errors.Is(err, model.ErrSessionRequired) {
		return "", model.ErrRevisionConflict
	}
	if err != nil {
		return "", err
	}
	if game.Revision != revision || game.State.Stage != "revealed" {
		return "", model.ErrRevisionConflict
	}
	var id, owner string
	err = tx.QueryRowContext(ctx, "SELECT id,account_id FROM account_trips WHERE session_hash=? FOR UPDATE", key[:]).Scan(&id, &owner)
	if err == nil {
		if owner != accountID {
			return "", model.ErrForbidden
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id = newID()
	_, err = tx.ExecContext(ctx, `INSERT INTO account_trips(id,account_id,session_hash,revision,schema_version,catalog_version,state)
 SELECT ?,?,session_hash,revision,schema_version,catalog_version,state FROM adventures WHERE session_hash=?`, id, accountID, key[:])
	return id, err
}

// Вызывается после блокировки игры. Выход конкурирует с командой за строку токена.
func lockedTrip(ctx context.Context, tx *sql.Tx, key, token [32]byte) (string, error) {
	var id, owner string
	err := tx.QueryRowContext(ctx, "SELECT id,account_id FROM account_trips WHERE session_hash=? FOR UPDATE", key[:]).Scan(&id, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var expires, idle time.Time
	err = tx.QueryRowContext(ctx, `SELECT expires_at,idle_expires_at FROM account_sessions
 WHERE token_hash=? AND account_id=? FOR SHARE`, token[:], owner).Scan(&expires, &idle)
	if errors.Is(err, sql.ErrNoRows) {
		return "", model.ErrSessionRequired
	}
	if err != nil {
		return "", err
	}
	now := time.Now()
	if !now.Before(expires) || !now.Before(idle) {
		return "", model.ErrSessionRequired
	}
	return id, nil
}

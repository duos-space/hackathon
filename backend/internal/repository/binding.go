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
func (s Sessions) Bind(ctx context.Context, tx *sql.Tx, key [32]byte, revision uint64, accountID, binding string, previous [32]byte) (string, error) {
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
	var id, owner, active string
	err = tx.QueryRowContext(ctx, "SELECT id,account_id,COALESCE(game_binding,'') FROM account_trips WHERE session_hash=? FOR UPDATE", key[:]).Scan(&id, &owner, &active)
	if err == nil {
		if owner != accountID {
			return "", model.ErrForbidden
		}
		if active == binding {
			return id, nil
		}
		// Повторный вход с выбором переносит только действующую привязку.
		var valid bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM account_sessions
 WHERE token_hash=? AND account_id=? AND offline_binding=?
 AND expires_at>UTC_TIMESTAMP(6) AND idle_expires_at>UTC_TIMESTAMP(6))`, previous[:], accountID, active).Scan(&valid)
		if err != nil {
			return "", err
		}
		if !valid {
			return "", model.ErrRevisionConflict
		}
		_, err = tx.ExecContext(ctx, "UPDATE account_trips SET game_binding=? WHERE id=?", binding, id)
		return id, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id = newID()
	_, err = tx.ExecContext(ctx, `INSERT INTO account_trips(id,account_id,game_binding,session_hash,revision,schema_version,catalog_version,state)
 SELECT ?,?,?,session_hash,revision,schema_version,catalog_version,state FROM adventures WHERE session_hash=?`, id, accountID, binding, key[:])
	return id, err
}

// Вызывается после блокировки игры. Выход конкурирует с командой за строку токена.
func lockedTrip(ctx context.Context, tx *sql.Tx, key, token [32]byte) (string, error) {
	var id, owner, binding string
	err := tx.QueryRowContext(ctx, "SELECT id,account_id,COALESCE(game_binding,'') FROM account_trips WHERE session_hash=? FOR UPDATE", key[:]).Scan(&id, &owner, &binding)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var expires, idle time.Time
	err = tx.QueryRowContext(ctx, `SELECT expires_at,idle_expires_at FROM account_sessions
 WHERE token_hash=? AND account_id=? AND offline_binding=? FOR SHARE`, token[:], owner, binding).Scan(&expires, &idle)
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

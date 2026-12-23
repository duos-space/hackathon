package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// При входе и командах игры блокируем сессию до игры и поездки.
// Для гостя отсутствие сессии допустимо. Права проверяем по актуальной привязке.
func lockSessionToken(ctx context.Context, tx *sql.Tx, token [32]byte) error {
	if token == ([32]byte{}) {
		return nil
	}
	var locked int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM account_sessions WHERE token_hash=? FOR UPDATE", token[:]).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// Bind и Change сериализуются на одной строке adventures. Уникальный ключ
// дополнительно запрещает создание двух поездок из одного выбора.
func (s Sessions) Bind(ctx context.Context, tx *sql.Tx, key [32]byte, revision uint64, accountID string, previous [32]byte) (string, error) {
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
		// Повтор с ротацией токена допустим только для еще активной привязки.
		if err := requireTripSession(ctx, tx, previous, owner, id); err != nil {
			if errors.Is(err, model.ErrSessionRequired) {
				return "", model.ErrRevisionConflict
			}
			return "", err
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
	return id, requireTripSession(ctx, tx, token, owner, id)
}

// Новая сессия того же владельца не наследует выбор из старой вкладки.
func requireTripSession(ctx context.Context, tx *sql.Tx, token [32]byte, owner, id string) error {
	var session model.AccountSession
	err := tx.QueryRowContext(ctx, `SELECT expires_at,idle_expires_at FROM account_sessions
		WHERE token_hash=? AND account_id=? AND trip_id=? FOR UPDATE`, token[:], owner, id).Scan(&session.ExpiresAt, &session.IdleExpiresAt)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !session.Active(time.Now()) {
		return model.ErrSessionRequired
	}
	return err
}

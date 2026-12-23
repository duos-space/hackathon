package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
	"github.com/go-sql-driver/mysql"
)

type Accounts struct {
	DB     *sql.DB
	Limits config.SessionLimits
	Games  Sessions
}

func newID() string {
	var buf [16]byte
	rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func (a Accounts) CreateAccount(ctx context.Context, tx *sql.Tx, login string, hash []byte, role string) (string, error) {
	id := newID()
	_, err := tx.ExecContext(ctx, `INSERT INTO accounts (id,login,password_hash,role,permissions)
 VALUES (?,?,?,?,JSON_ARRAY())`, id, login, hash, role)
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return "", model.ErrKeyConflict
	}
	return id, err
}

func (a Accounts) limits(role string) config.Limits {
	if role == "user" {
		return a.Limits.User
	}
	return a.Limits.Staff
}

func loadAccount(ctx context.Context, tx *sql.Tx, id string) (s model.AccountSession, err error) {
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT id,login,role,permissions,permissions_version
 FROM accounts WHERE id=? AND deleted_at IS NULL FOR UPDATE`, id).Scan(&s.AccountID, &s.DisplayName, &s.Role, &raw, &s.PermissionsVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return s, model.ErrLoginRequired
	}
	if err != nil {
		return s, err
	}
	switch s.Role {
	case "user":
		s.Permissions = []string{}
	case "supervisor":
		s.Permissions = AllPermissions()
	case "manager":
		if json.Unmarshal(raw, &s.Permissions) != nil || !(Grants{Permissions: s.Permissions, Version: s.PermissionsVersion}).Valid() {
			return s, model.ErrInvalidState
		}
	default:
		return s, model.ErrInvalidState
	}
	return s, nil
}

// Сначала блокируем аккаунт, затем сессию, как при удалении менеджера.
// Первое чтение только находит владельца. После блокировки проверяем токен заново.
func (a Accounts) Authenticate(ctx context.Context, tx *sql.Tx, token [32]byte) (s model.AccountSession, err error) {
	if token == ([32]byte{}) {
		return s, model.ErrLoginRequired
	}
	var id string
	err = tx.QueryRowContext(ctx, "SELECT account_id FROM account_sessions WHERE token_hash=?", token[:]).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return s, model.ErrLoginRequired
	}
	if err != nil {
		return s, err
	}
	s, err = loadAccount(ctx, tx, id)
	if err != nil {
		return s, err
	}
	err = tx.QueryRowContext(ctx, `SELECT offline_binding,expires_at,idle_expires_at FROM account_sessions
 WHERE token_hash=? AND account_id=? FOR UPDATE`, token[:], id).Scan(&s.OfflineBinding, &s.ExpiresAt, &s.IdleExpiresAt)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !s.Active(time.Now()) {
		return model.AccountSession{}, model.ErrLoginRequired
	}
	return s, err
}

func (a Accounts) Session(ctx context.Context, token [32]byte) (model.AccountSession, error) {
	return a.WithSession(ctx, token, nil)
}

// SessionForGame возвращает только поездку, привязанную к обеим cookie.
// После переноса игры в другой браузер старый вход теряет эту привязку.
func (a Accounts) SessionForGame(ctx context.Context, token, guest [32]byte) (model.AccountSession, error) {
	return a.WithSession(ctx, token, func(tx *sql.Tx, s *model.AccountSession) error {
		return loadSessionTrip(ctx, tx, s, token, guest)
	})
}

func loadSessionTrip(ctx context.Context, tx *sql.Tx, s *model.AccountSession, token, guest [32]byte) error {
	if guest == ([32]byte{}) {
		return nil
	}
	return tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT t.id FROM account_sessions a
 JOIN account_trips t ON t.id=a.trip_id AND t.account_id=a.account_id
 WHERE a.token_hash=? AND t.account_id=? AND t.session_hash=?),'')`, token[:], s.AccountID, guest[:]).Scan(&s.TripID)
}

type SessionAction func(*sql.Tx, *model.AccountSession) error

func (a Accounts) WithSession(ctx context.Context, token [32]byte, action SessionAction) (s model.AccountSession, err error) {
	if token == ([32]byte{}) {
		return s, model.ErrLoginRequired
	}
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	s, err = a.Authenticate(ctx, tx, token)
	if err != nil || action == nil {
		return s, err
	}
	if err = action(tx, &s); err != nil {
		return s, err
	}
	return s, tx.Commit()
}

// WithStaffAccess удерживает блокировку аккаунта до окончания действия.
// Проверка конкретного объекта выполняется в action в той же транзакции.
func (a Accounts) WithStaffAccess(ctx context.Context, token [32]byte, permission string, action SessionAction) error {
	_, err := a.WithSession(ctx, token, func(tx *sql.Tx, s *model.AccountSession) error {
		if !Allowed(*s, permission) {
			return model.ErrForbidden
		}
		return action(tx, s)
	})
	return err
}

func (a Accounts) Activity(ctx context.Context, token, guest [32]byte) (model.AccountSession, error) {
	return a.WithSession(ctx, token, func(tx *sql.Tx, s *model.AccountSession) error {
		now := time.Now().UTC().Truncate(time.Microsecond)
		if !s.Active(now) {
			return model.ErrLoginRequired
		}
		s.Extend(now, a.limits(s.Role).Idle)
		_, err := tx.ExecContext(ctx, "UPDATE account_sessions SET idle_expires_at=? WHERE token_hash=?", s.IdleExpiresAt, token[:])
		if err != nil {
			return err
		}
		return loadSessionTrip(ctx, tx, s, token, guest)
	})
}

func (a Accounts) Logout(ctx context.Context, token [32]byte) error {
	_, err := a.WithSession(ctx, token, func(tx *sql.Tx, _ *model.AccountSession) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM account_sessions WHERE token_hash=?", token[:])
		return err
	})
	return err
}

type Login struct {
	Name, Password  string
	Register        bool
	Previous, Token [32]byte
	Guest           [32]byte
	Revision        *uint64
}

func (a Accounts) Login(ctx context.Context, in Login) (s model.AccountSession, err error) {
	// Дорогую проверку выполняем вне транзакции. Смена пароля в MVP отсутствует.
	var hash []byte
	var id string
	if in.Register {
		hash, err = service.PasswordHash(in.Password)
		if err != nil {
			return s, err
		}
	} else {
		err = a.DB.QueryRowContext(ctx, `SELECT id,password_hash FROM accounts WHERE login=? AND deleted_at IS NULL`, in.Name).Scan(&id, &hash)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return s, err
		}
		if !service.PasswordMatches(hash, in.Password) {
			return s, model.ErrInvalidCredentials
		}
	}
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	if in.Register {
		id, err = a.CreateAccount(ctx, tx, in.Name, hash, "user")
		if err != nil {
			return s, err
		}
	}
	s, err = loadAccount(ctx, tx, id)
	if err != nil {
		return s, err
	}
	if in.Revision != nil {
		if s.Role != "user" {
			return s, model.ErrForbidden
		}
		if err := lockSessionToken(ctx, tx, in.Previous); err != nil {
			return s, err
		}
		s.TripID, err = a.Games.Bind(ctx, tx, in.Guest, *in.Revision, id, in.Previous)
		if err != nil {
			return s, err
		}
	}
	if in.Previous != ([32]byte{}) {
		if _, err = tx.ExecContext(ctx, "DELETE FROM account_sessions WHERE token_hash=?", in.Previous[:]); err != nil {
			return s, err
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	limits := a.limits(s.Role)
	s.ExpiresAt = now.Add(limits.Absolute)
	s.Extend(now, limits.Idle)
	s.OfflineBinding = newID()
	_, err = tx.ExecContext(ctx, `INSERT INTO account_sessions
 (token_hash,account_id,offline_binding,expires_at,idle_expires_at,trip_id)
		VALUES (?,?,?,?,?,NULLIF(?,''))`,
		in.Token[:], id, s.OfflineBinding, s.ExpiresAt, s.IdleExpiresAt, s.TripID)
	if err != nil {
		return s, err
	}
	return s, tx.Commit()
}

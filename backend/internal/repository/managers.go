package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func AllPermissions() []string {
	return []string{"view", "edit", "protected", "issue", "reissue", "cancel", "refund"}
}

// Allowed проверяет разрешение после Authenticate в транзакции самой операции.
// Ограничения конкретной поездки и документа проверяет владелец операции.
func Allowed(s model.AccountSession, permission string) bool {
	if !slices.Contains(AllPermissions(), permission) {
		return false
	}
	return s.Role == "supervisor" || s.Role == "manager" &&
		slices.Contains(s.Permissions, "view") && slices.Contains(s.Permissions, permission)
}

type Grants struct {
	Permissions []string `json:"permissions"`
	Version     uint64   `json:"permissionsVersion"`
}

func (g Grants) Valid() bool {
	if g.Permissions == nil || g.Version < 1 || g.Version > 1<<53-1 {
		return false
	}
	for i, p := range g.Permissions {
		if !slices.Contains(AllPermissions(), p) || slices.Contains(g.Permissions[:i], p) {
			return false
		}
	}
	return true
}

type Manager struct {
	ID    string `json:"managerId"`
	Login string `json:"login"`
	Grants
}

type Managers struct {
	Items      []Manager `json:"items"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

func validManagerID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == id
}

func (a Accounts) Managers(ctx context.Context, token [32]byte, cursor string) (Managers, error) {
	var page Managers
	actor, err := a.WithSession(ctx, token, func(tx *sql.Tx, s *model.AccountSession) error {
		result := "forbidden"
		if s.Role == "supervisor" {
			if cursor != "" && !validManagerID(cursor) {
				return model.ErrInvalidInput
			}
			var err error
			page, err = listManagers(ctx, tx, cursor)
			if err != nil {
				return err
			}
			result = "ok"
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO manager_audit(actor_id,action,result)
			VALUES (?, 'list', ?)`, s.AccountID, result)
		return err
	})
	if err != nil {
		return Managers{}, err
	}
	// Отказ возвращаем после фиксации журнала, без чтения списка.
	if actor.Role != "supervisor" {
		return Managers{}, model.ErrForbidden
	}
	return page, nil
}

func listManagers(ctx context.Context, tx *sql.Tx, cursor string) (Managers, error) {
	const size = 50
	rows, err := tx.QueryContext(ctx, `SELECT id,login,permissions,permissions_version
        FROM accounts WHERE role='manager' AND deleted_at IS NULL AND id > ?
        ORDER BY id LIMIT ?`, cursor, size+1)
	if err != nil {
		return Managers{}, err
	}
	defer rows.Close()
	page := Managers{Items: []Manager{}}
	for rows.Next() {
		if len(page.Items) == size {
			page.NextCursor = page.Items[size-1].ID
			break
		}
		var m Manager
		var data []byte
		if err := rows.Scan(&m.ID, &m.Login, &data, &m.Version); err != nil {
			return Managers{}, err
		}
		if json.Unmarshal(data, &m.Permissions) != nil || !m.Valid() {
			return Managers{}, model.ErrInvalidState
		}
		page.Items = append(page.Items, m)
	}
	return page, rows.Err()
}

type ManagerChange struct {
	Action, ID, Login string
	Grants
	Password string `json:"-"`
}

// Только окончательные результаты команды фиксируются вместе с ключом.
// Сбой хранилища должен откатить и операцию, и аудит.
var managerRefusals = map[string]error{
	"forbidden":         model.ErrForbidden,
	"key_conflict":      model.ErrKeyConflict,
	"revision_conflict": model.ErrRevisionConflict,
}

func managerResult(err error) string {
	if err == nil {
		return "ok"
	}
	for code, refusal := range managerRefusals {
		if errors.Is(err, refusal) {
			return code
		}
	}
	return ""
}

// ChangeManager фиксирует результат, аудит и эффект команды одной транзакцией.
// Второе значение отличает изменение от повтора для оповещения открытых вкладок.
func (a Accounts) ChangeManager(ctx context.Context, token [32]byte, key string, c ManagerChange) (Manager, bool, error) {
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Manager{}, false, err
	}
	defer tx.Rollback()
	actor, err := a.Authenticate(ctx, tx, token)
	if err != nil {
		return Manager{}, false, err
	}

	var m Manager
	var replay bool
	if actor.Role != "supervisor" {
		err = model.ErrForbidden
	} else {
		m, replay, err = a.manage(ctx, tx, actor.AccountID, key, c)
	}
	if replay {
		return m, false, err
	}

	result := managerResult(err)
	if result == "" {
		return Manager{}, false, err
	}
	id := c.ID
	var permissions []byte
	if err == nil {
		id = m.ID
		if c.Action != "remove" {
			permissions, _ = json.Marshal(m.Permissions)
		}
	}
	if !validManagerID(id) {
		id = ""
	}
	_, auditErr := tx.ExecContext(ctx, `INSERT INTO manager_audit(actor_id,manager_id,action,result,permissions)
        VALUES (?, NULLIF(?, ''), ?, ?, ?)`, actor.AccountID, id, c.Action, result, permissions)
	if auditErr != nil {
		return Manager{}, false, auditErr
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return Manager{}, false, commitErr
	}
	return m, err == nil, err
}

type managerKey struct {
	actor             string
	hash, fingerprint [32]byte
}

// Authenticate уже заблокировал запись исполнителя. Команды управления
// сотрудниками и платежными обращениями разделяют журнал идемпотентности.
func managerOperation(ctx context.Context, tx *sql.Tx, actor, key string, command any) (managerKey, []byte, error) {
	data, err := json.Marshal(command)
	if err != nil {
		return managerKey{}, nil, err
	}
	op := managerKey{actor, sha256.Sum256([]byte(key)), sha256.Sum256(data)}
	var stored, response []byte
	err = tx.QueryRowContext(ctx, `SELECT fingerprint,response FROM manager_operations
        WHERE actor_id=? AND key_hash=? FOR UPDATE`, actor, op.hash[:]).Scan(&stored, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return op, nil, nil
	}
	if err != nil {
		return op, nil, err
	}
	if !bytes.Equal(stored, op.fingerprint[:]) {
		return op, nil, model.ErrKeyConflict
	}
	return op, response, nil
}

func (op managerKey) save(ctx context.Context, tx *sql.Tx, outcome any) error {
	response, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO manager_operations(actor_id,key_hash,fingerprint,response)
        VALUES (?,?,?,?)`, op.actor, op.hash[:], op.fingerprint[:], response)
	return err
}

func (a Accounts) manage(ctx context.Context, tx *sql.Tx, actor, key string, c ManagerChange) (Manager, bool, error) {
	// Не сохраняем пароль или его быстрый отпечаток даже для сравнения повторов.
	op, data, err := managerOperation(ctx, tx, actor, key, c)
	if err != nil {
		return Manager{}, false, err
	}
	if data != nil {
		var saved struct {
			Manager
			Code string `json:"code"`
		}
		if err = json.Unmarshal(data, &saved); err != nil {
			return Manager{}, false, err
		}
		if saved.Code != "" {
			refusal, ok := managerRefusals[saved.Code]
			if !ok {
				return Manager{}, false, model.ErrInvalidState
			}
			return Manager{}, true, refusal
		}
		if !validManagerID(saved.ID) {
			return Manager{}, false, model.ErrInvalidState
		}
		m := saved.Manager
		if c.Action == "create" {
			var hash []byte
			if err := tx.QueryRowContext(ctx, `SELECT password_hash FROM accounts WHERE id=?`, m.ID).Scan(&hash); err != nil {
				return Manager{}, false, err
			}
			if !service.PasswordMatches(hash, c.Password) {
				return Manager{}, false, model.ErrKeyConflict
			}
		}
		return m, true, nil
	}
	m, changeErr := a.applyManagerChange(ctx, tx, c)
	// Сюда попадаем только с новым ключом. При несовпадении отпечатка
	// выше возвращаем конфликт, не заменяя исходный результат.
	var outcome any = m
	if changeErr != nil {
		code := managerResult(changeErr)
		if code == "" {
			return Manager{}, false, changeErr
		}
		outcome = map[string]string{"code": code}
	}
	if err = op.save(ctx, tx, outcome); err != nil {
		return Manager{}, false, err
	}
	return m, false, changeErr
}

func (a Accounts) applyManagerChange(ctx context.Context, tx *sql.Tx, c ManagerChange) (Manager, error) {
	if c.Action == "create" {
		hash, err := service.PasswordHash(c.Password)
		if err != nil {
			return Manager{}, err
		}
		id, err := a.CreateAccount(ctx, tx, c.Login, hash, "manager")
		return Manager{ID: id, Login: c.Login, Grants: Grants{Permissions: []string{}, Version: 1}}, err
	}

	if !validManagerID(c.ID) {
		return Manager{}, model.ErrForbidden
	}
	m := Manager{ID: c.ID}
	var previous []byte
	err := tx.QueryRowContext(ctx, `SELECT login,permissions_version,permissions FROM accounts
        WHERE id=? AND role='manager' AND deleted_at IS NULL FOR UPDATE`, c.ID).Scan(&m.Login, &m.Version, &previous)
	if errors.Is(err, sql.ErrNoRows) {
		return Manager{}, model.ErrForbidden
	}
	if err != nil {
		return Manager{}, err
	}
	switch c.Action {
	case "permissions":
		if !c.Valid() {
			return Manager{}, model.ErrInvalidInput
		}
		if m.Version != c.Version || m.Version == 1<<53-1 {
			return Manager{}, model.ErrRevisionConflict
		}
		if json.Unmarshal(previous, &m.Permissions) != nil || !m.Valid() {
			return Manager{}, model.ErrInvalidState
		}
		// Новые права доступны только после нового входа. При чистом отзыве
		// сессии продолжают работать с уменьшенным набором разрешений.
		for _, permission := range c.Permissions {
			if !slices.Contains(m.Permissions, permission) {
				if _, err = tx.ExecContext(ctx, `DELETE FROM account_sessions WHERE account_id=?`, c.ID); err != nil {
					return Manager{}, err
				}
				break
			}
		}
		revoked := func(right string) bool {
			return slices.Contains(m.Permissions, right) && !slices.Contains(c.Permissions, right)
		}
		releaseCases := revoked("view") || revoked("edit")
		m.Permissions = c.Permissions
		m.Version++
		rights, _ := json.Marshal(m.Permissions)
		_, err = tx.ExecContext(ctx, `UPDATE accounts SET permissions=?, permissions_version=? WHERE id=?`, rights, m.Version, c.ID)
		// Назначение и права меняются под одной блокировкой аккаунта.
		if err == nil && releaseCases {
			_, err = tx.ExecContext(ctx, `UPDATE manager_case_assignments m
 JOIN payment_events e ON e.event_id=m.case_id AND e.kind='support'
 SET m.manager_id=NULL, m.refund_by_assignee=FALSE WHERE m.manager_id=? AND m.closed_at IS NULL`, c.ID)
		}
	case "remove":
		if _, err = tx.ExecContext(ctx, `UPDATE accounts SET deleted_at=UTC_TIMESTAMP(6),permissions=JSON_ARRAY()
            WHERE id=?`, c.ID); err != nil {
			return Manager{}, err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM account_sessions WHERE account_id=?`, c.ID); err != nil {
			return Manager{}, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE manager_case_assignments SET manager_id=NULL, refund_by_assignee=FALSE
            WHERE manager_id=? AND closed_at IS NULL`, c.ID)
	default:
		return Manager{}, model.ErrInvalidInput
	}
	return m, err
}

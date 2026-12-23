package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

type Attempt struct {
	Number int       `json:"number"`
	Time   time.Time `json:"occurredAt"`
	Result string    `json:"result"`
	Reply  string    `json:"providerReply"`
}

type IssueCase struct {
	ID           string     `json:"caseId"`
	Order        string     `json:"orderId"`
	Service      string     `json:"serviceId"`
	Deadline     time.Time  `json:"deadline"`
	Status       string     `json:"status"`
	Attempts     []Attempt  `json:"attempts"`
	Replacements []struct{} `json:"replacements"`
}

type Cases struct {
	Items []IssueCase `json:"items"`
	Next  string      `json:"nextCursor,omitempty"`
}

func (q Issuance) Cases(ctx context.Context, token [32]byte, cursor string) (Cases, error) {
	var page Cases
	err := q.WithStaffAccess(ctx, token, "view", func(tx *sql.Tx, _ *model.AccountSession) error {
		if cursor != "" && !validManagerID(cursor) {
			return model.ErrInvalidInput
		}
		var err error
		page, err = readCases(ctx, tx, cursor, "")
		return err
	})
	return page, err
}

// Ограничиваем число обращений до присоединения истории из 0-6 попыток.
func readCases(ctx context.Context, tx *sql.Tx, cursor, id string) (Cases, error) {
	page := Cases{Items: []IssueCase{}}
	where := "case_id>?"
	if id != "" {
		where = "case_id=?"
		cursor = id
	}
	rows, err := tx.QueryContext(ctx, `SELECT j.case_id,j.order_id,j.service_id,j.deadline,
 CASE WHEN m.closed_at IS NOT NULL THEN 'closed' WHEN m.manager_id IS NULL THEN 'open' ELSE 'in_progress' END,
 a.attempt,a.occurred_at,a.result
 FROM (SELECT id,case_id,order_id,service_id,deadline FROM issuance_jobs WHERE `+where+`
 ORDER BY case_id LIMIT 51) j
 JOIN manager_case_assignments m ON m.case_id=j.case_id
 LEFT JOIN issuance_attempts a ON a.job_id=j.id ORDER BY j.case_id,a.attempt`, cursor)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var item IssueCase
		var n sql.NullInt64
		var at sql.NullTime
		var status sql.NullString
		if err = rows.Scan(&item.ID, &item.Order, &item.Service, &item.Deadline, &item.Status, &n, &at, &status); err != nil {
			return page, err
		}
		size := len(page.Items)
		if size == 0 || page.Items[size-1].ID != item.ID {
			if size == 50 {
				page.Next = page.Items[49].ID
				break
			}
			item.Attempts = []Attempt{}
			item.Replacements = []struct{}{}
			page.Items = append(page.Items, item)
		}
		if n.Valid {
			last := &page.Items[len(page.Items)-1]
			last.Attempts = append(last.Attempts, Attempt{int(n.Int64), at.Time, status.String, "supplier_" + status.String})
		}
	}
	return page, rows.Err()
}

type caseCommand struct {
	id, action string
	hash       [32]byte
	job        issueJob
	response   IssueCase
	pending    bool
	result     string
}

func (c *caseCommand) replay(ctx context.Context, tx *sql.Tx, actor string) (bool, error) {
	var data []byte
	var id, action string
	err := tx.QueryRowContext(ctx, "SELECT case_id,action,result,response FROM issuance_actions WHERE actor_id=? AND key_hash=?", actor, c.hash[:]).Scan(&id, &action, &c.result, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if id != c.id || action != c.action {
		return false, model.ErrKeyConflict
	}
	c.pending = c.result == "pending"
	if c.pending {
		return false, nil
	}
	return true, json.Unmarshal(data, &c.response)
}

func (c *caseCommand) save(ctx context.Context, tx *sql.Tx, actor, result string) error {
	_, err := tx.ExecContext(ctx, `UPDATE manager_case_assignments SET manager_id=?,
 closed_at=IF(?='closed',UTC_TIMESTAMP(6),NULL) WHERE case_id=?`, actor, result, c.id)
	if err != nil {
		return err
	}
	page, err := readCases(ctx, tx, "", c.id)
	if err != nil {
		return err
	}
	if len(page.Items) != 1 {
		return model.ErrInvalidState
	}
	c.response = page.Items[0]
	data, err := json.Marshal(c.response)
	if err != nil {
		return err
	}
	c.result = result
	if c.pending {
		_, err = tx.ExecContext(ctx, `UPDATE issuance_actions SET result=?,response=?,created_at=UTC_TIMESTAMP(6)
        WHERE actor_id=? AND key_hash=? AND result='pending'`, result, data, actor, c.hash[:])
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO issuance_actions (actor_id,key_hash,case_id,action,result,response)
 VALUES (?,?,?,?,?,?)`, actor, c.hash[:], c.id, c.action, result, data)
	return err
}

func (q Issuance) HandleCase(ctx context.Context, token [32]byte, key, id, action string) (IssueCase, error) {
	c := caseCommand{id: id, action: action, hash: sha256.Sum256([]byte(key))}
	permission := "edit"
	switch action {
	case "issue":
		permission = "issue"
	case "clarify", "call", "close":
	default:
		return IssueCase{}, model.ErrInvalidInput
	}
	j := &c.job
	err := q.WithStaffAccess(ctx, token, permission, func(tx *sql.Tx, user *model.AccountSession) error {
		if !validManagerID(id) || key == "" {
			return model.ErrInvalidInput
		}
		if replay, err := c.replay(ctx, tx, user.AccountID); err != nil || replay {
			return err
		}
		err := j.scan(tx.QueryRowContext(ctx, jobFields+`WHERE case_id=? AND (lease_until IS NULL OR lease_until<=UTC_TIMESTAMP(6)) FOR UPDATE`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return model.ErrActionUnavailable
		}
		if err != nil {
			return err
		}
		var open bool
		err = tx.QueryRowContext(ctx, "SELECT closed_at IS NULL FROM manager_case_assignments WHERE case_id=? FOR UPDATE", id).Scan(&open)
		if err != nil {
			return err
		}
		if !open {
			return model.ErrActionUnavailable
		}
		if action == "close" {
			if j.phase != "done" {
				if j.phase != "stopped" {
					return model.ErrActionUnavailable
				}
				var settled bool
				err = tx.QueryRowContext(ctx, `SELECT EXISTS(
     SELECT 1 FROM services s JOIN fare_lines f USING(order_id,service_id)
     JOIN payments p USING(order_id,quote_version)
     LEFT JOIN refund_lines l USING(payment_id,service_id)
     LEFT JOIN payment_refunds r USING(payment_id,refund_id)
     WHERE s.order_id=? AND s.service_id=? AND f.quote_version=? AND s.status='cancelled'
     AND p.verified_at IS NOT NULL AND (f.total_kopecks=0 OR r.status='confirmed'))`, j.order, j.service, j.version).Scan(&settled)
				if err != nil {
					return err
				}
				if !settled {
					return model.ErrActionUnavailable
				}
			}
			return c.save(ctx, tx, user.AccountID, "closed")
		}
		if j.phase != "manual" {
			return model.ErrActionUnavailable
		}
		var active bool
		if err = tx.QueryRowContext(ctx, `SELECT s.status='waiting' AND t.order_status IN ('issuing','partial')
   FROM services s JOIN account_trips t USING(order_id) WHERE s.order_id=? AND s.service_id=?`, j.order, j.service).Scan(&active); err != nil {
			return err
		}
		if !active {
			return model.ErrActionUnavailable
		}
		if err = j.load(ctx, tx); err != nil {
			return err
		}
		if action == "call" {
			if err = j.notify(ctx, tx, "reply_required", time.Now().UTC()); err != nil {
				return err
			}
			return c.save(ctx, tx, user.AccountID, "requested")
		}
		// Блокировка аккаунта сериализует резервирование ключа даже для разных обращений.
		if !c.pending {
			_, err = tx.ExecContext(ctx, `INSERT INTO issuance_actions(actor_id,key_hash,case_id,action,result)
            VALUES (?,?,?,?,'pending')`, user.AccountID, c.hash[:], id, action)
			if err != nil {
				return err
			}
		}
		return j.lease(ctx, tx, "manual")
	})
	if err != nil || c.response.ID != "" {
		return c.outcome(err)
	}
	mode := "clarify"
	if action == "issue" {
		mode = "retry"
	}
	if !time.Now().Before(j.deadline) {
		mode = "check"
	}
	number, result := q.contact(ctx, *j, mode, fmt.Sprintf("staff-%s-%x", j.id, c.hash[:10]))
	// Отзыв прав и удаление сотрудника во время сверки вступают в силу
	// до записи. Следующий сотрудник сверит тот же ключ у поставщика.
	err = q.WithStaffAccess(ctx, token, permission, func(tx *sql.Tx, user *model.AccountSession) error {
		if replay, err := c.replay(ctx, tx, user.AccountID); err != nil || replay {
			return err
		}
		ok, err := j.lockResult(ctx, tx, "manual")
		if err != nil {
			return err
		}
		if !ok {
			return model.ErrActionUnavailable
		}
		if result == "confirmed" {
			err = j.confirm(ctx, tx, number)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE issuance_jobs SET lease_until=NULL WHERE id=?", j.id)
		}
		if err != nil {
			return err
		}
		return c.save(ctx, tx, user.AccountID, result)
	})
	return c.outcome(err)
}

func (c caseCommand) outcome(err error) (IssueCase, error) {
	if err != nil {
		return IssueCase{}, err
	}
	if c.result == "unknown" {
		return IssueCase{}, model.ErrInvalidState
	}
	if c.action == "issue" && c.result == "failed" {
		return IssueCase{}, model.ErrActionUnavailable
	}
	return c.response, nil
}

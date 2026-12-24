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

type CasePayment struct {
	PaymentID string `json:"paymentId"`
	Reason    string `json:"reason"`
}

type IssueCase struct {
	ID           string       `json:"caseId"`
	Order        string       `json:"orderId"`
	Service      string       `json:"serviceId,omitempty"`
	Payment      *CasePayment `json:"payment,omitempty"`
	Refund       *refundView  `json:"refund,omitempty"`
	CallStatus   string       `json:"callStatus,omitempty"`
	Deadline     *time.Time   `json:"deadline,omitempty"`
	Status       string       `json:"status"`
	Attempts     []Attempt    `json:"attempts"`
	Replacements []struct{}   `json:"replacements"`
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

// Страницу строим по обращениям до присоединения попыток и строк возврата.
func readCases(ctx context.Context, tx *sql.Tx, cursor, id string) (Cases, error) {
	page := Cases{Items: []IssueCase{}}
	where := "m.case_id>?"
	args := []any{cursor, cursor}
	boarding := ` UNION ALL
 SELECT case_id,order_id,service_id,NULL,deadline,'open','','','',0,''
 FROM boarding_cases WHERE resolved_at IS NULL AND case_id>?`
	if id != "" {
		where = "m.case_id=?"
		args = []any{id}
		boarding = ""
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.case_id,c.order_id,c.service_id,c.deadline,c.status,
 a.attempt,a.occurred_at,a.result,c.refund_id,c.payment_id,c.amount_kopecks,c.refund_status,l.service_id,c.reason,COALESCE(d.status,'')
 FROM (SELECT m.case_id,COALESCE(j.order_id,p.order_id) AS order_id,COALESCE(j.service_id,'') AS service_id,
 j.id,j.deadline,CASE WHEN m.closed_at IS NOT NULL THEN 'closed' WHEN m.manager_id IS NULL THEN 'open' ELSE 'in_progress' END AS status,
 COALESCE(r.refund_id,'') AS refund_id,COALESCE(p.payment_id,'') AS payment_id,COALESCE(e.status,'') AS reason,
 COALESCE(r.amount_kopecks,0) AS amount_kopecks,COALESCE(r.status,'') AS refund_status
 FROM manager_case_assignments m
 LEFT JOIN issuance_jobs j ON j.case_id=m.case_id
 LEFT JOIN payment_events e ON e.event_id=m.case_id AND e.kind='support'
 LEFT JOIN payment_refunds r ON r.payment_id=e.payment_id AND r.refund_id=e.operation_id
 LEFT JOIN payments p ON p.payment_id=e.payment_id
 WHERE `+where+` AND (j.id IS NOT NULL OR r.refund_id IS NOT NULL
 OR (e.operation_id=p.payment_id AND e.status IN ('release_unknown','unknown_operation','payment_unconfirmed')))
 `+boarding+` ORDER BY case_id LIMIT 51) c
 LEFT JOIN account_trips t ON c.id IS NOT NULL AND t.order_id=c.order_id
 LEFT JOIN order_notifications n ON n.order_id=t.order_id AND n.recipient_id=t.account_id
 AND n.event_id=CONCAT(c.order_id,'-',c.service_id,'-reply_required') AND n.event_type='reply_required'
 LEFT JOIN notification_deliveries d ON d.notification_id=n.id AND d.channel='call'
 LEFT JOIN issuance_attempts a ON a.job_id=c.id
 LEFT JOIN refund_lines l ON l.payment_id=c.payment_id AND l.refund_id=c.refund_id
 ORDER BY c.case_id,a.attempt,l.service_id`, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var item IssueCase
		var n sql.NullInt64
		var at sql.NullTime
		var status, line sql.NullString
		var refund refundView
		var reason string
		if err = rows.Scan(&item.ID, &item.Order, &item.Service, &item.Deadline, &item.Status, &n, &at, &status,
			&refund.ID, &refund.PaymentID, &refund.Amount, &refund.Status, &line, &reason, &item.CallStatus); err != nil {
			return page, err
		}
		size := len(page.Items)
		if size == 0 || page.Items[size-1].ID != item.ID {
			if size == 50 {
				page.Next = page.Items[49].ID
				break
			}
			if refund.ID != "" {
				item.Refund = &refund
			} else if refund.PaymentID != "" {
				item.Payment = &CasePayment{PaymentID: refund.PaymentID, Reason: reason}
			}
			item.Attempts = []Attempt{}
			item.Replacements = []struct{}{}
			page.Items = append(page.Items, item)
		}
		last := &page.Items[len(page.Items)-1]
		if line.Valid {
			last.Refund.ServiceIDs = append(last.Refund.ServiceIDs, line.String)
		}
		if n.Valid {
			last.Attempts = append(last.Attempts, Attempt{int(n.Int64), at.Time, status.String, "supplier_" + status.String})
		}
	}
	return page, rows.Err()
}

type caseCommand struct {
	id, action, binding string
	hash                [32]byte
	job                 issueJob
	response            IssueCase
	pending             bool
	result              string
}

// Проверяем привязку и до резервирования ключа, и при записи ответа поставщика.
func (c *caseCommand) checkAndReplay(ctx context.Context, tx *sql.Tx, user *model.AccountSession) (bool, error) {
	if c.binding == "" || c.binding != user.OfflineBinding {
		return false, model.ErrRevisionConflict
	}
	actor := user.AccountID
	var data []byte
	var id, action string
	err := tx.QueryRowContext(ctx, "SELECT case_id,action,result,response FROM issuance_actions WHERE actor_id=? AND key_hash=?", actor, c.hash[:]).Scan(&id, &action, &c.result, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return c.replayRefund(ctx, tx, actor)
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

func (q Issuance) HandleCase(ctx context.Context, token [32]byte, binding, key, id, action string, checkOnly bool) (IssueCase, error) {
	c := caseCommand{id: id, action: action, binding: binding, hash: sha256.Sum256([]byte(key))}
	permission := "edit"
	switch action {
	case "issue", "refund":
		permission = action
	case "clarify", "call", "close":
	default:
		return IssueCase{}, model.ErrInvalidInput
	}
	j := &c.job
	err := q.WithStaffAccess(ctx, token, permission, func(tx *sql.Tx, user *model.AccountSession) error {
		if !validManagerID(id) || key == "" {
			return model.ErrInvalidInput
		}
		if replay, err := c.checkAndReplay(ctx, tx, user); err != nil || replay {
			return err
		}
		if action == "refund" {
			return c.recheckRefund(ctx, tx, user.AccountID)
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
		// Сверка из браузера с опережающими часами не должна выписать услугу.
		if !open || (checkOnly && time.Now().Before(j.deadline)) {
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
     WHERE s.order_id=? AND s.service_id=? AND f.quote_version=? AND p.verified_at IS NOT NULL
     AND (s.status='used' OR (s.status='cancelled' AND (f.total_kopecks=0 OR r.status='confirmed'))))`, j.order, j.service, j.version).Scan(&settled)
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
	if checkOnly || !time.Now().Before(j.deadline) {
		mode = "check"
	}
	ticket, result := q.contact(ctx, *j, mode, fmt.Sprintf("staff-%s-%x", j.id, c.hash[:10]))
	// Отзыв прав и удаление сотрудника во время сверки вступают в силу
	// до записи. Следующий сотрудник сверит тот же ключ у поставщика.
	err = q.WithStaffAccess(ctx, token, permission, func(tx *sql.Tx, user *model.AccountSession) error {
		if replay, err := c.checkAndReplay(ctx, tx, user); err != nil || replay {
			return err
		}
		ok, err := j.lockResult(ctx, tx, "manual")
		if err != nil {
			return err
		}
		if !ok {
			return model.ErrActionUnavailable
		}
		if result == "released" {
			if err = j.cancelUnissued(ctx, tx); err != nil {
				return err
			}
			return c.save(ctx, tx, user.AccountID, "failed")
		}
		if result == "confirmed" {
			err = j.confirm(ctx, tx, ticket)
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

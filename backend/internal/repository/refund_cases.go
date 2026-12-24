package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// У финансового обращения может не быть задания выписки. Ключ и результат
// сохраняем в журнале сотрудника под той же блокировкой его учетной записи.
func (c caseCommand) refundFingerprint() [32]byte {
	return sha256.Sum256([]byte("refund:" + c.id))
}

func (c *caseCommand) replayRefund(ctx context.Context, tx *sql.Tx, actor string) (bool, error) {
	var stored, data []byte
	err := tx.QueryRowContext(ctx, "SELECT fingerprint,response FROM manager_operations WHERE actor_id=? AND key_hash=?", actor, c.hash[:]).Scan(&stored, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	fingerprint := c.refundFingerprint()
	if c.action != "refund" || !bytes.Equal(stored, fingerprint[:]) {
		return false, model.ErrKeyConflict
	}
	return true, json.Unmarshal(data, &c.response)
}

func (c *caseCommand) recheckRefund(ctx context.Context, tx *sql.Tx, actor string) error {
	// Без внешнего идентификатора Sync выполнил бы POST. Возобновляем только
	// остановленное чтение по известному ID, не перехватывая активную аренду.
	res, err := tx.ExecContext(ctx, `UPDATE payment_refunds r
 JOIN payment_events e ON e.payment_id=r.payment_id AND e.operation_id=r.refund_id
 JOIN manager_case_assignments m ON m.case_id=e.event_id
 SET r.next_check=UTC_TIMESTAMP(6), r.status='checking',
 m.refund_by_assignee=(m.manager_id IS NULL OR m.manager_id=?), m.manager_id=COALESCE(m.manager_id,?)
 WHERE e.event_id=? AND e.kind='support' AND m.closed_at IS NULL
 AND r.provider_id<>'' AND r.status='failed' AND r.next_check IS NULL`, actor, actor, c.id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return model.ErrActionUnavailable
	}
	page, err := readCases(ctx, tx, "", c.id)
	if err != nil {
		return err
	}
	if len(page.Items) != 1 || page.Items[0].Refund == nil {
		return model.ErrInvalidState
	}
	c.response = page.Items[0]
	data, err := json.Marshal(c.response)
	if err != nil {
		return err
	}
	fingerprint := c.refundFingerprint()
	_, err = tx.ExecContext(ctx, `INSERT INTO manager_operations(actor_id,key_hash,fingerprint,response) VALUES(?,?,?,?)`, actor, c.hash[:], fingerprint[:], data)
	return err
}

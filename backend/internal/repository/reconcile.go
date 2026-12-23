package repository

import (
	"context"
	"time"
)

// Reconcile восстанавливает отмену после обрыва запроса или процесса.
// Действующая оплата и начатая выписка не попадают под автоматическое снятие.
func (c Checkout) Reconcile(ctx context.Context) error {
	if c.Supplier == nil {
		return nil
	}
	_, err := c.DB.ExecContext(ctx, `UPDATE checkout_holds h JOIN account_trips t USING(order_id)
 JOIN services s USING(order_id)
 SET h.state='releasing',t.order_status='draft',s.status='draft',s.reservation_expires_at=NULL
 WHERE h.state IN ('pending','aborted','held') AND h.deadline<=UTC_TIMESTAMP(6) AND t.order_status IN ('draft','reserved')`)
	if err != nil {
		return err
	}
	rows, err := c.DB.QueryContext(ctx, "SELECT DISTINCT order_id FROM checkout_holds WHERE state='releasing' LIMIT 32")
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if e := c.release(ctx, id); e != nil {
			err = e
		}
	}
	return err
}

func (c Checkout) RunCleanup(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			step, cancel := context.WithTimeout(ctx, 8*time.Second)
			_ = c.Reconcile(step)
			cancel()
		}
	}
}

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
	if err := c.expireHolds(ctx); err != nil {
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

// При истечении срока меняем состояние услуг и записываем событие до
// обращения к поставщику. Активную оплату и выписку не затрагиваем.
func (c Checkout) expireHolds(ctx context.Context) error {
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT t.order_id FROM account_trips t JOIN checkout_holds h USING(order_id)
 WHERE h.state IN ('pending','aborted','held') AND h.deadline<=UTC_TIMESTAMP(6)
 AND t.order_status IN ('draft','reserved') ORDER BY h.deadline LIMIT 32 FOR UPDATE SKIP LOCKED`)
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
		if err = dropHolds(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

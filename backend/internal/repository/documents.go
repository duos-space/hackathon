package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

// Сотруднику нужен отдельный допуск к оригиналу. Доступ к обычному
// представлению заказа по этому пути остается только у владельца.
func (c Checkout) CheckedOrder(ctx context.Context, token [32]byte, id, document string, version int) (any, error) {
	for attempt := 0; attempt < 2; attempt++ {
		result, err := c.readChecked(ctx, token, id, document, version)
		if !errors.Is(err, model.ErrRevisionConflict) {
			return result, err
		}
	}
	return nil, inventory.ErrUnavailable
}

func (c Checkout) readChecked(ctx context.Context, token [32]byte, id, document string, version int) (any, error) {
	var q *probe
	var result any
	withOrder := func(run func(Profile, order) error) error {
		_, err := c.WithSession(ctx, token, func(tx *sql.Tx, s *model.AccountSession) error {
			owner := s.AccountID
			if s.Role != "user" {
				if document == "" || !Allowed(*s, "protected") {
					return model.ErrForbidden
				}
				err := tx.QueryRowContext(ctx, "SELECT account_id FROM account_trips WHERE order_id=? FOR UPDATE", id).Scan(&owner)
				if errors.Is(err, sql.ErrNoRows) {
					return model.ErrForbidden
				}
				if err != nil {
					return err
				}
			}
			p := Profile{ctx: ctx, tx: tx, owner: owner, games: c.Games}
			o, err := p.loadOrder(id)
			if err != nil {
				return err
			}
			if err = run(p, o); err != nil {
				return err
			}
			if !s.Active(time.Now()) {
				return model.ErrLoginRequired
			}
			return nil
		})
		return err
	}
	err := withOrder(func(p Profile, o order) error {
		var err error
		q, err = p.prepare(o)
		if err != nil {
			return err
		}
		if q == nil && document == "" {
			result, err = p.orderView(o)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if q != nil {
		q.lookup(ctx, c.Supplier)
		err = withOrder(func(p Profile, o order) error {
			check, err := p.inspect(o, q)
			if err != nil {
				return err
			}
			if document != "" {
				for _, d := range check.Documents {
					if d.ID == document && d.Version == version {
						result = d.Content
						break
					}
				}
				// Даже при отказе записываем отзыв версии и обращение.
				return nil
			}
			view, err := p.orderView(o)
			if err != nil {
				return err
			}
			check.Apply(view)
			result = view
			return p.warnings(id, view)
		})
	}
	if document != "" && err == nil && result == nil {
		return nil, model.ErrForbidden
	}
	return result, err
}

// Сверка без активного клиента после выписки и перед отправлением.
// Отказ одной брони не задерживает следующую до ее полного восстановления.
func (c Checkout) RunBoarding(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			step, cancel := context.WithTimeout(ctx, 8*time.Second)
			_ = c.CheckDue(step)
			cancel()
		}
	}
}

func (c Checkout) CheckDue(ctx context.Context) error {
	rows, err := c.DB.QueryContext(ctx, `SELECT t.account_id,t.order_id FROM boarding_checks b JOIN account_trips t USING(order_id)
        WHERE b.next_check<=UTC_TIMESTAMP(6) AND t.past=0
        ORDER BY b.next_check LIMIT 8`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var batch [][2]string
	for rows.Next() {
		var pair [2]string
		if err = rows.Scan(&pair[0], &pair[1]); err != nil {
			return err
		}
		batch = append(batch, pair)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, pair := range batch {
		if e := c.checkOne(ctx, pair[0], pair[1]); e != nil {
			err = e
		}
	}
	return err
}

func (c Checkout) checkOne(ctx context.Context, owner, id string) error {
	var q *probe
	for i := 0; i < 2; i++ {
		tx, err := c.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		p := Profile{ctx: ctx, tx: tx, games: c.Games, owner: owner}
		o, err := p.loadOrder(id)
		if err != nil {
			tx.Rollback()
			return err
		}
		if i == 0 {
			q, err = p.prepare(o)
			tx.Rollback()
			if err != nil || q == nil {
				return err
			}
			q.lookup(ctx, c.Supplier)
		} else {
			if _, err = p.inspect(o, q); err != nil {
				tx.Rollback()
				return err
			}
			return tx.Commit()
		}
	}
	return nil
}

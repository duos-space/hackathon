package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

// CheckedOrder проверяет права и до сверки с поставщиком, и после нее.
// Оригинал требует отдельного допуска даже при наличии доступа к карточке.
func (b Billing) CheckedOrder(ctx context.Context, token [32]byte, id, document string, version int) (any, error) {
	for attempt := 0; attempt < 2; attempt++ {
		result, err := b.readChecked(ctx, token, id, document, version)
		if !errors.Is(err, model.ErrRevisionConflict) {
			return result, err
		}
	}
	return nil, inventory.ErrUnavailable
}

func (b Billing) readChecked(ctx context.Context, token [32]byte, id, document string, version int) (any, error) {
	var ownerView bool
	var q *probe
	var result any
	withOrder := func(run func(Profile, order) error) error {
		_, err := b.WithSession(ctx, token, func(tx *sql.Tx, s *model.AccountSession) error {
			ownerView = s.Role == "user" && document == ""
			owner := s.AccountID
			if s.Role != "user" {
				if !Allowed(*s, "view") || document != "" && !Allowed(*s, "protected") {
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
			p := Profile{ctx: ctx, tx: tx, owner: owner, games: b.Games}
			o, err := p.loadOrder(id)
			if err != nil {
				return err
			}
			if err = run(p, o); err != nil {
				return err
			}
			if result != nil && document == "" && s.Role != "user" && !Allowed(*s, "protected") {
				maskStaffOrder(result.(map[string]any))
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
		q.lookup(ctx, b.Supplier)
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
			result, err = p.checkedView(o, check)
			return err
		})
	}
	if err != nil {
		return nil, err
	}
	if document != "" && result == nil {
		return nil, model.ErrForbidden
	}
	if ownerView {
		return b.withPaymentURL(ctx, token, result.(map[string]any))
	}
	return result, nil
}

func (p Profile) checkedView(o order, check checkout.Inspection) (map[string]any, error) {
	view, err := p.orderView(o)
	if err != nil {
		return nil, err
	}
	check.Apply(view)
	return view, p.warnings(o.OrderID, view)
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

// После финала игры еще возможен обратный рейс. После последней отмены
// завершаем открытое обращение и отзываем оставшиеся версии документов.
func (c Checkout) CheckDue(ctx context.Context) error {
	rows, err := c.DB.QueryContext(ctx, `SELECT t.account_id,t.order_id FROM boarding_checks b JOIN account_trips t USING(order_id)
        WHERE b.next_check<=UTC_TIMESTAMP(6) AND (
            EXISTS (SELECT 1 FROM services s WHERE s.order_id=b.order_id AND s.status NOT IN ('cancelled','used'))
            OR EXISTS (SELECT 1 FROM boarding_cases c WHERE c.active_order=b.order_id)
            OR EXISTS (SELECT 1 FROM boarding_documents d WHERE d.order_id=b.order_id AND d.revoked_at IS NULL)
        )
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

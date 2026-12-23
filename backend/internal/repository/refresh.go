package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

type Checkout struct {
	Accounts
	Game     service.Adventure
	Supplier checkout.Supplier
}

type Refresh struct {
	OrderID  string
	Version  uint64
	Consents []checkout.Consent
}

// Две короткие транзакции вокруг сетевых запросов. Сначала закрываем
// прежнюю версию для оплаты и фиксируем ключ для последующей сверки.
func (c Checkout) Refresh(ctx context.Context, token [32]byte, key string, in Refresh) (any, error) {
	var old order
	var refused error
	var result any
	id := newID()
	err := c.WithProfile(ctx, token, func(p Profile) error {
		var err error
		old, err = p.loadOrder(in.OrderID)
		if err != nil {
			return err
		}
		if replay, err := p.Once(key, in, nil); err != nil {
			return err
		} else if replay != nil {
			result = replay
			return nil
		}
		if old.OrderStatus != "draft" && old.OrderStatus != "reserved" || old.Session.State.Stage != "revealed" {
			return model.ErrActionUnavailable
		}
		if in.Version != old.Trip.Quote.Version {
			return model.ErrQuoteChanged
		}
		if _, err = p.validateGroup(old, in.Consents); err != nil {
			var invalid service.ValidationError
			if errors.As(err, &invalid) || errors.Is(err, model.ErrRevisionConflict) {
				if _, e := p.tx.ExecContext(ctx, "UPDATE checkout_holds SET state='aborted' WHERE order_id=? AND state='pending'", in.OrderID); e != nil {
					return e
				}
				refused = err
				return dropHolds(ctx, p.tx, in.OrderID)
			}
			return err
		}
		if c.Supplier == nil {
			refused = inventory.ErrUnavailable
			return dropHolds(ctx, p.tx, in.OrderID)
		}
		if err = dropHolds(ctx, p.tx, in.OrderID); err != nil {
			return err
		}
		var busy bool
		if err = p.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM checkout_holds WHERE order_id=? AND state IN ('pending','aborted'))", in.OrderID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return model.ErrActionUnavailable
		}
		_, err = p.tx.ExecContext(ctx, `INSERT INTO checkout_holds(booking_id,order_id,state,deadline)
   VALUES(?,?,'pending',UTC_TIMESTAMP(6)+INTERVAL 30 SECOND)`, id, in.OrderID)
		return err
	})
	if err != nil || result != nil {
		return result, err
	}

	if refused != nil {
		if c.Supplier != nil {
			_ = c.release(ctx, in.OrderID)
		}
		return nil, refused
	}
	// До отправки POST освобождать у поставщика нечего. При потере
	// ответа COMMIT условие в UPDATE защищает уже принятую бронь.
	onError := "released"
	defer func() {
		if err == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		if onError == "aborted" {
			// После тайм-аута GET может опередить запись POST. Снимаем
			// найденную бронь сразу, иначе повторяем сверку после истечения срока попытки.
			if _, e := c.Supplier.Lookup(cleanup, old.Trip.RouteID, id); e == nil {
				onError = "releasing"
			}
		}
		if _, e := c.DB.ExecContext(cleanup, "UPDATE checkout_holds SET state=? WHERE booking_id=? AND state IN ('pending','aborted')", onError, id); e == nil && onError == "releasing" {
			_ = c.release(cleanup, in.OrderID)
		}
	}()
	if err = c.release(ctx, in.OrderID); err != nil {
		return nil, err
	}
	t, err := c.Game.Requote(ctx, old.Session.CatalogVersion, old.Session.State.Chosen.Search, old.Trip, false)
	if err != nil {
		return nil, err
	}
	b, err := c.Supplier.Reserve(ctx, id, t)
	if err != nil {
		if !errors.Is(err, model.ErrQuoteChanged) && !errors.Is(err, model.ErrInvalidState) {
			onError = "aborted"
		}
		return nil, err
	}
	onError = "releasing"
	if err = b.Validate(t, time.Now()); err != nil {
		return nil, err
	}
	t.ExpiresAt = b.ExpiresAt.UTC().Truncate(time.Microsecond)
	if b.ID != id {
		err = inventory.ErrUnavailable
		return nil, err
	}
	err = c.WithProfile(ctx, token, func(p Profile) error {
		current, e := p.loadOrder(in.OrderID)
		if e != nil {
			return e
		}
		if current.Session.Revision != old.Session.Revision || current.Trip.Quote.Version != in.Version || current.OrderStatus != "draft" || current.Session.State.Stage != "revealed" {
			return model.ErrQuoteChanged
		}
		result, e = p.Once(key, in, func() (any, error) {
			s, e := p.validateGroup(current, in.Consents)
			if e != nil {
				return nil, e
			}
			s.Trip, s.BookingID = t, id
			s.Changes = s.Difference(old.Snapshot)
			if e = p.saveGroup(current.ID, s); e != nil {
				return nil, e
			}
			if e = AppendQuote(ctx, p.tx, t); e != nil {
				return nil, e
			}
			if e = p.appendSnapshot(s); e != nil {
				return nil, e
			}
			if e = changeStatus(ctx, p.tx, in.OrderID, "reserved", t.ExpiresAt, t.Cancellation); e != nil {
				return nil, e
			}
			res, e := p.tx.ExecContext(ctx, `UPDATE checkout_holds SET state='held',deadline=?
    WHERE booking_id=? AND state='pending' AND deadline>UTC_TIMESTAMP(6) AND ?>UTC_TIMESTAMP(6)`, t.ExpiresAt, id, t.ExpiresAt)
			if e != nil {
				return nil, e
			}
			if n, e := res.RowsAffected(); e != nil || n != 1 {
				return nil, model.ErrQuoteChanged
			}
			return p.Order(in.OrderID)
		})
		return e
	})
	return result, err
}

func dropHolds(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE checkout_holds SET state='releasing'
 WHERE order_id=? AND (state='held' OR (state IN ('pending','aborted') AND deadline<=UTC_TIMESTAMP(6)))`, id); err != nil {
		return err
	}
	return changeStatus(ctx, tx, id, "draft", nil, "")
}

// Освобождаем по одному ключу. При неизвестном результате не меняем
// releasing, следующий проход снова читает состояние у поставщика.
func (c Checkout) release(ctx context.Context, orderID string) error {
	for {
		var id, route string
		err := c.DB.QueryRowContext(ctx, `SELECT booking_id,route_id FROM checkout_holds JOIN orders USING(order_id)
   WHERE state='releasing' AND order_id=? LIMIT 1`, orderID).Scan(&id, &route)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		slots, err := c.orderSlots(ctx, orderID)
		if err != nil {
			return err
		}
		if err = c.Supplier.Release(ctx, route, id, slots); err != nil {
			return err
		}
		if _, err = c.DB.ExecContext(ctx, "UPDATE checkout_holds SET state='released' WHERE booking_id=? AND state='releasing'", id); err != nil {
			return err
		}
	}
}

func (c Checkout) orderSlots(ctx context.Context, orderID string) ([]model.Slot, error) {
	rows, err := c.DB.QueryContext(ctx, "SELECT slot_id,category FROM order_slots WHERE order_id=? ORDER BY slot_id", orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var slots []model.Slot
	for rows.Next() {
		var slot model.Slot
		var category string
		if err = rows.Scan(&slot.ID, &category); err != nil {
			return nil, err
		}
		if category != "adult" && category != "child" {
			return nil, model.ErrInvalidState
		}
		slot.Child = category == "child"
		slots = append(slots, slot)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(slots) == 0 {
		return nil, model.ErrInvalidState
	}
	return slots, nil
}

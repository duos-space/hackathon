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

// PaymentIntent сохраняет намерение #56 в одной транзакции с согласованием.
// Сетевой вызов и сверка платежа выполняются платежным адаптером отдельно.
type PaymentIntent func(context.Context, *sql.Tx, checkout.Snapshot) (any, error)

func (c Checkout) Approve(ctx context.Context, token [32]byte, key, id string, a checkout.Approval, create PaymentIntent) (any, error) {
	request := struct {
		OrderID  string
		Approval checkout.Approval
	}{id, a}
	var o order
	var owner string
	var result any
	err := c.WithProfile(ctx, token, func(p Profile) error {
		var e error
		owner = p.owner
		o, e = p.loadOrder(id)
		if e != nil {
			return e
		}
		if prior, e := p.Once(key, request, nil); e != nil {
			return e
		} else if prior != nil {
			result = prior
			return nil
		}
		if o.Session.State.Stage != "revealed" || o.OrderStatus != "reserved" || !o.Matches(a) {
			return model.ErrQuoteChanged
		}
		return nil
	})
	if err != nil || result != nil {
		return result, err
	}
	check := o.Verify(ctx, c.Game, c.Supplier, owner, o.Session)
	err = c.WithProfile(ctx, token, func(p Profile) error {
		current, e := p.loadOrder(id)
		if e != nil {
			return e
		}
		if prior, e := p.Once(key, request, nil); e != nil {
			return e
		} else if prior != nil {
			result = prior
			check = nil
			return nil
		}
		if current.Session.State.Stage != "revealed" || current.OrderStatus != "reserved" || current.BookingID != o.BookingID || !current.Matches(a) {
			return model.ErrQuoteChanged
		}
		if check == nil {
			check = p.lockHolds(current)
			if check != nil && !errors.Is(check, model.ErrQuoteChanged) {
				return check
			}
		}
		now := time.Now()
		if !now.Before(issueDeadline(current.Trip, now, c.Games.now())) {
			check = model.ErrQuoteChanged
		}
		if check != nil {
			return dropHolds(ctx, p.tx, id)
		}
		if create == nil {
			return inventory.ErrUnavailable
		}
		result, e = p.Once(key, request, func() (any, error) {
			if e := setOrderStatus(ctx, p.tx, id, "paying"); e != nil {
				return nil, e
			}
			return create(ctx, p.tx, current.Snapshot)
		})
		return e
	})
	if err != nil {
		return nil, err
	}
	if check != nil {
		if c.Supplier != nil {
			_ = c.release(ctx, id)
		}
		return nil, check
	}
	return result, nil
}

func (p Profile) lockHolds(o order) error {
	var count int
	err := p.tx.QueryRowContext(p.ctx, `SELECT COUNT(*) FROM services s JOIN checkout_holds h USING(order_id)
 WHERE s.order_id=? AND h.booking_id=? AND h.state='held' AND h.deadline>UTC_TIMESTAMP(6)
 AND s.status='reserved' AND s.reservation_expires_at=h.deadline AND h.deadline=?
 AND s.cancellation_terms=? FOR UPDATE`, o.OrderID, o.BookingID, o.Trip.ExpiresAt, o.Trip.Cancellation).Scan(&count)
	if err != nil {
		return err
	}
	if count != len(o.Trip.Quote.Lines) {
		return model.ErrQuoteChanged
	}
	return nil
}

// Проверка поставщика выполняется вне транзакции. После сетевого вызова
// повторно читаем текущую версию и блокируем ее резервы до принятия решения.
func (c Checkout) payingOrder(ctx context.Context, tx *sql.Tx, id string) (Profile, order, error) {
	var owner string
	if err := tx.QueryRowContext(ctx, "SELECT account_id FROM account_trips WHERE order_id=?", id).Scan(&owner); err != nil {
		return Profile{}, order{}, err
	}
	p := Profile{ctx: ctx, tx: tx, owner: owner, games: c.Games}
	o, err := p.loadOrder(id)
	if err == nil && o.OrderStatus != "paying" {
		err = model.ErrQuoteChanged
	}
	return p, o, err
}

func (c Checkout) verifyPayment(ctx context.Context, id string, paid checkout.Approval) (order, error) {
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return order{}, err
	}
	p, o, err := c.payingOrder(ctx, tx, id)
	tx.Rollback()
	if err != nil {
		return order{}, err
	}
	if !o.Matches(paid) {
		return o, model.ErrQuoteChanged
	}
	return o, o.Verify(ctx, c.Game, c.Supplier, p.owner, o.Session)
}

// BeforeIssue вызывается только из серверной сверки подтвержденного платежа.
// Неполный ответ оставляет paying до следующей сверки в пределах срока.
// Решение и запись задания на выписку или возврат фиксируются вместе.
func (c Checkout) BeforeIssue(ctx context.Context, id string, paid checkout.Approval, record func(*sql.Tx, checkout.Snapshot, bool) error) error {
	if record == nil || !validProfileID(id) {
		return model.ErrInvalidInput
	}
	o, check := c.verifyPayment(ctx, id, paid)
	if check != nil && o.OrderID == "" {
		return check
	}
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, current, err := c.payingOrder(ctx, tx, id)
	if err != nil {
		return err
	}
	if current.BookingID != o.BookingID || !current.Matches(paid) || !o.Matches(paid) {
		check = model.ErrQuoteChanged
	}
	if err = p.lockHolds(current); err != nil {
		if !errors.Is(err, model.ErrQuoteChanged) {
			return err
		}
		check = err
	}
	now := time.Now()
	deadline := issueDeadline(current.Trip, now, c.Games.now())
	if !now.Before(deadline) {
		check = model.ErrQuoteChanged
	}
	if check != nil && !errors.Is(check, model.ErrQuoteChanged) {
		return check
	}
	if check != nil {
		if _, err = tx.ExecContext(ctx, "UPDATE checkout_holds SET state='releasing' WHERE order_id=? AND state='held'", id); err != nil {
			return err
		}
		err = changeStatus(ctx, tx, id, "cancelled", nil, current.Trip.Cancellation)
	} else {
		if _, err = tx.ExecContext(ctx, "UPDATE services SET status='issuing' WHERE order_id=?", id); err != nil {
			return err
		}
		err = setOrderStatus(ctx, tx, id, "issuing")
	}
	if err != nil {
		return err
	}
	if err = record(tx, current.Snapshot, check == nil); err != nil {
		return err
	}
	if check == nil {
		if err = enqueueIssuance(ctx, tx, current.Snapshot, deadline); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO boarding_checks(order_id,quote_version) VALUES (?,?)", id, paid.Version); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if check != nil && c.Supplier != nil {
		_ = c.release(ctx, id)
	}
	return check
}

package supplier

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/go-sql-driver/mysql"
)

func Open(addr, password string) (*sql.DB, error) {
	if addr == "" || password == "" {
		return nil, errInvalid
	}
	cfg := mysql.NewConfig()
	cfg.User = "supplier_api"
	cfg.Passwd = password
	cfg.Net = "tcp"
	cfg.Addr = addr
	cfg.DBName = "supplier"
	cfg.Timeout = 2 * time.Second
	cfg.ReadTimeout = 4 * time.Second
	cfg.WriteTimeout = 4 * time.Second
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(8)
	return db, nil
}

type store struct {
	db  *sql.DB
	now func() time.Time
}

// Все записи и сверки одного маршрута проходят через одну блокировку.
// Время берем после ожидания, чтобы не выписать просроченный резерв.
func (s store) locked(ctx context.Context, id string, fn func(*sql.Tx, Route, time.Time) error) error {
	if !validID.MatchString(id) {
		return errInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var r Route
	err = tx.QueryRowContext(ctx, `SELECT id,city,minutes,adult_kopecks,night_kopecks,extra_adult_night_kopecks,access_mode,scenario,revision
        FROM routes WHERE id=? FOR UPDATE`, id).Scan(&r.ID, &r.City, &r.Minutes, &r.Adult, &r.NightRate, &r.ExtraAdultNight, &r.Access, &r.Scenario, &r.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return errMissing
	}
	if err != nil {
		return err
	}
	if err = fn(tx, r, s.now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

func available(ctx context.Context, tx *sql.Tx, r Route, now time.Time) (Inventory, error) {
	inv := inventory(r)
	rows, err := tx.QueryContext(ctx, "SELECT snapshot FROM bookings WHERE route_id=?", r.ID)
	if err != nil {
		return Inventory{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return Inventory{}, err
		}
		var b Booking
		if err := json.Unmarshal(raw, &b); err != nil {
			return Inventory{}, err
		}
		b.expire(now)
		inv.subtract(b)
	}
	return inv, rows.Err()
}

func (s store) query(ctx context.Context, id, scenario string) (Inventory, error) {
	var inv Inventory
	err := s.locked(ctx, id, func(tx *sql.Tx, r Route, now time.Time) error {
		if scenario != "" && r.Scenario != scenario {
			if _, err := tx.ExecContext(ctx, "UPDATE routes SET scenario=?, revision=revision+1 WHERE id=?", scenario, id); err != nil {
				return err
			}
			r.Version++
			r.Scenario = scenario
		}
		var err error
		inv, err = available(ctx, tx, r, now)
		return err
	})
	return inv, err
}

func loadBooking(ctx context.Context, tx *sql.Tx, id, key string, now time.Time) (Booking, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, "SELECT snapshot FROM bookings WHERE route_id=? AND id=?", id, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Booking{}, errMissing
	}
	if err != nil {
		return Booking{}, err
	}
	var b Booking
	if err = json.Unmarshal(raw, &b); err != nil {
		return Booking{}, err
	}
	b.expire(now)
	return b, nil
}

// nil означает сверку. Повтор успешного запроса возвращает текущее состояние
// той же брони, включая отмену, даже если инвентарь уже изменился.
func (s store) operation(ctx context.Context, id, key string, c *Command, refuse bool) (Booking, error) {
	var b Booking
	var rejection error
	err := s.locked(ctx, id, func(tx *sql.Tx, r Route, now time.Time) error {
		var original []byte
		var bookingID string
		body, err := json.Marshal(c)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT booking_id,request_body FROM operations
            WHERE route_id=? AND operation_key=?`, id, key).Scan(&bookingID, &original)
		if err == nil {
			if c != nil && !bytes.Equal(body, original) {
				return errConflict
			}
			b, err = loadBooking(ctx, tx, id, bookingID, now)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if c == nil {
			return errMissing
		}
		if refuse {
			return errRefused
		}

		if c.Action == "reserve" {
			inv, err := available(ctx, tx, r, now)
			if err != nil {
				return err
			}
			b, err = inv.reserve(key, *c, now)
			if err != nil {
				return err
			}
		} else {
			b, err = loadBooking(ctx, tx, id, c.BookingID, now)
			if err != nil {
				return err
			}
			if err = b.apply(*c, now, r.Version); err != nil {
				if c.Action != "issue" || !errors.Is(err, errChanged) {
					return err
				}
				// checkFirstIssue сообщает о смене версии только до выдачи
				// первого номера. Снимаем весь комплект под той же блокировкой.
				// Повтор GET увидит снятие даже при потере ответа 409.
				for i := range b.Services {
					if b.Services[i].Status == "reserved" {
						b.Services[i].status("cancelled")
					}
				}
				rejection = err
			}
		}
		snapshot, err := json.Marshal(b)
		if err != nil {
			return err
		}
		if c.Action == "reserve" {
			_, err = tx.ExecContext(ctx, "INSERT INTO bookings(snapshot,route_id,id) VALUES(?,?,?)", snapshot, id, b.ID)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE bookings SET snapshot=? WHERE route_id=? AND id=?", snapshot, id, b.ID)
		}
		if err != nil {
			return err
		}
		if rejection != nil {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO operations(route_id,operation_key,booking_id,request_body)
            VALUES(?,?,?,?)`, id, key, b.ID, body)
		return err
	})
	if err == nil && rejection != nil {
		return Booking{}, rejection
	}
	return b, err
}

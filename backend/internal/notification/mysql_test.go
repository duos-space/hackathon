package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/go-sql-driver/mysql"
)

func database(t *testing.T) *sql.DB {
	t.Helper()
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL 8.4")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	connector, err := mysql.NewConnector(cfg.MySQL)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { db.Close() })
	return db
}

func transaction(t *testing.T, db *sql.DB, fn func(*sql.Tx) error) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func testEvent(t *testing.T, db *sql.DB) Event {
	order := fmt.Sprintf("test-%d", time.Now().UnixNano())
	if _, err := db.Exec(`INSERT INTO orders (order_id,session_hash,catalog_version,route_id,offer_id)
		VALUES (?,RANDOM_BYTES(32),'demo','route','offer')`, order); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var status string
		if err := db.QueryRow("SELECT status FROM services WHERE order_id=? AND service_id='one'", order).Scan(&status); err != nil || status != "waiting" {
			t.Error("service changed", err)
		}
		for _, q := range []string{
			`DELETE d FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id WHERE n.order_id=?`,
			`DELETE FROM order_notifications WHERE order_id=?`,
			`DELETE FROM services WHERE order_id=?`,
			`DELETE FROM orders WHERE order_id=?`,
		} {
			if _, err := db.Exec(q, order); err != nil {
				t.Error(err)
			}
		}
	})
	for _, service := range []string{"one", "two"} {
		if _, err := db.Exec(`INSERT INTO services (order_id,service_id,supplier,status,cancellation_terms)
			VALUES (?,?,'simulator','waiting','demo')`, order, service); err != nil {
			t.Fatal(err)
		}
	}
	return Event{OrderID: order, RecipientID: "owner", EventID: "event", Type: "paid", OccurredAt: time.Now().UTC().Add(-time.Hour)}
}

func record(t *testing.T, db *sql.DB, e Event) {
	t.Helper()
	transaction(t, db, func(tx *sql.Tx) error { return Record(t.Context(), tx, e) })
}

func history(t *testing.T, db *sql.DB, e Event, count int) []Notification {
	t.Helper()
	events, err := History(t.Context(), db, e.OrderID, e.RecipientID)
	if err != nil || len(events) != count {
		t.Fatalf("history count %d, want %d: %v", len(events), count, err)
	}
	return events
}

func TestMySQLHistory(t *testing.T) {
	db := database(t)
	e := testEvent(t, db)
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE services SET status='issued' WHERE order_id=?", e.OrderID); err != nil {
		t.Fatal(err)
	}
	urgent := e
	urgent.Type, urgent.Deadline, urgent.Verified, urgent.Phone = "delay", time.Now().Add(time.Hour), true, demoPhone
	if err = Record(ctx, tx, urgent); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	history(t, db, e, 0)
	for i, kind := range []string{"paid", "issued", "waiting", "waiting", "waiting", "support", "document", "boarding", "cancelled", "refunded"} {
		e.Type, e.EventID, e.ServiceID = kind, fmt.Sprintf("event-%d", i), ""
		if kind == "waiting" {
			e.ServiceID = "one"
		}
		if i == 4 {
			e.ServiceID = "two"
		}
		record(t, db, e)
		record(t, db, e)
	}
	events := history(t, db, e, 9)
	transaction(t, db, func(tx *sql.Tx) error {
		conflict := e
		conflict.Type = "cancelled"
		if !errors.Is(Record(ctx, tx, conflict), ErrInvalid) {
			t.Fatal("conflicting event ID accepted")
		}
		return nil
	})
	for i, n := range events {
		if n.Kind != strings.Fields("payment issue waiting waiting support document boarding cancellation refund")[i] ||
			n.Urgent || n.Deliveries == nil || len(n.Deliveries) != 0 || (n.Kind == "waiting") != (n.ServiceID != "") {
			t.Fatal(n)
		}
	}
	if events[2].ServiceID != "one" || events[3].ServiceID != "two" {
		t.Fatal("waiting")
	}
	raw, _ := json.Marshal(events[0])
	if !strings.Contains(string(raw), `"deliveries":[]`) || strings.Contains(string(raw), "serviceId") {
		t.Fatal(string(raw))
	}
	e.RecipientID = "other"
	history(t, db, e, 0)
	record(t, db, e)
	history(t, db, e, 1)
	e.OrderID = "other-order"
	history(t, db, e, 0)
}

const demoPhone = "+79000000000"

type fakeProvider struct {
	sms, calls   atomic.Int32
	result       Result
	beforeReturn func()
}

func (p *fakeProvider) Send(ctx context.Context, channel, phone, message string) Result {
	if phone != demoPhone || !strings.HasPrefix(message, "Проверить время отправления в заказе до ") || !strings.HasSuffix(message, " UTC") {
		panic("unsafe message")
	}
	if channel == "sms" {
		p.sms.Add(1)
	} else {
		p.calls.Add(1)
	}
	if p.beforeReturn != nil {
		p.beforeReturn()
	}
	return p.result
}

func process(t *testing.T, w Worker, want bool) {
	t.Helper()
	ok, err := w.ProcessOne(t.Context())
	if err != nil || ok != want {
		t.Fatalf("work=%v want=%v: %v", ok, want, err)
	}
}

func tasks(t *testing.T, db *sql.DB, want int) []Task {
	t.Helper()
	tasks, err := Tasks(t.Context(), db)
	if err != nil || len(tasks) != want {
		t.Fatalf("tasks=%d want=%d: %v", len(tasks), want, err)
	}
	return tasks
}

func execSQL(t *testing.T, db *sql.DB, q string, key int64) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, key); err != nil {
		t.Fatal(err)
	}
}

func expire(t *testing.T, db *sql.DB, key int64) {
	t.Helper()
	execSQL(t, db, `UPDATE order_notifications SET deadline=UTC_TIMESTAMP(6) WHERE id=?`, key)
	execSQL(t, db, `UPDATE notification_deliveries SET due_at=UTC_TIMESTAMP(6) WHERE notification_id=? AND due_at IS NOT NULL`, key)
}

func urgentEvent(t *testing.T, db *sql.DB) (Event, int64) {
	t.Helper()
	e := testEvent(t, db)
	e.Type, e.Phone, e.Verified, e.Deadline = "delay", demoPhone, true, time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	record(t, db, e)
	var key int64
	if err := db.QueryRow("SELECT id FROM order_notifications WHERE order_id=?", e.OrderID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return e, key
}

func claimDelivery(t *testing.T, w Worker, channel string) (Event, job) {
	t.Helper()
	e, key := urgentEvent(t, w.DB)
	if channel == "call" {
		expire(t, w.DB, key)
		process(t, w, true)
		transaction(t, w.DB, func(tx *sql.Tx) error { return RequestCall(t.Context(), tx, key) })
	}
	j, err := w.claim(t.Context())
	if err != nil || j == nil || j.channel != channel || j.key != key {
		t.Fatalf("не удалось закрепить %s: %v", channel, err)
	}
	return e, *j
}

func TestMySQLRestart(t *testing.T) {
	db := database(t)
	for _, channel := range []string{"sms", "call"} {
		for _, stage := range []string{"before_send", "lost_response"} {
			t.Run(channel+"/"+stage, func(t *testing.T) {
				p := &fakeProvider{result: Result{"accepted", "test-sid"}}
				first := Worker{db, p}
				_, j := claimDelivery(t, first, channel)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if stage == "before_send" {
					cancel()
				} else {
					// Провайдер получил запрос. Сервер остановился до записи ответа.
					p.beforeReturn = cancel
				}
				if err := first.dispatch(ctx, j); !errors.Is(err, context.Canceled) {
					t.Fatalf("ожидалась отмена контекста, получено %v", err)
				}
				p.beforeReturn = nil
				second := Worker{db, p}
				process(t, second, false)
				if stage == "before_send" {
					if p.sms.Load()+p.calls.Load() != 0 {
						t.Fatal("запрос до начала отправки")
					}
					execSQL(t, db, "UPDATE notification_deliveries SET due_at=UTC_TIMESTAMP(6) WHERE notification_id=? AND due_at IS NOT NULL", j.key)
					next, err := second.claim(t.Context())
					if err != nil || next == nil || next.key != j.key || next.channel != channel || next.version <= j.version {
						t.Fatalf("задание не получило новую версию после перезапуска: %v", err)
					}
					if err := first.dispatch(t.Context(), j); err != nil {
						t.Fatal(err)
					}
					if p.sms.Load()+p.calls.Load() != 0 {
						t.Fatal("прежний обработчик отправил запрос после повторного захвата")
					}
					if err := second.dispatch(t.Context(), *next); err != nil {
						t.Fatal(err)
					}
				}
				if err := first.dispatch(t.Context(), j); err != nil {
					t.Fatal(err)
				}
				if channel == "call" {
					transaction(t, db, func(tx *sql.Tx) error { return RequestCall(t.Context(), tx, j.key) })
				} else {
					expire(t, db, j.key)
					process(t, second, true)
				}
				process(t, second, false)
				tasks(t, db, 1)
				var status string
				if err := db.QueryRow("SELECT status FROM notification_deliveries WHERE notification_id=? AND channel=?", j.key, channel).Scan(&status); err != nil {
					t.Fatal(err)
				}
				want := "accepted"
				if stage == "lost_response" {
					want = "unknown"
				}
				calls := p.sms.Load()
				if channel == "call" {
					calls = p.calls.Load()
				}
				if status != want || calls != 1 || p.sms.Load()+p.calls.Load() != 1 {
					t.Fatalf("статус %s вместо %s, SMS %d, звонков %d", status, want, p.sms.Load(), p.calls.Load())
				}
			})
		}
	}
}

func TestMySQLStaleClaim(t *testing.T) {
	db := database(t)
	for _, tc := range []struct{ channel, change string }{
		{"sms", "resolve"}, {"call", "resolve"}, {"sms", "phone"}, {"sms", "deadline"}, {"call", "lease"}, {"sms", "version"},
	} {
		t.Run(tc.channel+"/"+tc.change, func(t *testing.T) {
			ctx := t.Context()
			p := &fakeProvider{result: Result{"accepted", "test-sid"}}
			w := Worker{db, p}
			e, j := claimDelivery(t, w, tc.channel)
			key := j.key
			switch tc.change {
			case "resolve":
				transaction(t, db, func(tx *sql.Tx) error { return Resolve(ctx, tx, e.OrderID, e.RecipientID, e.EventID) })
			case "phone":
				execSQL(t, db, "UPDATE order_notifications SET demo_phone='+79000000001' WHERE id=?", key)
			case "deadline":
				execSQL(t, db, "UPDATE order_notifications SET deadline=UTC_TIMESTAMP(6) WHERE id=?", key)
			case "lease":
				execSQL(t, db, "UPDATE notification_deliveries SET due_at=UTC_TIMESTAMP(6) WHERE notification_id=? AND channel='call'", key)
			case "version":
				execSQL(t, db, "UPDATE notification_deliveries SET version=version+1 WHERE notification_id=?", key)
			}
			if err := w.dispatch(ctx, j); err != nil {
				t.Fatal(err)
			}
			if p.sms.Load() != 0 || p.calls.Load() != 0 {
				t.Fatal("устаревший захват привел к отправке")
			}
		})
	}
}

func TestMySQLResponseAfterEscalation(t *testing.T) {
	db := database(t)
	e, key := urgentEvent(t, db)
	p := &fakeProvider{result: Result{"accepted", "late-sid"}}
	other := Worker{db, p}
	// Второй обработчик фиксирует эскалацию, пока первый еще ждет ответ на POST.
	p.beforeReturn = func() {
		expire(t, db, key)
		process(t, other, true)
		tasks(t, db, 1)
	}
	process(t, Worker{db, p}, true)
	for _, want := range []string{"accepted", "delivered"} {
		if want == "delivered" {
			if err := Confirm(t.Context(), db, key, "sms", Result{"delivered", "late-sid"}); err != nil {
				t.Fatal(err)
			}
		}
		if got := history(t, db, e, 1)[0].Deliveries[0].Status; got != want {
			t.Fatalf("status=%s, want %s", got, want)
		}
		var done bool
		if err := db.QueryRow(`SELECT due_at IS NULL AND provider_id='late-sid' FROM notification_deliveries
			WHERE notification_id=? AND channel='sms'`, key).Scan(&done); err != nil || !done {
			t.Fatalf("результат попытки не сохранен: %v", err)
		}
		process(t, other, false)
		if tasks(t, db, 1)[0].ID != key || p.sms.Load() != 1 {
			t.Fatal("повторная отправка или потеря задачи")
		}
	}
}

func TestMySQLResponseAfterResolve(t *testing.T) {
	db := database(t)
	e, key := urgentEvent(t, db)
	p := &fakeProvider{result: Result{"accepted", "cancelled-sid"}}
	p.beforeReturn = func() {
		transaction(t, db, func(tx *sql.Tx) error {
			return Resolve(t.Context(), tx, e.OrderID, e.RecipientID, e.EventID)
		})
	}
	w := Worker{db, p}
	process(t, w, true)
	var cancelled bool
	if err := db.QueryRow(`SELECT due_at IS NULL AND provider_id IS NULL AND status='unknown'
		FROM notification_deliveries WHERE notification_id=? AND channel='sms'`, key).Scan(&cancelled); err != nil || !cancelled {
		t.Fatalf("ответ перезаписал отмененную попытку: %v", err)
	}
	process(t, w, false)
	tasks(t, db, 0)
	if p.sms.Load() != 1 {
		t.Fatal("ожидался один начатый запрос до отмены")
	}
}

func TestMySQLDelivery(t *testing.T) {
	db := database(t)
	for _, mode := range []string{"confirmed", "timeout", "legacy_unknown", "expired", "resolved", "unverified", "foreign", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			e := testEvent(t, db)
			e.Type, e.Phone, e.Verified, e.Deadline = "delay", demoPhone, mode != "unverified", time.Now().Add(time.Hour)
			if mode == "foreign" {
				e.Phone = "+77000000000"
			}
			record(t, db, e)
			record(t, db, e)
			var key int64
			if err := db.QueryRow("SELECT id FROM order_notifications WHERE order_id=?", e.OrderID).Scan(&key); err != nil {
				t.Fatal(err)
			}
			p := &fakeProvider{result: Result{"accepted", "test-sid"}}
			w := Worker{db, p}
			if mode == "disabled" {
				w.Provider = nil
			}
			if mode == "resolved" {
				transaction(t, db, func(tx *sql.Tx) error { return Resolve(ctx, tx, e.OrderID, e.RecipientID, e.EventID) })
				process(t, w, false)
				tasks(t, db, 0)
				return
			}
			if mode == "expired" {
				expire(t, db, key)
			}
			if mode == "legacy_unknown" {
				// Старая сборка могла сохранить unknown еще до запроса. Не повторяем его вслепую.
				execSQL(t, db, `UPDATE notification_deliveries SET status='unknown',version=1 WHERE notification_id=?`, key)
			}
			results := make(chan error, 2)
			for range 2 {
				go func() { _, err := w.ProcessOne(ctx); results <- err }()
			}
			for range 2 {
				if err := <-results; err != nil {
					t.Fatal(err)
				}
			}
			process(t, w, false)
			want := int32(0)
			if mode == "confirmed" || mode == "timeout" {
				want = 1
			}
			if p.sms.Load() != want {
				t.Fatalf("sms=%d want=%d", p.sms.Load(), want)
			}
			n := history(t, db, e, 1)[0]
			if len(n.Deliveries) != 1 || n.Deadline == nil || !n.Urgent {
				t.Fatal(n)
			}
			if mode == "confirmed" {
				for _, sid := range []string{"wrong", "test-sid", "test-sid"} {
					if err := Confirm(ctx, db, key, "sms", Result{"delivered", sid}); err != nil {
						t.Fatal(err)
					}
					actual := history(t, db, e, 1)[0].Deliveries[0].Status
					if sid == "wrong" && actual != "accepted" || sid == "test-sid" && actual != "delivered" {
						t.Fatal(actual)
					}
				}
				expire(t, db, key)
				process(t, w, false)
				tasks(t, db, 0)
				return
			}
			if mode != "expired" {
				tasks(t, db, 0)
				expire(t, db, key)
				process(t, w, true)
			}
			process(t, w, false)
			task := tasks(t, db, 1)[0]
			if task.ID != key || task.OrderID != e.OrderID {
				t.Fatal(task)
			}
			if mode == "timeout" {
				if err := Confirm(ctx, db, key, "sms", Result{"delivered", "test-sid"}); err != nil {
					t.Fatal(err)
				}
				process(t, w, false)
				tasks(t, db, 1)
			}
			if mode == "unverified" || mode == "foreign" {
				transaction(t, db, func(tx *sql.Tx) error {
					if !errors.Is(RequestCall(ctx, tx, key), ErrInvalid) {
						t.Fatal("unsafe call")
					}
					return nil
				})
				process(t, w, false)
				return
			}
			w.Provider = p
			for range 2 {
				transaction(t, db, func(tx *sql.Tx) error { return RequestCall(ctx, tx, key) })
			}
			process(t, w, true)
			process(t, w, false)
			if p.calls.Load() != 1 || tasks(t, db, 1)[0].CallStatus != "accepted" || len(history(t, db, e, 1)[0].Deliveries) != 2 {
				t.Fatal("call")
			}
		})
	}
}

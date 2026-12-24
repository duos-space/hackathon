package notification

import (
	"database/sql"
	"testing"
	"time"
)

func ticketEvent(t *testing.T, db *sql.DB) (Event, int64) {
	t.Helper()
	e := testEvent(t, db)
	e.Type, e.Phone, e.Verified = "ticket_problem", demoPhone, true
	e.Deadline = time.Now().UTC().Add(2 * time.Hour).Truncate(time.Microsecond)
	record(t, db, e)
	var id int64
	if err := db.QueryRow("SELECT id FROM order_notifications WHERE order_id=?", e.OrderID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return e, id
}

func TestMySQLTicketDeadline(t *testing.T) {
	db := database(t)
	e, id := ticketEvent(t, db)
	// После попытки SMS очередь ждет первоначальный срок обращения.
	execSQL(t, db, `UPDATE notification_deliveries d JOIN order_notifications n ON d.notification_id=n.id
 SET d.status='unknown',d.due_at=n.deadline WHERE n.id=?`, id)
	e.Deadline = e.Deadline.Add(-time.Hour)
	advance := func(now bool) {
		t.Helper()
		transaction(t, db, func(tx *sql.Tx) error {
			return AdvanceTicketDeadline(t.Context(), tx, e, now)
		})
	}
	advance(false)
	var ok bool
	err := db.QueryRow(`SELECT n.deadline=? AND d.due_at=n.deadline AND n.manager_at IS NULL
 FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id WHERE n.id=?`, e.Deadline, id).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("не перенесен срок ожидания SMS", err)
	}
	e.OccurredAt = time.Now().UTC().Truncate(time.Microsecond)
	e.Deadline = e.OccurredAt.Add(time.Microsecond)
	advance(true)
	advance(true)
	err = db.QueryRow(`SELECT n.deadline=? AND n.manager_at=? AND d.due_at IS NULL AND d.status='unknown'
 FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id WHERE n.id=?`, e.Deadline, e.OccurredAt, id).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("не выполнена эскалация или повторно создана попытка", err)
	}
}

func TestMySQLTicketDeliveryDeadline(t *testing.T) {
	db := database(t)
	w := Worker{DB: db}
	for _, tc := range []struct {
		name               string
		late, recheckFirst bool
		want               int
	}{
		{"late_queue_first", true, false, 1},
		{"late_recheck_first", true, true, 1},
		{"on_time_recheck_first", false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, id := ticketEvent(t, db)
			execSQL(t, db, `UPDATE notification_deliveries d JOIN order_notifications n ON d.notification_id=n.id
 SET d.status='accepted',d.provider_id='test-sid',d.due_at=n.deadline WHERE n.id=? AND d.channel='sms'`, id)
			if tc.late {
				expire(t, db, id)
			}
			if err := Confirm(t.Context(), db, id, "sms", Result{Status: "delivered", ProviderID: "test-sid"}); err != nil {
				t.Fatal(err)
			}
			if !tc.late {
				e.Deadline = e.Deadline.Add(-40 * time.Minute)
				transaction(t, db, func(tx *sql.Tx) error { return AdvanceTicketDeadline(t.Context(), tx, e, false) })
				if got := history(t, db, e, 1)[0].Deadline; got == nil || !got.Equal(e.Deadline) {
					t.Errorf("срок уведомления %v, ожидался %v", got, e.Deadline)
				}
				expire(t, db, id)
			}
			if err := db.QueryRow("SELECT deadline, UTC_TIMESTAMP(6) FROM order_notifications WHERE id=?", id).Scan(&e.Deadline, &e.OccurredAt); err != nil {
				t.Fatal(err)
			}
			recheck := func() {
				transaction(t, db, func(tx *sql.Tx) error { return AdvanceTicketDeadline(t.Context(), tx, e, true) })
			}
			if tc.recheckFirst {
				recheck()
			}
			process(t, w, !tc.recheckFirst)
			recheck()
			process(t, w, false)
			got := tasks(t, db, tc.want)
			if len(got) > 0 && got[0].ID != id {
				t.Fatal("задача относится к другой доставке")
			}
			var done bool
			if err := db.QueryRow("SELECT status='delivered' AND due_at IS NULL FROM notification_deliveries WHERE notification_id=? AND channel='sms'", id).Scan(&done); err != nil || !done {
				t.Fatal("потеряно подтверждение или осталась повторная попытка SMS", err)
			}
		})
	}
}

func TestMySQLTicketDeadlineAfterDemoClockUpgrade(t *testing.T) {
	db := database(t)
	e := testEvent(t, db)
	now := time.Now().UTC().Truncate(time.Microsecond)
	e.Type, e.Phone, e.Verified = "ticket_problem", demoPhone, true
	e.OccurredAt = now.Add(48 * time.Hour)
	e.Deadline = e.OccurredAt.Add(time.Hour)
	record(t, db, e)
	e.OccurredAt, e.Deadline = now, now.Add(time.Hour)
	transaction(t, db, func(tx *sql.Tx) error { return AdvanceTicketDeadline(t.Context(), tx, e, false) })
	var ready bool
	err := db.QueryRow(`SELECT n.occurred_at=? AND d.due_at=n.occurred_at AND n.deadline=? AND d.status='created' AND n.manager_at IS NULL
        FROM order_notifications n JOIN notification_deliveries d ON d.notification_id=n.id
        WHERE n.order_id=? AND d.channel='sms'`, e.OccurredAt, e.Deadline, e.OrderID).Scan(&ready)
	if err != nil || !ready {
		t.Fatal("SMS предыдущей сборки не перенесена с часов демо", err)
	}
}

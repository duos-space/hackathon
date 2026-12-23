package notification

import (
	"database/sql"
	"testing"
	"time"
)

func TestMySQLTicketDeadline(t *testing.T) {
	db := database(t)
	e := testEvent(t, db)
	e.Type, e.Phone, e.Verified = "ticket_problem", demoPhone, true
	e.Deadline = time.Now().UTC().Add(2 * time.Hour).Truncate(time.Microsecond)
	record(t, db, e)
	var id int64
	if err := db.QueryRow("SELECT id FROM order_notifications WHERE order_id=?", e.OrderID).Scan(&id); err != nil {
		t.Fatal(err)
	}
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

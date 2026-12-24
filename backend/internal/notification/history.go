// Package notification stores order events and delivers urgent demo notifications.
package notification

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"time"

	"github.com/go-sql-driver/mysql"
)

type Event struct {
	OrderID, RecipientID, EventID string
	Type, ServiceID               string
	OccurredAt, Deadline          time.Time
	// Only the immutable demo profile selected by the server may supply this contact.
	Phone    string
	Verified bool
}

type template struct {
	kind, status, action string
	urgent               bool
}

// Never forward free-form text or details from a supplier to a passenger.
var templates = map[string]template{
	"reservation_changed": {"cancellation", "Оформление отменено. Срок брони истек или условия изменились", "Подобрать поездку заново", false},
	"refund_pending":      {"refund", "Возврат в обработке", "Проверить заказ", false},
	"release_unknown":     {"support", "Поддержка проверяет снятие брони", "Проверить заказ", false},
	"refund_unconfirmed":  {"support", "Поддержка проверяет возврат", "Проверить заказ", false},
	"payment_unconfirmed": {"support", "Поддержка проверяет оплату", "Проверить заказ", false},
	"unknown_operation":   {"support", "Поддержка проверяет операцию", "Проверить заказ", false},
	"paid":                {"payment", "Оплачено", "Проверить заказ", false},
	"payment_failed":      {"payment", "Оплата отклонена", "Проверить заказ", false},
	"issued":              {"issue", "Услуга оформлена", "Проверить услуги", false},
	"waiting":             {"waiting", "Услуга в ожидании", "Следить за статусом", false},
	"support":             {"support", "Передано менеджеру", "Проверить статус в заказе", false},
	"document":            {"document", "Документы готовы", "Открыть документы", false},
	"boarding":            {"boarding", "Посадка открыта", "Открыть билет", false},
	"cancelling":          {"cancellation", "Отмена в обработке", "Проверить заказ", false},
	"partially_used":      {"cancellation", "Часть билета использована. Остальные участки действуют", "Проверить заказ", false},
	"used":                {"cancellation", "Услуга уже использована, отмена недоступна", "Проверить заказ", false},
	"cancelled":           {"cancellation", "Услуга отменена", "Проверить заказ", false},
	"refunded":            {"refund", "Возврат подтвержден", "Проверить заказ", false},
	"delay":               {"delay", "Риск опоздания", "Проверить время отправления в заказе", true},
	"rescheduled":         {"change", "Рейс перенесен", "Проверить изменения в заказе", true},
	"flight_cancelled":    {"cancellation", "Рейс отменен", "Проверить статус в заказе", true},
	"ticket_problem":      {"document", "Требуется проверка билета", "Проверить статус в заказе", true},
	"reply_required":      {"support", "Менеджер запросил тестовый звонок", "Проверить статус в заказе", true},
}

type Notification struct {
	EventID    string     `json:"eventId"`
	OccurredAt time.Time  `json:"occurredAt"`
	Kind       string     `json:"kind"`
	ServiceID  string     `json:"serviceId,omitempty"`
	Status     string     `json:"status"`
	Action     string     `json:"action"`
	Urgent     bool       `json:"urgent"`
	Deadline   *time.Time `json:"deadline,omitempty"`
	Deliveries []Delivery `json:"deliveries"`
}

type Delivery struct {
	Channel string `json:"channel"`
	Status  string `json:"status"`
}

var (
	mobile     = regexp.MustCompile("^\\+79[0-9]{9}$")
	id         = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
	ErrInvalid = errors.New("invalid notification event")
)

func (e Event) valid() bool {
	t, ok := templates[e.Type]
	if !ok || len(e.OrderID) > 64 || !id.MatchString(e.OrderID) || e.OccurredAt.IsZero() ||
		!id.MatchString(e.RecipientID) || !id.MatchString(e.EventID) ||
		(e.Type == "waiting" && (len(e.ServiceID) > 64 || !id.MatchString(e.ServiceID))) ||
		(e.Type != "waiting" && e.ServiceID != "") {
		return false
	}
	if !t.urgent {
		return e.Deadline.IsZero()
	}
	return e.Deadline.Truncate(time.Microsecond).After(e.OccurredAt.Truncate(time.Microsecond))
}

// Record participates in the caller's order transaction. Roll it back on error.
// EventID identifies a business transition and must be stable across retries.
func Record(ctx context.Context, tx *sql.Tx, e Event) error {
	return recordEvent(ctx, tx, e, false)
}

// ManagerCall ставит только звонок по явному действию сотрудника.
func ManagerCall(ctx context.Context, tx *sql.Tx, e Event) error {
	if e.Type != "reply_required" || !e.Verified || !mobile.MatchString(e.Phone) {
		return ErrInvalid
	}
	return recordEvent(ctx, tx, e, true)
}

func recordEvent(ctx context.Context, tx *sql.Tx, e Event, call bool) error {
	if !e.valid() {
		return ErrInvalid
	}
	var phone string
	if e.Verified && mobile.MatchString(e.Phone) && !e.Deadline.IsZero() {
		phone = e.Phone
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO order_notifications
 (order_id,recipient_id,event_id,event_type,service_id,occurred_at,deadline,demo_phone)
 VALUES (?,?,?,?,NULLIF(?,''),?,?,NULLIF(?,''))`, e.OrderID, e.RecipientID, e.EventID, e.Type, e.ServiceID,
		e.OccurredAt.UTC(), sql.NullTime{Time: e.Deadline.UTC(), Valid: !e.Deadline.IsZero()}, phone)
	var duplicate *mysql.MySQLError
	if errors.As(err, &duplicate) && duplicate.Number == 1062 {
		// A retry may repeat the first waiting event under a new ID. Reusing
		// an existing ID for a different transition is a producer error.
		var code, service string
		err = tx.QueryRowContext(ctx, `SELECT event_type,COALESCE(service_id,'') FROM order_notifications
			WHERE order_id=? AND recipient_id=? AND event_id=? FOR SHARE`, e.OrderID, e.RecipientID, e.EventID).Scan(&code, &service)
		if errors.Is(err, sql.ErrNoRows) && e.Type == "waiting" {
			return nil
		}
		if err != nil {
			return err
		}
		if code != e.Type || service != e.ServiceID {
			return ErrInvalid
		}
		return nil
	}
	if err != nil || e.Deadline.IsZero() {
		return err
	}
	key, err := result.LastInsertId()
	if err != nil {
		return err
	}
	if call {
		if _, err = tx.ExecContext(ctx, "UPDATE order_notifications SET manager_at=UTC_TIMESTAMP(6) WHERE id=?", key); err != nil {
			return err
		}
		return RequestCall(ctx, tx, key)
	}
	status, due := "created", e.OccurredAt
	if phone == "" {
		status, due = "failed", e.Deadline
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notification_deliveries
 (notification_id,channel,status,due_at) VALUES (?,'sms',?,?)`, key, status, due.UTC())
	return err
}

// AdvanceTicketDeadline синхронизирует срок активного уведомления с обращением.
// В очередь и к менеджеру попадают только SMS с незавершенным ожиданием.
// При своевременной доставке due_at уже NULL, при поздней сохраняется до передачи.
func AdvanceTicketDeadline(ctx context.Context, tx *sql.Tx, e Event, immediate bool) error {
	// Прежняя сборка могла записать событие в будущем по часам демо.
	// Переносим его к моменту проверки. Сразу ставим в очередь лишь SMS,
	// которую еще никто не брал, сохраняя аренды и подтвержденные ответы.
	_, err := tx.ExecContext(ctx, `UPDATE order_notifications n
 LEFT JOIN notification_deliveries d ON n.id=d.notification_id
 AND d.channel='sms' AND d.due_at IS NOT NULL AND n.manager_at IS NULL
 SET n.occurred_at=LEAST(n.occurred_at,?),n.deadline=LEAST(n.deadline,?),
 n.manager_at=IF(? AND d.notification_id IS NOT NULL,?,n.manager_at),
 d.status=IF(? AND d.status='created','failed',d.status),
 d.due_at=IF(?,NULL,LEAST(d.due_at,?,IF(d.status='created' AND d.version=0,?,d.due_at)))
 WHERE n.order_id=? AND n.recipient_id=? AND n.event_id=? AND n.event_type='ticket_problem'
 AND n.active`,
		e.OccurredAt.UTC(), e.Deadline.UTC(), immediate, e.OccurredAt.UTC(), immediate, immediate, e.Deadline.UTC(), e.OccurredAt.UTC(),
		e.OrderID, e.RecipientID, e.EventID)
	return err
}

// History reads the projection for an already authorized order and recipient.
func History(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, order, recipient string) ([]Notification, error) {
	rows, err := db.QueryContext(ctx, `SELECT n.event_id,n.event_type,n.occurred_at,COALESCE(n.service_id,''),
 n.deadline,d.channel,d.status FROM order_notifications n
 LEFT JOIN notification_deliveries d ON n.id=d.notification_id
 WHERE n.order_id=? AND n.recipient_id=? ORDER BY n.occurred_at,n.id,d.channel`, order, recipient)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		var n Notification
		var code string
		var channel, status sql.NullString
		if err = rows.Scan(&n.EventID, &code, &n.OccurredAt, &n.ServiceID, &n.Deadline, &channel, &status); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].EventID != n.EventID {
			t, ok := templates[code]
			if !ok {
				return nil, ErrInvalid
			}
			n.Kind, n.Status, n.Action, n.Urgent = t.kind, t.status, t.action, t.urgent
			n.Deliveries = []Delivery{}
			out = append(out, n)
		}
		if channel.Valid {
			p := &out[len(out)-1]
			p.Deliveries = append(p.Deliveries, Delivery{channel.String, status.String})
		}
	}
	return out, rows.Err()
}

// Resolve stops pending contact when the order changes or a manager closes the task.
func Resolve(ctx context.Context, tx *sql.Tx, order, recipient, event string) error {
	_, err := tx.ExecContext(ctx, `UPDATE order_notifications n JOIN notification_deliveries d ON n.id=d.notification_id
 SET n.active=FALSE,n.demo_phone=NULL,d.due_at=NULL,d.version=d.version+1,
 d.status=IF(d.status='created','failed',d.status)
 WHERE n.order_id=? AND n.recipient_id=? AND n.event_id=?`, order, recipient, event)
	return err
}

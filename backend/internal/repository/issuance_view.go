package repository

import (
	"database/sql"
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
)

type issuedLine struct {
	id, status, phase, caseID, number   string
	retries                             int
	scheduled, created                  time.Time
	waiting, opened, confirmed, contact sql.NullTime
}

func (p Profile) issuanceView(o order, history []checkout.Event) (map[string]any, error) {
	view := o.View(o.ID, o.OrderStatus, history)
	if o.OrderStatus != "issuing" && o.OrderStatus != "partial" && o.OrderStatus != "complete" && o.OrderStatus != "cancelling" && o.OrderStatus != "cancelled" {
		return view, nil
	}
	rows, err := p.tx.QueryContext(p.ctx, `SELECT j.service_id,s.status,j.phase,COALESCE(j.case_id,''),COALESCE(t.ticket_number,h.booking_number,''),
 COALESCE((SELECT MAX(attempt) FROM issuance_attempts WHERE job_id=j.id),0), j.run_at,j.created_at,
 a.occurred_at,j.opened_at,j.confirmed_at,
 (SELECT MIN(created_at) FROM issuance_actions WHERE case_id=j.case_id AND action='call')
 FROM issuance_jobs j JOIN services s USING(order_id,service_id)
 LEFT JOIN tickets t USING(order_id,service_id)
 LEFT JOIN hotel_stays h USING(order_id,service_id)
 LEFT JOIN issuance_attempts a ON a.job_id=j.id AND a.attempt=0 AND a.result<>'confirmed'
 WHERE j.order_id=? AND j.quote_version=? ORDER BY j.created_at,j.service_id`, o.OrderID, o.Trip.Quote.Version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[string]issuedLine{}
	var notifications []map[string]any
	var first, last time.Time
	for rows.Next() {
		var l issuedLine
		if err = rows.Scan(&l.id, &l.status, &l.phase, &l.caseID, &l.number, &l.retries, &l.scheduled, &l.created, &l.waiting, &l.opened, &l.confirmed, &l.contact); err != nil {
			return nil, err
		}
		if len(byID) == 0 {
			history = append(history, checkout.Event{Status: "issuing", Time: l.created})
		}
		byID[l.id] = l
		notify := func(at time.Time, kind, status, action string) {
			msg := map[string]any{"eventId": o.OrderID + "-" + l.id + "-" + kind, "occurredAt": at, "kind": kind, "status": status, "action": action, "urgent": false, "deliveries": []any{}}
			if kind == "waiting" {
				msg["serviceId"] = l.id
			}
			notifications = append(notifications, msg)
		}
		if l.waiting.Valid {
			history = append(history, checkout.Event{Status: "waiting", ServiceID: l.id, Time: l.waiting.Time})
			notify(l.waiting.Time, "waiting", "Услуга в ожидании", "Дождитесь подтверждения")
		}
		if l.opened.Valid {
			notify(l.opened.Time, "support", "Обращение передано менеджеру", "Следите за статусом заказа")
		}
		if l.contact.Valid {
			notify(l.contact.Time, "support", "Менеджер запросил связь", "Свяжитесь с поддержкой")
			notifications[len(notifications)-1]["eventId"] = l.caseID + "-contact"
		}
		if l.confirmed.Valid {
			issued := "issued"
			if l.id == "hotel" {
				issued = "booked"
			}
			history = append(history, checkout.Event{Status: issued, ServiceID: l.id, Time: l.confirmed.Time})
			if first.IsZero() || l.confirmed.Time.Before(first) {
				first = l.confirmed.Time
			}
			if l.confirmed.Time.After(last) {
				last = l.confirmed.Time
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(byID) == 0 {
		return view, nil
	}
	if !first.IsZero() {
		history = append(history, checkout.Event{Status: "partial", Time: first})
		notifications = append(notifications, map[string]any{"eventId": o.OrderID + "-issue", "occurredAt": first, "kind": "issue", "status": "Началась выписка услуг", "action": "Проверьте заказ", "urgent": false, "deliveries": []any{}})
	}
	if o.OrderStatus == "complete" {
		history = append(history, checkout.Event{Status: "complete", Time: last})
	}
	view["acceptedVersion"] = o.Trip.Quote.Version
	view["paidKopecks"] = o.Trip.Quote.TotalKopecks
	view["balanceKopecks"] = o.Trip.Quote.TotalKopecks
	for _, item := range view["services"].([]map[string]any) {
		l, ok := byID[item["serviceId"].(string)]
		if !ok {
			return nil, model.ErrInvalidState
		}
		l.apply(item, o.Trip.ExpiresAt)
		if l.id == view["gameServiceId"] && (l.status == "cancelled" || l.status == "used" || l.status == "cancelling") {
			view["readiness"].(map[string]any)["reasons"] = []string{"game_ticket_invalid"}
		}
	}
	slices.SortStableFunc(history, func(a, b checkout.Event) int { return a.Time.Compare(b.Time) })
	view["history"] = history
	if len(notifications) > 0 {
		slices.SortStableFunc(notifications, func(a, b map[string]any) int { return a["occurredAt"].(time.Time).Compare(b["occurredAt"].(time.Time)) })
		view["notifications"] = notifications
	}
	return view, nil
}

func (l issuedLine) apply(item map[string]any, expires time.Time) {
	item["status"], item["retries"] = l.status, l.retries
	item["reservation"] = map[string]any{"status": "held", "expiresAt": expires}
	if !time.Now().Before(expires) {
		item["reservation"] = map[string]any{"status": "expired"}
	}
	details := item["details"].(map[string]any)
	segment := "reserved"
	if l.status == "waiting" {
		item["verification"] = "unknown"
		if l.caseID != "" {
			item["caseId"] = l.caseID
		} else if l.phase == "ready" {
			item["nextRetryAt"] = l.scheduled
		}
	}
	switch l.status {
	case "cancelled":
		item["verification"] = "invalid"
		item["reservation"] = map[string]any{"status": "released"}
		segment = "cancelled"
	case "cancelling":
		item["reservation"] = map[string]any{"status": "releasing"}
	case "used":
		item["reservation"] = map[string]any{"status": "consumed"}
		segment = "used"
	default:
		if l.confirmed.Valid {
			item["verification"], item["checkedAt"] = "valid", l.confirmed.Time
			item["reservation"] = map[string]any{"status": "consumed"}
			if l.id == "hotel" {
				details["bookingNumber"] = l.number
			} else {
				details["ticketNumber"] = l.number
			}
			segment = "issued"
		}
	}
	if legs, ok := details["segments"].([]map[string]any); ok {
		for _, leg := range legs {
			leg["status"] = segment
		}
	}
}

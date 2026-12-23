package repository

import (
	"database/sql"
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/notification"
)

type issuedLine struct {
	id, status, phase, caseID, number string
	retries, used                     int
	scheduled, created                time.Time
	waiting, confirmed, cancelled     sql.NullTime
}

func (p Profile) issuedLines(o order) ([]issuedLine, error) {
	rows, err := p.tx.QueryContext(p.ctx, `SELECT j.service_id,s.status,j.phase,COALESCE(j.case_id,''),COALESCE(t.ticket_number,h.booking_number,''),
 COALESCE((SELECT MAX(attempt) FROM issuance_attempts WHERE job_id=j.id),0), j.run_at,j.created_at,
 a.occurred_at,j.confirmed_at,e.occurred_at,
 (SELECT COUNT(*) FROM ticket_segments ts WHERE ts.order_id=j.order_id AND ts.service_id=j.service_id AND ts.status='used')
 FROM issuance_jobs j JOIN services s USING(order_id,service_id)
 LEFT JOIN tickets t USING(order_id,service_id)
 LEFT JOIN hotel_stays h USING(order_id,service_id)
 LEFT JOIN payment_events e ON e.operation_id=j.id AND e.kind='cancellation' AND e.status='cancelled'
 LEFT JOIN issuance_attempts a ON a.job_id=j.id AND a.attempt=0 AND a.result<>'confirmed'
 WHERE j.order_id=? AND j.quote_version=? ORDER BY j.created_at,j.service_id`, o.OrderID, o.Trip.Quote.Version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lines []issuedLine
	for rows.Next() {
		var l issuedLine
		if err = rows.Scan(&l.id, &l.status, &l.phase, &l.caseID, &l.number, &l.retries, &l.scheduled, &l.created, &l.waiting, &l.confirmed, &l.cancelled, &l.used); err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	return lines, rows.Err()
}

func (p Profile) issuanceView(o order, history []checkout.Event) (map[string]any, error) {
	view := o.View(o.ID, o.OrderStatus, history)
	if o.OrderStatus != "issuing" && o.OrderStatus != "partial" && o.OrderStatus != "complete" && o.OrderStatus != "cancelling" && o.OrderStatus != "cancelled" {
		return view, nil
	}
	lines, err := p.issuedLines(o)
	if err != nil {
		return nil, err
	}
	byID := map[string]issuedLine{}

	var first, last time.Time
	for _, l := range lines {
		if len(byID) == 0 {
			history = append(history, checkout.Event{Status: "issuing", Time: l.created})
		}
		byID[l.id] = l
		if l.waiting.Valid {
			history = append(history, checkout.Event{Status: "waiting", ServiceID: l.id, Time: l.waiting.Time})
		}
		if l.cancelled.Valid && l.cancelled.Time.After(last) {
			last = l.cancelled.Time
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
	if len(byID) == 0 {
		return view, nil
	}
	if !first.IsZero() {
		history = append(history, checkout.Event{Status: "partial", Time: first})
	}
	if o.OrderStatus == "complete" {
		history = append(history, checkout.Event{Status: "complete", Time: last})
	}
	view["acceptedVersion"] = o.Trip.Quote.Version
	for _, item := range view["services"].([]map[string]any) {
		l, ok := byID[item["serviceId"].(string)]
		if !ok {
			return nil, model.ErrInvalidState
		}
		l.apply(item, o.Trip.ExpiresAt)
	}
	gate, err := p.startGate(o, lines)
	if err != nil {
		return nil, err
	}
	view["readiness"] = gate
	slices.SortStableFunc(history, func(a, b checkout.Event) int { return a.Time.Compare(b.Time) })
	view["history"] = history
	notes, err := notification.History(p.ctx, p.tx, o.OrderID, p.owner)
	if err != nil {
		return nil, err
	}
	view["notifications"] = notes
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
		for i, leg := range legs {
			leg["status"] = segment
			if segment == "issued" && i < l.used {
				leg["status"] = "used"
			}
		}
	}
}

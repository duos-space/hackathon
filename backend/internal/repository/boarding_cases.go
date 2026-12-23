package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/notification"
)

// При общем сбое первой в заказе может идти бронь отеля. Срок выбираем
// по всем неподтвержденным билетам, исключая уже использованные участки.
func boardingDeadline(trip model.Trip, check checkout.Inspection) (time.Time, bool) {
	now := check.CheckedAt.UTC()
	var deadline time.Time
	for id, c := range check.Services {
		if id == "hotel" || (c.Verification != "invalid" && c.Verification != "unknown") {
			continue
		}
		for i, leg := range trip.Segments {
			if i < len(c.UsedSegments) && c.UsedSegments[i] {
				continue
			}
			at := leg.Departure.UTC()
			switch {
			case trip.Access == "early" || trip.Access == "" && trip.EarlyDisclosure:
				at = checkout.EarlyRelease(at.Add(-30 * time.Minute))
			case trip.Access == "immediate":
				at = now
			}
			if deadline.IsZero() || at.Before(deadline) {
				deadline = at
			}
			break
		}
	}
	if deadline.IsZero() {
		// При проблеме только с проживанием сохраняем срок ближайшего рейса.
		for _, leg := range trip.Segments {
			if leg.Departure.After(now) {
				deadline = leg.Departure.UTC()
				break
			}
		}
	}
	if !deadline.After(now) {
		// DATETIME(6) требует deadline > occurred_at. Задача менеджеру
		// создается в той же транзакции, без ожидания следующего тика.
		return now.Add(time.Microsecond), true
	}
	return deadline, false
}

func (p Profile) recordInspection(o order, check checkout.Inspection) error {
	_, err := p.tx.ExecContext(p.ctx, `UPDATE boarding_checks SET checked_at=?,ready=?,generation=generation+1,
        next_check=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL 15 SECOND) WHERE order_id=?`, check.CheckedAt, check.Readiness.CanStart, o.OrderID)
	if err != nil {
		return err
	}
	event := notification.Event{OrderID: o.OrderID, RecipientID: p.owner, OccurredAt: check.CheckedAt}
	record := func(kind, key string) error {
		event.EventID = key
		event.Type = kind
		return notification.Record(p.ctx, p.tx, event)
	}
	for _, d := range check.Documents {
		if err = record("document", "document-"+d.ID); err != nil {
			return err
		}
	}
	if check.Readiness.Boarding != "closed" {
		game := check.Services["ticket-"+o.Trip.Slots[0].ID]
		if err = record("boarding", fmt.Sprintf("boarding-%d", game.Remote.Documents[0].Version)); err != nil {
			return err
		}
	}
	var key string
	var previous time.Time
	err = p.tx.QueryRowContext(p.ctx, "SELECT case_id,deadline FROM boarding_cases WHERE active_order=? FOR UPDATE", o.OrderID).Scan(&key, &previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if check.FailedService == "" {
		if key == "" {
			return nil
		}
		if _, err = p.tx.ExecContext(p.ctx, "UPDATE boarding_cases SET resolved_at=? WHERE case_id=?", check.CheckedAt, key); err != nil {
			return err
		}
		return notification.Resolve(p.ctx, p.tx, o.OrderID, p.owner, key+"-ticket")
	}
	deadline, immediate := boardingDeadline(o.Trip, check)
	if key != "" {
		if previous.Before(deadline) {
			deadline = previous
			immediate = !previous.After(check.CheckedAt)
		}
		_, err = p.tx.ExecContext(p.ctx, "UPDATE boarding_cases SET service_id=?,deadline=? WHERE case_id=?", check.FailedService, deadline, key)
		if err != nil || !immediate && deadline.Equal(previous) {
			return err
		}
		event.EventID, event.Deadline = key+"-ticket", deadline
		return notification.AdvanceTicketDeadline(p.ctx, p.tx, event, immediate)
	}
	key = newID()
	_, err = p.tx.ExecContext(p.ctx, `INSERT INTO boarding_cases(case_id,order_id,service_id,deadline,opened_at)
        VALUES(?,?,?,?,?)`, key, o.OrderID, check.FailedService, deadline, check.CheckedAt)
	if err != nil {
		return err
	}
	if err = record("support", key); err != nil {
		return err
	}
	event.Deadline = deadline
	event.Phone = o.DemoContact(p.owner)
	event.Verified = event.Phone != ""
	if err = record("ticket_problem", key+"-ticket"); err != nil || !immediate {
		return err
	}
	return notification.AdvanceTicketDeadline(p.ctx, p.tx, event, true)
}

func (p Profile) warnings(id string, view map[string]any) error {
	var key, service string
	err := p.tx.QueryRowContext(p.ctx, "SELECT case_id,service_id FROM boarding_cases WHERE active_order=?", id).Scan(&key, &service)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if key != "" {
		for _, item := range view["services"].([]map[string]any) {
			if item["serviceId"] == service {
				item["caseId"] = key
			}
		}
	}
	messages, err := notification.History(p.ctx, p.tx, id, p.owner)
	if err != nil {
		return err
	}
	view["notifications"] = messages
	return nil
}

func (a Accounts) BoardingCases(ctx context.Context, token [32]byte, cursor string) (model.Page[map[string]any], error) {
	page := model.Page[map[string]any]{Items: []map[string]any{}}
	err := a.WithStaffAccess(ctx, token, "view", func(tx *sql.Tx, s *model.AccountSession) error {
		p := Profile{owner: s.AccountID}
		after, err := p.after("boarding", cursor)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT case_id,order_id,service_id,deadline FROM boarding_cases
            WHERE resolved_at IS NULL AND case_id>? ORDER BY case_id LIMIT ?`, after, profilePageSize+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(page.Items) == profilePageSize {
				page.Next = p.cursor("boarding", page.Items[profilePageSize-1]["caseId"].(string))
				break
			}
			var key, id, service string
			var deadline time.Time
			if err = rows.Scan(&key, &id, &service, &deadline); err != nil {
				return err
			}
			page.Items = append(page.Items, map[string]any{"caseId": key, "orderId": id, "serviceId": service,
				"deadline": deadline, "status": "open", "attempts": []any{}, "replacements": []any{}})
		}
		return rows.Err()
	})
	return page, err
}

package repository

import (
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
// Время расписания в демо фиксировано. В реальную очередь переносим
// только остаток до срока, чтобы SMS можно было отправить сразу.
func boardingDeadline(trip model.Trip, check checkout.Inspection, observedAt time.Time) (time.Time, bool) {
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
		return observedAt.UTC().Add(time.Microsecond), true
	}
	return observedAt.UTC().Add(deadline.Sub(now)), false
}

func (p Profile) recordInspection(o order, check checkout.Inspection, observedAt time.Time) error {
	_, err := p.tx.ExecContext(p.ctx, `UPDATE boarding_checks SET checked_at=?,ready=?,generation=generation+1,
        next_check=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL 15 SECOND) WHERE order_id=?`, check.CheckedAt, check.Readiness.CanStart, o.OrderID)
	if err != nil {
		return err
	}
	event := notification.Event{OrderID: o.OrderID, RecipientID: p.owner, OccurredAt: observedAt}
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
		if _, err = p.tx.ExecContext(p.ctx, "UPDATE boarding_cases SET opened_at=LEAST(opened_at,?),resolved_at=? WHERE case_id=?", observedAt, observedAt, key); err != nil {
			return err
		}
		return notification.Resolve(p.ctx, p.tx, o.OrderID, p.owner, key+"-ticket")
	}
	deadline, immediate := boardingDeadline(o.Trip, check, observedAt)
	if key != "" {
		if previous.Before(deadline) {
			deadline = previous
			immediate = !previous.After(observedAt)
		}
		_, err = p.tx.ExecContext(p.ctx, "UPDATE boarding_cases SET service_id=?,deadline=?,opened_at=LEAST(opened_at,?) WHERE case_id=?", check.FailedService, deadline, observedAt, key)
		if err != nil || !immediate && deadline.Equal(previous) {
			return err
		}
		event.EventID, event.Deadline = key+"-ticket", deadline
		return notification.AdvanceTicketDeadline(p.ctx, p.tx, event, immediate)
	}
	key = newID()
	_, err = p.tx.ExecContext(p.ctx, `INSERT INTO boarding_cases(case_id,order_id,service_id,deadline,opened_at)
        VALUES(?,?,?,?,?)`, key, o.OrderID, check.FailedService, deadline, observedAt)
	if err != nil {
		return err
	}
	if err = record("support", key); err != nil {
		return err
	}
	event.Deadline = deadline
	event.Phone = o.Contact(p.owner)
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

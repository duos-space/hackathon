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
	err = p.tx.QueryRowContext(p.ctx, "SELECT case_id FROM boarding_cases WHERE active_order=? FOR UPDATE", o.OrderID).Scan(&key)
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
	if key != "" {
		_, err = p.tx.ExecContext(p.ctx, "UPDATE boarding_cases SET service_id=? WHERE case_id=?", check.FailedService, key)
		return err
	}
	key = newID()
	deadline := o.Trip.Segments[0].Departure.UTC()
	for _, leg := range o.Trip.Segments {
		if leg.Departure.After(check.CheckedAt) {
			deadline = leg.Departure.UTC()
			break
		}
	}
	if !deadline.After(check.CheckedAt) {
		deadline = check.CheckedAt.Add(time.Minute)
	}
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
	return record("ticket_problem", key+"-ticket")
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

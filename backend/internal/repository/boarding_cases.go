package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
)

func (p Profile) recordInspection(o order, check checkout.Inspection) error {
	_, err := p.tx.ExecContext(p.ctx, `UPDATE boarding_checks SET checked_at=?,ready=?,generation=generation+1,
        next_check=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL 15 SECOND) WHERE order_id=?`, check.CheckedAt, check.Readiness.CanStart, o.OrderID)
	if err != nil {
		return err
	}
	if check.FailedService == "" {
		_, err = p.tx.ExecContext(p.ctx, "UPDATE boarding_cases SET resolved_at=? WHERE active_order=?", check.CheckedAt, o.OrderID)
		return err
	}
	deadline := o.Trip.Segments[0].Departure.UTC()
	_, err = p.tx.ExecContext(p.ctx, `INSERT INTO boarding_cases(case_id,order_id,service_id,deadline,opened_at)
        VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE service_id=?`, newID(), o.OrderID, check.FailedService, deadline, check.CheckedAt, check.FailedService)
	return err
}

func (p Profile) warnings(id string, view map[string]any) error {
	rows, err := p.tx.QueryContext(p.ctx, "SELECT case_id,service_id,opened_at,resolved_at FROM boarding_cases WHERE order_id=? ORDER BY opened_at", id)
	if err != nil {
		return err
	}
	defer rows.Close()
	messages, _ := view["notifications"].([]map[string]any)
	for rows.Next() {
		var key, service string
		var opened time.Time
		var closed sql.NullTime
		if err = rows.Scan(&key, &service, &opened, &closed); err != nil {
			return err
		}
		messages = append(messages, map[string]any{"eventId": key, "occurredAt": opened, "kind": "support",
			"status": "Проверка документов не пройдена", "action": "Обращение у менеджера. Проверьте статус до отправления.",
			"urgent": true, "deliveries": []any{}})
		if !closed.Valid {
			for _, item := range view["services"].([]map[string]any) {
				if item["serviceId"] == service {
					item["caseId"] = key
				}
			}
		}
		if closed.Valid {
			messages = append(messages, map[string]any{"eventId": key + "-closed", "occurredAt": closed.Time, "kind": "support",
				"status": "Проверка завершена", "action": "Проверьте доступные документы", "urgent": false, "deliveries": []any{}})
		}
	}
	if len(messages) > 0 {
		view["notifications"] = messages
	}
	return rows.Err()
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

package repository

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

// Доступ к сети всегда между транзакциями. Поколение не дает запоздалому
// ответу заменить более свежую проверку, в том числе при обмене.
type probe struct {
	orderID, bookingID, route string
	generation, quoteVersion  uint64
	booking                   inventory.Booking
	unavailable               bool
}

func (p Profile) prepare(o order) (*probe, error) {
	q := &probe{orderID: o.OrderID, bookingID: o.BookingID, route: o.Trip.RouteID, quoteVersion: o.Trip.Quote.Version}
	err := p.tx.QueryRowContext(p.ctx, `SELECT generation FROM boarding_checks
        WHERE order_id=? AND quote_version=? FOR UPDATE`, o.OrderID, o.Trip.Quote.Version).Scan(&q.generation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return q, err
}

func (q *probe) matches(o order) bool {
	return q != nil && q.orderID == o.OrderID && q.bookingID == o.BookingID && q.route == o.Trip.RouteID && q.quoteVersion == o.Trip.Quote.Version
}

func (q *probe) lookup(ctx context.Context, supplier checkout.Supplier) {
	if supplier == nil {
		q.unavailable = true
		return
	}
	var err error
	q.booking, err = supplier.Lookup(ctx, q.route, q.bookingID)
	q.unavailable = err != nil
}

func (p Profile) inspect(o order, q *probe) (checkout.Inspection, error) {
	var empty checkout.Inspection
	current, err := p.prepare(o)
	if err != nil {
		return empty, err
	}
	if current == nil || !q.matches(o) || current.generation != q.generation {
		return empty, model.ErrRevisionConflict
	}
	observedAt := time.Now().UTC()
	now := p.games.now().UTC().Truncate(time.Microsecond)
	// Время расписания может быть зафиксировано для демо. Симулятор
	// ставит фактическую метку посадки, проверяем ее по реальным часам.
	remote := q.booking.VerifiedServices(o.Trip, o.BookingID, observedAt)
	if q.unavailable || o.Session.State.RouteID != o.Trip.RouteID {
		remote = nil
	}
	if err = checkTransport(p.ctx, p.tx, o.Trip); err != nil {
		if !errors.Is(err, model.ErrInvalidState) {
			return empty, err
		}
		remote = nil
	}
	local, err := p.serviceRecords(o)
	if err != nil {
		return empty, err
	}
	checks := map[string]checkout.Check{}
	var files []checkout.Document
	for _, line := range o.Trip.Quote.Lines {
		id := line.ServiceID
		record := local[id]
		s, found := remote[id]
		c := checkout.Check{Status: record.status, Verification: "pending"}
		switch record.status {
		case "cancelled", "used":
			err = p.revoke(o.OrderID, id, now)
		case "cancelling":
			// Пока отмена не подтверждена, оригинал закрыт, а сверку
			// выполняет обработчик отмены. Не создаем второе обращение.
		case "issued", "booked":
			c.Verification = "invalid"
			if q.unavailable {
				c.Verification = "unknown"
			}
			if id != "hotel" {
				c.UsedSegments = make([]bool, len(o.Trip.Segments))
				ok, err := p.matchUsage(o.OrderID, id, s, c.UsedSegments)
				if err != nil {
					return empty, err
				}
				if !ok {
					break
				}
			}
			if found && record.matches(o, id, s) {
				var docs []checkout.Document
				var valid bool
				docs, valid, err = p.saveOriginals(o, id, record, s, now)
				if valid {
					for i, leg := range s.Segments {
						if leg.Status == "used" {
							c.UsedSegments[i] = true
							if _, err = p.tx.ExecContext(p.ctx, `UPDATE ticket_segments SET status='used'
                                WHERE order_id=? AND service_id=? AND segment_id=? AND status<>'used'`, o.OrderID, id, leg.ID); err != nil {
								return empty, err
							}
						}
					}
					if s.Status == "used" {
						if _, err = p.tx.ExecContext(p.ctx, "UPDATE services SET status='used' WHERE order_id=? AND service_id=?", o.OrderID, id); err != nil {
							return empty, err
						}
						c.Status, c.Verification = "used", "pending"
						err = p.revoke(o.OrderID, id, now)
						break
					}
					c.Verification = "valid"
					c.Remote = s
					files = append(files, docs...)
				}
			}
		case "waiting", "issuing", "reserved", "draft":
		default:
			c.Verification = "invalid"
		}
		if err != nil {
			return empty, err
		}
		checks[id] = c
	}
	result := o.Inspect(checks, o.Session.State.Stage, o.OrderStatus, now)
	if len(local) != len(checks) {
		result.Readiness.CanStart = false
		if !slices.Contains(result.Readiness.Reasons, "verification_failed") {
			result.Readiness.Reasons = append(result.Readiness.Reasons, "verification_failed")
		}
		result.FailedService = "ticket-" + o.Trip.Slots[0].ID
	}
	if result.Readiness.CanStart {
		paid, err := p.issuedAndPaid(o)
		if err != nil {
			return empty, err
		}
		if !paid {
			result.Readiness.CanStart = false
			result.Readiness.Reasons = append(result.Readiness.Reasons, "verification_failed")
		}
	}
	result.Documents = append(result.Documents, files...)
	if err = p.recordInspection(o, result, observedAt.Truncate(time.Microsecond)); err != nil {
		return empty, err
	}
	return result, nil
}

type serviceRecord struct {
	status, number, slot, carrier, property, first, last string
}

func (p Profile) serviceRecords(o order) (map[string]serviceRecord, error) {
	rows, err := p.tx.QueryContext(p.ctx, `SELECT s.service_id,s.status,COALESCE(t.ticket_number,h.booking_number,''),
        COALESCE(t.slot_id,''),COALESCE(t.carrier,''),COALESCE(h.property_name,''),
        COALESCE(DATE_FORMAT(h.check_in,'%Y-%m-%d'),''),COALESCE(DATE_FORMAT(h.check_out,'%Y-%m-%d'),'')
        FROM services s LEFT JOIN tickets t USING(order_id,service_id)
        LEFT JOIN hotel_stays h USING(order_id,service_id) WHERE s.order_id=? FOR UPDATE`, o.OrderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	local := map[string]serviceRecord{}
	for rows.Next() {
		var id string
		var v serviceRecord
		if err = rows.Scan(&id, &v.status, &v.number, &v.slot, &v.carrier, &v.property, &v.first, &v.last); err != nil {
			return nil, err
		}
		local[id] = v
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// Проверяем зафиксированное согласие именно на пассажира билета,
	// независимо от последующего редактирования профиля.
	for _, slot := range o.Trip.Slots {
		id := "ticket-" + slot.ID
		i := slices.IndexFunc(o.Consents, func(c checkout.ConsentRecord) bool { return c.PassengerID == slot.ID })
		valid := false
		if i >= 0 {
			c := o.Consents[i]
			if c.GrantedBy == p.owner && !c.GrantedAt.IsZero() {
				err = p.tx.QueryRowContext(p.ctx, `SELECT 1 FROM passengers WHERE order_id=? AND passenger_id=? AND slot_id=?
                    AND traveller_id=? AND demo_profile_id=? FOR SHARE`, o.OrderID, c.PassengerID, slot.ID, c.TravellerID, c.DemoProfileID).Scan(&valid)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
			}
		}
		if !valid {
			for _, key := range []string{id, "hotel"} {
				r := local[key]
				r.number = ""
				local[key] = r
			}
		}
	}
	return local, nil
}

func (r serviceRecord) matches(o order, id string, s inventory.ReservedService) bool {
	// Поставщик подтверждает использование последнего участка или проживания.
	used := s.Status == "used" && (id == "hotel" && r.status == "booked" || id != "hotel" && r.status == "issued")
	if r.number == "" || r.status != s.Status && !used {
		return false
	}
	if id == "hotel" {
		nights := o.Trip.Nights
		last, err := time.Parse(time.DateOnly, nights[len(nights)-1].Date)
		return err == nil && r.number == s.Number && r.property == s.Property && r.first == nights[0].Date && r.last == last.AddDate(0, 0, 1).Format(time.DateOnly)
	}
	return "ticket-"+r.slot == id && r.carrier == s.Carrier
}

// Уже использованный участок нельзя заново открыть запоздалым ответом
// или обменом билета. Выписка может оставить исходный статус draft.
func (p Profile) matchUsage(orderID, serviceID string, s inventory.ReservedService, used []bool) (bool, error) {
	rows, err := p.tx.QueryContext(p.ctx, `SELECT position,status FROM ticket_segments
        WHERE order_id=? AND service_id=? ORDER BY position FOR UPDATE`, orderID, serviceID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	// Вычитываем все локальные статусы даже без ответа поставщика.
	// Запрет отката не должен скрывать историю использованных участков.
	count := 0
	valid := len(s.Segments) == len(used)
	for rows.Next() {
		var pos int
		var status string
		if err = rows.Scan(&pos, &status); err != nil {
			return false, err
		}
		count++
		if pos != count || pos > len(used) {
			valid = false
			continue
		}
		switch status {
		case "used":
			used[pos-1] = true
			valid = valid && s.Segments[pos-1].Status == "used"
		case "draft", "reserved", "issued":
		default:
			valid = false
		}
	}
	return valid && count == len(used), rows.Err()
}

func (p Profile) revoke(orderID, serviceID string, now time.Time) error {
	_, err := p.tx.ExecContext(p.ctx, "UPDATE boarding_documents SET revoked_at=? WHERE order_id=? AND service_id=? AND revoked_at IS NULL", now, orderID, serviceID)
	return err
}

func (p Profile) saveOriginals(o order, id string, r serviceRecord, s inventory.ReservedService, now time.Time) ([]checkout.Document, bool, error) {
	version := s.Documents[0].Version
	var latest int
	err := p.tx.QueryRowContext(p.ctx, "SELECT COALESCE(MAX(version),0) FROM boarding_documents WHERE order_id=? AND service_id=? FOR UPDATE", o.OrderID, id).Scan(&latest)
	if err != nil {
		return nil, false, err
	}
	if version < latest {
		return nil, false, nil
	}
	if r.number != s.Number {
		// После восстановления выписки локальный номер уже может быть
		// обмененным, хотя оригиналы еще ни разу не загружались.
		previous := inventory.TicketVersion(o.Trip.RouteID, o.BookingID, s.ID, r.number)
		if id == "hotel" || previous == 0 || version <= previous || latest != 0 && previous != latest {
			return nil, false, nil
		}
		if _, err = p.tx.ExecContext(p.ctx, "UPDATE tickets SET ticket_number=? WHERE order_id=? AND service_id=?", s.Number, o.OrderID, id); err != nil {
			return nil, false, err
		}
	}
	if version > latest && latest > 0 {
		if err = p.revoke(o.OrderID, id, now); err != nil {
			return nil, false, err
		}
	}
	var files []checkout.Document
	for _, d := range s.Documents {
		key := newID()
		if latest == version {
			err = p.tx.QueryRowContext(p.ctx, `SELECT document_id FROM boarding_documents WHERE order_id=? AND service_id=? AND kind=?
                AND version=? AND revoked_at IS NULL AND original=? FOR UPDATE`, o.OrderID, id, d.Kind, d.Version, []byte(d.Content)).Scan(&key)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, false, nil
			}
		} else {
			_, err = p.tx.ExecContext(p.ctx, `INSERT INTO boarding_documents(order_id,service_id,document_id,kind,version,original)
                VALUES(?,?,?,?,?,?)`, o.OrderID, id, key, d.Kind, d.Version, []byte(d.Content))
		}
		if err != nil {
			return nil, false, err
		}
		passenger := r.slot
		if id == "hotel" {
			passenger = o.Trip.Slots[0].ID
		}
		if checkout.Available(s, d.Kind, now) {
			files = append(files, checkout.Document{ID: key, ServiceID: id, PassengerID: passenger, Kind: d.Kind, Version: version, Content: d.Content, CheckedAt: now})
		}
	}
	return files, true, nil
}

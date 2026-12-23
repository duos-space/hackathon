package repository

import (
	"context"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

// В JSON попадает только результат. Для сверки после завершения транзакции
// нужны исходная бронь и номера оставшихся активных услуг.
type boardingGate struct {
	CanStart bool     `json:"canStart"`
	Boarding string   `json:"boarding"`
	Reasons  []string `json:"reasons"`
	ready    bool
	trip     model.Trip
	booking  string
	numbers  map[string]string
}

func (p Profile) startGate(o order, lines []issuedLine) (*boardingGate, error) {
	g := &boardingGate{Boarding: "closed", Reasons: []string{"service_pending"}}
	if o.Session.State.Stage != "revealed" {
		g.Reasons = []string{"already_started"}
		return g, nil
	}
	t := o.Trip
	game := "ticket-" + t.Slots[0].ID
	rail := -1
	for i, leg := range t.Segments {
		if leg.Kind == "rail" {
			rail = i
			break
		}
	}
	pending := false
	g.numbers = map[string]string{}
	for _, l := range lines {
		if l.id == game && (l.status == "cancelled" || l.status == "used" || l.status == "cancelling" || l.used > rail) {
			g.Reasons = []string{"game_ticket_invalid"}
			return g, nil
		}
		if l.status == "cancelled" || l.status == "used" {
			continue
		}
		if l.phase == "done" && l.confirmed.Valid && l.number != "" && (l.status == "issued" || l.status == "booked") {
			g.numbers[l.id] = l.number
		} else {
			pending = true
		}
	}
	if pending || o.OrderStatus != "complete" || len(lines) != len(t.Quote.Lines) || g.numbers[game] == "" {
		return g, nil
	}
	g.Reasons = []string{"verification_failed"}
	// Полный возврат за платные строки не аннулирует бесплатный билет.
	free := true
	for _, line := range t.Quote.Lines {
		if g.numbers[line.ServiceID] != "" && line.TotalKopecks != 0 {
			free = false
			break
		}
	}
	var paid bool
	err := p.tx.QueryRowContext(p.ctx, `SELECT EXISTS(SELECT 1 FROM payments
 WHERE order_id=? AND quote_version=? AND amount_kopecks=? AND verified_at IS NOT NULL
 AND provider_id<>'' AND (status IN ('confirmed','refund_pending','partially_refunded') OR (status='refunded' AND ?)) FOR SHARE)`,
		o.OrderID, t.Quote.Version, t.Quote.TotalKopecks, free).Scan(&paid)
	if err != nil {
		return nil, err
	}
	if paid && o.BookingID != "" {
		g.ready = true
		g.trip = t
		g.booking = o.BookingID
	}
	return g, nil
}

func (s Sessions) now() time.Time {
	if s.BoardingTime != nil {
		return s.BoardingTime()
	}
	return time.Now()
}

func (s Sessions) lookupBoarding(ctx context.Context, g *boardingGate) inventory.Booking {
	if s.Supplier != nil {
		b, err := s.Supplier.Lookup(ctx, g.trip.RouteID, g.booking)
		if err == nil {
			return b
		}
	}
	return inventory.Booking{}
}

func (g *boardingGate) inspect(b inventory.Booking, now time.Time) {
	if !g.ready {
		return
	}
	mode, reason := b.Boarding(g.trip, g.booking, g.numbers, now)
	g.Boarding = mode
	if reason != "" {
		g.Reasons = []string{reason}
		return
	}
	g.Reasons = []string{}
	g.CanStart = true
}

// Завершаем чтение после фиксации команды, в том числе при повторе.
func (s Sessions) CheckBoarding(ctx context.Context, result any) {
	view, ok := result.(map[string]any)
	if !ok {
		return
	}
	if g, ok := view["readiness"].(*boardingGate); ok && g.ready {
		b := s.lookupBoarding(ctx, g)
		g.inspect(b, s.now())
	}
}

package inventory

import (
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// Boarding проверяет действующие услуги именно этой версии брони.
// Участки до игрового поезда могут быть уже использованы.
func (b Booking) Boarding(t model.Trip, booking string, numbers map[string]string, now time.Time) (string, string) {
	ids, err := supplierPassengers(t.Slots)
	if err != nil || !b.Demo || b.ID != booking || b.RouteID != t.RouteID || b.Version != t.SupplierVersion ||
		!b.ExpiresAt.Truncate(time.Microsecond).Equal(t.ExpiresAt.Truncate(time.Microsecond)) {
		return "closed", "verification_failed"
	}
	game := "ticket-" + t.Slots[0].ID
	rail := slices.IndexFunc(t.Segments, func(l model.Segment) bool { return l.Kind == "rail" })
	if rail < 0 || numbers[game] == "" {
		return "closed", "game_ticket_invalid"
	}
	mode, reason := "closed", "boarding_closed"
	seen := map[string]bool{}
	for _, s := range b.Services {
		id, slot := "hotel", ""
		if s.ID != "hotel" {
			i := slices.Index(ids, s.Passenger)
			if i < 0 || s.ID != "ticket-"+s.Passenger {
				return "closed", "verification_failed"
			}
			slot = t.Slots[i].ID
			id = "ticket-" + slot
		}
		if numbers[id] == "" {
			continue
		}
		if seen[id] || s.Number != numbers[id] {
			return "closed", "verification_failed"
		}
		seen[id] = true
		if id == "hotel" {
			if s.Status != "booked" || s.checkHotel(t, ids) != nil {
				return "closed", "verification_failed"
			}
			continue
		}
		if s.Status != "issued" || s.checkRoute(t, slot) != nil {
			return "closed", "verification_failed"
		}
		remaining := false
		for _, leg := range s.Segments {
			switch leg.Status {
			case "used":
				if remaining {
					return "closed", "verification_failed"
				}
			case "issued":
				remaining = true
			default:
				return "closed", "verification_failed"
			}
		}
		if id != game {
			continue
		}
		leg := s.Segments[rail]
		if leg.Status != "issued" {
			return "closed", "game_ticket_invalid"
		}
		switch {
		case leg.BoardingAt != nil && !leg.BoardingAt.IsZero() && !leg.BoardingAt.After(now):
			mode, reason = "event", ""
		case !now.Before(leg.Departure.Add(-20 * time.Minute)):
			mode, reason = "schedule", ""
		}
	}
	if len(seen) != len(numbers) {
		return "closed", "verification_failed"
	}
	return mode, reason
}

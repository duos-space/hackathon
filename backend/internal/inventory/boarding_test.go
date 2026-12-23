package inventory

import (
	"testing"
	"time"
)

func TestBoarding(t *testing.T) {
	trip, b := demoReservation(t, "rail-south")
	trip.ExpiresAt = b.ExpiresAt
	ticket := &b.Services[0]
	ticket.Status, ticket.Number = "issued", "DEMO-1"
	numbers := map[string]string{"ticket-slot-1": ticket.Number}
	for i := range ticket.Segments {
		ticket.Segments[i].Status = "issued"
	}
	leg := &ticket.Segments[0]
	at := leg.Departure.Add(-20 * time.Minute)
	check := func(now time.Time, mode, reason string) {
		t.Helper()
		if m, r := b.Boarding(trip, b.ID, numbers, now); m != mode || r != reason {
			t.Fatalf("получено %s %s, ожидалось %s %s", m, r, mode, reason)
		}
	}
	before := at.Add(-time.Second)
	check(before, "closed", "boarding_closed")
	check(at, "schedule", "")
	leg.BoardingAt = &at
	check(before, "closed", "boarding_closed")
	check(at, "event", "")
	leg.Status = "used"
	check(at, "closed", "game_ticket_invalid")
	leg.Status = "issued"
	numbers["ticket-slot-3"] = "DEMO-3"
	check(at, "closed", "verification_failed")
	delete(numbers, "ticket-slot-3")
	leg.Seat = "чужое место"
	check(at, "closed", "verification_failed")
}

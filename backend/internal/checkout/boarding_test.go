package checkout

import (
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/pricing"
)

func TestBoardingAndDisclosure(t *testing.T) {
	dep := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	need := dep.Add(-30 * time.Minute)
	leg := inventory.ReservedSegment{Leg: inventory.Leg{Kind: "rail", Departure: dep}, Status: "issued"}
	ticket := inventory.ReservedService{Access: "boarding", Segments: []inventory.ReservedSegment{leg, leg}}
	order := Snapshot{Trip: model.Trip{Slots: []model.Slot{{ID: "slot-1"}}, Segments: []model.Segment{{Kind: "rail"}, {Kind: "rail"}},
		Quote: pricing.Quote{Lines: []pricing.Line{{ServiceID: "ticket-slot-1"}, {ServiceID: "hotel"}}}}}
	inspect := func(now time.Time, hotel string) Readiness {
		return order.Inspect(map[string]Check{"ticket-slot-1": {Status: "issued", Verification: "valid", Remote: ticket},
			"hotel": {Status: hotel, Verification: "valid"}}, "revealed", "complete", now).Readiness
	}
	board := dep.Add(-20 * time.Minute)
	before := board.Add(-time.Nanosecond)
	if !Available(ticket, "admission", before) || Available(ticket, "receipt", before) || inspect(before, "booked").CanStart {
		t.Fatal("до посадки доступен только допуск")
	}
	if r := inspect(board, "cancelled"); !r.CanStart || r.Boarding != "schedule" || !Available(ticket, "receipt", board) {
		t.Fatal(r)
	}
	ticket.Access = "early"
	ticket.RequiredAt = &need
	release := need.Add(-10 * time.Minute)
	if Available(ticket, "receipt", release.Add(-time.Nanosecond)) || !Available(ticket, "receipt", release) || inspect(release, "booked").CanStart {
		t.Fatal("нарушен срок ранней выдачи")
	}
	ticket.RequiredAt = nil
	if !Available(ticket, "receipt", release.Add(-time.Hour)) {
		t.Fatal("неизвестный срок")
	}
	ticket.Access = "immediate"
	if !Available(ticket, "receipt", release.Add(-time.Hour)) || inspect(before, "booked").CanStart {
		t.Fatal("ранняя выдача разрешила старт")
	}
	ticket.Segments[0].BoardingAt = &release
	if r := inspect(release, "booked"); !r.CanStart || r.Boarding != "event" {
		t.Fatal(r)
	}
	for _, status := range []string{"cancelling", "issuing", "waiting", "draft", "reserved"} {
		if inspect(release, status).CanStart {
			t.Fatal(status)
		}
	}
	ticket.Segments[0].Status = "used"
	if inspect(board, "booked").CanStart {
		t.Fatal("обратный участок разрешил старт")
	}
}

func TestInspectionPreservesRefundBalance(t *testing.T) {
	view := map[string]any{
		"payment": object{"status": "partially_refunded"}, "services": []object{},
		"quote": Quote{Quote: pricing.Quote{Version: 4, TotalKopecks: 9000}}, "acceptedVersion": uint64(3),
		"paidKopecks": int64(8000), "refundedKopecks": int64(2500), "balanceKopecks": int64(5500),
	}
	Inspection{}.Apply(view)
	if view["acceptedVersion"] != uint64(3) || view["paidKopecks"] != int64(8000) || view["balanceKopecks"] != int64(5500) {
		t.Fatal("сверка билетов изменила расчет платежа")
	}
}

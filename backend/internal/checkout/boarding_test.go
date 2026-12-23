package checkout

import (
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/pricing"
)

func TestBoardingAndDisclosure(t *testing.T) {
	msk := time.FixedZone("MSK", 3*60*60)
	dep := time.Date(2026, 12, 24, 8, 0, 0, 0, msk)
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
	// Метка симулятора уже проверена по реальным часам. Во время показа
	// она позже времени, на котором остановили расписание.
	event := time.Date(2026, 12, 24, 14, 0, 0, 0, msk)
	ticket.Segments[0].BoardingAt = &event
	for _, schedule := range []time.Time{before, board} {
		if r := inspect(schedule, "cancelled"); !r.CanStart || r.Boarding != "event" || !Available(ticket, "receipt", schedule) {
			t.Fatal("событие при фиксированном расписании", schedule, r)
		}
	}
	ticket.Segments[0].BoardingAt = nil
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
	if r := order.Inspect(map[string]Check{"ticket-slot-1": {Status: "issued", Verification: "valid", Remote: ticket}}, "revealed", "complete", board).Readiness; r.CanStart {
		t.Fatal("нельзя начать поездку при пропущенной услуге")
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

func TestInspectionPreservesRefundAndCancellation(t *testing.T) {
	for _, tc := range []struct{ status, reservation, verification string }{
		{"cancelling", "releasing", "pending"},
		{"cancelled", "released", "invalid"},
		{"waiting", "held", "unknown"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			hotel := object{"serviceId": "hotel", "details": object{}, "reservation": object{"status": "held"}, "verification": "unknown"}
			view := object{"quote": Quote{Quote: pricing.Quote{Version: 2, TotalKopecks: 10001}},
				"paidKopecks": int64(10001), "refundedKopecks": int64(3999), "balanceKopecks": int64(6002), "services": []object{hotel}}
			inspection := Inspection{Services: map[string]Check{"hotel": {Status: tc.status, Verification: "pending"}}}
			inspection.Apply(view)
			if view["paidKopecks"] != int64(10001) || view["refundedKopecks"] != int64(3999) || view["balanceKopecks"] != int64(6002) {
				t.Fatal("сверка изменила сумму оплаты или возврата")
			}
			if hotel["reservation"].(object)["status"] != tc.reservation || hotel["verification"] != tc.verification {
				t.Fatal("сверка изменила состояние услуги", hotel)
			}
		})
	}
}

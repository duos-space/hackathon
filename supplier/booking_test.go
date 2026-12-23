package supplier

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func group(version uint64) Command {
	return Command{Action: "reserve", Version: version, Passengers: []string{"a1", "a2", "a3"}, Hotel: true}
}

func TestSeparateServices(t *testing.T) {
	now := time.Now().UTC()
	inv := inventory(Route{ID: "rail-south", Access: "boarding", Version: 1})
	b, err := inv.reserve("test", group(1), now)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(action, id, leg string, want error) {
		t.Helper()
		if got := b.apply(Command{Action: action, ServiceID: id, SegmentID: leg}, now, b.Version); got != want {
			t.Fatalf("%s %s %s: got %v, want %v", action, id, leg, got, want)
		}
	}
	apply("board", "ticket-a1", "leg-1", errState)
	apply("issue", "ticket-a1", "", nil)
	apply("issue", "ticket-a1", "", errState)
	apply("remind", "ticket-a1", "", errState)
	ticket := &b.Services[0]
	if len(ticket.Documents) != 2 || ticket.Documents[1].Kind != "admission" {
		t.Fatal("нет допуска")
	}
	receipt := ticket.Documents[0]
	apply("board", "ticket-a1", "leg-2", errState)
	apply("use", "ticket-a1", "leg-1", errState)
	apply("board", "ticket-a1", "leg-1", nil)
	apply("use", "ticket-a1", "leg-1", nil)
	apply("cancel", "ticket-a1", "", errState)
	if ticket.Status != "issued" || ticket.Segments[1].Status != "issued" {
		t.Fatal("потерян обратный сегмент")
	}
	apply("board", "ticket-a1", "leg-2", nil)
	apply("use", "ticket-a1", "leg-2", nil)
	if ticket.Status != "used" || ticket.Documents[0] != receipt {
		t.Fatal("ошибка использования билета")
	}
	apply("issue", "hotel", "", nil)
	if b.Services[3].Documents[0].Kind != "voucher" {
		t.Fatal("нет ваучера")
	}
	apply("use", "hotel", "", nil)
	apply("cancel", "hotel", "", errState)
	apply("cancel", "ticket-a2", "", nil)
	apply("issue", "ticket-a2", "", errState)
	b.expire(b.ExpiresAt.Add(-time.Nanosecond))
	if b.Services[2].Status != "reserved" {
		t.Fatal("досрочное истечение")
	}
	b.expire(b.ExpiresAt)
	apply("issue", "ticket-a3", "", errState)
	if b.Services[2].Status != "expired" || b.Services[1].Status != "cancelled" {
		t.Fatal("срок брони")
	}
	inv.subtract(b)
	if len(inv.Segments[0].Adult) != 1 || len(inv.Segments[1].Child) != 1 || inv.Nights[0].Available {
		t.Fatal("неверный остаток")
	}
}

func TestRejectedBeforeStorage(t *testing.T) {
	h := Handler(nil, "demo", "operator")
	for _, body := range []string{
		`{}`, `{} {}`, strings.Repeat(" ", 4096) + `{}`,
		`{"action":"reserve","version":1,"passengers":["a1","a1"]}`,
		`{"action":"reserve","version":1,"passengers":["a3"]}`,
		`{"action":"reserve","version":1,"passengers":["a1","real"]}`,
		`{"action":"reserve","version":1,"passengers":["a1"],"passport":"no"}`,
		`{"action":"issue","bookingId":"b","serviceId":"hotel","segmentId":"leg-1"}`,
		`{"action":"board","bookingId":"b","serviceId":"hotel"}`,
	} {
		r := httptest.NewRequest("POST", "/v1/routes/rail-north/operations/k", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer demo")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status %d", w.Code)
		}
	}
	r := httptest.NewRequest("GET", "/v1/routes/rail-north", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	r = httptest.NewRequestWithContext(ctx, "POST", "/v1/routes/rail-north/operations/k", strings.NewReader(`{"action":"issue","bookingId":"b","serviceId":"hotel"}`))
	r.Header.Set("Authorization", "Bearer operator")
	r.Header.Set("X-Demo-Fault", "delay")
	h.ServeHTTP(httptest.NewRecorder(), r)
}

func TestIssueAfterFirstCancellation(t *testing.T) {
	now := time.Now()
	b, err := inventory(Route{Version: 1}).reserve("test", group(1), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []Command{
		{Action: "issue", ServiceID: "hotel"},
		{Action: "cancel", ServiceID: "hotel"},
		{Action: "issue", ServiceID: "ticket-a1"},
	} {
		if err := b.apply(c, now, b.Version); err != nil {
			t.Fatal(err)
		}
	}
	if b.Services[0].Status != "issued" || b.Services[3].Status != "cancelled" {
		t.Fatal("заблокирована раздельная выписка")
	}
}

package supplier

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func group(version uint64) Command {
	return Command{Action: "reserve", Version: version, Passengers: []string{"a1", "a2", "a3"}, Hotel: true}
}

func TestDemoSchedule(t *testing.T) {
	moscow := time.FixedZone("Europe/Moscow", 3*3600)
	pitch := time.Date(2026, 12, 24, 14, 0, 0, 0, moscow)
	results := time.Date(2026, 12, 25, 17, 0, 0, 0, moscow)
	offers := demoOffers(t)
	if len(offers) != 3 {
		t.Fatal("нужны три демомаршрута")
	}
	for id, offer := range offers {
		t.Run(id, func(t *testing.T) {
			inv := inventory(Route{ID: id, Access: "boarding", Version: 3})
			// Билеты предыдущего показа с теми же ID сегментов относятся к другим рейсам.
			old, err := inv.reserve("old", group(inv.Version), pitch)
			if err != nil {
				t.Fatal(err)
			}
			for i := range old.Services {
				for j := range old.Services[i].Segments {
					leg := &old.Services[i].Segments[j]
					leg.Departure = leg.Departure.AddDate(0, 0, -2)
				}
				old.Services[i].Nights = nil
			}
			inv.subtract(old)
			b, err := inv.reserve("show", group(inv.Version), pitch)
			if err != nil {
				t.Fatal(err)
			}
			legs := b.Services[0].Segments
			if !legs[0].Departure.After(results) || legs[0].Departure.Format(time.DateOnly) != offer.DateFrom ||
				legs[1].Departure.Format(time.DateOnly) != offer.DateTo {
				t.Fatal("поездка должна соответствовать каталогу и начинаться после оценки")
			}
			for _, s := range b.Services {
				if err := b.apply(Command{Action: "issue", ServiceID: s.ID}, pitch, inv.Version); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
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
		`{"action":"exchange","bookingId":"b","serviceId":"hotel"}`,
		`{"action":"exchange","bookingId":"b","serviceId":"ticket-a1","segmentId":"leg-1"}`,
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

func TestPaidCancellation(t *testing.T) {
	now := time.Now()
	b, err := inventory(Route{Version: 3}).reserve("payment", group(3), now)
	if err != nil {
		t.Fatal(err)
	}
	cancel := Command{Action: "cancelPaid", BookingID: b.ID, ServiceID: "hotel"}
	if cancel.valid() {
		t.Fatal("принята отмена без версии")
	}
	cancel.Version = 2
	if err := b.apply(cancel, now, b.Version); err != errChanged {
		t.Fatal("отмена по другой версии", err)
	}
	cancel.Version = b.Version
	if !cancel.valid() {
		t.Fatal("отклонена корректная команда")
	}
	if err := b.apply(cancel, now, b.Version); err != nil {
		t.Fatal(err)
	}
	issue := Command{Action: "issue", BookingID: b.ID, ServiceID: "ticket-a1"}
	if err := b.apply(issue, now, b.Version+1); err != errChanged {
		t.Fatal("первая выписка по устаревшей версии", err)
	}
	if err := b.apply(issue, now, b.Version); err != nil {
		t.Fatal("заблокирован соседний билет", err)
	}
	if err := b.apply(Command{Action: "exchange", ServiceID: issue.ServiceID}, now, b.Version); err != nil {
		t.Fatal("обмен до отмены", err)
	}
	cancel.ServiceID = issue.ServiceID
	if err := b.apply(cancel, now, b.Version+1); err != nil {
		t.Fatal("недоступна отмена выписанного билета", err)
	}
	if len(b.Services[0].Documents) != 0 || b.Services[0].Status != "cancelled" ||
		b.Services[1].Status != "reserved" || b.Services[3].Status != "cancelled" {
		t.Fatal("ошибка отзыва документов или отменена соседняя бронь")
	}
	if err := b.apply(issue, now, b.Version); err != errState {
		t.Fatal("повторная выписка после отмены", err)
	}
	if err := b.apply(Command{Action: "exchange", ServiceID: issue.ServiceID}, now, b.Version); err != errState {
		t.Fatal("обмен после отмены", err)
	}
}

func TestExchangeKeepsUsedSegments(t *testing.T) {
	now := time.Now().UTC()
	b, err := inventory(Route{ID: "rail-south", Access: "boarding", Version: 1}).reserve("test", group(1), now)
	if err != nil {
		t.Fatal(err)
	}
	ticket := &b.Services[0]
	apply := func(action, leg string, want error) {
		t.Helper()
		cmd := Command{Action: action, BookingID: b.ID, ServiceID: ticket.ID, SegmentID: leg}
		if !cmd.valid() {
			t.Fatalf("недопустимая команда %s", action)
		}
		if got := b.apply(cmd, now, b.Version); got != want {
			t.Fatalf("%s %s: got %v, want %v", action, leg, got, want)
		}
	}
	apply("exchange", "", errState)
	apply("issue", "", nil)
	original := ticket.Number
	apply("board", "leg-1", nil)
	apply("use", "leg-1", nil)
	used := ticket.Segments[0]
	apply("board", "leg-2", nil)
	apply("exchange", "", nil)
	if b.Version != 1 || ticket.Number != original+"-v2" || ticket.Status != "issued" ||
		ticket.Segments[0] != used || ticket.Segments[1].Status != "issued" || ticket.Segments[1].BoardingAt != nil {
		t.Fatal("ошибка обмена после использования первого сегмента")
	}
	if len(ticket.Documents) != 2 {
		t.Fatal("неверный комплект документов")
	}
	receipt, admission := ticket.Documents[0], ticket.Documents[1]
	if receipt.Version != 2 || receipt.Kind != "receipt" || receipt.ID != ticket.Number+"-receipt" ||
		admission != (Document{ticket.Number + "-admission", "admission", 2, "ДЕМО. Допуск " + ticket.Number}) {
		t.Fatal("остались реквизиты старого билета")
	}
	snapshot := *ticket
	snapshot.Documents = nil
	data, err := json.Marshal(snapshot)
	if err != nil || receipt.Content != "ДЕМО\n"+string(data) {
		t.Fatal("квитанция не соответствует обмену")
	}
	cancel := Command{Action: "cancelPaid", BookingID: b.ID, ServiceID: ticket.ID, Version: b.Version}
	if err := b.apply(cancel, now, b.Version); err != errState || ticket.Segments[0] != used || len(ticket.Documents) != 2 {
		t.Fatal("отмена частично использованного билета после обмена", err)
	}
	apply("use", "leg-2", errState)
	apply("exchange", "", nil)
	if ticket.Number != original+"-v3" || ticket.Documents[0].Version != 3 {
		t.Fatal("ошибка повторного обмена")
	}
	apply("board", "leg-2", nil)
	apply("use", "leg-2", nil)
	apply("exchange", "", errState)
}

func TestExchangeBeforeBoarding(t *testing.T) {
	now := time.Now().UTC()
	b, err := inventory(Route{ID: "rail-north", Access: "early", Version: 1}).reserve("test", group(1), now)
	if err != nil {
		t.Fatal(err)
	}
	before, err := json.Marshal(b.Services[1:])
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"issue", "exchange", "cancel"} {
		if err = b.apply(Command{Action: action, ServiceID: "ticket-a1"}, now, b.Version); err != nil {
			t.Fatal(err)
		}
		if action == "exchange" && (len(b.Services[0].Documents) != 1 || b.Services[0].Documents[0].Version != 2) {
			t.Fatal("нет новой квитанции")
		}
	}
	if err = b.apply(Command{Action: "exchange", ServiceID: "ticket-a1"}, now, b.Version); err != errState || len(b.Services[0].Documents) != 0 {
		t.Fatal("обмен отмененного билета")
	}
	after, err := json.Marshal(b.Services[1:])
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("изменение соседней услуги")
	}
}

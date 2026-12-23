package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

// Продолжение TestMySQLCheckout после подтверждения оплаты. Имитируем
// только результат раздельной выписки, без внешних вызовов и списаний.
func checkBoarding(t *testing.T, db *sql.DB, c repository.Checkout, h *testHolds, id string, request func(string, string, string, string, int, any), now *time.Time) {
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	path := "/orders/" + id
	start := func(code int) {
		t.Helper()
		var view service.View
		request("POST", "/adventure/start", `{"revision":5}`, "", code, &view)
		if code == 200 && (view.Stage != "travelling" || view.Position != 0 || view.Revision != 6) {
			t.Fatal("неверная позиция старта")
		}
	}
	start(409)
	issue := func(i, version int) {
		s := &h.Services[i]
		s.Number = inventory.TicketNumber(h.RouteID, h.ID, s.ID, version)
		s.Status = "issued"
		kind := "receipt"
		if s.ID == "hotel" {
			s.Status = "booked"
			kind = "voucher"
		}
		for j := range s.Segments {
			s.Segments[j].Status = "issued"
			s.Segments[j].BoardingAt = nil
		}
		s.Documents = nil
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		s.Documents = []inventory.ServiceDocument{{ID: s.Number + "-" + kind, Kind: kind, Version: version, Content: "ДЕМО\n" + string(data)}}
		if s.Access == "boarding" {
			s.Documents = append(s.Documents, inventory.ServiceDocument{ID: s.Number + "-admission", Kind: "admission", Version: version, Content: "ДЕМО. Допуск " + s.Number})
		}
		if version == 1 {
			if s.ID == "hotel" {
				exec("UPDATE hotel_stays SET booking_number=? WHERE order_id=?", s.Number, id)
			} else {
				exec("UPDATE tickets SET ticket_number=? WHERE order_id=? AND service_id=?", s.Number, id, fmt.Sprint("ticket-slot-", i+1))
			}
		}
	}
	for i := range h.Services {
		issue(i, 1)
	}
	exec("UPDATE services SET status=IF(service_id='hotel','booked','issued') WHERE order_id=?", id)
	exec("UPDATE account_trips SET order_status='complete' WHERE order_id=?", id)
	game := &h.Services[0]
	dep := game.Segments[0].Departure
	*now = dep.Add(-time.Hour)
	c.Games.BoardingTime = func() time.Time { return *now }
	if err := c.CheckDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	document := func(v int) string {
		var key string
		err := db.QueryRowContext(t.Context(), `SELECT document_id FROM boarding_documents
            WHERE order_id=? AND service_id='ticket-slot-1' AND kind='receipt' AND version=?`, id, v).Scan(&key)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s/documents/%s/versions/%d", path, key, v)
	}
	type state struct {
		Readiness     checkout.Readiness
		Documents     []checkout.Document
		Notifications []struct{ Kind string }
		Services      []struct{ CaseID, Verification string }
	}
	read := func() state {
		var o state
		request("GET", path, "", "", 200, &o)
		return o
	}
	early := read()
	if early.Readiness.CanStart || len(early.Documents) != 1 || early.Documents[0].Kind != "voucher" {
		t.Fatalf("до срока: %v, %d документов, %s", early.Readiness, len(early.Documents), game.Access)
	}
	old := document(1)
	request("GET", old, "", "", 403, nil)
	*now = dep.Add(-40 * time.Minute)
	var content string
	request("GET", old, "", "", 200, &content)
	if content != game.Documents[0].Content {
		t.Fatal("изменен оригинал")
	}
	start(409)
	event := *now
	game.Segments[0].BoardingAt = &event
	if r := read().Readiness; !r.CanStart || r.Boarding != "event" {
		t.Fatal("нет допуска", r)
	}
	h.scenario = "unknown"
	start(409)
	request("GET", old, "", "", 403, nil)
	failed := read()
	if failed.Readiness.CanStart || len(failed.Documents) != 0 || len(failed.Notifications) != 1 || failed.Notifications[0].Kind != "support" || failed.Services[0].CaseID == "" {
		t.Fatal("нет предупреждения или повторное обращение")
	}
	request("GET", "/staff/cases", "", "", 403, nil)
	h.scenario = ""
	issue(0, 2)
	request("GET", old, "", "", 403, nil)
	request("GET", document(2), "", "", 200, &content)
	if content != game.Documents[0].Content {
		t.Fatal("не выдан обмен")
	}
	start(409)
	*now = dep.Add(-20 * time.Minute)
	if r := read().Readiness; !r.CanStart || r.Boarding != "schedule" {
		t.Fatal("расписание", r)
	}
	h.Services[1].Segments[1].Status = "cancelled"
	start(409)
	h.Services[1].Segments[1].Status = "issued"
	for _, status := range []string{"waiting", "cancelling"} {
		exec("UPDATE services SET status=? WHERE order_id=? AND service_id='hotel'", status, id)
		start(409)
	}
	exec("UPDATE services SET status='cancelled' WHERE order_id=? AND service_id IN ('hotel','ticket-slot-1')", id)
	start(409)
	request("GET", document(2), "", "", 403, nil)
	exec("UPDATE services SET status='issued' WHERE order_id=? AND service_id='ticket-slot-1'", id)
	start(409)
	issue(0, 3)
	start(200)
	if read().Readiness.CanStart {
		t.Fatal("повторный старт разрешен")
	}
}

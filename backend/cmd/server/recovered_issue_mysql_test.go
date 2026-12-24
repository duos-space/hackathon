package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

// До срока осталось 40 секунд. В ответ на единственный POST поставщик
// выписал последний билет, но клиент получил оригиналы только по ключу брони.
func checkRecoveredIssue(t *testing.T, q repository.Issuance, h *testHolds, id string, gameAmount int64, request func(string, string, string, string, int, any)) {
	t.Helper()
	if err := h.issueOriginal(0, 1); err != nil {
		t.Fatal(err)
	}
	snapshot, err := json.Marshal(h.Booking)
	if err != nil {
		t.Fatal(err)
	}
	var posts, gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
			panic(http.ErrAbortHandler)
		}
		if r.Method != http.MethodGet || posts.Load() != 1 || !strings.HasSuffix(r.URL.Path, "/operations/"+h.ID) {
			t.Error("ожидалась сверка по ключу брони после выписки")
		}
		gets.Add(1)
		w.Write(snapshot)
	}))
	defer server.Close()
	remote, err := inventory.NewReservations(server.URL, strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	q.Supplier = remote
	ctx := t.Context()
	if ok, err := q.ProcessOne(ctx); err != nil || !ok {
		t.Fatal("восстановление выписки", err)
	}
	if ok, err := q.ProcessOne(ctx); err != nil || ok || posts.Load() != 1 || gets.Load() != 1 {
		t.Fatal("ожидались один POST и один GET", posts.Load(), gets.Load(), err)
	}
	var confirmed bool
	err = q.DB.QueryRowContext(ctx, `SELECT j.phase='done' AND j.case_id IS NULL AND t.ticket_number=?
 AND NOT EXISTS (SELECT 1 FROM ticket_segments s WHERE s.order_id=j.order_id AND s.service_id=j.service_id AND s.status<>'issued')
 FROM issuance_jobs j JOIN tickets t USING(order_id,service_id)
 WHERE j.order_id=? AND j.service_id='ticket-slot-1'`, h.Services[0].Number, id).Scan(&confirmed)
	if err != nil || !confirmed {
		t.Fatal("билет не сохранен или передан на ручную проверку", err)
	}
	event := time.Now().UTC()
	h.Services[0].Segments[0].BoardingAt = &event
	var order cancellationOrder
	request("GET", "/orders/"+id, "", "", 200, &order)
	if order.Status != "complete" || order.BalanceKopecks != gameAmount || len(order.Refunds) != 3 || !order.Readiness.CanStart || order.Readiness.Boarding != "event" {
		t.Fatal("нет допуска по восстановленному билету", order.Status, order.Readiness)
	}
	var game struct{ Revision uint64 }
	request("GET", "/adventure", "", "", 200, &game)
	request("POST", "/adventure/start", fmt.Sprintf(`{"revision":%d}`, game.Revision), "", 200, nil)
}

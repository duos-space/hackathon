package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

type issuanceProbe struct {
	direct         bool
	mu             sync.Mutex
	hotelKey       string
	partialOnRetry string
	hotelCalls     int
	issued         map[string]string
	crash          context.CancelFunc
	duringIssue    func()
}

func (h *testHolds) IssueService(ctx context.Context, trip model.Trip, booking, service, key, reminder, mode string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if until, ok := ctx.Deadline(); !ok || time.Until(until) > 5*time.Second || booking != h.ID || trip.RouteID != h.RouteID || key == "" || reminder == "" {
		return "", model.ErrInvalidState
	}
	if h.scenario == "changed-at-issue" {
		for i := range h.Services {
			s := &h.Services[i]
			s.Status = "cancelled"
			for j := range s.Segments {
				s.Segments[j].Status = "cancelled"
			}
		}
		if !h.Booking.Unissued(trip) {
			return "", inventory.ErrUnavailable
		}
		h.held = false
		return "", inventory.ErrUnissuedReleased
	}
	if h.issued == nil {
		h.issued = map[string]string{}
	}
	index := -1
	for i, item := range h.Services {
		if service == fmt.Sprintf("ticket-slot-%d", i+1) && item.ID != "hotel" || service == "hotel" && item.ID == "hotel" {
			index = i
			break
		}
	}
	if index < 0 {
		return "", model.ErrInvalidState
	}
	if h.issued[service] != "" {
		if mode == "first" || h.issued[service] != key {
			return "", model.ErrInvalidState
		}
		if h.partialOnRetry == service {
			return "", &inventory.PartialUse{Number: h.Services[index].Number, Used: 1}
		}
		return h.Services[index].Number, nil
	}
	if h.direct {
		if mode != "first" {
			return "", model.ErrInvalidState
		}
	} else if service == "hotel" {
		if h.hotelKey == "" {
			h.hotelKey = key
		}
		if h.hotelKey != key || h.hotelCalls > 0 && mode == "first" {
			return "", model.ErrInvalidState
		}
		h.hotelCalls++
		if h.duringIssue != nil {
			h.duringIssue()
			h.duringIssue = nil
		}
		if mode == "clarify" || h.hotelCalls <= 6 {
			return "", inventory.ErrNotIssued
		}
	}
	if err := h.issueOriginal(index, 1); err != nil {
		return "", err
	}
	h.issued[service] = key
	if h.crash != nil {
		h.crash()
		h.crash = nil
	}
	return h.Services[index].Number, nil
}

func checkJobCount(t *testing.T, db *sql.DB, id string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow("SELECT COUNT(*) FROM issuance_jobs WHERE order_id=?", id).Scan(&got); err != nil || got != want {
		t.Fatal("задания", got, want, err)
	}
}

type orderProgress struct {
	Status   string
	History  []struct{ Status, ServiceID string }
	Services []struct {
		ServiceID, Status, CaseID string
		NextRetryAt               *time.Time
		Retries                   int
	}
	Notifications []struct{ Kind, ServiceID string }
}

func checkIssuance(t *testing.T, db *sql.DB, h *testHolds, id, actor string, request func(string, string, string, string, int, any), stale func(string)) {
	t.Helper()
	ctx := t.Context()
	q := repository.Issuance{Accounts: repository.Accounts{DB: db}, Supplier: h}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var active int
	if err := db.QueryRow("SELECT COUNT(*) FROM issuance_jobs WHERE order_id=? AND deadline>UTC_TIMESTAMP(6)+INTERVAL 56 SECOND", id).Scan(&active); err != nil || active != 4 {
		t.Fatal("недостаточно времени на выписку", active, err)
	}
	// Поставщик успел записать билет, процесс оборвался до записи результата.
	exec("UPDATE issuance_jobs SET run_at=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE order_id=? AND service_id=(SELECT MIN(service_id) FROM tickets WHERE order_id=?)", id, id)
	step, cancel := context.WithCancel(ctx)
	defer cancel()
	h.crash = cancel
	if ok, err := q.ProcessOne(step); !ok || !errors.Is(err, context.Canceled) {
		t.Fatal("обрыв", ok, err)
	}
	exec("UPDATE issuance_jobs SET lease_until=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE order_id=? AND phase='running'", id)
	run := func(want int) {
		t.Helper()
		var group sync.WaitGroup
		results := make(chan bool, 2)
		for range 2 {
			group.Go(func() {
				worked, err := q.ProcessOne(ctx)
				if err != nil {
					t.Error(err)
				}
				results <- worked
			})
		}
		group.Wait()
		close(results)
		for worked := range results {
			if worked {
				want--
			}
		}
		if want != 0 {
			t.Fatalf("неверное число обработанных заданий, разница %d", want)
		}
	}
	run(2)
	run(2)
	get := func(status string, retries int) string {
		t.Helper()
		var p orderProgress
		request("GET", "/orders/"+id, "", "", 200, &p)
		if len(p.Services) != 4 || p.Status != status {
			t.Fatal("состояние заказа", p.Status)
		}
		last := ""
		for _, event := range p.History {
			if event.ServiceID == "" {
				last = event.Status
			}
		}
		if last != status {
			t.Fatal("история не соответствует заказу", last, status)
		}
		var caseID string
		for _, line := range p.Services {
			if line.ServiceID != "hotel" {
				if line.Status != "issued" {
					t.Fatal("потерян билет", line.Status)
				}
				continue
			}
			caseID = line.CaseID
			if line.Retries != retries || status == "partial" && (line.Status != "waiting" || (line.NextRetryAt != nil) != (retries < 5) || (caseID != "") != (retries == 5)) || status == "complete" && line.Status != "booked" {
				t.Fatal("состояние отеля", line)
			}
		}
		count := 0
		for _, event := range p.Notifications {
			if event.Kind == "waiting" && event.ServiceID == "hotel" {
				count++
			}
		}
		if count != 1 {
			t.Fatal("уведомления об ожидании", count)
		}
		return caseID
	}
	get("partial", 0)
	var game struct {
		Revision int
		Stage    string
	}
	request("GET", "/adventure", "", "", 200, &game)
	request("POST", "/adventure/start", fmt.Sprintf(`{"revision":%d}`, game.Revision), "", 409, nil)
	request("GET", "/adventure", "", "", 200, &game)
	if game.Stage != "revealed" {
		t.Fatal("игра началась с ожидающим отелем")
	}
	var caseID string
	for retry := 1; retry <= 5; retry++ {
		var delay int
		err := db.QueryRow(`SELECT TIMESTAMPDIFF(MICROSECOND,a.occurred_at,j.run_at)
   FROM issuance_jobs j JOIN issuance_attempts a ON a.job_id=j.id AND a.attempt=j.attempt-1
   WHERE j.order_id=? AND j.service_id='hotel' AND j.phase='ready'`, id).Scan(&delay)
		if err != nil || delay != 1000000<<(retry-1) {
			t.Fatal("задержка", retry, delay, err)
		}
		exec("UPDATE issuance_jobs SET run_at=UTC_TIMESTAMP(6) WHERE order_id=? AND phase='ready'", id)
		run(1)
		caseID = get("partial", retry)
	}
	run(0)
	if h.hotelCalls != 6 || len(h.issued) != 3 {
		t.Fatal("повторная выписка")
	}
	const list = "/staff/cases"
	path := list + "/" + caseID + "/actions"
	command := func(action, key string, code int) repository.IssueCase {
		t.Helper()
		var item repository.IssueCase
		request("POST", path, fmt.Sprintf(`{"action":%q}`, action), key, code, &item)
		return item
	}
	request("GET", list, "", "", 403, nil)
	// Только для тестовой учетной записи. Проверка прав идет в той же сессии.
	exec("UPDATE accounts SET role='manager',permissions=JSON_ARRAY('view','edit') WHERE id=?", actor)
	var page repository.Cases
	request("GET", list, "", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].ID != caseID || len(page.Items[0].Attempts) != 6 || page.Items[0].Status != "open" {
		t.Fatal("история обращения")
	}
	command("issue", "denied", 403)
	command("close", "early-close", 409)
	for range 2 {
		if item := command("call", "contact", 200); item.CallStatus != "created" {
			t.Fatal("статус звонка", item.CallStatus)
		}
	}
	request("GET", list, "", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].CallStatus != "created" || len(page.Items[0].Attempts) != 6 {
		t.Fatal("повторное чтение звонка и попыток")
	}
	var calls int
	if err := db.QueryRow(`SELECT COUNT(*) FROM notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id
    WHERE n.order_id=? AND n.active AND d.channel='call' AND d.status='created'`, id).Scan(&calls); err != nil || calls != 1 {
		t.Fatal("тестовый звонок", calls, err)
	}
	command("clarify", "ask", 200)
	command("issue", "denied", 403)
	exec("UPDATE accounts SET permissions=JSON_ARRAY('view','edit','issue') WHERE id=?", actor)
	// Часы браузера могут спешить. Сверка не должна запускать выписку.
	request("POST", path, `{"action":"issue","checkOnly":true}`, "early-check", 409, nil)
	request("POST", path, `{"action":"call","checkOnly":true}`, "wrong-check", 422, nil)
	h.duringIssue = func() {
		var problem struct{ Code string }
		request("POST", "/staff/cases/00000000000000000000000000000000/actions", `{"action":"issue"}`, "manual", 409, &problem)
		if problem.Code != "key_conflict" {
			t.Fatal("ключ не закреплен до сетевого вызова", problem.Code)
		}
		command("issue", "concurrent", 409)
	}
	stale(path)
	command("issue", "manual", 200)
	stale(path)
	command("issue", "manual", 200)
	command("call", "manual", 409)
	command("issue", "other", 409)
	if c := command("close", "close", 200); c.Status != "closed" {
		t.Fatal("обращение не закрыто")
	}
	if h.hotelCalls != 8 || len(h.issued) != 4 {
		t.Fatal("ручная обработка", h.hotelCalls)
	}
	exec("UPDATE accounts SET permissions=JSON_ARRAY('view') WHERE id=?", actor)
	command("issue", "manual", 403)
	exec("UPDATE accounts SET role='user',permissions=JSON_ARRAY() WHERE id=?", actor)
	get("complete", 5)
	run(0)
}

package payments

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestFindPayment(t *testing.T) {
	created := time.Date(2026, 12, 23, 15, 4, 5, 0, time.FixedZone("MSK", 10800))
	calls := 0
	p := provider(t, func(r *http.Request) (*http.Response, error) {
		calls++
		user, pass, ok := r.BasicAuth()
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "api.yookassa.ru" || r.URL.Path != "/v3/payments" ||
			!ok || user != testShop || pass != testSecret || r.Header.Get("Idempotence-Key") != "" ||
			q.Get("created_at.gte") != "2026-12-23T12:03:05Z" || q.Get("limit") != "50" {
			t.Fatal("неверный запрос списка платежей")
		}
		if calls == 1 && !q.Has("cursor") {
			return response(`{"type":"list","items":[` + strings.Replace(paid, "order-1", "other", 1) + `],"next_cursor":"next+page"}`), nil
		}
		if calls != 2 || q.Get("cursor") != "next+page" {
			t.Fatal("неверный курсор")
		}
		return response(`{"type":"list","items":[` + paid + `]}`), nil
	})
	if id, err := p.FindPayment(t.Context(), payment(), created); err != nil || id != "pay-1" || calls != 2 {
		t.Fatal("не найден платеж", err)
	}
}

func TestFindPaymentUnverified(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		pages  int
	}{
		{"absent", 200, `{"type":"list","items":[]}`, 1},
		{"amount", 200, `{"type":"list","items":[` + strings.Replace(paid, "101.01", "100.00", 1) + `]}`, 1},
		{"shop", 200, `{"type":"list","items":[` + strings.Replace(paid, "123\"}", "456\"}", 1) + `]}`, 1},
		{"wrong-type", 200, `{"type":"error","items":[` + paid + `]}`, 1},
		{"error", 500, `{"type":"list","items":[` + paid + `]}`, 1},
		{"large", 200, `{"type":"list","items":[` + paid + `]}` + strings.Repeat(" ", 1<<20), 1},
		{"pagination", 200, `{"type":"list","items":[],"next_cursor":"cursor%d"}`, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			p := provider(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > tc.pages || r.Method != "GET" {
					t.Fatal("лишний запрос")
				}
				body := tc.body
				if tc.pages > 1 {
					body = fmt.Sprintf(body, calls)
				}
				resp := response(body)
				resp.StatusCode = tc.status
				return resp, nil
			})
			if id, err := p.FindPayment(t.Context(), payment(), time.Now()); id != "" || err == nil || calls != tc.pages {
				t.Fatal("непроверенный платеж или неверное число запросов", calls)
			}
		})
	}
}

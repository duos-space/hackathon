package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Недопустимые запросы отклоняются до обращения к хранилищу.
func TestAccountValidation(t *testing.T) {
	mux := http.NewServeMux()
	Accounts{Events: &AccessEvents{}}.Register(mux)
	for _, tc := range []struct {
		origin, body string
		status       int
	}{
		{"https://other.test", `{"login":"test","password":"test"}`, 403},
		{"", `{}`, 403},
		{"https://site.test", `{"login":"test","password":"test","role":"supervisor"}`, 422},
		{"https://site.test", `{"login":"test","password":"test","guestRevision":null}`, 422},
		{"https://site.test", `{"login":"test","password":"test","guestRevision":-1}`, 422},
		{"https://site.test", `{"login":"test","password":"test","login":"other"}`, 422},
		{"https://site.test", `{"login":"test","password":""}`, 422},
		{"https://site.test", `{"login":"test","password":"test","guestRevision":0}`, 409},
		{"https://site.test", strings.Repeat(" ", maxCommandBytes) + `{}`, 422},
	} {
		r := httptest.NewRequest("POST", "https://site.test/api/v1/accounts", strings.NewReader(tc.body))
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("получен HTTP %d, ожидался %d без cookie", w.Code, tc.status)
		}
	}
}

func TestCaseSessionHeader(t *testing.T) {
	mux := http.NewServeMux()
	Accounts{Events: &AccessEvents{}}.Register(mux)
	for _, headers := range [][]string{nil, {""}, {"private", "private"}} {
		r := httptest.NewRequest("POST", "https://site.test/api/v1/staff/cases/case-01/actions", strings.NewReader(`{"action":"issue"}`))
		r.Header.Set("Origin", "https://site.test")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", "manual")
		for _, value := range headers {
			r.Header.Add("X-Expected-Session-Binding", value)
		}
		send(t, mux, r, 409, "revision_conflict")
	}
}

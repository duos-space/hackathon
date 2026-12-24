package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPaymentCaseValidation(t *testing.T) {
	mux := http.NewServeMux()
	Accounts{}.Register(mux)
	const base = "https://test.local/api/v1/staff/payment-cases"
	const command = "/0123456789abcdef0123456789abcdef/actions"
	for _, tc := range []struct {
		method, suffix, body, key string
		status                    int
	}{
		{"GET", "", "", "", 401},
		{"GET", "?cursor=", "", "", 422},
		{"GET", "?cursor=a&cursor=b", "", "", 422},
		{"GET", "?orderId=123", "", "", 422},
		{"POST", command, `{"action":"claim"}`, "", 422},
		{"POST", command, `{"action":"claim"}`, "key", 401},
		{"POST", command, `{"action":"issue"}`, "key", 422},
		{"POST", command, `{"action":"close","resolved":true}`, "key", 422},
		{"POST", command, `{"action":"close","action":"claim"}`, "key", 422},
		{"POST", command + "?force=1", `{"action":"close"}`, "key", 422},
	} {
		r := httptest.NewRequest(tc.method, base+tc.suffix, strings.NewReader(tc.body))
		r.Header.Set("Origin", "https://test.local")
		r.Header.Set("Content-Type", "application/json")
		if tc.key != "" {
			r.Header.Set("Idempotency-Key", tc.key)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%+v, ответ %d", tc, w.Code)
		}
	}
}

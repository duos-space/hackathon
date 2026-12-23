package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCancellationValidation(t *testing.T) {
	mux := http.NewServeMux()
	Accounts{}.Register(mux)
	valid := `{"quoteVersion":1,"serviceIds":["hotel"]}`
	for _, tc := range []struct {
		body, key string
		want      int
	}{
		{valid, "", 422}, {valid, "cancel", 401},
		{`{"quoteVersion":0,"serviceIds":["hotel"]}`, "cancel", 422},
		{`{"quoteVersion":1,"serviceIds":[]}`, "cancel", 422},
		{`{"quoteVersion":1,"serviceIds":["hotel","hotel"]}`, "cancel", 422},
		{`{"quoteVersion":1,"serviceIds":[null]}`, "cancel", 422},
		{`{"quoteVersion":1,"serviceIds":["hotel "],"amount":1}`, "cancel", 422},
	} {
		r := httptest.NewRequest("POST", "https://site.test/api/v1/orders/123/cancellations", strings.NewReader(tc.body))
		r.Header.Set("Origin", "https://site.test")
		r.Header.Set("Content-Type", "application/json")
		if tc.key != "" {
			r.Header.Set("Idempotency-Key", tc.key)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: HTTP %d вместо %d", tc.body, w.Code, tc.want)
		}
	}
}

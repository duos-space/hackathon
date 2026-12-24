package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealth(t *testing.T) {
	ready := func() bool { return true }
	for _, tc := range []struct {
		name    string
		catalog func() bool
		dbErr   error
		want    int
	}{
		{"ready", ready, nil, 200},
		{"missing catalog", nil, nil, 503},
		{"invalid catalog", func() bool { return false }, nil, 503},
		{"database failure", ready, errors.New("private details"), 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := Health(func(ctx context.Context) error {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("проверка БД без тайм-аута")
				}
				return tc.dbErr
			}, tc.catalog)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
			if w.Code != tc.want || w.Header().Get("Set-Cookie") != "" ||
				w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("неверный статус или заголовки готовности, HTTP %d", w.Code)
			}
			var body map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tc.want == 200 && (len(body) != 1 || body["status"] != "ok") {
				t.Error("неверный ответ готовности")
			}
			if tc.want == 503 && (len(body) != 2 || body["code"] != "unavailable" ||
				body["message"] == "" || strings.Contains(w.Body.String(), "private")) {
				t.Error("неверный ответ при недоступности")
			}
		})
	}
}

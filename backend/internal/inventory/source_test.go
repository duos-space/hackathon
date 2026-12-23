package inventory

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSupplier(t *testing.T) {
	token := strings.Repeat("x", 32)
	for _, url := range []string{"", "http://demo.test", "https://user@demo.test", "https://demo.test?x=1"} {
		if _, err := NewSource(url, token); err == nil {
			t.Fatal("неверная настройка поставщика")
		}
	}
	if _, err := NewSource("https://demo.test", ""); err == nil {
		t.Fatal("пропуск токена")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.Method != "GET" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/routes/rail-north":
			options, _ := Demo(r.Context(), "rail-north")
			json.NewEncoder(w).Encode(options[0])
		case "/v1/routes/redirect":
			http.Redirect(w, r, "/v1/routes/rail-north", 302)
		case "/v1/routes/unknown":
			w.WriteHeader(404)
		case "/v1/routes/missing":
			w.Write([]byte(`{"demo":true,"version":1,"routeId":"missing"}`))
		default:
			w.WriteHeader(503)
		}
	}))
	defer server.Close()
	source, err := NewSource(server.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	data, err := source(t.Context(), "rail-north")
	if err != nil || len(data) != 1 || *data[0].Adult != 240000 || len(data[0].Nights) != 2 {
		t.Fatal("неверный ответ поставщика")
	}
	if data, err = source(t.Context(), "unknown"); err != nil || len(data) != 0 {
		t.Fatal("подмена отсутствующего маршрута")
	}
	for _, route := range []string{"missing", "rail-south", "redirect"} {
		if _, err = source(t.Context(), route); err != ErrUnavailable {
			t.Fatalf("сбой %s скрыт", route)
		}
	}
}

func TestRequiredAdjustmentFields(t *testing.T) {
	for _, raw := range []string{`{"adjustments":[{"amountKopecks":10}]}`, `{"adjustments":[{"included":true}]}`, `{"adjustments":[{"amountKopecks":null,"included":false}]}`} {
		if _, err := decodeOption([]byte(raw)); err == nil {
			t.Fatal("принят неполный сбор")
		}
	}
	o, err := decodeOption([]byte(`{"adjustments":[{"id":"x","amountKopecks":0,"included":false}]}`))
	if err != nil || len(o.Adjustments) != 1 || o.Adjustments[0].ID != "x" {
		t.Fatal("потеряно начисление")
	}
}

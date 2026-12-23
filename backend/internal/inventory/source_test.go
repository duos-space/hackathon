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

// Изменяем ровно одно поле полного ответа, чтобы исключить ложный отказ
// из-за пропуска другого обязательного значения.
func TestRequiredSupplierFields(t *testing.T) {
	options, _ := Demo(t.Context(), "rail-north")
	raw, err := json.Marshal(options[0])
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	charge := map[string]any{"id": "tax", "kind": "tax", "recipient": "Демо", "amountKopecks": 0, "included": false}
	doc["adjustments"] = []any{charge}
	first := func(field string) map[string]any { return doc[field].([]any)[0].(map[string]any) }
	delete(first("segments"), "kind") // В #53 у поездов тип не указан.
	first("segments")["adultSeats"] = []string{}
	first("segments")["childSeats"] = []string{}
	first("nights")["available"] = false
	first("nights")["maxChildren"] = 0
	first("nightRates")["rateKopecks"] = 0
	doc["childKopecks"] = 0
	encode := func() []byte {
		t.Helper()
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	o, err := decodeOption(encode())
	if err != nil || o.Nights[0].Available || o.Nights[0].MaxChildren != 0 || *o.NightRates[0].Price != 0 ||
		*o.Child != 0 || o.NightRates[0].Children != 0 || len(o.Segments[0].Adult) != 0 || len(o.Segments[0].Child) != 0 ||
		len(o.Adjustments) != 1 || o.Adjustments[0].ID != "tax" || o.Adjustments[0].Included || o.Adjustments[0].AmountKopecks != 0 {
		t.Fatalf("не приняты явные нули, false или пустые места: %v", err)
	}
	for _, group := range []struct {
		name   string
		obj    map[string]any
		fields string
	}{
		{"route", doc, "routeId city minutes adultKopecks childKopecks nightKopecks access version scenario demo holdSeconds cancellationTerms tariff segments nights nightRates"},
		{"segment", first("segments"), "segmentId from to departure arrival number adultSeats childSeats"},
		{"night", first("nights"), "date available maxAdults maxChildren"},
		{"rate", first("nightRates"), "adults children rateKopecks"},
		{"charge", charge, "id kind recipient amountKopecks included"},
	} {
		for _, field := range strings.Fields(group.fields) {
			t.Run(group.name+"/"+field, func(t *testing.T) {
				original := group.obj[field]
				defer func() { group.obj[field] = original }()
				delete(group.obj, field)
				if _, err := decodeOption(encode()); err != ErrUnavailable {
					t.Error("принят пропуск поля")
				}
				group.obj[field] = nil
				if _, err := decodeOption(encode()); err != ErrUnavailable {
					t.Error("принят null")
				}
			})
		}
	}
}

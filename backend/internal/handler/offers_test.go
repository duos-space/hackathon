package handler

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestSearchValidation(t *testing.T) {
	store := &testStore{state: model.InitialState()}
	h := testAdventure(t, store)
	created := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	cookie := created.Result().Cookies()[0]
	request := func(method, command, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path+command, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("X-Adventure-Generation", created.Header().Get("X-Adventure-Generation"))
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json")
		return send(t, h, r, status, "")
	}
	d, _ := testdata.Fixture(t)
	data, err := json.Marshal(d.Demo)
	if err != nil {
		t.Fatal(err)
	}
	valid := `{"revision":0,` + string(data[1:])
	w := request("PUT", "/search", valid, 200)
	var first struct {
		Offers []map[string]any
		Search map[string]any
	}
	if json.Unmarshal(w.Body.Bytes(), &first) != nil || len(first.Offers) != 3 || len(first.Search) != 12 {
		t.Fatal("неполная выдача")
	}
	for _, o := range first.Offers {
		if len(o) != 5 || o["offerId"] == nil || o["atmosphere"] == nil || o["travelMinutes"] == nil || o["priceRub"] == nil || o["hints"] == nil {
			t.Fatal("поля конверта")
		}
	}
	saved := store.state
	check := func(method, command, body, field string) {
		t.Helper()
		w := request(method, command, body, 422)
		var problem apiError
		if json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != "validation_error" || problem.Fields[field] == "" || !reflect.DeepEqual(store.state, saved) {
			t.Fatalf("ожидалась ошибка %s без записи, получено %s", field, w.Body.String())
		}
	}
	for _, tc := range []struct {
		field string
		value any
	}{
		{"originCityId", "tula"}, {"dateFrom", "2026-02-29"}, {"dateTo", "2026-12-23"},
		{"dateFrom", "0000-12-24"}, {"dateTo", "0000-12-26"},
		{"budgetRub", 1 << 53}, {"adults", 1 << 53}, {"children", 1 << 53}, {"maxTravelMinutes", 1 << 53},
		{"durationDays", 4}, {"durationDays", 0}, {"budgetRub", 0}, {"adults", 0}, {"children", -1},
		{"maxTravelMinutes", 0}, {"transport", "unknown"}, {"mood", "unknown"}, {"excludedCityIds", []string{"bad"}},
		{"visitedCityIds", []string{"tula", "tula"}}, {"excludedCityIds", []any{nil}},
		{"children", nil}, {"adults", 1.5}, {"budgetRub", "12000"}, {"revision", -1},
	} {
		var m map[string]any
		if err := json.Unmarshal([]byte(valid), &m); err != nil {
			t.Fatal(err)
		}
		m["revision"] = 1
		m[tc.field] = tc.value
		bad, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		check("PUT", "/search", string(bad), tc.field)
		delete(m, tc.field)
		missing, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		check("PUT", "/search", string(missing), tc.field)
	}
	for _, bad := range []string{valid + "{}", valid[:len(valid)-1] + `,"mood":"calm"}`, valid[:len(valid)-1] + `,"routeId":"x"}`} {
		check("PUT", "/search", bad, "body")
	}
	for _, bad := range []string{`{"revision":1}`, `{"revision":1,"offerId":""}`, `{"revision":1,"offerId":null}`} {
		check("POST", "/reveal", bad, "offerId")
	}
}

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
			t.Fatalf("ожидалась ошибка %s без записи", field)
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
		{"maxTravelMinutes", 0}, {"transport", "unknown"}, {"mood", "unknown"}, {"mood", nil}, {"excludedCityIds", []string{"bad"}},
		{"visitedCityIds", []string{"tula", "tula"}}, {"excludedCityIds", []any{nil}},
		{"children", nil}, {"adults", 1.5}, {"budgetRub", "12000"}, {"revision", -1}, {"revision", 1 << 53},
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
		if tc.field == "mood" {
			continue
		}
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
	for i, omit := range []bool{true, false} {
		m := first.Search
		m["revision"] = i + 1
		if omit {
			delete(m, "mood")
		} else {
			m["mood"] = ""
		}
		body, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		w := request("PUT", "/search", string(body), 200)
		var result struct{ Search map[string]any }
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Search["mood"] != "" {
			t.Fatal("ожидалась анкета без предпочтений")
		}
	}
}

func TestPeekAndReturnToEnvelopes(t *testing.T) {
	store := &testStore{state: model.InitialState()}
	h := testAdventure(t, store)
	created := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	request := func(method, command, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path+command, strings.NewReader(body))
		r.AddCookie(created.Result().Cookies()[0])
		r.Header.Set(generationHeader, created.Header().Get(generationHeader))
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json")
		return send(t, h, r, status, "")
	}
	d, _ := testdata.Fixture(t)
	data, _ := json.Marshal(d.Demo)
	request("POST", "/back", `{"revision":0}`, 409)
	request("PUT", "/search", `{"revision":0,`+string(data[1:]), 200)
	before, _ := json.Marshal(store.state)
	id := store.state.Selection.Envelopes[1].ID
	peek := "/peek?revision=1&offerId=" + id
	request("GET", peek+"&offerId="+id, "", 422)
	request("GET", "/peek?revision=0&offerId="+id, "", 409)
	request("GET", "/peek?revision=1&offerId=unknown", "", 409)
	var city map[string]string
	w := request("GET", peek, "", 200)
	if json.Unmarshal(w.Body.Bytes(), &city) != nil || len(city) != 1 || city["destination"] == "" || store.revision != 1 {
		t.Fatal("просмотр должен вернуть только название города без изменения ревизии")
	}
	request("POST", "/reveal", `{"revision":1,"offerId":"`+id+`"}`, 200)
	request("GET", "/peek?revision=2&offerId="+id, "", 409)
	raw, _ := json.Marshal(store.state)
	var err error
	if store.state, err = model.DecodeState(raw); err != nil {
		t.Fatal(err)
	}
	request("POST", "/back", `{"revision":1}`, 409)
	request("POST", "/back", `{"revision":2}`, 200)
	after, _ := json.Marshal(store.state)
	if string(before) != string(after) || store.revision != 3 {
		t.Fatal("изменились конверты или ревизия")
	}
}

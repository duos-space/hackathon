package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestSearchIncompleteSupplier(t *testing.T) {
	var scenario atomic.Value
	scenario.Store("normal")
	supplier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := strings.TrimPrefix(r.URL.Path, "/v1/routes/")
		options, _ := inventory.Demo(r.Context(), route)
		if len(options) != 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, _ := json.Marshal(options[0])
		if route == "rail-east" {
			switch scenario.Load() {
			case "no nights":
				raw = bytes.Replace(raw, []byte(`"nights":`), []byte(`"unknown":`), 1)
			case "no category":
				raw = bytes.ReplaceAll(raw, []byte(`"children":0,`), nil)
			case "no availability":
				raw = bytes.Replace(raw, []byte(`"available":true,`), nil, 1)
			case "sold":
				raw = bytes.Replace(raw, []byte(`"available":true`), []byte(`"available":false`), 1)
			}
		}
		w.Write(raw)
	}))
	defer supplier.Close()
	source, err := inventory.NewSource(supplier.URL, strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	d, public := testdata.Fixture(t)
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	store := &testStore{state: model.InitialState()}
	h := Adventure{Store: store, Game: service.Adventure{Catalog: c, Inventory: source}}.Handler()
	created := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	cookie := created.Result().Cookies()[0]
	d.Demo.Children = 0
	search := func(revision int, status int, code string) string {
		t.Helper()
		body, err := json.Marshal(struct {
			Revision int `json:"revision"`
			model.Search
		}{revision, d.Demo})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("PUT", path+"/search", bytes.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set(generationHeader, created.Header().Get(generationHeader))
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json")
		return send(t, h, r, status, code).Body.String()
	}
	first := search(0, 200, "")
	if len(store.state.Selection.Envelopes) != 3 {
		t.Fatal("ожидались три направления")
	}
	for _, name := range []string{"no nights", "no category", "no availability"} {
		scenario.Store(name)
		search(1, 503, "unavailable")
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(cookie)
		if send(t, h, r, 200, "").Body.String() != first || store.revision != 1 || store.changes != 1 {
			t.Fatalf("%s: ошибка изменила прежнюю выдачу", name)
		}
	}
	scenario.Store("sold")
	search(1, 200, "")
	if len(store.state.Selection.Envelopes) != 2 || store.revision != 2 {
		t.Fatal("недоступная ночь должна исключить только один вариант")
	}
}

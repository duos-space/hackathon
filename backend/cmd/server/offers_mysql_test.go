package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestBundledOffers(t *testing.T) {
	game := service.Adventure{Catalog: bundledCatalog(t)}
	raw, err := os.ReadFile("../docs/api/fixtures/search.json")
	if err != nil {
		t.Fatal(err)
	}
	var search model.Search
	if err := json.Unmarshal(raw, &search); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mood, city, firstPoint string
		price                  int
	}{
		{"discovery", "Ярославль", "p1", 9000},
		{"festive", "Тула", "t1", 6000},
		{"calm", "Владимир", "v1", 12000},
	} {
		t.Run(tc.mood, func(t *testing.T) {
			s := model.Session{CatalogVersion: "demo-v1", State: model.InitialState()}
			query := search
			query.Mood = tc.mood
			offers, err := game.Search(s, query)
			if err != nil {
				t.Fatal(err)
			}
			s.State = offers
			view, err := game.View(s)
			if err != nil || len(view.Offers) != 3 || view.Offers[0].PriceRub != tc.price {
				t.Fatal("неверный порядок или цена конвертов")
			}
			revealed, err := game.Reveal(s, view.Offers[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			s.State = revealed
			view, err = game.View(s)
			if err != nil || view.Route == nil || view.Route.Destination != tc.city ||
				len(view.Route.Points) != 5 || view.Route.Points[0].PointID != tc.firstPoint {
				t.Fatalf("ожидался маршрут в %s из пяти точек", tc.city)
			}
		})
	}
}

func TestMySQLOffers(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с таблицей adventures")
	}
	for _, stage := range []string{"revealed", "finished", "damaged"} {
		t.Run(stage, func(t *testing.T) { checkOffers(t, stage) })
	}
}

func checkOffers(t *testing.T, stage string) {
	db, _ := testDatabase(t)
	h := routes(db, testVersions(t, "demo-v1"))
	const url = "https://demo.test/api/v1/adventure"
	first := httptest.NewRecorder()
	h.ServeHTTP(first, httptest.NewRequest("GET", url, nil))
	if first.Code != 200 || len(first.Result().Cookies()) != 1 {
		t.Fatal("не удалось создать сессию")
	}
	cookie := first.Result().Cookies()[0]
	key := sha256.Sum256([]byte(cookie.Value))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DELETE FROM adventures WHERE session_hash = ?", key[:]); err != nil {
			t.Error("не удалось удалить тестовую сессию")
		}
	})
	h = routes(db, testVersions(t, "demo-v2", "demo-v1"))
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url+path, strings.NewReader(body))
		r.Header.Set("Origin", "https://demo.test")
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(cookie)
		if method != "GET" {
			r.Header.Set("X-Adventure-Generation", first.Header().Get("X-Adventure-Generation"))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	d, _ := testdata.Fixture(t)
	search := func(revision int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(struct {
			Revision int `json:"revision"`
			model.Search
		}{revision, d.Demo})
		if err != nil {
			t.Fatal(err)
		}
		return request("PUT", "/search", string(data))
	}
	w := search(0)
	var offers service.View
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &offers) != nil || offers.Revision != 1 || len(offers.Offers) != 3 ||
		offers.Dictionaries == nil || offers.Dictionaries.CatalogVersion != "demo-v1" {
		t.Fatalf("неверный результат поиска, HTTP %d", w.Code)
	}
	if stage == "damaged" {
		ctx := t.Context()
		_, err := db.ExecContext(ctx, `UPDATE adventures SET state = JSON_SET(state, '$.selection.envelopes', JSON_ARRAY())
			WHERE session_hash = ?`, key[:])
		if err != nil {
			t.Fatal("не удалось удалить конверты")
		}
		var before string
		if err := db.QueryRowContext(ctx, "SELECT state FROM adventures WHERE session_hash = ?", key[:]).Scan(&before); err != nil {
			t.Fatal("не удалось прочитать поврежденную выдачу")
		}
		get := request("GET", "", "")
		reset := request("POST", "/restart", `{"revision":1}`)
		var unchanged bool
		err = db.QueryRowContext(ctx, `SELECT revision = 1 AND catalog_version = 'demo-v1' AND schema_version = 1
			AND state = CAST(? AS JSON) FROM adventures WHERE session_hash = ?`, before, key[:]).Scan(&unchanged)
		if get.Code != 503 || reset.Code != 503 || err != nil || !unchanged {
			t.Fatalf("поврежденная выдача: GET %d, перезапуск %d, строка сохранена %t", get.Code, reset.Code, unchanged)
		}
		return
	}
	d.Demo.Adults = 0
	if search(1).Code != 422 || request("GET", "", "").Body.String() != w.Body.String() {
		t.Fatal("ошибка изменила выдачу")
	}
	d.Demo.Adults = 2
	d.Demo.BudgetRub = 1
	empty := search(1)
	var noOffers service.View
	if empty.Code != 200 || json.Unmarshal(empty.Body.Bytes(), &noOffers) != nil || noOffers.Revision != 2 ||
		noOffers.Stage != "offers" || noOffers.Offers == nil || len(noOffers.Offers) != 0 || noOffers.Search == nil ||
		noOffers.Search.BudgetRub != 1 || request("GET", "", "").Body.String() != empty.Body.String() {
		t.Fatal("пустая выдача не заменила старую")
	}
	oldID := offers.Offers[0].ID
	d.Demo.BudgetRub = 12000
	w = search(2)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &offers) != nil || len(offers.Offers) != 3 || offers.Revision != 3 {
		t.Fatal("повторный поиск")
	}
	reveal := func(id string) *httptest.ResponseRecorder {
		return request("POST", "/reveal", fmt.Sprintf(`{"revision":3,"offerId":%q}`, id))
	}
	if stale := reveal(oldID); stale.Code != 409 || !strings.Contains(stale.Body.String(), `"action_unavailable"`) {
		t.Fatal("принят конверт из замененной выдачи")
	}

	index, winner := raceCommands(t,
		func() *httptest.ResponseRecorder { return reveal(offers.Offers[0].ID) },
		func() *httptest.ResponseRecorder { return reveal(offers.Offers[1].ID) },
	)
	var revealed service.View
	dec := json.NewDecoder(strings.NewReader(winner.Body.String()))
	dec.DisallowUnknownFields()
	if dec.Decode(&revealed) != nil || revealed.Stage != "revealed" || revealed.Revision != 4 || revealed.Position != 0 ||
		revealed.Route == nil || len(revealed.Route.Points) != 5 || revealed.Dictionaries != nil || revealed.Search != nil ||
		revealed.Route.Destination != []string{"Ярославль", "Тула"}[index] {
		t.Fatal("неверная проекция раскрытия")
	}
	if got := request("GET", "", ""); got.Code != 200 || got.Body.String() != winner.Body.String() {
		t.Fatal("маршрут не восстановлен")
	}
	restart := func(rev uint64) {
		t.Helper()
		w := request("POST", "/restart", fmt.Sprintf(`{"revision":%d}`, rev))
		restored := request("GET", "", "")
		var form service.View
		if w.Code != 200 || restored.Code != 200 || restored.Body.String() != w.Body.String() ||
			json.Unmarshal(restored.Body.Bytes(), &form) != nil || form.Stage != "form" || form.Revision != rev+1 ||
			form.Position != 0 || form.Route != nil || form.Summary != nil || form.Search != nil ||
			form.Dictionaries == nil || form.Dictionaries.CatalogVersion != "demo-v1" ||
			form.Passport == nil || len(form.Passport) != 0 || form.Offers == nil || len(form.Offers) != 0 ||
			restored.Header().Get("X-Adventure-Generation") != first.Header().Get("X-Adventure-Generation") {
			t.Fatalf("после перезапуска из %s не восстановлена пустая форма той же сессии", stage)
		}
	}
	if stage == "revealed" {
		restart(revealed.Revision)
		return
	}
	// На каждом шаге восстанавливаем состояние из MySQL той же сессии.
	step := func(action string, rev int, status int) {
		t.Helper()
		before := request("GET", "", "")
		w := request("POST", "/"+action, fmt.Sprintf(`{"revision":%d}`, rev))
		after := request("GET", "", "")
		if w.Code != status || after.Code != 200 {
			t.Fatalf("%s: HTTP %d, чтение %d", action, w.Code, after.Code)
		}
		if status == 409 {
			if before.Body.String() != after.Body.String() {
				t.Fatalf("отказ %s изменил сессию", action)
			}
			return
		}
		var view service.View
		if after.Body.String() != w.Body.String() || json.Unmarshal(after.Body.Bytes(), &view) != nil ||
			view.Revision != uint64(rev+1) || view.Route == nil || view.Route.Destination != revealed.Route.Destination {
			t.Fatalf("после %s не восстановлены ревизия или маршрут", action)
		}
		if action == "finish" && (view.Summary == nil || len(view.Summary.VisitedPointIDs) != 5 || view.Summary.CompletedCount != 0) {
			t.Fatal("не восстановлен итог без наград")
		}
	}
	step("start", 4, 200)
	step("finish", 5, 409)
	for rev := 5; rev < 10; rev++ {
		step("advance", rev, 200)
		step("advance", rev, 409)
	}
	step("advance", 10, 409)
	step("finish", 10, 200)
	step("advance", 11, 409)
	step("finish", 11, 409)
	restart(11)
}

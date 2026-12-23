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

func TestMySQLOffers(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с таблицей adventures")
	}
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
		t.Fatalf("поиск: %s", w.Body.String())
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

	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	for _, o := range offers.Offers[:2] {
		go func() {
			<-start
			responses <- reveal(o.ID)
		}()
	}
	close(start)
	winner, loser := <-responses, <-responses
	if winner.Code == 409 {
		winner, loser = loser, winner
	}
	if winner.Code != 200 || loser.Code != 409 || !strings.Contains(loser.Body.String(), `"revision_conflict"`) {
		t.Fatalf("раскрытие: %d, %d", winner.Code, loser.Code)
	}
	var revealed service.View
	dec := json.NewDecoder(strings.NewReader(winner.Body.String()))
	dec.DisallowUnknownFields()
	if dec.Decode(&revealed) != nil || revealed.Stage != "revealed" || revealed.Revision != 4 || revealed.Position != 0 ||
		revealed.Route == nil || len(revealed.Route.Points) != 5 || revealed.Dictionaries != nil || revealed.Search != nil ||
		(revealed.Route.Destination != "Ярославль" && revealed.Route.Destination != "Тула") {
		t.Fatal("неверная проекция раскрытия")
	}
	if request("GET", "", "").Body.String() != winner.Body.String() {
		t.Fatal("маршрут не восстановлен")
	}
	if request("POST", "/restart", `{"revision":4}`).Code != 200 {
		t.Fatal("не удалось сбросить выбор")
	}
}

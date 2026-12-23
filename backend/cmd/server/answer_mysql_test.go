package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestMySQLAnswer(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с таблицей adventures")
	}
	db, _ := testDatabase(t)
	versions := testVersions(t, "demo-v1")
	h := routes(db, versions)
	const url = "https://demo.test/api/v1/adventure"
	first := httptest.NewRecorder()
	h.ServeHTTP(first, httptest.NewRequest("GET", url, nil))
	if first.Code != 200 || len(first.Result().Cookies()) != 1 {
		t.Fatal("не удалось создать сессию")
	}
	cookie := first.Result().Cookies()[0]
	generation := first.Header().Get("X-Adventure-Generation")
	key := sha256.Sum256([]byte(cookie.Value))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DELETE FROM adventures WHERE session_hash = ?", key[:]); err != nil {
			t.Error("не удалось удалить тестовую сессию")
		}
	})
	game := service.Adventure{Catalog: versions}
	store := repository.Sessions{DB: db, CatalogVersion: versions.CurrentVersion(), ValidState: game.ValidState}
	_, err := store.Change(t.Context(), key, [32]byte{}, 0, func(model.Session) (model.State, error) {
		return model.State{Stage: "travelling", RouteID: "rail-south", Position: 3}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url+path, strings.NewReader(body))
		r.Header.Set("Origin", "https://demo.test")
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(cookie)
		if method == "POST" {
			r.Header.Set("X-Adventure-Generation", generation)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	checkConflict := func(w *httptest.ResponseRecorder, want string) {
		t.Helper()
		var problem struct {
			Code string `json:"code"`
		}
		if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != want {
			t.Fatalf("ожидали HTTP 409 %s, получили HTTP %d %q", want, w.Code, problem.Code)
		}
	}
	const answer = `{"revision":1,"pointId":"tula-1","answerIds":["c","a"]}`
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-start
			responses <- request("POST", "/answer", answer)
		}()
	}
	close(start)
	winner, loser := <-responses, <-responses
	if winner.Code == 409 {
		winner, loser = loser, winner
	}
	if winner.Code != 200 {
		t.Fatalf("двойная отправка: %d, %d", winner.Code, loser.Code)
	}
	checkConflict(loser, "revision_conflict")

	// Тело успешного ответа потеряно. Восстанавливаем результат только через GET.
	w := request("GET", "", "")
	var view service.View
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Revision != 2 ||
		len(view.Passport) != 1 || view.Passport[0].PointID != "tula-1" || view.Route == nil || len(view.Route.Points) != 5 {
		t.Fatal("не восстановлена единственная открытка")
	}
	if task := view.Route.Points[1].Task; task == nil || task.Attempts != 1 || task.Result != "correct" {
		t.Fatal("ожидалась одна успешная попытка")
	}
	retry := request("POST", "/answer", `{"revision":2,"pointId":"tula-1","answerIds":["a"]}`)
	checkConflict(retry, "action_unavailable")
	if after := request("GET", "", ""); after.Code != 200 || after.Body.String() != w.Body.String() {
		t.Fatal("повтор изменил решенное задание")
	}
}

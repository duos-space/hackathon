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

func mysqlTrip(t *testing.T, position int) func(method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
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
		return model.State{Stage: "travelling", RouteID: "rail-south", Position: position}, nil
	})
	if err != nil {
		t.Fatal("не удалось подготовить поездку")
	}

	return func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url+path, strings.NewReader(body))
		r.Header.Set("Origin", "https://demo.test")
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(cookie)
		if method != "GET" {
			r.Header.Set("X-Adventure-Generation", generation)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
}

func TestMySQLAnswer(t *testing.T) {
	request := mysqlTrip(t, 3)
	const answer = `{"revision":1,"pointId":"tula-1","answerIds":["c","a"]}`
	submit := func() *httptest.ResponseRecorder { return request("POST", "/answer", answer) }
	raceCommands(t, submit, submit)

	// Сервер записал ответ, но клиент не получил тело и повторил ту же команду.
	checkConflict(t, submit(), "revision_conflict")
	w := request("GET", "", "")
	var view service.View
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Revision != 2 || view.Stage != "travelling" || view.Position != 3 ||
		len(view.Passport) != 1 || view.Passport[0].PointID != "tula-1" || view.Route == nil || len(view.Route.Points) != 5 {
		t.Fatal("не восстановлена единственная открытка")
	}
	if task := view.Route.Points[1].Task; task == nil || task.Attempts != 1 || task.Result != "correct" {
		t.Fatal("ожидалась одна успешная попытка")
	}
	retry := request("POST", "/answer", `{"revision":2,"pointId":"tula-1","answerIds":["a"]}`)
	checkConflict(t, retry, "action_unavailable")
	if after := request("GET", "", ""); after.Code != 200 || after.Body.String() != w.Body.String() {
		t.Fatal("повтор изменил решенное задание")
	}

	reset := request("POST", "/restart", `{"revision":2}`)
	checkConflict(t, submit(), "revision_conflict")
	after := request("GET", "", "")
	var form service.View
	if reset.Code != 200 || after.Code != 200 || reset.Body.String() != after.Body.String() ||
		json.Unmarshal(after.Body.Bytes(), &form) != nil || form.Stage != "form" || form.Revision != 3 ||
		form.Route != nil || len(form.Passport) != 0 {
		t.Fatal("запоздавший ответ изменил состояние после перезапуска")
	}
}

func TestMySQLAnswerFinish(t *testing.T) {
	for _, order := range []string{"concurrent", "answer_first", "finish_first"} {
		t.Run(order, func(t *testing.T) { checkAnswerFinish(t, order) })
	}
}

func checkAnswerFinish(t *testing.T, order string) {
	request := mysqlTrip(t, 5)
	answer := func() *httptest.ResponseRecorder {
		return request("POST", "/answer", `{"revision":1,"pointId":"tula-4","answerIds":["a","c"]}`)
	}
	finish := func() *httptest.ResponseRecorder {
		return request("POST", "/finish", `{"revision":1}`)
	}
	var winner *httptest.ResponseRecorder
	var index int
	switch order {
	case "concurrent":
		index, winner = raceCommands(t, answer, finish)
	case "answer_first":
		index, winner = 0, answer()
		checkConflict(t, finish(), "revision_conflict")
	case "finish_first":
		index, winner = 1, finish()
		checkConflict(t, answer(), "revision_conflict")
	}
	checkConflict(t, answer(), "revision_conflict")
	checkConflict(t, finish(), "revision_conflict")

	restore := func(w *httptest.ResponseRecorder, revision uint64) service.View {
		t.Helper()
		got := request("GET", "", "")
		var view service.View
		if w.Code != 200 || got.Code != 200 || got.Body.String() != w.Body.String() ||
			json.Unmarshal(got.Body.Bytes(), &view) != nil || view.Revision != revision || view.Position != 5 ||
			view.Route == nil || len(view.Route.Points) != 5 || view.Route.Points[4].Task == nil {
			t.Fatal("GET не восстановил результат команды на пятой точке")
		}
		return view
	}
	view := restore(winner, 2)
	want := model.TaskResult{Result: "unanswered"}
	wantCards := 0
	if index == 0 {
		wantCards = 1
		want = model.TaskResult{Attempts: 1, Result: "correct"}
		if view.Stage != "travelling" || view.Summary != nil || view.Route.Points[4].Task.TaskResult != want ||
			len(view.Passport) != 1 || view.Passport[0].PointID != "tula-4" {
			t.Fatal("после ответа ожидались одна открытка и незавершенная поездка")
		}
		view = restore(request("POST", "/finish", `{"revision":2}`), 3)
	}
	if view.Stage != "finished" || view.Summary == nil || len(view.Summary.VisitedPointIDs) != 5 ||
		view.Route.Points[4].Task.TaskResult != want || view.Summary.CompletedCount != wantCards ||
		len(view.Passport) != wantCards || (len(view.Passport) == 1 && view.Passport[0].PointID != "tula-4") {
		t.Fatal("попытки, итог или паспорт не соответствуют победившей команде")
	}
}

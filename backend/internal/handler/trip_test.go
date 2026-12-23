package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestTripCommands(t *testing.T) {
	store := &testStore{state: model.InitialState()}
	h := testAdventure(t, store)
	first := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	cookie := first.Result().Cookies()[0]
	revision := 0
	post := func(action string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", path+"/"+action, strings.NewReader(fmt.Sprintf(`{"revision":%d}`, revision)))
		r.AddCookie(cookie)
		r.Header.Set("X-Adventure-Generation", first.Header().Get("X-Adventure-Generation"))
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json")
		before, _ := json.Marshal(store.state)
		if status == 409 {
			send(t, h, r, status, "action_unavailable")
			after, _ := json.Marshal(store.state)
			if string(before) != string(after) {
				t.Fatalf("%s изменил состояние при отказе", action)
			}
			return
		}
		w := send(t, h, r, status, "")
		revision++
		var view struct {
			Stage              string
			Position, Revision int
			Route              struct{ Points []map[string]any }
			Summary            json.RawMessage
		}
		if json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Revision != revision || len(view.Route.Points) != 5 {
			t.Fatalf("неверный ответ на %s: %s", action, w.Body.String())
		}
		if action == "finish" {
			if view.Stage != "finished" || view.Position != 5 || view.Summary == nil {
				t.Fatal("нет итогов поездки")
			}
		} else if view.Stage != "travelling" || view.Position != revision-1 || view.Summary != nil {
			t.Fatalf("неверный этап или позиция после %s", action)
		}
		for i, p := range view.Route.Points {
			if p["pointId"] != fmt.Sprintf("tula-%d", i) {
				t.Fatal("изменился порядок точек")
			}
			if i >= view.Position {
				if len(p) != 4 || p["name"] == nil || p["x"] == nil || p["y"] == nil {
					t.Fatal("лишние или пропущенные поля закрытой точки")
				}
				continue
			}
			task, ok := p["task"].(map[string]any)
			if len(p) != 6 || p["story"] != "Тестовая история" || !ok || len(task) != 5 ||
				task["type"] == nil || task["question"] == nil || task["options"] == nil ||
				task["attempts"] != float64(0) || task["result"] != "unanswered" {
				t.Fatalf("нарушен контракт открытой точки %d", i)
			}
		}
	}

	post("start", 409)
	store.state = model.State{Stage: "revealed", RouteID: "route-tula"}
	post("advance", 409)
	post("finish", 409)
	post("start", 200)
	post("start", 409)
	for range 5 {
		post("finish", 409)
		post("advance", 200)
	}
	post("advance", 409)
	post("finish", 200)
	for _, action := range []string{"start", "advance", "finish"} {
		post(action, 409)
	}
}

func TestFinishAfterSessionReplacement(t *testing.T) {
	const header = "X-Adventure-Generation"
	store := &testStore{state: model.State{Stage: "travelling", Position: 5, RouteID: "route-tula"}}
	h := testAdventure(t, store)
	old := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	current := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	cookie := current.Result().Cookies()[0]
	generation := current.Header().Get(header)
	oldGeneration := old.Header().Get(header)
	if generation == "" || oldGeneration == "" || generation == oldGeneration || generation == cookie.Value {
		t.Fatal("нет отдельного идентификатора для каждой сессии")
	}
	read := httptest.NewRequest("GET", path, nil)
	read.AddCookie(cookie)
	if send(t, h, read, 200, "").Header().Get(header) != generation {
		t.Fatal("повторное чтение изменило поколение")
	}
	finish := func(values ...string) *http.Request {
		r := httptest.NewRequest("POST", path+"/finish", strings.NewReader(`{"revision":8}`))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		for _, value := range values {
			r.Header.Add(header, value)
		}
		return r
	}
	for _, request := range []*http.Request{finish(oldGeneration), finish(), finish(generation, generation)} {
		send(t, h, request, 409, "revision_conflict")
		if store.state.Stage != "travelling" {
			t.Fatal("чужая команда завершила поездку")
		}
	}
	send(t, h, finish(generation), 200, "")
}

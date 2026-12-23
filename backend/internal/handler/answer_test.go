package handler

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestAnswer(t *testing.T) {
	store := &testStore{state: model.State{Stage: "travelling", RouteID: "route-tula", Position: 3}}
	h := testAdventure(t, store)
	first := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	cookie := first.Result().Cookies()[0]
	revision := 0
	submit := func(point, ids string, status int, field string) service.View {
		t.Helper()
		body := fmt.Sprintf(`{"revision":%d,"pointId":%q,"answerIds":%s}`, revision, point, ids)
		r := httptest.NewRequest("POST", path+"/answer", strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("X-Adventure-Generation", first.Header().Get("X-Adventure-Generation"))
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json")
		position := store.state.Position
		before, _ := json.Marshal(store.state)
		w := send(t, h, r, status, "")
		var view service.View
		if status != 200 {
			after, _ := json.Marshal(store.state)
			var problem apiError
			if string(before) != string(after) || json.Unmarshal(w.Body.Bytes(), &problem) != nil ||
				(status == 409 && problem.Code != "action_unavailable") ||
				(status == 422 && (problem.Code != "validation_error" || problem.Fields[field] == "")) {
				t.Fatalf("отказ изменил состояние или вернул неверную ошибку: %s", w.Body.String())
			}
			return view
		}
		revision++
		if json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Revision != uint64(revision) ||
			view.Stage != "travelling" || view.Position != position || view.Passport == nil ||
			view.Route == nil || len(view.Route.Points) != 5 {
			t.Fatalf("неверная проекция поездки: %s", w.Body.String())
		}
		for _, key := range []string{`"answer":`, `"answerIds":`, `"source":`, `"postcard":`} {
			if strings.Contains(w.Body.String(), key) {
				t.Fatalf("раскрыто служебное поле %s", key)
			}
		}
		return view
	}

	submit("", `["a"]`, 422, "pointId")
	submit("yaroslavl-0", `["b"]`, 422, "pointId")
	submit("tula-3", `["b"]`, 409, "")
	for _, tc := range []struct{ point, ids string }{
		{"tula-0", `null`}, {"tula-0", `"b"`}, {"tula-0", `[null]`},
		{"tula-0", `["a","b"]`}, {"tula-0", `["x"]`},
		{"tula-1", `[]`}, {"tula-1", `["a","a"]`}, {"tula-1", `["a","x"]`},
		{"tula-2", `["a","c"]`}, {"tula-2", `["a","b","a"]`}, {"tula-2", `["b","c","x"]`},
	} {
		submit(tc.point, tc.ids, 422, "answerIds")
	}
	for _, tc := range []struct {
		index        int
		wrong, right string
	}{
		{2, `["a","b","c"]`, `["b","c","a"]`},
		{1, `["a"]`, `["c","a"]`},
		{0, `["a"]`, `["b"]`},
	} {
		id := fmt.Sprintf("tula-%d", tc.index)
		wrong := submit(id, tc.wrong, 200, "")
		task := wrong.Route.Points[tc.index].Task
		if task == nil || task.Attempts != 1 || task.Result != "incorrect" || len(wrong.Passport) != 2-tc.index {
			t.Fatalf("ошибка ответа на %s не учтена", id)
		}
		submit(id, `["x"]`, 422, "answerIds")
		right := submit(id, tc.right, 200, "")
		task = right.Route.Points[tc.index].Task
		if task == nil || task.Attempts != 2 || task.Result != "correct" || len(right.Passport) != 3-tc.index {
			t.Fatalf("не учтена повторная попытка на %s", id)
		}
		for i, card := range right.Passport {
			want := fmt.Sprintf("tula-%d", tc.index+i)
			if card.PointID != want || card.Title != want || card.ImagePath != "/postcards/"+want+".svg" {
				t.Fatalf("неверный паспорт: %v", right.Passport)
			}
		}
		submit(id, tc.right, 409, "")
		submit(id, tc.wrong, 409, "")
	}
	store.state.Position = 5
	for _, ids := range []string{`["a","b"]`, `["a","b","c"]`} {
		view := submit("tula-4", ids, 200, "")
		if view.Route.Points[4].Task.Result != "incorrect" || len(view.Passport) != 3 {
			t.Fatal("неверное множество вариантов дало награду")
		}
	}
	view := submit("tula-4", `["a","c"]`, 200, "")
	if view.Route.Points[4].Task.Attempts != 3 || len(view.Passport) != 4 {
		t.Fatal("потеряны попытки или награда на пятой точке")
	}
	store.state.Stage = "finished"
	submit("tula-3", `["b"]`, 409, "")
}

func TestAnswerFromPreviousSession(t *testing.T) {
	store := &testStore{state: model.State{Stage: "travelling", RouteID: "route-tula", Position: 1}}
	h := testAdventure(t, store)
	old := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	current := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	r := httptest.NewRequest("POST", path+"/answer", strings.NewReader(`{"revision":0,"pointId":"tula-0","answerIds":["b"]}`))
	r.AddCookie(current.Result().Cookies()[0])
	r.Header.Set(generationHeader, old.Header().Get(generationHeader))
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Content-Type", "application/json")
	send(t, h, r, 409, "revision_conflict")
	if len(store.state.Results) != 0 {
		t.Fatal("ответ из старой вкладки изменил результаты новой поездки")
	}
}

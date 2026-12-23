package service

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestTripSummary(t *testing.T) {
	d, public := testdata.Fixture(t)
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	game := Adventure{Catalog: c}
	for _, r := range d.Routes {
		for _, tc := range []struct {
			name   string
			solved []int
		}{
			{"none", nil}, {"partial", []int{1, 4}}, {"all", []int{0, 1, 2, 3, 4}},
		} {
			t.Run(r.ID+"/"+tc.name, func(t *testing.T) {
				s := model.Session{CatalogVersion: c.CurrentVersion(), State: model.State{Stage: "revealed", RouteID: r.ID}}
				started, err := Start(s)
				if err != nil {
					t.Fatal(err)
				}
				s.State = started
				s.State.Results = make(map[string]model.TaskResult)
				var visited []string
				cards := []Postcard{}
				for i, p := range r.Points {
					s.State, err = Advance(s)
					if err != nil {
						t.Fatal(err)
					}
					visited = append(visited, p.PointID)
					view, err := game.View(s)
					if err != nil || view.Stage != "travelling" || view.Summary != nil ||
						view.Route.Points[i].Task == nil || view.Route.Points[i].Task.Result != "unanswered" {
						t.Fatalf("точка %d недоступна до завершения", i)
					}
					// Результат записывается после открытия точки, в том числе пятой.
					if slices.Contains(tc.solved, i) {
						s.State.Results[p.PointID] = model.TaskResult{Attempts: 2, Result: "correct"}
						cards = append(cards, Postcard{PointID: p.PointID, CatalogPostcard: p.Postcard})
					} else if i == 0 && len(tc.solved) > 0 {
						s.State.Results[p.PointID] = model.TaskResult{Attempts: 1, Result: "incorrect"}
					}
				}
				s.State, err = Finish(s)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(s.State)
				if err != nil {
					t.Fatal(err)
				}
				s.State, err = model.DecodeState(raw)
				if err != nil {
					t.Fatal(err)
				}
				view, err := game.View(s)
				want := &Summary{VisitedPointIDs: visited, CompletedCount: len(tc.solved)}
				if err != nil || view.Stage != "finished" || !reflect.DeepEqual(view.Summary, want) || !reflect.DeepEqual(view.Passport, cards) {
					t.Fatalf("неверный итог: %+v, паспорт: %+v, ошибка: %v", view.Summary, view.Passport, err)
				}
				for i, p := range view.Route.Points {
					want, ok := s.State.Results[visited[i]]
					if !ok {
						want.Result = "unanswered"
					}
					if p.PointID != visited[i] || p.Story != r.Points[i].Story || p.Task == nil || p.Task.TaskResult != want {
						t.Fatalf("потеряно содержимое точки %d", i)
					}
				}
			})
		}
	}
}

func TestTripInvalidState(t *testing.T) {
	d, public := testdata.Fixture(t)
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	game := Adventure{Catalog: c}
	for _, tc := range []struct {
		stage    string
		position int
		id       string
		attempts int
		result   string
	}{
		{"revealed", 1, "", 0, ""},
		{"travelling", -1, "", 0, ""},
		{"travelling", 6, "", 0, ""},
		{"finished", 4, "", 0, ""},
		{"travelling", 1, "tula-1", 1, "correct"},
		{"finished", 5, "vladimir-0", 1, "correct"},
		{"travelling", 1, "tula-0", 0, "correct"},
		{"travelling", 1, "tula-0", 1, "unanswered"},
		{"travelling", 1, "tula-0", 1, "unknown"},
	} {
		state := model.State{Stage: tc.stage, RouteID: "rail-south", Position: tc.position}
		if tc.id != "" {
			state.Results = map[string]model.TaskResult{tc.id: {Attempts: tc.attempts, Result: tc.result}}
		}
		if game.ValidState(c.CurrentVersion(), state) {
			t.Errorf("принято поврежденное состояние %+v", state)
		}
	}
}

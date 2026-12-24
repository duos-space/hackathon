package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestProfileProjection(t *testing.T) {
	a := service.Adventure{Catalog: bundledCatalog(t)}
	raw, err := os.ReadFile("../docs/api/fixtures/search.json")
	if err != nil {
		t.Fatal(err)
	}
	var query model.Search
	if err := json.Unmarshal(raw, &query); err != nil {
		t.Fatal(err)
	}
	s := model.Session{CatalogVersion: a.Catalog.CurrentVersion(), State: model.InitialState()}
	s.State, err = a.Search(t.Context(), s, query)
	if err != nil || len(s.State.Selection.Envelopes) != 3 {
		t.Fatalf("подбор: %v", err)
	}
	for _, e := range s.State.Selection.Envelopes {
		t.Run(e.CatalogOfferID, func(t *testing.T) {
			state, err := a.Reveal(s, e.ID)
			if err != nil {
				t.Fatal(err)
			}
			trip := model.SavedTrip{ID: "trip", Session: model.Session{CatalogVersion: s.CatalogVersion, State: state}}
			view, err := a.TripSnapshot(trip)
			if err != nil || view.Itinerary == nil || view.Itinerary.Total != e.Trip.Quote.TotalKopecks || view.Itinerary.Adults != query.Adults || view.Itinerary.Children != query.Children || view.Itinerary.CheckOut == "" || len(view.Map.Points) != 5 || len(view.Map.Line) != 6 {
				t.Fatalf("потеряны условия %v", err)
			}
			for i, p := range view.Adventure.Route.Points {
				if p.PointID != view.Map.Points[i].PointID || p.Story != "" || p.Task != nil {
					t.Fatal("точки перепутаны или раскрыты раньше времени")
				}
			}
			invalid := trip
			invalid.Session.State.Chosen = nil
			invalid.OrderID = "order"
			if _, err := a.TripSnapshot(invalid); err != model.ErrInvalidState {
				t.Fatalf("заказ без расчета: %v", err)
			}
			first := view.Map.Points[0].PointID
			state, err = service.Start(model.Session{State: state})
			if err != nil || state.PreviousOffers != nil {
				t.Fatal("после старта нужно оставить только выбранный маршрут")
			}
			state.Position = 1
			state.Results = map[string]model.TaskResult{first: {Result: "correct", Attempts: 2}}
			trip.Session.State = state
			view, err = a.TripSnapshot(trip)
			if err != nil || view.Sequence != 1 || len(view.Adventure.Passport) != 1 || view.Adventure.Route.Points[0].Task == nil || view.Adventure.Route.Points[1].Task != nil {
				t.Fatalf("ошибка текущей поездки %v", err)
			}
			state.Stage = "finished"
			state.Position = 5
			trip.Session.State = state
			view, err = a.TripSnapshot(trip)
			if err != nil || view.Adventure.Summary == nil || view.Adventure.Summary.CompletedCount != 1 || len(view.Adventure.Summary.VisitedPointIDs) != 5 || view.Adventure.Route.Points[4].Task.Result != "unanswered" {
				t.Fatalf("ошибка итогов %v", err)
			}
			encoded, err := json.Marshal(view)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{`"answer"`, `"documents"`, `"chosen"`, `"Seats"`, `"passengers"`} {
				if strings.Contains(string(encoded), secret) {
					t.Errorf("закрытое поле %s", secret)
				}
			}
		})
	}
}

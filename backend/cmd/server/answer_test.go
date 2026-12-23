package main

import (
	"slices"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestBundledAnswers(t *testing.T) {
	game := service.Adventure{Catalog: bundledCatalog(t)}
	v, err := game.Catalog.Version("demo-v1")
	if err != nil {
		t.Fatal(err)
	}
	for _, offer := range v.Offers() {
		route, err := v.Route(offer.RouteID)
		if err != nil {
			t.Fatal(err)
		}
		s := model.Session{CatalogVersion: "demo-v1", State: model.State{
			Stage: "travelling", RouteID: route.ID, Position: len(route.Points),
		}}
		// Возвращаемся от последней точки к первой. Паспорт должен сохранить порядок маршрута.
		for _, point := range slices.Backward(route.Points) {
			ids := slices.Clone(point.Task.Answer)
			if point.Task.Type == "multiple" {
				slices.Reverse(ids)
			}
			next, err := game.Answer(s, point.PointID, ids)
			if err != nil || next.Results[point.PointID].Result != "correct" || len(next.Results) != len(s.State.Results)+1 {
				t.Fatalf("не удалось решить %s без изменения прежнего снимка: %v", point.PointID, err)
			}
			s.State = next
		}
		s.State, err = service.Finish(s)
		if err != nil {
			t.Fatal(err)
		}
		view, err := game.View(s)
		if err != nil || view.Summary == nil || view.Summary.CompletedCount != 5 || len(view.Passport) != 5 {
			t.Fatalf("неполный итог маршрута %s: %v", route.ID, err)
		}
		for i, p := range route.Points {
			if card := view.Passport[i]; card.PointID != p.PointID || card.CatalogPostcard != p.Postcard {
				t.Fatalf("открытка не соответствует точке %s", p.PointID)
			}
		}
	}
}

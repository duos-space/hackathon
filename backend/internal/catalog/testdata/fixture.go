// Package testdata готовит синтетические маршруты для тестов каталога, сервиса и HTTP.
package testdata

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"testing"
	"testing/fstest"

	"github.com/duos-space/hackathon/backend/internal/model"
)

//go:embed form.json
var form []byte

type Dataset struct {
	SearchUpgradeFrom string               `json:"searchUpgradeFrom,omitempty"`
	Dictionaries      model.Dictionaries   `json:"dictionaries"`
	Demo              model.Search         `json:"demo"`
	Offers            []model.CatalogOffer `json:"offers"`
	Routes            []model.CatalogRoute `json:"routes"`
}

// Анкета и справочники совпадают с offers-3 из #6. Точки синтетические, без авторских данных #9.
func Fixture(t *testing.T) (Dataset, fstest.MapFS) {
	t.Helper()
	var d Dataset
	if err := json.Unmarshal(form, &d); err != nil {
		t.Fatal(err)
	}
	public := fstest.MapFS{}
	for i, dest := range []string{"yaroslavl", "tula", "vladimir"} {
		r := model.CatalogRoute{ID: []string{"rail-north", "rail-south", "rail-east"}[i], DestinationCityID: dest}
		r.Origin = model.Coordinate{Lat: 55, Lon: 37}
		for j, kind := range []string{"single", "multiple", "order", "single", "multiple"} {
			id := fmt.Sprintf("%s-%d", dest, j)
			x, y := float64(j)/4, 1-float64(j)/4
			path := "postcards/" + id + ".svg"
			public[path] = &fstest.MapFile{Data: []byte("<svg/>")}
			answer := map[string][]string{"single": {"b"}, "multiple": {"a", "c"}, "order": {"b", "c", "a"}}
			r.Points = append(r.Points, model.CatalogPoint{
				PointID: id, Name: id, X: &x, Y: &y, Story: "Тестовая история", Source: "https://example.org/" + id,
				Coordinates: model.Coordinate{Lat: 56 + float64(j), Lon: 37 + float64(i)},
				Task: model.CatalogTask{Type: kind, Question: "Вопрос", Answer: answer[kind],
					Options: []model.CatalogOption{{ID: "a", Text: "А"}, {ID: "b", Text: "Б"}, {ID: "c", Text: "В"}}},
				Postcard: model.CatalogPostcard{Title: id, ImagePath: "/" + path},
			})
		}
		d.Routes = append(d.Routes, r)
		price := []int{3600, 2400, 4800}[i]
		d.Offers = append(d.Offers, model.CatalogOffer{
			ID: "offer-" + dest, RouteID: r.ID, OriginCityID: "moscow", Transport: "train",
			DateFrom: "2026-12-26", DateTo: "2026-12-28", DurationDays: 3, TravelMinutes: []int{155, 120, 240}[i],
			MaxAdults: 2, MaxChildren: 1, AdultPriceRub: price, ChildPriceRub: price / 2,
			Mood: d.Dictionaries.Moods[i].ID, Atmosphere: "Зима", Hints: []string{"Парк"},
		})
	}
	return d, public
}

func Files(t *testing.T, d Dataset) fstest.MapFS {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	id := d.Dictionaries.CatalogVersion
	return fstest.MapFS{"current.txt": {Data: []byte(id + "\n")}, id + ".json": {Data: raw}}
}

package handler

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

// В профиле и на карте координаты одной поездки должны совпадать.
// Сравниваем публичную форму данных, независимо от типов внутри сервера.
func TestTripAndPositionUseOneMap(t *testing.T) {
	versions, err := catalog.LoadBundled(os.DirFS("../../../frontend/public"))
	if err != nil {
		t.Fatal(err)
	}
	game := service.Adventure{Catalog: versions}
	for _, route := range []string{"rail-north", "rail-south", "rail-east"} {
		t.Run(route, func(t *testing.T) {
			s := model.Session{CatalogVersion: versions.CurrentVersion(), State: model.State{Stage: "travelling", RouteID: route}}
			saved, err := game.TripSnapshot(model.SavedTrip{Session: s, ID: "trip-01"})
			if err != nil {
				t.Fatal(err)
			}
			positions := Positions{Store: recordedTrip{s}, Game: game}
			live, err := positions.snapshot(t.Context(), [32]byte{}, "trip-01")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(saved.Map)
			if err != nil {
				t.Fatal(err)
			}
			var profile model.RouteMap
			if err = json.Unmarshal(raw, &profile); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(profile, *live.Map) {
				t.Error("Координаты или линия в профиле расходятся с текущей картой")
			}
		})
	}
}

// Добавление маршрута в валидный каталог не требует ручной таблицы в профиле.
func TestTripSnapshotAcceptsCatalogPointIDs(t *testing.T) {
	data, public := testdata.Fixture(t)
	versions, err := catalog.Load(testdata.Files(t, data), public)
	if err != nil {
		t.Fatal(err)
	}
	game := service.Adventure{Catalog: versions}
	s := model.Session{CatalogVersion: versions.CurrentVersion(), State: model.InitialState()}
	s.State, err = game.Search(t.Context(), s, data.Demo)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.State.Selection.Envelopes) == 0 {
		t.Fatal("Не получены конверты")
	}
	s.State, err = game.Reveal(s, s.State.Selection.Envelopes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = game.TripSnapshot(model.SavedTrip{Session: s, ID: "trip-01"}); err != nil {
		t.Fatalf("Не удалось получить снимок раскрытого маршрута из каталога: %v", err)
	}
}

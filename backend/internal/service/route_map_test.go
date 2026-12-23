package service

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestDemoRouteMaps(t *testing.T) {
	c, err := catalog.LoadBundled(os.DirFS("../../../frontend/public"))
	if err != nil {
		t.Fatal(err)
	}
	game := Adventure{Catalog: c}
	session := model.Session{CatalogVersion: "demo-v1", State: model.State{Stage: "form"}}
	if v, err := game.View(session); err != nil || v.Map != nil {
		t.Fatalf("карта до раскрытия: %v, %v", v.Map, err)
	}
	for id, last := range map[string]model.Coordinate{
		"rail-north": {Lat: 57.6256, Lon: 39.8353},
		"rail-south": {Lat: 54.19986, Lon: 37.57726},
		"rail-east":  {Lat: 56.12953, Lon: 40.41999},
	} {
		t.Run(id, func(t *testing.T) {
			session.State = model.State{Stage: "revealed", RouteID: id}
			v, err := game.View(session)
			if err != nil || v.Map == nil || len(v.Map.Points) != model.RoutePointCount || len(v.Map.Line) != model.RoutePointCount+1 {
				t.Fatalf("карта маршрута: %v, %v", v.Map, err)
			}
			if v.Map.Line[model.RoutePointCount] != last {
				t.Fatalf("неверное назначение: %v", v.Map.Line)
			}
			for i, p := range v.Route.Points {
				stop := v.Map.Points[i]
				if stop.PointID != p.PointID || stop.Coordinate != v.Map.Line[i+1] || stop.Lat < 54 || stop.Lat > 58 || stop.Lon < 37 || stop.Lon > 41 {
					t.Fatalf("точка %d не соответствует маршруту: %+v", i+1, stop)
				}
				previous := v.Map.Line[i]
				if (id == "rail-north" && stop.Lat <= previous.Lat) ||
					(id == "rail-south" && stop.Lat >= previous.Lat) ||
					(id == "rail-east" && stop.Lon <= previous.Lon) {
					t.Fatalf("нарушен порядок демомаршрута у %s", p.Name)
				}
			}
			raw, err := json.Marshal(v)
			if err != nil || bytes.Contains(raw, []byte(`"map"`)) || bytes.Contains(raw, []byte(`"lat"`)) {
				t.Fatalf("изменена базовая проекция adventure: %s, %v", raw, err)
			}
		})
	}
}

package catalog

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
)

func fixture(t *testing.T) (dataset, fstest.MapFS) {
	d, public := testdata.Fixture(t)
	return dataset(d), public
}

func files(t *testing.T, d dataset) fstest.MapFS {
	return testdata.Files(t, testdata.Dataset(d))
}

func TestRequiredNumbers(t *testing.T) {
	d, public := fixture(t)
	d.Demo.Children = 0
	d.Offers[2].MaxChildren = 0
	d.Offers[2].ChildPriceRub = 0
	d.Routes[2].Origin.Lat, d.Routes[2].Origin.Lon = 0, 0
	d.Routes[2].Points[0].Coordinates.Lat, d.Routes[2].Points[0].Coordinates.Lon = -90, -180
	d.Routes[2].Points[1].Coordinates.Lat, d.Routes[2].Points[1].Coordinates.Lon = 90, 180
	data := files(t, d)
	if c, err := Load(data, public); err != nil || !c.Ready() {
		t.Fatalf("явные нули в данных детей и координатах допустимы: %v", err)
	}
	file := data[d.Dictionaries.CatalogVersion+".json"]
	var raw map[string]any
	if err := json.Unmarshal(file.Data, &raw); err != nil {
		t.Fatal(err)
	}
	route := raw["routes"].([]any)[2].(map[string]any)
	for _, group := range []struct {
		name   string
		object map[string]any
		fields []string
	}{
		{"demo", raw["demo"].(map[string]any), []string{"durationDays", "budgetRub", "adults", "children", "maxTravelMinutes"}},
		{"offer", raw["offers"].([]any)[2].(map[string]any), []string{"durationDays", "travelMinutes", "maxAdults", "maxChildren", "adultPriceRub", "childPriceRub"}},
		{"point", route["points"].([]any)[0].(map[string]any), []string{"x", "y"}},
		{"origin", route["origin"].(map[string]any), []string{"lat", "lon"}},
		{"coordinates", route["points"].([]any)[0].(map[string]any)["coordinates"].(map[string]any), []string{"lat", "lon"}},
	} {
		for _, field := range group.fields {
			original := group.object[field]
			for _, kind := range []string{"missing", "null"} {
				t.Run(group.name+"/"+field+"/"+kind, func(t *testing.T) {
					if kind == "missing" {
						delete(group.object, field)
					} else {
						group.object[field] = nil
					}
					var err error
					file.Data, err = json.Marshal(raw)
					if err != nil {
						t.Fatal(err)
					}
					if c, err := Load(data, public); err == nil || c.Ready() {
						t.Fatal("каталог принят без обязательного числа")
					}
				})
			}
			group.object[field] = original
		}
	}
}

func TestRequiredChildFields(t *testing.T) {
	for _, field := range []string{"children", "maxChildren", "childPriceRub"} {
		t.Run(field, func(t *testing.T) {
			d, public := fixture(t)
			d.Demo.BudgetRub = 11999
			if field == "maxChildren" {
				// Нулевой лимит подходит группе без детей.
				d.Demo.Children = 0
			} else if c, err := Load(files(t, d), public); err == nil || c.Ready() {
				t.Fatal("принято направление дороже бюджета")
			}
			data := files(t, d)
			file := data["demo-v1.json"]
			var raw map[string]any
			if err := json.Unmarshal(file.Data, &raw); err != nil {
				t.Fatal(err)
			}
			target := raw["demo"].(map[string]any)
			if field != "children" {
				target = raw["offers"].([]any)[2].(map[string]any)
			}
			for _, tc := range []struct {
				name  string
				value any
				ready bool
			}{{"missing", nil, false}, {"null", nil, false}, {"zero", 0, true}, {"negative", -1, false}} {
				t.Run(tc.name, func(t *testing.T) {
					if tc.name == "missing" {
						delete(target, field)
					} else {
						target[field] = tc.value
					}
					var err error
					file.Data, err = json.Marshal(raw)
					if err != nil {
						t.Fatal(err)
					}
					c, err := Load(data, public)
					if (err == nil) != tc.ready || c.Ready() != tc.ready {
						t.Fatalf("готовность %t, ожидалась %t, ошибка %v", c.Ready(), tc.ready, err)
					}
				})
			}
		})
	}
}

func TestBundledVersionsMatchDisk(t *testing.T) {
	public := os.DirFS("../../../frontend/public")
	disk, err := Load(os.DirFS("data"), public)
	if err != nil {
		t.Fatal(err)
	}
	build, err := LoadBundled(public)
	if err != nil {
		t.Fatal(err)
	}
	if build.CurrentVersion() != disk.CurrentVersion() || !reflect.DeepEqual(build.versions, disk.versions) {
		t.Fatal("версии каталога на диске и в сборке различаются")
	}
}

func TestVersionPinning(t *testing.T) {
	d, public := fixture(t)
	data := files(t, d)
	first, err := Load(data, public)
	if err != nil || !first.Ready() {
		t.Fatalf("загрузка: %v", err)
	}
	pinned := first.CurrentVersion()
	d.Dictionaries.CatalogVersion = "demo-v2"
	d.Routes[0].Points[0].Story = "Новая история"
	next := files(t, d)
	next["demo-v1.json"] = data["demo-v1.json"]
	c, err := Load(next, public)
	if err != nil || c.CurrentVersion() != "demo-v2" {
		t.Fatalf("смена версии: %v", err)
	}
	for id, want := range map[string]string{pinned: "Тестовая история", c.CurrentVersion(): "Новая история"} {
		v, err := c.Version(id)
		if err != nil {
			t.Fatal(err)
		}
		r, err := v.Route("rail-north")
		dict, dictErr := c.Dictionaries(id)
		if err != nil || r.Points[0].Story != want || dictErr != nil || dict.CatalogVersion != id {
			t.Fatalf("подмена данных %s", id)
		}
		if _, err := v.Route("missing"); !errors.Is(err, ErrUnavailable) {
			t.Fatal("подмена маршрута")
		}
	}
	delete(next, "demo-v1.json")
	c, err = Load(next, public)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{pinned, "", "DEMO-V2"} {
		if v, err := c.Version(id); v != nil || !errors.Is(err, ErrUnavailable) {
			t.Fatalf("подмена версии %q", id)
		}
	}
}

func TestDataIsolation(t *testing.T) {
	d, public := fixture(t)
	c, err := Load(files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.Version(c.CurrentVersion())
	if err != nil {
		t.Fatal(err)
	}
	v.Dictionaries().Cities[0].Label = "другое"
	v.Offers()[0].Hints[0] = "другая"
	r, err := v.Route(d.Routes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	*r.Points[0].X = 1
	r.Points[0].Task.Answer[0] = "a"
	r.Points[0].Task.Options[0].Text = "другой"
	got, err := v.Route(r.ID)
	if err != nil || !reflect.DeepEqual(got, d.Routes[0]) || !reflect.DeepEqual(v.Offers(), d.Offers) ||
		!reflect.DeepEqual(v.Dictionaries(), d.Dictionaries) {
		t.Fatal("данные каталога изменены через выданную копию")
	}
	raw, err := json.Marshal(v.Dictionaries())
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err = json.Unmarshal(raw, &keys); err != nil || len(keys) != 5 {
		t.Fatal("лишние поля публичного справочника")
	}
	for _, key := range []string{"cities", "originCityIds", "moods", "transports", "catalogVersion"} {
		if keys[key] == nil {
			t.Errorf("нет %s", key)
		}
	}
}

func TestOfferTextRejectsCityNamesAndCodes(t *testing.T) {
	base, _ := fixture(t)
	for _, city := range base.Dictionaries.Cities {
		for _, token := range []string{city.ID, city.Label} {
			for _, field := range []string{"atmosphere", "hints"} {
				t.Run(field+"/"+token, func(t *testing.T) {
					d, public := fixture(t)
					text := "Зима-" + strings.ToUpper(token) + "-снег"
					if field == "atmosphere" {
						d.Offers[0].Atmosphere = text
					} else {
						d.Offers[0].Hints = []string{"Парк", text}
					}
					if c, err := Load(files(t, d), public); err == nil || c.Ready() {
						t.Fatal("принят конверт с кодом или названием города")
					}
				})
			}
		}
	}
}

func TestOfferTextRejectsCoordinates(t *testing.T) {
	for _, text := range []string{
		"Место встречи (57.6261, 39.8845).",
		"Зимний вечер (0,45; 0,65)",
		"У реки -57.6261 +39.8845",
		"Уютный двор 57.6261° N, 39.8845° E",
		"На карте x=0,45, y=0,65",
		"Широта 57.6261, долгота 39.8845",
		"57.6261° с. ш., 39.8845° в. д.",
		"57,6261° с. ш., 39,8845° в. д.",
		"57,6261° с. ш, 39,8845° в. д",
		"57.6261 СШ 39.8845 ВД",
		"Даты ярмарки 24.12, 25.12. Место 57.6261, 39.8845",
		"Дни ярмарки 24.12, 25.12. Координаты 24.12, 25.12",
		"Даты 24.12, 25.1234",
		"Даты 31.02, 25.12",
		"24.12, 25.12",
		"Дни ярмарки 24.12, 25.12 и 26.12. Место 57.6261, 39.8845",
		"Координаты 24.12, 25.12",
		"Координаты 24.12, 25.12 и 26.12",
		"Место 57.6261, 24.12, 25.12 и 26.12",
	} {
		for _, field := range []string{"atmosphere", "hints"} {
			t.Run(field+"/"+text, func(t *testing.T) {
				d, public := fixture(t)
				if field == "atmosphere" {
					d.Offers[0].Atmosphere = text
				} else {
					d.Offers[0].Hints = []string{"Парк", text}
				}
				if c, err := Load(files(t, d), public); err == nil || c.Ready() {
					t.Fatal("принят конверт с координатами")
				}
			})
		}
	}
	for _, text := range []string{
		"До реки 1,5 км, прогулка займет 30 минут",
		"Дни ярмарки 24.12.2026, 25.12.2026",
		"Дни ярмарки 24.12, 25.12 и 26.12",
		"Дни ярмарки 24.12, 25.12",
		"Ярмарка 24.12, 25.12 и 26.12",
		"Ярмарка 24.12, 25.12.",
		"Даты: 29.02, 1.03",
		"Даты показа 24.12, 25.12, 26.12",
		"Дни ярмарки 24.12, 25.12. Даты показа 1.01, 2.01",
		"В пути 1,5 часа, еще 2,5 в дороге",
	} {
		t.Run(text, func(t *testing.T) {
			d, public := fixture(t)
			d.Offers[0].Atmosphere = text
			d.Offers[0].Hints = []string{"Парк", text}
			if _, err := Load(files(t, d), public); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInvalidCatalog(t *testing.T) {
	for name, change := range map[string]func(*dataset){
		"duplicate city":        func(d *dataset) { d.Dictionaries.Cities[1].ID = "vladimir" },
		"unknown origin":        func(d *dataset) { d.Dictionaries.OriginCityIDs = append(d.Dictionaries.OriginCityIDs, "bad") },
		"city in hints":         func(d *dataset) { d.Offers[0].Hints = []string{"Парк", "город ТуЛа"} },
		"city in atmosphere":    func(d *dataset) { d.Offers[1].Atmosphere = "Winter-MOSCOW" },
		"unknown mood":          func(d *dataset) { d.Offers[0].Mood = "bad" },
		"unknown transport":     func(d *dataset) { d.Offers[0].Transport = "bad" },
		"duplicate offer":       func(d *dataset) { d.Offers[1].ID = d.Offers[0].ID },
		"unknown route":         func(d *dataset) { d.Offers[0].RouteID = "bad" },
		"duplicate route":       func(d *dataset) { d.Routes[1].ID = d.Routes[0].ID },
		"duplicate destination": func(d *dataset) { d.Routes[1].DestinationCityID = "yaroslavl" },
		"unknown destination":   func(d *dataset) { d.Routes[1].DestinationCityID = "bad" },
		"four points":           func(d *dataset) { d.Routes[0].Points = d.Routes[0].Points[:4] },
		"duplicate point":       func(d *dataset) { d.Routes[1].Points[0].PointID = d.Routes[0].Points[0].PointID },
		"missing x":             func(d *dataset) { d.Routes[0].Points[0].X = nil },
		"outside map":           func(d *dataset) { *d.Routes[0].Points[0].Y = 1.01 },
		"invalid latitude":      func(d *dataset) { d.Routes[0].Origin.Lat = -90.01 },
		"invalid longitude":     func(d *dataset) { d.Routes[0].Points[2].Coordinates.Lon = 180.01 },
		"empty segment":         func(d *dataset) { d.Routes[0].Origin = d.Routes[0].Points[0].Coordinates },
		"source":                func(d *dataset) { d.Routes[0].Points[0].Source = "https://" },
		"story":                 func(d *dataset) { d.Routes[0].Points[0].Story = " " },
		"outside public":        func(d *dataset) { d.Routes[0].Points[0].Postcard.ImagePath = "/postcards/../file" },
		"missing type":          func(d *dataset) { d.Routes[0].Points[2].Task.Type = "multiple" },
		"unknown type":          func(d *dataset) { d.Routes[0].Points[2].Task.Type = "sort" },
		"duplicate option":      func(d *dataset) { d.Routes[0].Points[0].Task.Options[1].ID = "a" },
		"unknown answer":        func(d *dataset) { d.Routes[0].Points[0].Task.Answer = []string{"d"} },
		"single":                func(d *dataset) { d.Routes[0].Points[0].Task.Answer = []string{"a", "b"} },
		"multiple":              func(d *dataset) { d.Routes[0].Points[1].Task.Answer = []string{"a", "a"} },
		"order":                 func(d *dataset) { d.Routes[0].Points[2].Task.Answer = []string{"a", "b"} },
		"budget":                func(d *dataset) { d.Demo.BudgetRub-- },
		"time":                  func(d *dataset) { d.Demo.MaxTravelMinutes-- },
		"children":              func(d *dataset) { d.Demo.Children++ },
		"visited":               func(d *dataset) { d.Demo.VisitedCityIDs = []string{"tula"} },
		"excluded":              func(d *dataset) { d.Demo.ExcludedCityIDs = []string{"tula"} },
		"date":                  func(d *dataset) { d.Demo.DateTo = "2026-12-32" },
		"short overlap":         func(d *dataset) { d.Offers[0].DateFrom = "2026-12-25"; d.Offers[0].DateTo = "2026-12-27" },
		"long version":          func(d *dataset) { d.Dictionaries.CatalogVersion = strings.Repeat("x", 65) },
	} {
		t.Run(name, func(t *testing.T) {
			d, public := fixture(t)
			change(&d)
			if c, err := Load(files(t, d), public); err == nil || c.Ready() {
				t.Fatal("каталог принят")
			}
		})
	}
}

func TestUnavailableFiles(t *testing.T) {
	d, public := fixture(t)
	data := files(t, d)
	reject := func() {
		t.Helper()
		if c, err := Load(data, public); err == nil || c.Ready() {
			t.Fatal("каталог принят")
		}
	}
	data["old.json"] = &fstest.MapFile{Data: []byte("{")}
	reject()
	delete(data, "old.json")
	data["current.txt"].Data = []byte("missing")
	reject()
	data = files(t, d)
	delete(public, "postcards/tula-0.svg")
	reject()
}

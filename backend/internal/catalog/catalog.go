// Package catalog загружает неизменяемые версии маршрутов при старте сервера.
package catalog

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"

	"github.com/duos-space/hackathon/backend/internal/model"
)

//go:embed all:data
var bundled embed.FS

var ErrUnavailable = errors.New("версия каталога или маршрут недоступны")

type Catalog struct {
	current  string
	versions map[string]*Version
}

type Version struct {
	data          dataset
	routes        map[string]model.CatalogRoute
	offerAlphabet string
}

type dataset struct {
	SearchUpgradeFrom string               `json:"searchUpgradeFrom,omitempty"`
	Dictionaries      model.Dictionaries   `json:"dictionaries"`
	Demo              model.Search         `json:"demo"`
	Offers            []model.CatalogOffer `json:"offers"`
	Routes            []model.CatalogRoute `json:"routes"`
}

type coordinateInput struct {
	Lat *float64 `json:"lat"`
	Lon *float64 `json:"lon"`
}

func (c coordinateInput) valid() bool {
	return c.Lat != nil && c.Lon != nil && *c.Lat >= -90 && *c.Lat <= 90 && *c.Lon >= -180 && *c.Lon <= 180
}

// Для обязательных полей с допустимым нулем отличаем число от пропуска и null.
func (d *dataset) decode(raw []byte) error {
	var input struct {
		SearchUpgradeFrom string             `json:"searchUpgradeFrom,omitempty"`
		Dictionaries      model.Dictionaries `json:"dictionaries"`
		Routes            []struct {
			model.CatalogRoute
			Origin coordinateInput `json:"origin"`
			Points []struct {
				model.CatalogPoint
				Coordinates coordinateInput `json:"coordinates"`
			} `json:"points"`
		} `json:"routes"`
		Demo struct {
			model.Search
			Children *int `json:"children"`
		} `json:"demo"`
		Offers []struct {
			model.CatalogOffer
			MaxChildren   *int `json:"maxChildren"`
			ChildPriceRub *int `json:"childPriceRub"`
		} `json:"offers"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("лишние данные после JSON")
	}
	if input.Demo.Children == nil {
		return errors.New("демоанкета: укажите children")
	}
	d.SearchUpgradeFrom = input.SearchUpgradeFrom
	d.Dictionaries = input.Dictionaries
	d.Routes = make([]model.CatalogRoute, len(input.Routes))
	for i, route := range input.Routes {
		if !route.Origin.valid() {
			return fmt.Errorf("маршрут %d: проверьте координаты отправления", i+1)
		}
		r := route.CatalogRoute
		r.Origin = model.Coordinate{Lat: *route.Origin.Lat, Lon: *route.Origin.Lon}
		previous := r.Origin
		for j, point := range route.Points {
			if !point.Coordinates.valid() {
				return fmt.Errorf("маршрут %d, точка %d: проверьте широту и долготу", i+1, j+1)
			}
			p := point.CatalogPoint
			p.Coordinates = model.Coordinate{Lat: *point.Coordinates.Lat, Lon: *point.Coordinates.Lon}
			if p.Coordinates == previous {
				return fmt.Errorf("маршрут %d, точка %d: совпадают соседние координаты", i+1, j+1)
			}
			previous = p.Coordinates
			r.Points = append(r.Points, p)
		}
		d.Routes[i] = r
	}
	d.Demo = input.Demo.Search
	d.Demo.Children = *input.Demo.Children
	d.Offers = make([]model.CatalogOffer, len(input.Offers))
	for i, offer := range input.Offers {
		if offer.MaxChildren == nil || offer.ChildPriceRub == nil {
			return fmt.Errorf("предложение %d: укажите maxChildren и childPriceRub", i+1)
		}
		d.Offers[i] = offer.CatalogOffer
		d.Offers[i].MaxChildren = *offer.MaxChildren
		d.Offers[i].ChildPriceRub = *offer.ChildPriceRub
	}
	return nil
}

func LoadBundled(public fs.FS) (*Catalog, error) {
	data, err := fs.Sub(bundled, "data")
	if err != nil {
		return nil, err
	}
	return Load(data, public)
}

// Load публикует каталог целиком только после проверки всех версий и их ресурсов.
func Load(data, public fs.FS) (*Catalog, error) {
	if data == nil || public == nil {
		return nil, ErrUnavailable
	}
	current, err := fs.ReadFile(data, "current.txt")
	if err != nil {
		return nil, err
	}
	files, err := fs.Glob(data, "*.json")
	if err != nil {
		return nil, err
	}
	c := &Catalog{current: strings.TrimSpace(string(current)), versions: make(map[string]*Version)}
	for _, name := range files {
		raw, err := fs.ReadFile(data, name)
		if err != nil {
			return nil, err
		}
		v := &Version{}
		if err := v.data.decode(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		id := v.data.Dictionaries.CatalogVersion
		if !validID(id) || len([]rune(id)) > 64 || name != id+".json" {
			return nil, fmt.Errorf("%s: неверная версия каталога", name)
		}
		if err := v.validate(public); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		c.versions[id] = v
	}
	if !c.Ready() {
		return nil, ErrUnavailable
	}
	return c, nil
}

func (c *Catalog) Ready() bool {
	return c != nil && c.HasVersion(c.current)
}

// CurrentVersion используется только при создании сессии.
func (c *Catalog) CurrentVersion() string {
	if !c.Ready() {
		return ""
	}
	return c.current
}

// SearchVersion меняет только явно замененное расписание. Произвольные
// обновления каталога не снимают закрепление версии за сессией.
func (c *Catalog) SearchVersion(id string) string {
	if c.HasVersion(id) && c.Ready() && c.versions[c.current].data.SearchUpgradeFrom == id {
		return c.current
	}
	return id
}

func (c *Catalog) HasVersion(id string) bool {
	return c != nil && c.versions[id] != nil
}

// Version требует точного совпадения с adventures.catalog_version до изменения сессии.
func (c *Catalog) Version(id string) (*Version, error) {
	if !c.HasVersion(id) {
		return nil, ErrUnavailable
	}
	return c.versions[id], nil
}

func (v *Version) Dictionaries() model.Dictionaries {
	d := v.data.Dictionaries
	d.Cities = slices.Clone(d.Cities)
	d.OriginCityIDs = slices.Clone(d.OriginCityIDs)
	d.Transports = slices.Clone(d.Transports)
	d.Moods = slices.Clone(d.Moods)
	return d
}

func (v *Version) Offers() []model.CatalogOffer {
	offers := slices.Clone(v.data.Offers)
	for i := range offers {
		offers[i].Hints = slices.Clone(offers[i].Hints)
	}
	return offers
}

func (v *Version) Route(id string) (model.CatalogRoute, error) {
	r, ok := v.routes[id]
	if !ok {
		return model.CatalogRoute{}, ErrUnavailable
	}
	r.Points = slices.Clone(r.Points)
	for i := range r.Points {
		p := &r.Points[i]
		x, y := *p.X, *p.Y
		p.X, p.Y = &x, &y
		p.Task.Options = slices.Clone(p.Task.Options)
		p.Task.Answer = slices.Clone(p.Task.Answer)
	}
	return r, nil
}

// Dictionaries возвращает только справочники версии, сохраненной в сессии.
func (c *Catalog) Dictionaries(id string) (model.Dictionaries, error) {
	v, err := c.Version(id)
	if err != nil {
		return model.Dictionaries{}, err
	}
	return v.Dictionaries(), nil
}

// DestinationID не копирует закрытое содержание точек при подборе.
func (v *Version) DestinationID(routeID string) string {
	return v.routes[routeID].DestinationCityID
}

func (v *Version) Offer(id string) (model.CatalogOffer, error) {
	for _, o := range v.data.Offers {
		if o.ID == id {
			o.Hints = slices.Clone(o.Hints)
			return o, nil
		}
	}
	return model.CatalogOffer{}, ErrUnavailable
}

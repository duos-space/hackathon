package service

import (
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// ID обозначает неизменяемый набор тестовых данных. Новые варианты получают новый ID.
var demoProfiles = []model.DemoProfile{
	{ID: "profile-1", Name: "Пассажир 1", Category: "adult", Document: "ru_internal_passport", Phone: "ru"},
	{ID: "profile-2", Name: "Пассажир 2", Category: "adult", Document: "ru_internal_passport", Phone: "ru"},
	{ID: "profile-3", Name: "Пассажир 3", Category: "child", Document: "ru_internal_passport", Phone: "ru"},
	{ID: "profile-4", Name: "Пассажир 4", Category: "adult", Document: "unsupported", Phone: "ru"},
	{ID: "profile-5", Name: "Пассажир 5", Category: "adult", Document: "ru_internal_passport", Phone: "unsupported"},
}

const PolicyVersion = 1
const PolicyPurpose = "Оформление демонстрационной поездки"

func Checkout() any {
	return map[string]any{
		"profiles": demoProfiles,
		"policy": map[string]any{
			"version": PolicyVersion, "purpose": PolicyPurpose,
			"data":       []string{"Вымышленный профиль", "Категория пассажира", "Тестовый документ и телефон", "Согласие и полномочия"},
			"recipients": []string{"Симулятор перевозчика и отеля"},
			"retention":  "До удаления данных демонстрационного стенда",
			"withdrawal": "Обратитесь в поддержку до оформления",
		},
	}
}

func DemoProfile(id string) (model.DemoProfile, error) {
	for _, p := range demoProfiles {
		if p.ID == id {
			return p, nil
		}
	}
	return model.DemoProfile{}, ValidationError{"demoProfileId": "Выберите профиль из каталога."}
}

type TripSummary struct {
	ID          string     `json:"tripId"`
	Destination string     `json:"destination"`
	Stage       string     `json:"stage"`
	OrderID     string     `json:"orderId,omitempty"`
	OrderStatus string     `json:"orderStatus,omitempty"`
	Passport    []Postcard `json:"passport,omitempty"`
}

type TripView struct {
	ID        string         `json:"tripId"`
	Version   string         `json:"routeVersion"`
	OrderID   string         `json:"orderId,omitempty"`
	Adventure View           `json:"adventure"`
	Itinerary *DemoItinerary `json:"itinerary,omitempty"`
	GameOnly  bool           `json:"gameOnly,omitempty"`
	Map       RouteMap       `json:"map"`
	Sequence  int            `json:"sequence"`
	UpdatedAt string         `json:"updatedAt"`
}

type Coordinate struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

type MapPoint struct {
	ID string `json:"pointId"`
	Coordinate
}

type RouteMap struct {
	Points []MapPoint   `json:"points"`
	Line   []Coordinate `json:"line"`
}

// Схематические координаты демостенда, отдельно от x/y игровой иллюстрации.
var demoPoints = map[string]Coordinate{
	"p1": {56.31, 38.13}, "p2": {56.39, 38.72}, "p3": {57.18, 39.41}, "p4": {57.30, 39.54}, "p5": {57.63, 39.89},
	"t1": {55.43, 37.55}, "t2": {55.15, 37.48}, "t3": {54.92, 37.41}, "t4": {54.73, 37.40}, "t5": {54.19, 37.62},
	"v1": {55.76, 37.86}, "v2": {55.78, 38.65}, "v3": {55.81, 38.97}, "v4": {55.93, 39.46}, "v5": {56.13, 40.41},
}

type DemoItinerary struct {
	Adults       int       `json:"adults"`
	Children     int       `json:"children"`
	Legs         []DemoLeg `json:"legs"`
	Hotel        string    `json:"hotel"`
	CheckIn      string    `json:"checkIn"`
	CheckOut     string    `json:"checkOut"`
	Total        int64     `json:"totalKopecks"`
	Cancellation string    `json:"cancellationTerms"`
	Early        bool      `json:"earlyDisclosure"`
}

type DemoLeg struct {
	From      string    `json:"from"`
	To        string    `json:"to"`
	Departure time.Time `json:"departure"`
	Arrival   time.Time `json:"arrival"`
	Number    string    `json:"number"`
}

// Восстановление не обращается к поставщику и не меняет исходный расчет.
func (a Adventure) TripSnapshot(t model.SavedTrip) (TripView, error) {
	s := t.Session
	v, err := a.View(s)
	if err != nil || v.Route == nil {
		return TripView{}, model.ErrInvalidState
	}
	route := RouteMap{Line: []Coordinate{{55.77, 37.65}}}
	for _, p := range v.Route.Points {
		coord, ok := demoPoints[p.PointID]
		if !ok {
			return TripView{}, model.ErrInvalidState
		}
		route.Points = append(route.Points, MapPoint{p.PointID, coord})
		route.Line = append(route.Line, coord)
	}
	view := TripView{ID: t.ID, Version: s.CatalogVersion, Adventure: v, OrderID: t.OrderID,
		Map: route, Sequence: v.Position, UpdatedAt: t.UpdatedAt}
	// Старые игры сохраняли маршрут без расчета. Повторный подбор изменил бы условия.
	c := s.State.Chosen
	if c == nil {
		if t.OrderID != "" {
			return TripView{}, model.ErrInvalidState
		}
		view.GameOnly = true
		return view, nil
	}
	trip := t.CurrentTrip
	if trip == nil {
		trip = c.Envelopes[0].Trip
	}
	plan := DemoItinerary{Adults: c.Search.Adults, Children: c.Search.Children, Hotel: trip.Hotel,
		CheckIn: trip.Nights[0].Date, Cancellation: trip.Cancellation, Early: trip.EarlyDisclosure,
		Total: trip.Quote.TotalKopecks}
	for _, leg := range trip.Segments {
		if leg.From == v.Route.Destination {
			plan.CheckOut = leg.Departure.Format(time.DateOnly)
		}
		plan.Legs = append(plan.Legs, DemoLeg{leg.From, leg.To, leg.Departure, leg.Arrival, leg.Number})
	}
	view.Itinerary = &plan
	return view, nil
}

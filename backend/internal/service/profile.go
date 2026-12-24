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
	Map       model.RouteMap `json:"map"`
	Sequence  int            `json:"sequence"`
	UpdatedAt string         `json:"updatedAt"`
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
	if err != nil || v.Route == nil || v.Map == nil {
		return TripView{}, model.ErrInvalidState
	}
	view := TripView{ID: t.ID, Version: s.CatalogVersion, Adventure: v, OrderID: t.OrderID,
		Map: *v.Map, Sequence: v.Position, UpdatedAt: t.UpdatedAt}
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

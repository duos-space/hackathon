package service

import (
	"encoding/hex"
	"strings"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/model"
)

// View содержит только публичные поля текущего этапа.
type View struct {
	Revision     uint64              `json:"revision"`
	Stage        string              `json:"stage"`
	Position     int                 `json:"position"`
	Offers       []Offer             `json:"offers"`
	Passport     []Postcard          `json:"passport"`
	Dictionaries *model.Dictionaries `json:"dictionaries,omitempty"`
	Search       *model.Search       `json:"search,omitempty"`
	Route        *Route              `json:"route,omitempty"`
	Summary      *Summary            `json:"summary,omitempty"`
}

type Offer struct {
	ID            string   `json:"offerId"`
	Atmosphere    string   `json:"atmosphere"`
	TravelMinutes int      `json:"travelMinutes"`
	PriceRub      int      `json:"priceRub"`
	Hints         []string `json:"hints"`
}

type Route struct {
	Destination string  `json:"destination"`
	Points      []Point `json:"points"`
}

type Point struct {
	PointID string  `json:"pointId"`
	Name    string  `json:"name"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Story   string  `json:"story,omitempty"`
	Task    *Task   `json:"task,omitempty"`
}

type Task struct {
	Type     string                `json:"type"`
	Question string                `json:"question"`
	Options  []model.CatalogOption `json:"options"`
	model.TaskResult
}

type Postcard struct {
	PointID string `json:"pointId"`
	model.CatalogPostcard
}

type Summary struct {
	VisitedPointIDs []string `json:"visitedPointIds"`
	CompletedCount  int      `json:"completedCount"`
}

// ValidState запрещает перезаписать снимок, который нельзя восстановить.
func (a Adventure) ValidState(version string, state model.State) bool {
	_, err := a.View(model.Session{CatalogVersion: version, State: state})
	return err == nil
}

func (a Adventure) View(session model.Session) (View, error) {
	v, err := a.Catalog.Version(session.CatalogVersion)
	if err != nil {
		return View{}, err
	}
	state := session.State
	view := View{Revision: session.Revision, Stage: state.Stage, Position: state.Position, Offers: []Offer{}, Passport: []Postcard{}}
	if state.Stage != "travelling" && state.Stage != "finished" && (state.Position != 0 || state.Results != nil) {
		return View{}, model.ErrInvalidState
	}
	d := v.Dictionaries()
	switch state.Stage {
	case "form":
		if state.Selection != nil || state.RouteID != "" {
			return View{}, model.ErrInvalidState
		}
		view.Dictionaries = &d
	case "offers":
		if state.RouteID != "" || state.Selection == nil {
			return View{}, model.ErrInvalidState
		}
		view.Dictionaries = &d
		view.Search = &state.Selection.Search
		view.Offers, err = savedOffers(v, state.Selection)
		if err != nil {
			return View{}, err
		}
	case "revealed", "travelling", "finished":
		if state.Selection != nil || state.Position < 0 || state.Position > model.RoutePointCount ||
			(state.Stage == "finished" && state.Position != model.RoutePointCount) {
			return View{}, model.ErrInvalidState
		}
		r, err := v.Route(state.RouteID)
		if err != nil {
			return View{}, err
		}
		view.Route = &Route{}
		for _, city := range d.Cities {
			if city.ID == r.DestinationCityID {
				view.Route.Destination = city.Label
				break
			}
		}
		if err := view.projectPoints(r.Points, state.Results); err != nil {
			return View{}, err
		}
	default:
		return View{}, model.ErrInvalidState
	}
	return view, nil
}

// Порядок историй, открыток и посещенных мест задает закрепленная версия маршрута.
func (v *View) projectPoints(points []model.CatalogPoint, results map[string]model.TaskResult) error {
	seen := 0
	for i, p := range points {
		point := Point{PointID: p.PointID, Name: p.Name, X: *p.X, Y: *p.Y}
		if i >= v.Position {
			v.Route.Points = append(v.Route.Points, point)
			continue
		}
		result, ok := results[p.PointID]
		if ok {
			if result.Attempts <= 0 || int64(result.Attempts) > 1<<53-1 ||
				(result.Result != "correct" && result.Result != "incorrect") {
				return model.ErrInvalidState
			}
			seen++
		} else {
			result.Result = "unanswered"
		}
		point.Story = p.Story
		point.Task = &Task{Type: p.Task.Type, Question: p.Task.Question, Options: p.Task.Options, TaskResult: result}
		v.Route.Points = append(v.Route.Points, point)
		if result.Result == "correct" {
			v.Passport = append(v.Passport, Postcard{PointID: p.PointID, CatalogPostcard: p.Postcard})
		}
	}
	// Чужую или еще закрытую точку нельзя молча потерять при перезаписи.
	if seen != len(results) {
		return model.ErrInvalidState
	}
	if v.Stage == "finished" {
		v.Summary = &Summary{CompletedCount: len(v.Passport)}
		for _, p := range v.Route.Points {
			v.Summary.VisitedPointIDs = append(v.Summary.VisitedPointIDs, p.PointID)
		}
	}
	return nil
}

// Читаем сохраненные связи в исходном порядке без повторного ранжирования.
func savedOffers(v *catalog.Version, selection *model.Selection) ([]Offer, error) {
	s := selection.Search
	if selection.Envelopes == nil || len(selection.Envelopes) > maxOffers || len(v.ValidateSearch(s)) != 0 {
		return nil, model.ErrInvalidState
	}
	offers := make([]Offer, 0, len(selection.Envelopes))
	ids, cities := map[string]bool{}, map[string]bool{}
	for _, e := range selection.Envelopes {
		o, err := v.Offer(e.CatalogOfferID)
		if err != nil {
			return nil, err
		}
		city := v.DestinationID(o.RouteID)
		if len(e.ID) != hex.EncodedLen(idBytes) || ids[e.ID] || v.MentionsCity(e.ID) || cities[city] || !catalog.Matches(s, o, city) {
			return nil, model.ErrInvalidState
		}
		if strings.Trim(e.ID, v.OfferAlphabet()) != "" {
			// Прежние выдачи хранят шестнадцатеричные ID.
			if _, err := hex.DecodeString(e.ID); err != nil {
				return nil, model.ErrInvalidState
			}
		}
		ids[e.ID], cities[city] = true, true
		offers = append(offers, Offer{ID: e.ID, Atmosphere: o.Atmosphere, TravelMinutes: o.TravelMinutes,
			PriceRub: o.AdultPriceRub*s.Adults + o.ChildPriceRub*s.Children, Hints: o.Hints})
	}
	// До лимита каждый подходящий город должен быть представлен в снимке.
	if len(cities) < maxOffers {
		for _, o := range v.Offers() {
			city := v.DestinationID(o.RouteID)
			if !cities[city] && catalog.Matches(s, o, city) {
				return nil, model.ErrInvalidState
			}
		}
	}
	return offers, nil
}

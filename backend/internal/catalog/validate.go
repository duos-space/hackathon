package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

type ids map[string]bool

func validID(id string) bool { return id != "" && strings.TrimSpace(id) == id }

func (seen ids) add(id string) bool {
	if !validID(id) || seen[id] {
		return false
	}
	seen[id] = true
	return true
}

func choices(items []model.Choice) (ids, error) {
	set := ids{}
	for _, item := range items {
		if !set.add(item.ID) || strings.TrimSpace(item.Label) == "" {
			return nil, errors.New("неверный элемент справочника")
		}
	}
	return set, nil
}

func subset(list []string, allowed ids) bool {
	seen := ids{}
	for _, id := range list {
		if !allowed[id] || !seen.add(id) {
			return false
		}
	}
	return list != nil
}

func (v *Version) validate(public fs.FS) error {
	d, demo := v.data.Dictionaries, v.data.Demo
	cities, err := choices(d.Cities)
	if err != nil || !subset(d.OriginCityIDs, cities) || !slices.Contains(d.OriginCityIDs, demo.OriginCityID) {
		return errors.New("проверьте города и пункты отправления")
	}
	transports, err := choices(d.Transports)
	if err != nil || !transports[demo.Transport] {
		return errors.New("проверьте транспорт")
	}
	moods, err := choices(d.Moods)
	if err != nil || !moods[demo.Mood] {
		return errors.New("проверьте настроения")
	}
	if !subset(demo.ExcludedCityIDs, cities) || !subset(demo.VisitedCityIDs, cities) ||
		!fits(demo.DateFrom, demo.DateTo, demo.DurationDays) || demo.BudgetRub < 1 ||
		demo.MaxTravelMinutes < 1 || demo.Adults < 1 || demo.Children < 0 {
		return errors.New("неверные параметры демоанкеты")
	}

	v.routes = make(map[string]model.CatalogRoute)
	points := ids{}
	for i, route := range v.data.Routes {
		_, duplicate := v.routes[route.ID]
		if !validID(route.ID) || duplicate || !cities[route.DestinationCityID] || len(route.Points) != 5 {
			return fmt.Errorf("маршрут %d: проверьте ID, назначение и число точек", i+1)
		}
		types := ids{}
		for j, p := range route.Points {
			if !points.add(p.PointID) {
				return fmt.Errorf("маршрут %d, точка %d: пустой или повторный ID", i+1, j+1)
			}
			if err := validatePoint(p, public); err != nil {
				return fmt.Errorf("маршрут %d, точка %d: %w", i+1, j+1, err)
			}
			types[p.Task.Type] = true
		}
		if len(types) != 3 {
			return fmt.Errorf("маршрут %d: нужны все три типа заданий", i+1)
		}
		v.routes[route.ID] = route
	}

	cityTokens := make([]string, 0, 2*len(d.Cities))
	for _, city := range d.Cities {
		cityTokens = append(cityTokens, strings.ToLower(city.ID), strings.ToLower(strings.TrimSpace(city.Label)))
	}
	mentionsCity := func(text string) bool {
		text = strings.ToLower(text)
		return slices.ContainsFunc(cityTokens, func(token string) bool { return strings.Contains(text, token) })
	}

	offers, destinations := ids{}, ids{}
	for i, o := range v.data.Offers {
		route, ok := v.routes[o.RouteID]
		if !offers.add(o.ID) || !ok || !slices.Contains(d.OriginCityIDs, o.OriginCityID) ||
			route.DestinationCityID == o.OriginCityID || !transports[o.Transport] || !moods[o.Mood] {
			return fmt.Errorf("предложение %d: неверные ID или ссылки", i+1)
		}
		if !fits(o.DateFrom, o.DateTo, o.DurationDays) || o.TravelMinutes < 1 ||
			o.MaxAdults < 1 || o.MaxChildren < 0 || o.AdultPriceRub < 1 || o.ChildPriceRub < 0 ||
			strings.TrimSpace(o.Atmosphere) == "" || len(o.Hints) == 0 || slices.ContainsFunc(o.Hints, blank) {
			return fmt.Errorf("предложение %d: неверные условия поездки или подсказки", i+1)
		}
		if mentionsCity(o.Atmosphere) || slices.ContainsFunc(o.Hints, mentionsCity) {
			return fmt.Errorf("предложение %d: код или название города в атмосфере или подсказке", i+1)
		}
		if matches(demo, o, route.DestinationCityID) {
			destinations[route.DestinationCityID] = true
		}
	}
	if len(destinations) < 3 {
		return errors.New("демоанкете подходят менее трех разных направлений")
	}
	return nil
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func fits(from, to string, days int) bool {
	start, err1 := time.Parse(time.DateOnly, from)
	end, err2 := time.Parse(time.DateOnly, to)
	return err1 == nil && err2 == nil && days > 0 && int64(days) <= 1+(end.Unix()-start.Unix())/86400
}

// Интервалы уже проверены и записаны в формате YYYY-MM-DD. Настроение влияет только на порядок.
func matches(s model.DemoSearch, o model.CatalogOffer, dest string) bool {
	if s.OriginCityID != o.OriginCityID || s.Transport != o.Transport ||
		s.DurationDays != o.DurationDays || s.MaxTravelMinutes < o.TravelMinutes ||
		s.Adults > o.MaxAdults || s.Children > o.MaxChildren ||
		slices.Contains(s.ExcludedCityIDs, dest) || slices.Contains(s.VisitedCityIDs, dest) ||
		!fits(max(s.DateFrom, o.DateFrom), min(s.DateTo, o.DateTo), s.DurationDays) {
		return false
	}
	// Сравнение до умножения защищает расчет цены группы от переполнения.
	if o.AdultPriceRub > s.BudgetRub/s.Adults {
		return false
	}
	return s.Children == 0 || o.ChildPriceRub <= (s.BudgetRub-o.AdultPriceRub*s.Adults)/s.Children
}

func validatePoint(p model.CatalogPoint, public fs.FS) error {
	if blank(p.Name) || blank(p.Story) || p.X == nil || p.Y == nil || *p.X < 0 || *p.X > 1 || *p.Y < 0 || *p.Y > 1 {
		return errors.New("нужны название, история и координаты от 0 до 1")
	}
	source, err := url.Parse(p.Source)
	if err != nil || source.Hostname() == "" || (source.Scheme != "https" && source.Scheme != "http") {
		return errors.New("нужна ссылка на источник истории")
	}
	path, ok := strings.CutPrefix(p.Postcard.ImagePath, "/postcards/")
	if !ok || blank(p.Postcard.Title) || !fs.ValidPath(path) || strings.ContainsAny(path, "\\?#%") {
		return errors.New("неверная открытка")
	}
	info, err := fs.Stat(public, "postcards/"+path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("файл открытки отсутствует или пуст")
	}
	return validateTask(p.Task)
}

func validateTask(t model.CatalogTask) error {
	options := ids{}
	for _, option := range t.Options {
		if !options.add(option.ID) || blank(option.Text) {
			return errors.New("неверный вариант ответа")
		}
	}
	if blank(t.Question) || len(options) < 2 || !subset(t.Answer, options) {
		return errors.New("проверьте вопрос, варианты и ссылки эталона")
	}
	n := len(t.Answer)
	switch t.Type {
	case "single":
		if n == 1 {
			return nil
		}
	case "multiple":
		if n >= 2 {
			return nil
		}
	case "order":
		if n == len(options) {
			return nil
		}
	}
	return errors.New("неверный тип задания или состав эталона")
}

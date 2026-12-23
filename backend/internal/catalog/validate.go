package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

type ids map[string]bool

// В тексте конверта нельзя раскрывать широту с долготой или пару координат карты.
var coordinatePair = regexp.MustCompile(`(?i)(?:^|[^\d.])(\d{1,3}[.,]\d+)(?:[\s\p{Z}]*°)?(?:[\s\p{Z}]*[NS])?(?:[\s\p{Z}]*[,;][\s\p{Z}]*|[\s\p{Z}]+)(?:y[\s\p{Z}]*=[\s\p{Z}]*)?[+−-]?\d{1,3}[.,]\d+`)

var labeledCoordinate = regexp.MustCompile(`(?i)(?:широта|долгота|координаты)[\s\p{Z}]*[:=]?[\s\p{Z}]*[+−-]?\d{1,3}[.,]\d+|\d{1,3}[.,]\d+[\s\p{Z}]*°?[\s\p{Z}]*(?:[сю]\.?[\s\p{Z}]*ш|[вз]\.?[\s\p{Z}]*д)(?:[^\p{L}]|$)`)

// Пара чисел без пояснения может быть координатами. Пропускаем только
// календарные списки с подписью или с союзом «и» перед последней датой.
const shortDate = `\d{1,2}\.\d{2}\b`

var (
	dateLabel = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:(?:даты|дни)(?:[\s\p{Z}]+\p{L}+)?|ярмарка)[\s\p{Z}]*:?[\s\p{Z}]*$`)
	dateList  = regexp.MustCompile(`(?i)^` + shortDate + `(?:,[\s\p{Z}]*` + shortDate + `)+(?:[\s\p{Z}]+и[\s\p{Z}]+` + shortDate + `)?`)
	dateItem  = regexp.MustCompile(shortDate)
)

func hasCoordinates(text string) bool {
	if labeledCoordinate.MatchString(text) {
		return true
	}
	// Список дат должен начинаться с первого числа найденной пары.
	// Иначе дата рядом с координатами может скрыть долготу.
	for {
		pair := coordinatePair.FindStringSubmatchIndex(text)
		if pair == nil {
			return false
		}
		first := pair[2]
		list := dateList.FindString(text[first:])
		if list == "" || (!strings.ContainsAny(list, "иИ") && !dateLabel.MatchString(text[:first])) {
			return true
		}
		for _, day := range dateItem.FindAllString(list, -1) {
			// Без года разрешаем 29 февраля.
			if _, err := time.Parse("2.01.2006", day+".2000"); err != nil {
				return true
			}
		}
		text = text[first+len(list):]
	}
}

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
	if err != nil || !subset(d.OriginCityIDs, cities) {
		return errors.New("проверьте города и пункты отправления")
	}
	// Удаляем по одному символу из каждого кода или названия, которое
	// еще можно составить из алфавита. Любая последовательность безопасна.
	alphabet := "0123456789abcdefghijklmnopqrstuvwxyz-_"
	for _, city := range d.Cities {
		for _, text := range []string{city.ID, city.Label} {
			token := strings.ToLower(strings.TrimSpace(text))
			if strings.Trim(token, alphabet) == "" {
				alphabet = strings.ReplaceAll(alphabet, token[:1], "")
			}
		}
	}
	if len(alphabet) < 16 {
		return errors.New("коды и названия городов не оставляют 16 символов для конвертов")
	}
	v.offerAlphabet = alphabet[:16]

	transports, err := choices(d.Transports)
	if err != nil {
		return errors.New("проверьте транспорт")
	}
	moods, err := choices(d.Moods)
	if err != nil {
		return errors.New("проверьте настроения")
	}
	if len(v.ValidateSearch(demo)) != 0 {
		return errors.New("неверные параметры демоанкеты")
	}

	v.routes = make(map[string]model.CatalogRoute)
	points := ids{}
	for i, route := range v.data.Routes {
		_, duplicate := v.routes[route.ID]
		if !validID(route.ID) || duplicate || !cities[route.DestinationCityID] || len(route.Points) != model.RoutePointCount {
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
		if v.MentionsCity(o.Atmosphere) || slices.ContainsFunc(o.Hints, v.MentionsCity) {
			return fmt.Errorf("предложение %d: город в тексте конверта", i+1)
		}
		if hasCoordinates(o.Atmosphere) || slices.ContainsFunc(o.Hints, hasCoordinates) {
			return fmt.Errorf("предложение %d: координаты в тексте конверта", i+1)
		}
		if Matches(demo, o, route.DestinationCityID) {
			destinations[route.DestinationCityID] = true
		}
	}
	if len(destinations) < 3 {
		return errors.New("демоанкете подходят менее трех разных направлений")
	}
	return nil
}

// OfferAlphabet содержит 16 ASCII-символов для кодирования случайных байтов.
func (v *Version) OfferAlphabet() string { return v.offerAlphabet }

// MentionsCity проверяет все публичные строки конверта, включая случайный ID.
func (v *Version) MentionsCity(text string) bool {
	text = strings.ToLower(text)
	for _, city := range v.data.Dictionaries.Cities {
		if strings.Contains(text, strings.ToLower(city.ID)) || strings.Contains(text, strings.ToLower(strings.TrimSpace(city.Label))) {
			return true
		}
	}
	return false
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func fits(from, to string, days int) bool {
	start, err1 := time.Parse(time.DateOnly, from)
	end, err2 := time.Parse(time.DateOnly, to)
	return err1 == nil && err2 == nil && days > 0 && int64(days) <= 1+(end.Unix()-start.Unix())/86400
}

// Matches проверяет ограничения анкеты. Интервалы уже проверены и записаны в формате YYYY-MM-DD. Настроение влияет только на порядок.
func Matches(s model.Search, o model.CatalogOffer, dest string) bool {
	if !Eligible(s, o, dest) || s.MaxTravelMinutes < o.TravelMinutes {
		return false
	}
	// Сравнение до умножения защищает расчет цены группы от переполнения.
	if o.AdultPriceRub > s.BudgetRub/s.Adults {
		return false
	}
	return s.Children == 0 || o.ChildPriceRub <= (s.BudgetRub-o.AdultPriceRub*s.Adults)/s.Children
}

// Eligible проверяет ограничения, которые не зависят от расписания и цен поставщика.
func Eligible(s model.Search, o model.CatalogOffer, dest string) bool {
	if s.Adults < 1 || s.Children < 0 || s.OriginCityID != o.OriginCityID || s.Transport != o.Transport ||
		s.DurationDays != o.DurationDays ||
		s.Adults > o.MaxAdults || s.Children > o.MaxChildren ||
		slices.Contains(s.ExcludedCityIDs, dest) || slices.Contains(s.VisitedCityIDs, dest) ||
		!fits(max(s.DateFrom, o.DateFrom), min(s.DateTo, o.DateTo), s.DurationDays) {
		return false
	}
	return true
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

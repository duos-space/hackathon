package model

type Choice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type Dictionaries struct {
	CatalogVersion string   `json:"catalogVersion"`
	Cities         []Choice `json:"cities"`
	OriginCityIDs  []string `json:"originCityIds"`
	Transports     []Choice `json:"transports"`
	Moods          []Choice `json:"moods"`
}

type Search struct {
	OriginCityID     string   `json:"originCityId"`
	DateFrom         string   `json:"dateFrom"`
	DateTo           string   `json:"dateTo"`
	DurationDays     int      `json:"durationDays"`
	BudgetRub        int      `json:"budgetRub"`
	Adults           int      `json:"adults"`
	Children         int      `json:"children"`
	MaxTravelMinutes int      `json:"maxTravelMinutes"`
	Transport        string   `json:"transport"`
	ExcludedCityIDs  []string `json:"excludedCityIds"`
	VisitedCityIDs   []string `json:"visitedCityIds"`
	Mood             string   `json:"mood"`
}

// CatalogOffer содержит внутренние связи. Клиент получает только проекцию конверта.
type CatalogOffer struct {
	ID            string   `json:"id"`
	RouteID       string   `json:"routeId"`
	OriginCityID  string   `json:"originCityId"`
	Transport     string   `json:"transport"`
	DateFrom      string   `json:"dateFrom"`
	DateTo        string   `json:"dateTo"`
	DurationDays  int      `json:"durationDays"`
	TravelMinutes int      `json:"travelMinutes"`
	MaxAdults     int      `json:"maxAdults"`
	MaxChildren   int      `json:"maxChildren"`
	AdultPriceRub int      `json:"adultPriceRub"`
	ChildPriceRub int      `json:"childPriceRub"`
	Mood          string   `json:"mood"`
	Atmosphere    string   `json:"atmosphere"`
	Hints         []string `json:"hints"`
}

const RoutePointCount = 5

type Coordinate struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

type MapPoint struct {
	PointID string `json:"pointId"`
	Coordinate
}

type RouteMap struct {
	Points []MapPoint   `json:"points"`
	Line   []Coordinate `json:"line"`
}

type CatalogRoute struct {
	ID                string         `json:"id"`
	DestinationCityID string         `json:"destinationCityId"`
	Origin            Coordinate     `json:"origin"`
	Points            []CatalogPoint `json:"points"`
}

// Линия начинается в позиции 0. Все следующие вершины имеют тот же
// порядок и источник координат, что и игровые точки.
func (r CatalogRoute) RouteMap() RouteMap {
	m := RouteMap{Line: []Coordinate{r.Origin}}
	for _, p := range r.Points {
		m.Points = append(m.Points, MapPoint{PointID: p.PointID, Coordinate: p.Coordinates})
		m.Line = append(m.Line, p.Coordinates)
	}
	return m
}

type CatalogPoint struct {
	PointID     string     `json:"pointId"`
	Name        string     `json:"name"`
	Coordinates Coordinate `json:"coordinates"`
	// Ноль допустим на границе карты, пропуск координаты запрещен.
	X        *float64        `json:"x"`
	Y        *float64        `json:"y"`
	Story    string          `json:"story"`
	Source   string          `json:"source"`
	Task     CatalogTask     `json:"task"`
	Postcard CatalogPostcard `json:"postcard"`
}

type CatalogTask struct {
	Type     string          `json:"type"`
	Question string          `json:"question"`
	Options  []CatalogOption `json:"options"`
	Answer   []string        `json:"answer"`
}

type CatalogOption struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type CatalogPostcard struct {
	Title     string `json:"title"`
	ImagePath string `json:"imagePath"`
}

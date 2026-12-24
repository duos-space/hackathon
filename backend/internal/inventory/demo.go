package inventory

import (
	"context"
	"time"
)

// Снимок демостенда #53 после переноса расписания на 26-28 декабря.
// Даты расписания фиксированы, срок действия цены отсчитывается от запроса.
var routes = map[string]struct {
	city, access             string
	minutes                  int
	adult, night, extraAdult int64
}{
	"rail-north": {"Ярославль", "early", 155, 240000, 149500, 60000},
	"rail-south": {"Тула", "boarding", 120, 160000, 99500, 40000},
	"rail-east":  {"Владимир", "immediate", 240, 320000, 199500, 80000},
}

func Demo(_ context.Context, route string) ([]Option, error) {
	r, ok := routes[route]
	if !ok {
		return nil, nil
	}
	zone := time.FixedZone("Europe/Moscow", 3*3600)
	leg := func(id, from, to string, day, hour int) Leg {
		start := time.Date(2026, 12, day, hour, 0, 0, 0, zone)
		return Leg{ID: "leg-" + id, Kind: "rail", From: from, To: to, Number: "Демо-" + id, Departure: start, Arrival: start.Add(time.Duration(r.minutes) * time.Minute), Adult: []string{"1", "2"}, Child: []string{"3"}}
	}
	child := r.adult / 2
	rate := func(a, c int) Rate {
		price := r.night - int64(2-a)*r.extraAdult - int64(1-c)*r.extraAdult/2
		return Rate{a, c, &price}
	}
	return []Option{{
		RouteID: route, Access: r.access, City: r.city, Version: 3, Demo: true, Adult: &r.adult, Child: &child,
		Minutes: r.minutes, NightRate: &r.night, Tariff: "Демо", Scenario: "normal",
		HoldSeconds: 900, Cancellation: "Без штрафа до использования",
		Segments:   []Leg{leg("1", "Москва", r.city, 26, 8), leg("2", r.city, "Москва", 28, 12)},
		Nights:     []Room{{"2026-12-26", true, 2, 1}, {"2026-12-27", true, 2, 1}},
		NightRates: []Rate{rate(1, 0), rate(1, 1), rate(2, 0), rate(2, 1)},
	}}, nil
}

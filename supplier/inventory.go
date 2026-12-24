package supplier

import (
	"slices"
	"time"
)

const hold = 15 * time.Minute

type Route struct {
	ID              string `json:"routeId"`
	City            string `json:"city"`
	Minutes         int    `json:"minutes"`
	Adult           int    `json:"adultKopecks"`
	Child           int    `json:"childKopecks"`
	NightRate       int    `json:"nightKopecks"`
	ExtraAdultNight int    `json:"-"`
	Access          string `json:"access"`
	Version         uint64 `json:"version"`
	Scenario        string `json:"scenario"`
}

type Inventory struct {
	Route
	Demo         bool           `json:"demo"`
	HoldSeconds  int            `json:"holdSeconds"`
	Cancellation string         `json:"cancellationTerms"`
	Tariff       string         `json:"tariff"`
	Segments     []Availability `json:"segments"`
	Nights       []Room         `json:"nights"`
	NightRates   []NightRate    `json:"nightRates"`
}

type Leg struct {
	ID        string    `json:"segmentId"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Departure time.Time `json:"departure"`
	Arrival   time.Time `json:"arrival"`
	Number    string    `json:"number"`
}

type Availability struct {
	Leg
	Adult []string `json:"adultSeats"`
	Child []string `json:"childSeats"`
}

type Room struct {
	Date        string `json:"date"`
	Available   bool   `json:"available"`
	MaxAdults   int    `json:"maxAdults"`
	MaxChildren int    `json:"maxChildren"`
}

type NightRate struct {
	Adults   int `json:"adults"`
	Children int `json:"children"`
	Price    int `json:"rateKopecks"`
}

func inventory(r Route) Inventory {
	if r.Scenario == "price" {
		r.Adult += 10000
	}
	r.Child = r.Adult / 2
	moscow := time.FixedZone("Europe/Moscow", 3*60*60)
	leg := func(id, from, to, number string, day, hour int) Availability {
		start := time.Date(2026, 12, day, hour, 0, 0, 0, moscow)
		return Availability{
			Leg:   Leg{id, from, to, start, start.Add(time.Duration(r.Minutes) * time.Minute), number},
			Adult: []string{"1", "2"}, Child: []string{"3"},
		}
	}
	inv := Inventory{
		Route: r, Demo: true, HoldSeconds: int(hold.Seconds()),
		Cancellation: "Без штрафа до использования", Tariff: "Демо",
		Segments: []Availability{
			leg("leg-1", "Москва", r.City, "Демо-1", 26, 8),
			leg("leg-2", r.City, "Москва", "Демо-2", 28, 12),
		},
		Nights: []Room{{"2026-12-26", true, 2, 1}, {"2026-12-27", r.Scenario != "room", 2, 1}},
	}
	// За ребенка доплата вдвое меньше, чем за второго взрослого.
	adult, child := r.ExtraAdultNight, r.ExtraAdultNight/2
	inv.NightRates = []NightRate{
		{1, 0, r.NightRate - adult - child},
		{1, 1, r.NightRate - adult},
		{2, 0, r.NightRate - child},
		{2, 1, r.NightRate},
	}
	if r.Scenario == "seat" {
		inv.Segments[1].Adult = inv.Segments[1].Adult[:1]
	}
	return inv
}

// Занятость выводится из броней. Отмена и истечение не увеличивают счетчик повторно.
func (i *Inventory) subtract(b Booking) {
	for _, s := range b.Services {
		if s.Status == "expired" || s.Status == "cancelled" {
			continue
		}
		for _, seg := range s.Segments {
			for j := range i.Segments {
				a := &i.Segments[j]
				if a.ID == seg.ID && a.Departure.Equal(seg.Departure) {
					busy := func(seat string) bool { return seat == seg.Seat }
					a.Adult = slices.DeleteFunc(a.Adult, busy)
					a.Child = slices.DeleteFunc(a.Child, busy)
				}
			}
		}
		for _, night := range s.Nights {
			for j := range i.Nights {
				if i.Nights[j].Date == night.Date {
					i.Nights[j].Available = false
				}
			}
		}
	}
}

// Для каждого пассажира выделяется место на обоих участках. Тариф общий за билет.
func (i Inventory) reserve(key string, c Command, now time.Time) (Booking, error) {
	if i.Version != c.Version {
		return Booking{}, errChanged
	}
	b := Booking{ID: key, RouteID: i.ID, Version: i.Version, ExpiresAt: now.Add(hold), Demo: true}
	adults, children := 0, 0
	for _, p := range c.Passengers {
		s := Service{ID: "ticket-" + p, Passenger: p, Carrier: "Демо-перевозчик", Access: i.Access, Status: "reserved", Price: i.Adult}
		child := p == "a3"
		if child {
			s.Price = i.Child
		}
		for _, a := range i.Segments {
			seats, n := a.Adult, adults
			if child {
				seats, n = a.Child, children
			}
			if n >= len(seats) {
				return Booking{}, errUnavailable
			}
			s.Segments = append(s.Segments, Segment{Leg: a.Leg, Seat: seats[n], Status: "reserved"})
		}
		if child {
			children++
		} else {
			adults++
		}
		if s.Access == "early" {
			required := s.Segments[0].Departure.Add(-30 * time.Minute)
			s.RequiredAt = &required
		}
		b.Services = append(b.Services, s)
	}
	if c.Hotel {
		idx := slices.IndexFunc(i.NightRates, func(rate NightRate) bool {
			return rate.Adults == adults && rate.Children == children
		})
		if idx < 0 {
			return Booking{}, errUnavailable
		}
		price := i.NightRates[idx].Price
		s := Service{ID: "hotel", Property: "Демо-отель", Guests: c.Passengers, Access: "voucher", Status: "reserved"}
		for _, r := range i.Nights {
			if !r.Available || adults > r.MaxAdults || children > r.MaxChildren {
				return Booking{}, errUnavailable
			}
			s.Nights = append(s.Nights, Night{"101", r.Date, price})
			s.Price += price
		}
		b.Services = append(b.Services, s)
	}
	return b, nil
}

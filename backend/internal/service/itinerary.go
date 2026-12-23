package service

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/pricing"
)

func cities(v *catalog.Version, o model.CatalogOffer) (origin, destination string) {
	dest := v.DestinationID(o.RouteID)
	for _, c := range v.Dictionaries().Cities {
		switch c.ID {
		case o.OriginCityID:
			origin = c.Label
		case dest:
			destination = c.Label
		}
	}
	return
}

// Места группы не определяют, какие профили будут выбраны при оформлении.
func group(s model.Search) []model.Slot {
	if s.Adults < 1 || s.Adults > 2 || s.Children < 0 || s.Children > 1 {
		return nil
	}
	p := []model.Slot{{ID: "slot-1"}}
	if s.Adults == 2 {
		p = append(p, model.Slot{ID: "slot-2"})
	}
	if s.Children == 1 {
		p = append(p, model.Slot{ID: "slot-3", Child: true})
	}
	return p
}

func firstTrip(v *catalog.Version, s model.Search, o model.CatalogOffer, options []inventory.Option) *model.Trip {
	return tripForSlots(v, s, o, options, group(s))
}

func tripForSlots(v *catalog.Version, s model.Search, o model.CatalogOffer, options []inventory.Option, slots []model.Slot) *model.Trip {
	origin, dest := cities(v, o)
	var first *model.Trip
	for _, in := range options {
		if !field(o.ID, 128) || !field(o.RouteID, 128) || in.City != dest || !in.Demo || in.RouteID != o.RouteID ||
			in.Version == 0 || in.HoldSeconds <= 0 || int64(in.HoldSeconds) > (1<<63-1)/int64(time.Second) ||
			strings.TrimSpace(in.Cancellation) == "" || in.Adult == nil || in.Child == nil {
			continue
		}
		t := &model.Trip{
			RouteID: o.RouteID, OfferID: o.ID, SupplierVersion: in.Version, Access: in.Access, Tariff: in.Tariff,
			ExpiresAt:    time.Now().UTC().Add(time.Duration(in.HoldSeconds) * time.Second).Truncate(time.Microsecond),
			Cancellation: in.Cancellation, EarlyDisclosure: in.Access == "early" || in.Access == "immediate",
			Slots: slots, Hotel: "Демо-отель", Room: "101",
		}
		if !selectSeats(t, in.Segments, s) || !selectNights(t, in, s) {
			continue
		}
		minutes, ok := schedule(v, t, s, o, origin, dest)
		if !ok {
			continue
		}
		t.TravelMinutes = minutes
		bases := map[string]int64{}
		for _, p := range t.Slots {
			price := *in.Adult
			if p.Child {
				price = *in.Child
			}
			bases["ticket-"+p.ID] = price
		}
		charges := append(slices.Clone(in.Adjustments), pricing.Adjustment{ID: "tutu", Kind: "service_fee", Recipient: "Туту", AmountKopecks: 1000})
		q, err := t.CalculateQuote(1, bases, charges)
		if err != nil || q.TotalKopecks > int64(s.BudgetRub)*100 {
			continue
		}
		t.Quote = q
		if first == nil || t.Segments[0].Departure.Before(first.Segments[0].Departure) {
			first = t
		}
	}
	return first
}

func selectSeats(t *model.Trip, legs []inventory.Leg, s model.Search) bool {
	if len(t.Slots) == 0 {
		return false
	}
	for _, leg := range legs {
		if len(leg.Adult) < s.Adults || len(leg.Child) < s.Children {
			return false
		}
		// В контракте #53 без типа передаются железнодорожные участки.
		kind := leg.Kind
		if kind == "" {
			kind = "rail"
		}
		segment := model.Segment{
			ID: leg.ID, Kind: kind, From: leg.From, To: leg.To, Number: leg.Number,
			Departure: leg.Departure, Arrival: leg.Arrival, Seats: map[string]string{},
		}
		for i, p := range t.Slots {
			if p.Child {
				segment.Seats[p.ID] = leg.Child[i-s.Adults]
			} else {
				segment.Seats[p.ID] = leg.Adult[i]
			}
		}
		t.Segments = append(t.Segments, segment)
	}
	return true
}

func selectNights(t *model.Trip, in inventory.Option, s model.Search) bool {
	var rate *int64
	for _, r := range in.NightRates {
		if r.Adults == s.Adults && r.Children == s.Children {
			if rate != nil || r.Price == nil {
				return false
			}
			rate = r.Price
		}
	}
	if rate == nil {
		return false
	}
	for _, r := range in.Nights {
		if !r.Available || r.MaxAdults < s.Adults || r.MaxChildren < s.Children {
			return false
		}
		t.Nights = append(t.Nights, model.Night{Date: r.Date, RateKopecks: *rate})
	}
	slices.SortFunc(t.Nights, func(a, b model.Night) int { return strings.Compare(a.Date, b.Date) })
	return true
}

func field(s string, limit int) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= limit
}

// Обе границы окна относятся к календарным датам в городе отправления.
// Ночи считаем по датам в месте проживания, пересадки входят во время пути.
func schedule(v *catalog.Version, t *model.Trip, s model.Search, o model.CatalogOffer, origin, dest string) (int, bool) {
	legs := t.Segments
	if len(legs) < 2 || len(t.Nights) == 0 || legs[0].From != origin || legs[len(legs)-1].To != origin {
		return 0, false
	}
	start, end := legs[0].Departure, legs[len(legs)-1].Arrival
	if start.UTC().Year() < 1000 || end.UTC().Year() > 9999 ||
		start.Format(time.DateOnly) < max(s.DateFrom, o.DateFrom) || end.Format(time.DateOnly) > min(s.DateTo, o.DateTo) ||
		start.AddDate(0, 0, s.DurationDays-1).Format(time.DateOnly) != end.Format(time.DateOnly) {
		return 0, false
	}
	// В демокаталоге перечислены российские города, допустимые для пересадок.
	allowed := map[string]bool{}
	for _, city := range v.Dictionaries().Cities {
		allowed[city.Label] = true
	}
	hasRail := false
	split := -1
	ids := map[string]bool{}
	for i, l := range legs {
		if !allowed[l.To] || ids[l.ID] || !field(l.ID, 64) || !field(l.Number, 64) ||
			!field(l.From, 128) || !field(l.To, 128) || l.From == l.To || (l.Kind != "rail" && l.Kind != "flight") ||
			!l.Arrival.After(l.Departure) || l.Departure.IsZero() || len(l.Seats) != len(t.Slots) {
			return 0, false
		}
		hasRail = hasRail || l.Kind == "rail"
		ids[l.ID] = true
		if i > 0 && (legs[i-1].To != l.From || !l.Departure.After(legs[i-1].Arrival) || l.From == origin) {
			return 0, false
		}
		if l.To == dest {
			if split != -1 {
				return 0, false
			}
			split = i + 1
		}
		taken := map[string]bool{}
		for _, p := range t.Slots {
			seat := strings.TrimSpace(l.Seats[p.ID])
			if !field(seat, 64) || seat != l.Seats[p.ID] || taken[seat] {
				return 0, false
			}
			taken[seat] = true
		}
	}
	if !hasRail || split <= 0 || split >= len(legs) {
		return 0, false
	}
	arrival, back := legs[split-1].Arrival, legs[split].Departure
	for i, n := range t.Nights {
		if arrival.AddDate(0, 0, i).Format(time.DateOnly) != n.Date {
			return 0, false
		}
	}
	if arrival.AddDate(0, 0, len(t.Nights)).Format(time.DateOnly) != back.Format(time.DateOnly) {
		return 0, false
	}
	longest := max(arrival.Sub(start), end.Sub(back))
	minutes := int((longest-1)/time.Minute) + 1
	return minutes, minutes <= s.MaxTravelMinutes
}

// В старых снимках ID мест совпадали с кодами тестовых профилей.
// Сохраняем их вместе с исходными ID услуг и долями.
func validSlots(s model.Search, slots []model.Slot) bool {
	expected := group(s)
	if slices.Equal(expected, slots) {
		return true
	}
	for i := range expected {
		expected[i].ID = "a" + strings.TrimPrefix(expected[i].ID, "slot-")
	}
	return slices.Equal(expected, slots)
}

// Сверяем сохраненные услуги и каждую долю без обращения к текущим остаткам.
func validTrip(v *catalog.Version, s model.Search, o model.CatalogOffer, t *model.Trip) bool {
	if t.OfferID != o.ID || t.RouteID != o.RouteID || t.SupplierVersion == 0 || t.ExpiresAt.IsZero() || t.Cancellation == "" || t.Hotel == "" || t.Room == "" ||
		len(t.Slots) == 0 || !validSlots(s, t.Slots) || t.Quote.TotalKopecks > int64(s.BudgetRub)*100 {
		return false
	}
	origin, dest := cities(v, o)
	minutes, ok := schedule(v, t, s, o, origin, dest)
	if !ok || minutes != t.TravelMinutes {
		return false
	}
	return t.ValidQuote()
}

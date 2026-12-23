package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/pricing"
)

func setupSearch(t *testing.T) (Adventure, model.Session, model.Search) {
	t.Helper()
	d, public := testdata.Fixture(t)
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	return Adventure{Catalog: c}, model.Session{CatalogVersion: c.CurrentVersion(), State: model.InitialState()}, d.Demo
}

func TestOnlyCompleteTrips(t *testing.T) {
	for name, edit := range map[string]func(*inventory.Option){
		"return":            func(o *inventory.Option) { o.Segments = o.Segments[:1] },
		"return seat":       func(o *inventory.Option) { o.Segments[1].Adult = []string{"1"} },
		"child seat":        func(o *inventory.Option) { o.Segments[0].Child = nil },
		"duplicate":         func(o *inventory.Option) { o.Segments[1].Child = []string{"2"} },
		"wrong destination": func(o *inventory.Option) { o.Segments[0].To = "Другой город" },
		"departure":         func(o *inventory.Option) { o.Segments[0].Departure = o.Segments[0].Departure.AddDate(0, 0, -1) },
		"late arrival":      func(o *inventory.Option) { o.Segments[1].Arrival = o.Segments[1].Arrival.AddDate(0, 0, 1) },
		"return time":       func(o *inventory.Option) { o.Segments[1].Arrival = o.Segments[1].Arrival.Add(time.Second) },
		"outbound time":     func(o *inventory.Option) { o.Segments[0].Arrival = o.Segments[0].Arrival.Add(time.Second) },
		"sold room":         func(o *inventory.Option) { o.Nights[1].Available = false },
		"missing night":     func(o *inventory.Option) { o.Nights = o.Nights[1:] },
		"night gap":         func(o *inventory.Option) { o.Nights[1].Date = "2026-12-26" },
		"room capacity":     func(o *inventory.Option) { o.Nights[1].MaxChildren = 0 },
		"missing rate":      func(o *inventory.Option) { o.NightRates = o.NightRates[:3] },
		"one kopeck": func(o *inventory.Option) {
			o.Adjustments = []pricing.Adjustment{{ID: "extra", Kind: "supplier_fee", Recipient: "Демо", AmountKopecks: 1}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, s, query := setupSearch(t)
			a.Inventory = func(ctx context.Context, id string) ([]inventory.Option, error) {
				options, err := inventory.Demo(ctx, id)
				if id == "rail-east" {
					edit(&options[0])
				}
				return options, err
			}
			state, err := a.Search(t.Context(), s, query)
			if err != nil || len(state.Selection.Envelopes) != 2 {
				t.Fatalf("ожидались два конверта: %v, %v", state.Selection, err)
			}
			for _, e := range state.Selection.Envelopes {
				if e.Trip.RouteID == "rail-east" {
					t.Fatal("принят неполный или слишком дорогой маршрут")
				}
			}
		})
	}
}

func TestSearchMinimumPrice(t *testing.T) {
	a, session, search := setupSearch(t)
	discount := int64(900000)
	a.Inventory = func(ctx context.Context, route string) ([]inventory.Option, error) {
		options, err := inventory.Demo(ctx, route)
		if route == "rail-north" {
			options[0].Adjustments = []pricing.Adjustment{{
				ID: "sale", Kind: "discount", AmountKopecks: discount, Recipient: "Демо",
			}}
		}
		return options, err
	}
	state, err := a.Search(t.Context(), session, search)
	if err != nil || len(state.Selection.Envelopes) != 2 {
		t.Fatalf("полная скидка должна исключить одно направление: %v", err)
	}
	for _, e := range state.Selection.Envelopes {
		if e.Trip.RouteID == "rail-north" {
			t.Fatal("бесплатная поездка попала в выдачу")
		}
	}
	discount--
	session.State, err = a.Search(t.Context(), session, search)
	if err != nil {
		t.Fatal(err)
	}
	view, err := a.View(session)
	if err != nil || len(view.Offers) != 3 || view.Offers[0].PriceRub != "0.01" {
		t.Fatalf("ожидалась цена в одну копейку: %v, %v", view.Offers, err)
	}
}

func TestFirstAvailableWithTransfers(t *testing.T) {
	a, session, s := setupSearch(t)
	v, _ := a.Catalog.Version(session.CatalogVersion)
	o := v.Offers()[0]
	o.DateTo = "2026-12-30"
	s.DateTo = "2026-12-28"
	s.MaxTravelMinutes = 180
	makeDay := func(day int) inventory.Option {
		options, _ := inventory.Demo(t.Context(), o.RouteID)
		in := options[0]
		first, last := in.Segments[0], in.Segments[1]
		first.Departure = first.Departure.AddDate(0, 0, day)
		first.Arrival = first.Departure.Add(time.Hour)
		first.Kind, first.To = "flight", "Калуга"
		second := first
		second.ID, second.From, second.To = "leg-3", "Калуга", in.City
		second.Departure = first.Arrival.Add(time.Hour)
		second.Arrival = second.Departure.Add(time.Hour)
		last.Departure = last.Departure.AddDate(0, 0, day)
		last.Arrival = last.Arrival.AddDate(0, 0, day)
		in.Segments = []inventory.Leg{first, second, last}
		for i := range in.Nights {
			in.Nights[i].Date = second.Arrival.AddDate(0, 0, i).Format(time.DateOnly)
		}
		return in
	}
	early, available, late := makeDay(0), makeDay(1), makeDay(2)
	early.Nights[0].Available = false
	trip := firstTrip(v, s, o, []inventory.Option{late, early, available})
	if trip == nil || trip.TravelMinutes != 180 || trip.Nights[0].Date != "2026-12-25" || trip.Quote.TotalKopecks != 900000 || len(trip.Quote.Lines) != 4 {
		t.Fatalf("неверный выбор или повторное начисление: %+v", trip)
	}
	s.MaxTravelMinutes--
	if firstTrip(v, s, o, []inventory.Option{available}) != nil {
		t.Fatal("пропущено ожидание пересадки")
	}
	s.MaxTravelMinutes++
	for _, edit := range []func(*inventory.Option){
		func(in *inventory.Option) { in.Segments[1].From = "Тула" },
		func(in *inventory.Option) {
			in.Segments[0].To = "Другой город"
			in.Segments[1].From = "Другой город"
		},
		func(in *inventory.Option) { in.Segments[2].Kind = "flight" },
		func(in *inventory.Option) { in.Segments[1].Departure = in.Segments[0].Arrival.Add(-time.Minute) },
		func(in *inventory.Option) { in.Segments[1].Adult = nil },
	} {
		in := makeDay(1)
		edit(&in)
		if firstTrip(v, s, o, []inventory.Option{in}) != nil {
			t.Fatal("принята невозможная пересадка")
		}
	}
}

func TestSavedQuote(t *testing.T) {
	a, s, query := setupSearch(t)
	query.BudgetRub = 8999
	a.Inventory = func(ctx context.Context, id string) ([]inventory.Option, error) {
		options, err := inventory.Demo(ctx, id)
		options[0].Adjustments = []pricing.Adjustment{
			{ID: "tax", Kind: "tax", ServiceID: "hotel", Recipient: "Демо", Included: true, AmountKopecks: 9000},
			{ID: "extra", Kind: "supplier_fee", Recipient: "Демо", AmountKopecks: 1},
			{ID: "sale", Kind: "discount", Recipient: "Демо", AmountKopecks: 102},
		}
		return options, err
	}
	state, err := a.Search(t.Context(), s, query)
	if err != nil {
		t.Fatal(err)
	}
	a.Inventory = func(context.Context, string) ([]inventory.Option, error) { return nil, inventory.ErrUnavailable }
	if _, err := a.Search(t.Context(), s, query); !errors.Is(err, inventory.ErrUnavailable) {
		t.Fatal("сбой подменен результатом поиска")
	}
	raw, _ := json.Marshal(state)
	s.State, err = model.DecodeState(raw)
	if err != nil {
		t.Fatal(err)
	}
	view, err := a.View(s)
	if err != nil || len(view.Offers) != 2 || view.Offers[0].PriceRub != "8998.99" {
		t.Fatalf("неверная цена: %v, %v", view.Offers, err)
	}
	s.State, err = a.Reveal(s, view.Offers[0].ID)
	if err != nil || !a.ValidState(s.CatalogVersion, s.State) || s.State.Selection != nil || s.State.Chosen == nil || len(s.State.Chosen.Envelopes) != 1 {
		t.Fatal("не восстановлен выбор")
	}
	q := &s.State.Chosen.Envelopes[0].Trip.Quote
	if q.TotalKopecks != 899899 || !slices.Equal(q.Adjustments[0].Shares, []pricing.Share{{ServiceID: "hotel", AmountKopecks: 1}, {ServiceID: "ticket-slot-1"}, {ServiceID: "ticket-slot-2"}, {ServiceID: "ticket-slot-3"}}) {
		t.Fatalf("доли %+v", q)
	}
	q.Adjustments[0].Shares[0].AmountKopecks++
	if a.ValidState(s.CatalogVersion, s.State) {
		t.Fatal("приняты поврежденные доли")
	}
}

func TestLegacySelection(t *testing.T) {
	a, s, query := setupSearch(t)
	state, err := a.Search(t.Context(), s, query)
	if err != nil {
		t.Fatal(err)
	}
	for i := range state.Selection.Envelopes {
		state.Selection.Envelopes[i].Trip = nil
	}
	if a.ValidState(s.CatalogVersion, state) {
		t.Fatal("потерянный расчет принят за старую выдачу")
	}
	state.Selection.OfferCount = nil
	state.Selection.WithQuotes = false
	s.State = state
	view, err := a.View(s)
	if err != nil || view.Offers[0].PriceRub != "9000" {
		t.Fatal("утрачена старая выдача")
	}
	next, err := a.Reveal(s, view.Offers[0].ID)
	if err != nil || next.Selection != nil || !a.ValidState(s.CatalogVersion, next) {
		t.Fatal("старый выбор подменен новым расчетом")
	}
	state.Selection.Envelopes = state.Selection.Envelopes[:1]
	if a.ValidState(s.CatalogVersion, state) {
		t.Fatal("принята неполная выдача без расчетов")
	}
}

func TestLegacyQuoteWithoutCount(t *testing.T) {
	a, s, query := setupSearch(t)
	a.Inventory = func(context.Context, string) ([]inventory.Option, error) { return nil, nil }
	state, err := a.Search(t.Context(), s, query)
	if err != nil {
		t.Fatal(err)
	}
	state.Selection.OfferCount = nil
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := model.DecodeState(raw)
	if err != nil || !a.ValidState(s.CatalogVersion, restored) {
		t.Fatal("старая пустая выдача с расчетами должна восстановиться")
	}
}

func TestPricePrecision(t *testing.T) {
	for cents, want := range map[int64]string{
		0: "0", 1: "0.01", 900000: "9000", 3518437208883202: "35184372088832.02",
		7036874417766399: "70368744177663.99", 7036874417766400: `"70368744177664.00"`,
		9007199254740990: `"90071992547409.90"`, 9007199254740991: `"90071992547409.91"`,
	} {
		value := priceRub(cents)
		raw, err := json.Marshal(value)
		var parsed rubles
		if err != nil || string(raw) != want || json.Unmarshal(raw, &parsed) != nil || parsed != value {
			t.Errorf("цена %d копеек: %s, %v", cents, raw, err)
		}
	}
}

func TestLegacyChosenTrip(t *testing.T) {
	a, s, query := setupSearch(t)
	var err error
	s.State, err = a.Search(t.Context(), s, query)
	if err != nil {
		t.Fatal(err)
	}
	state, err := a.Reveal(s, s.State.Selection.Envelopes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte(`"chosen"`), []byte(`"selection"`))
	raw = bytes.ReplaceAll(raw, []byte(`"Slots"`), []byte(`"Passengers"`))
	raw = bytes.ReplaceAll(raw, []byte("slot-"), []byte("a"))
	restored, err := model.DecodeState(raw)
	if err != nil || restored.Selection != nil || restored.Chosen == nil || !a.ValidState(s.CatalogVersion, restored) {
		t.Fatal("не восстановлена поездка до разделения мест и профилей", err)
	}
	trip := restored.Chosen.Envelopes[0].Trip
	if trip.Slots[0].ID != "a1" || trip.LegacySlots != nil || trip.Quote.TotalKopecks != state.Chosen.Envelopes[0].Trip.Quote.TotalKopecks {
		t.Fatal("изменились места или сумма")
	}
}

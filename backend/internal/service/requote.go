package service

import (
	"context"
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

// Requote повторяет подбор для согласованного комплекта. Заменить поезд или
// место молча нельзя. При смене маршрута нужен новый подбор.
func (a Adventure) Requote(ctx context.Context, version string, search model.Search, old model.Trip, held bool) (model.Trip, error) {
	v, err := a.Catalog.Version(version)
	if err != nil {
		return model.Trip{}, err
	}
	offer, err := v.Offer(old.OfferID)
	if err != nil {
		return model.Trip{}, err
	}
	if a.Inventory == nil {
		return model.Trip{}, inventory.ErrUnavailable
	}
	options, err := a.Inventory(ctx, old.RouteID)
	if err != nil {
		return model.Trip{}, err
	}
	if len(options) != 1 {
		return model.Trip{}, model.ErrQuoteChanged
	}
	in := options[0]
	if !field(in.Tariff, 128) || in.Access == "" {
		return model.Trip{}, inventory.ErrUnavailable
	}
	if held {
		// Собственные места и номер исключены из свободных остатков.
		// Их наличие подтверждается только по проверенной брони этой версии.
		if in.Version != old.SupplierVersion || len(in.Segments) != len(old.Segments) {
			return model.Trip{}, model.ErrQuoteChanged
		}
		in.Segments = slices.Clone(in.Segments)
		in.Nights = slices.Clone(in.Nights)
		for i := range in.Segments {
			leg := &in.Segments[i]
			leg.Adult, leg.Child = nil, nil
			for _, s := range old.Slots {
				seat := old.Segments[i].Seats[s.ID]
				if s.Child {
					leg.Child = append(leg.Child, seat)
				} else {
					leg.Adult = append(leg.Adult, seat)
				}
			}
		}
		for i := range in.Nights {
			in.Nights[i].Available = true
		}
	}
	if !validSlots(search, old.Slots) {
		return model.Trip{}, model.ErrInvalidState
	}
	t := tripForSlots(v, search, offer, []inventory.Option{in}, old.Slots)
	if t == nil || !sameItinerary(old, *t) {
		return model.Trip{}, model.ErrQuoteChanged
	}
	t.OrderID = old.OrderID
	t.Quote.Version = old.Quote.Version + 1
	if held {
		t.Quote.Version = old.Quote.Version
	}
	if !t.ValidQuote() {
		return model.Trip{}, model.ErrQuoteChanged
	}
	return *t, nil
}

func sameItinerary(a, b model.Trip) bool {
	if a.RouteID != b.RouteID || a.Room != b.Room || a.Hotel != b.Hotel || !slices.Equal(a.Slots, b.Slots) ||
		len(a.Nights) != len(b.Nights) || len(a.Segments) != len(b.Segments) {
		return false
	}
	for i, n := range a.Nights {
		if n.Date != b.Nights[i].Date {
			return false
		}
	}
	for i, l := range a.Segments {
		r := b.Segments[i]
		if l.ID != r.ID || l.Kind != r.Kind || l.From != r.From || l.To != r.To || l.Number != r.Number ||
			l.Departure.Format(time.RFC3339Nano) != r.Departure.Format(time.RFC3339Nano) ||
			l.Arrival.Format(time.RFC3339Nano) != r.Arrival.Format(time.RFC3339Nano) {
			return false
		}
		for _, s := range a.Slots {
			if l.Seats[s.ID] != r.Seats[s.ID] {
				return false
			}
		}
	}
	return true
}

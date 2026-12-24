package service

import (
	"context"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestRequote(t *testing.T) {
	game, session, search := setupSearch(t)
	ctx := t.Context()
	state, err := game.Search(ctx, session, search)
	if err != nil {
		t.Fatal(err)
	}
	trip := *state.Selection.Envelopes[0].Trip
	for name, edit := range map[string]func(*inventory.Option){
		"missing seat": func(o *inventory.Option) { o.Segments[1].Adult = nil },
		"room":         func(o *inventory.Option) { o.Nights[1].Available = false },
		"budget":       func(o *inventory.Option) { *o.Adult = int64(search.BudgetRub) * 100 },
		"number":       func(o *inventory.Option) { o.Segments[0].Number = "Другой" },
		"time":         func(o *inventory.Option) { o.Segments[1].Arrival = o.Segments[1].Arrival.Add(-time.Minute) },
		"connection":   func(o *inventory.Option) { o.Segments[1].Departure = o.Segments[0].Arrival },
	} {
		t.Run(name, func(t *testing.T) {
			game.Inventory = func(ctx context.Context, id string) ([]inventory.Option, error) {
				opts, err := inventory.Demo(ctx, id)
				edit(&opts[0])
				return opts, err
			}
			if _, err := game.Requote(ctx, session.CatalogVersion, search, trip, false); err != model.ErrQuoteChanged {
				t.Fatal(err)
			}
		})
	}
	game.Inventory = inventory.Demo
	v, _ := game.Catalog.Version(session.CatalogVersion)
	offer, _ := v.Offer(trip.OfferID)
	options, _ := inventory.Demo(ctx, trip.RouteID)
	legacy := tripForSlots(v, search, offer, options, []model.Slot{{ID: "a1"}, {ID: "a2"}, {ID: "a3", Child: true}})
	if legacy == nil {
		t.Fatal("нет старой поездки")
	}
	next, err := game.Requote(ctx, session.CatalogVersion, search, *legacy, false)
	if err != nil || next.Slots[0].ID != "a1" || next.Quote.Version != 2 {
		t.Fatal("обновление старых мест", err)
	}
}

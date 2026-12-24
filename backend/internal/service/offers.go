package service

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

type Adventure struct {
	Catalog   *catalog.Catalog
	Inventory inventory.Source
}

type ValidationError map[string]string

func (ValidationError) Error() string { return "проверьте поля запроса" }

const maxOffers = 3
const idBytes = 16

func (a Adventure) Search(ctx context.Context, session model.Session, s model.Search) (model.State, error) {
	if session.State.Stage != "form" && session.State.Stage != "offers" {
		return model.State{}, model.ErrActionUnavailable
	}
	v, err := a.Catalog.Version(a.Catalog.SearchVersion(session.CatalogVersion))
	if err != nil {
		return model.State{}, err
	}
	if fields := v.ValidateSearch(s); len(fields) > 0 {
		return model.State{}, ValidationError(fields)
	}

	selection := &model.Selection{WithQuotes: true, Search: s, Envelopes: make([]model.Envelope, 0, maxOffers)}
	source := a.Inventory
	if source == nil {
		source = inventory.Demo
	}
	seen := map[string]bool{}
	cache := map[string][]inventory.Option{}
	for _, o := range ranked(v, s) {
		city := v.DestinationID(o.RouteID)
		if seen[city] {
			continue
		}
		options, ok := cache[o.RouteID]
		if !ok {
			options, err = source(ctx, o.RouteID)
			if err != nil {
				return model.State{}, err
			}
			cache[o.RouteID] = options
		}
		trip := firstTrip(v, s, o, options)
		if trip == nil {
			continue
		}
		seen[city] = true
		id, err := newID(v, selection.Envelopes)
		if err != nil {
			return model.State{}, err
		}
		selection.Envelopes = append(selection.Envelopes, model.Envelope{ID: id, CatalogOfferID: o.ID, Trip: trip})
		if len(selection.Envelopes) == maxOffers {
			break
		}
	}
	// На чтении доступность у поставщика уже может измениться.
	count := len(selection.Envelopes)
	selection.OfferCount = &count
	return model.State{Stage: "offers", Selection: selection}, nil
}

func ranked(v *catalog.Version, s model.Search) []model.CatalogOffer {
	offers := slices.DeleteFunc(v.Offers(), func(o model.CatalogOffer) bool {
		return !catalog.Eligible(s, o, v.DestinationID(o.RouteID))
	})
	if s.Mood == "" {
		return offers
	}
	// При равенстве сохраняем порядок каталога. Один город может иметь разные настроения.
	slices.SortStableFunc(offers, func(a, b model.CatalogOffer) int {
		if (a.Mood == s.Mood) == (b.Mood == s.Mood) {
			return 0
		}
		if a.Mood == s.Mood {
			return -1
		}
		return 1
	})
	return offers
}

func newID(v *catalog.Version, existing []model.Envelope) (string, error) {
	alphabet := v.OfferAlphabet()
	// Повтор нужен только при совпадении случайных идентификаторов.
	for range 32 {
		var raw [idBytes]byte
		rand.Read(raw[:])
		var encoded [idBytes * 2]byte
		for i, b := range raw {
			encoded[2*i], encoded[2*i+1] = alphabet[b>>4], alphabet[b&15]
		}
		id := string(encoded[:])
		if !slices.ContainsFunc(existing, func(e model.Envelope) bool { return e.ID == id }) {
			return id, nil
		}
	}
	return "", catalog.ErrUnavailable
}

func (a Adventure) Reveal(session model.Session, id string) (model.State, error) {
	if strings.TrimSpace(id) == "" {
		return model.State{}, ValidationError{"offerId": "Укажите конверт."}
	}
	if session.State.Stage != "offers" || session.State.Selection == nil {
		return model.State{}, model.ErrActionUnavailable
	}
	v, err := a.Catalog.Version(session.CatalogVersion)
	if err != nil {
		return model.State{}, err
	}
	for _, e := range session.State.Selection.Envelopes {
		if e.ID == id {
			o, err := v.Offer(e.CatalogOfferID)
			if err != nil {
				return model.State{}, err
			}
			next := model.State{Stage: "revealed", RouteID: o.RouteID, PreviousOffers: session.State.Selection}
			if e.Trip != nil {
				next.Chosen = &model.Selection{WithQuotes: true, Search: session.State.Selection.Search, Envelopes: []model.Envelope{e}}
			}
			return next, nil
		}
	}
	return model.State{}, model.ErrActionUnavailable
}

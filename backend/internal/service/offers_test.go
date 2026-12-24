package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestSearch(t *testing.T) {
	d, public := testdata.Fixture(t)
	d.Dictionaries.Transports = append(d.Dictionaries.Transports, model.Choice{ID: "bus", Label: "Автобус"})
	d.Dictionaries.OriginCityIDs = append(d.Dictionaries.OriginCityIDs, "tula")
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	a := Adventure{Catalog: c}
	for _, tc := range []struct {
		name   string
		edit   func(*model.Search)
		prices []int
	}{
		{"inclusive", func(*model.Search) {}, []int{9000, 6000, 12000}},
		{"maximum safe budget", func(s *model.Search) { s.BudgetRub = 1<<53 - 1 }, []int{9000, 6000, 12000}},
		{"budget", func(s *model.Search) { s.BudgetRub-- }, []int{9000, 6000}},
		{"travel", func(s *model.Search) { s.MaxTravelMinutes-- }, []int{9000, 6000}},
		{"group", func(s *model.Search) { s.Children = 0; s.Adults = 1 }, []int{3600, 2400, 4800}},
		{"without mood", func(s *model.Search) { s.Mood = "" }, []int{9000, 6000, 12000}},
		{"mood", func(s *model.Search) { s.Mood = "festive" }, []int{12000, 9000, 6000}},
		{"filters", func(s *model.Search) {
			s.ExcludedCityIDs = []string{"yaroslavl"}
			s.VisitedCityIDs = []string{"vladimir"}
		}, []int{6000}},
		{"no offers", func(s *model.Search) { s.BudgetRub = 1 }, nil},
		{"overlap", func(s *model.Search) { s.DateFrom = "2026-12-27"; s.DateTo = "2026-12-29" }, nil},
		{"duration", func(s *model.Search) { s.DurationDays = 2 }, nil},
		{"origin", func(s *model.Search) { s.OriginCityID = "tula" }, nil},
		{"transport", func(s *model.Search) { s.Transport = "bus" }, nil},
		{"children", func(s *model.Search) { s.Children++ }, nil},
		{"adults", func(s *model.Search) { s.Adults++; s.BudgetRub = 1<<53 - 1 }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := d.Demo
			tc.edit(&s)
			session := model.Session{State: model.InitialState(), CatalogVersion: c.CurrentVersion()}
			next, err := a.Search(t.Context(), session, s)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(next)
			if err != nil {
				t.Fatal(err)
			}
			session.State, err = model.DecodeState(raw)
			if err != nil {
				t.Fatal(err)
			}
			view, err := a.View(session)
			if err != nil || view.Stage != "offers" || view.Offers == nil || !reflect.DeepEqual(view.Search, &s) || !reflect.DeepEqual(view.Dictionaries, &d.Dictionaries) || view.Route != nil {
				t.Fatalf("выдача не восстановлена: %v", err)
			}
			var prices []int
			for _, o := range view.Offers {
				price, err := strconv.Atoi(o.PriceRub.String())
				if err != nil {
					t.Fatal(err)
				}
				prices = append(prices, price)
			}
			if !slices.Equal(prices, tc.prices) {
				t.Fatalf("цены %v, ожидались %v", prices, tc.prices)
			}
		})
	}
}

func TestRankBeforeCityLimit(t *testing.T) {
	d, public := testdata.Fixture(t)
	// Четвертый город и второй тариф в первый город лучше совпадают по настроению.
	r := d.Routes[0]
	r.ID, r.DestinationCityID = "extra", "kaluga"
	r.Points = slices.Clone(r.Points)
	for i := range r.Points {
		r.Points[i].PointID += "extra"
	}
	d.Routes = append(d.Routes, r)
	extra, second := d.Offers[0], d.Offers[0]
	extra.ID, extra.RouteID, extra.Mood = "fourth", r.ID, "festive"
	second.ID, second.Mood = "second", "festive"
	duplicate := d.Offers[2]
	duplicate.ID = "duplicate"
	d.Offers = append(d.Offers, duplicate, extra, second)
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	s := d.Demo
	s.Mood = "festive"
	s.ExcludedCityIDs = []string{}
	a := Adventure{Catalog: c, Inventory: func(ctx context.Context, id string) ([]inventory.Option, error) {
		if id != "extra" {
			return inventory.Demo(ctx, id)
		}
		data, err := inventory.Demo(ctx, "rail-north")
		data[0].RouteID = id
		data[0].City = "Калуга"
		data[0].Segments[0].To = "Калуга"
		data[0].Segments[1].From = "Калуга"
		return data, err
	}}
	state, err := a.Search(t.Context(), model.Session{CatalogVersion: c.CurrentVersion(), State: model.InitialState()}, s)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range state.Selection.Envelopes {
		ids = append(ids, e.CatalogOfferID)
	}
	if !slices.Equal(ids, []string{"offer-vladimir", "fourth", "second"}) {
		t.Fatal(ids)
	}
	if !a.ValidState(c.CurrentVersion(), state) {
		t.Fatal("три конверта из четырех городов должны восстанавливаться")
	}
	all := state.Selection.Envelopes
	for n := range len(all) {
		state.Selection.Envelopes = all[:n]
		if a.ValidState(c.CurrentVersion(), state) {
			t.Fatalf("принята неполная выдача из %d конвертов", n)
		}
	}
	state.Selection.Envelopes = all
	// Повтор города с другим ID должен блокировать восстановление.
	state.Selection.Envelopes[0].CatalogOfferID = "offer-yaroslavl"
	if a.ValidState(c.CurrentVersion(), state) {
		t.Fatal("принят повтор города")
	}
}

func TestRevealCurrentSelectionOnly(t *testing.T) {
	d, public := testdata.Fixture(t)
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	a := Adventure{Catalog: c}
	session := model.Session{CatalogVersion: c.CurrentVersion(), State: model.InitialState()}
	foreign, err := a.Search(t.Context(), session, d.Demo)
	if err != nil {
		t.Fatal(err)
	}
	session.State, err = a.Search(t.Context(), session, d.Demo)
	if err != nil {
		t.Fatal(err)
	}
	old := session.State.Selection.Envelopes[0].ID
	session.State, err = a.Search(t.Context(), session, d.Demo)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{foreign.Selection.Envelopes[0].ID, old, d.Offers[0].ID} {
		if _, err := a.Reveal(session, id); !errors.Is(err, model.ErrActionUnavailable) {
			t.Fatal("принят недействующий конверт")
		}
	}
	for i, e := range session.State.Selection.Envelopes {
		next, err := a.Reveal(session, e.ID)
		if err != nil || next.RouteID != d.Routes[i].ID {
			t.Fatal("неверный маршрут")
		}
		revealed := model.Session{CatalogVersion: session.CatalogVersion, State: next}
		view, err := a.View(revealed)
		if err != nil || view.Stage != "revealed" || view.Search != nil || view.Dictionaries != nil || len(view.Offers) != 0 || len(view.Route.Points) != 5 {
			t.Fatal("неверное раскрытие")
		}
		for j, p := range view.Route.Points {
			want := d.Routes[i].Points[j]
			if p.PointID != want.PointID || p.Name != want.Name || p.X != *want.X || p.Y != *want.Y {
				t.Fatal("геометрия не совпала")
			}
		}
		if _, err := a.Search(t.Context(), revealed, d.Demo); !errors.Is(err, model.ErrActionUnavailable) {
			t.Fatal("поиск после раскрытия")
		}
		if _, err := a.Reveal(revealed, e.ID); !errors.Is(err, model.ErrActionUnavailable) {
			t.Fatal("повтор раскрытия")
		}
	}
}

func TestShortCityCodes(t *testing.T) {
	d, public := testdata.Fixture(t)
	addCodes := func(codes string) {
		for _, code := range codes {
			d.Dictionaries.Cities = append(d.Dictionaries.Cities, model.Choice{ID: string(code), Label: "Место " + string(code)})
		}
	}
	// Ни один шестнадцатеричный идентификатор не пройдет проверку.
	addCodes("0123456789abcdef")
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	a := Adventure{Catalog: c}
	s := model.Session{CatalogVersion: c.CurrentVersion(), State: model.InitialState()}
	s.State, err = a.Search(t.Context(), s, d.Demo)
	if err != nil {
		t.Fatal(err)
	}
	view, err := a.View(s)
	if err != nil || len(view.Offers) != 3 {
		t.Fatalf("не удалось восстановить три конверта: %v", err)
	}
	v, _ := c.Version(s.CatalogVersion)
	for _, offer := range view.Offers {
		if v.MentionsCity(offer.ID) {
			t.Fatal("код города в идентификаторе")
		}
	}
	addCodes("ghijklmnopqrstuvwxyz-_")
	if c, err := catalog.Load(testdata.Files(t, d), public); err == nil || c.Ready() {
		t.Fatal("каталог без допустимых идентификаторов не должен пройти загрузку")
	}
}

func TestSearchRequestsRoutesInParallel(t *testing.T) {
	game, session, query := setupSearch(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var calls atomic.Int32
	allStarted := make(chan struct{})
	game.Inventory = func(ctx context.Context, id string) ([]inventory.Option, error) {
		if calls.Add(1) == 3 {
			close(allStarted)
		}
		select {
		case <-allStarted:
			return inventory.Demo(ctx, id)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	query.Mood = "festive"
	state, err := game.Search(ctx, session, query)
	if err != nil {
		t.Fatal(err)
	}
	var routes []string
	for _, e := range state.Selection.Envelopes {
		routes = append(routes, e.Trip.RouteID)
	}
	if calls.Load() != 3 || !slices.Equal(routes, []string{"rail-east", "rail-north", "rail-south"}) {
		t.Fatalf("запросов %d, порядок %v", calls.Load(), routes)
	}
}

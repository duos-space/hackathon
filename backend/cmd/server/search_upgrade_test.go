package main

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestBundledSearchUpgrade(t *testing.T) {
	game := service.Adventure{Catalog: bundledCatalog(t)}
	data, _ := testdata.Fixture(t)
	old := model.Session{CatalogVersion: "demo-v1", State: model.InitialState()}
	offers, err := game.Search(t.Context(), old, data.Demo)
	if err != nil || len(offers.Selection.Envelopes) != 3 || !game.ValidState("demo-v2", offers) {
		t.Fatalf("поиск по обновленному расписанию: %v", err)
	}
	prior := data.Demo
	prior.DateFrom, prior.DateTo = "2026-12-24", "2026-12-26"
	offers, err = game.Search(t.Context(), old, prior)
	if err != nil || len(offers.Selection.Envelopes) != 0 {
		t.Fatalf("даты исходного запроса нельзя заменять: %v", err)
	}
	game.Inventory = func(context.Context, string) ([]inventory.Option, error) { return nil, inventory.ErrUnavailable }
	if _, err := game.Search(t.Context(), old, data.Demo); !errors.Is(err, inventory.ErrUnavailable) {
		t.Fatal("обновление каталога не должно подменять поставщика")
	}
}

func checkSearchUpgrade(t *testing.T) {
	db, _ := testDatabase(t)
	versions := bundledCatalog(t)
	game := service.Adventure{Catalog: versions}
	data, _ := testdata.Fixture(t)
	ctx := t.Context()
	var key, token [32]byte
	rand.Read(key[:])
	legacy := repository.Sessions{DB: db, CatalogVersion: "demo-v1", ValidState: game.ValidState}
	if _, err := legacy.Create(ctx, key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := db.ExecContext(cleanup, "DELETE FROM adventures WHERE session_hash=?", key[:]); err != nil {
			t.Error(err)
		}
	})
	store := repository.Sessions{DB: db, CatalogVersion: versions.CurrentVersion(), SearchVersion: versions.SearchVersion, ValidState: game.ValidState}
	form, err := store.Read(ctx, key, token)
	if err != nil || form.CatalogVersion != "demo-v2" || form.Revision != 0 {
		t.Fatalf("форма прежней сессии: %v", err)
	}

	// Снимок прежнего расписания. Тарифы и маршруты обеих версий совпадают.
	offers, err := game.Search(ctx, form, data.Demo)
	if err != nil || len(offers.Selection.Envelopes) != 3 {
		t.Fatal("не удалось собрать снимок")
	}
	chosen := offers.Selection.Envelopes[0]
	offers.Selection.Envelopes = []model.Envelope{chosen}
	*offers.Selection.OfferCount = len(offers.Selection.Envelopes)
	offers.Selection.Search.DateFrom, offers.Selection.Search.DateTo = "2026-12-24", "2026-12-26"
	for i := range chosen.Trip.Segments {
		leg := &chosen.Trip.Segments[i]
		leg.Departure = leg.Departure.AddDate(0, 0, -2)
		leg.Arrival = leg.Arrival.AddDate(0, 0, -2)
	}
	chosen.Trip.Nights[0].Date, chosen.Trip.Nights[1].Date = "2026-12-24", "2026-12-25"
	if _, err = legacy.Change(ctx, key, token, 0, func(model.Session) (model.State, error) { return offers, nil }); err != nil {
		t.Fatal(err)
	}
	projected, err := store.Read(ctx, key, token)
	if err != nil || projected.CatalogVersion != "demo-v2" || projected.Revision != 1 || projected.State.Selection.Search.DateFrom != "2026-12-24" || len(projected.State.Selection.Envelopes) != 0 {
		t.Fatalf("старые конверты должны быть скрыты без потери анкеты: %v", err)
	}
	reveal := func(s model.Session) (model.State, error) { return game.Reveal(s, chosen.ID) }
	if _, err = store.Change(ctx, key, token, 1, reveal); !errors.Is(err, model.ErrActionUnavailable) {
		t.Fatal("устаревший конверт доступен")
	}
	// Чтение и неудачная команда не меняют строку. Имитируем уже раскрытую поездку прежней версии.
	if _, err = legacy.Change(ctx, key, token, 1, reveal); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Read(ctx, key, token)
	if err != nil || saved.CatalogVersion != "demo-v1" || saved.State.Chosen.Envelopes[0].Trip.Nights[0].Date != "2026-12-24" {
		t.Fatalf("изменился выбор: %v", err)
	}
	reset, err := store.Change(ctx, key, token, 2, model.Restart)
	if err != nil || reset.CatalogVersion != "demo-v2" || reset.State.Stage != "form" {
		t.Fatalf("перезапуск: %v", err)
	}
	current, err := legacy.Read(ctx, key, token)
	if err != nil || current.CatalogVersion != "demo-v2" || current.Revision != 3 {
		t.Fatalf("не сохранена версия после перезапуска: %v", err)
	}
	next, err := store.Change(ctx, key, token, 3, func(s model.Session) (model.State, error) { return game.Search(ctx, s, data.Demo) })
	if err != nil || len(next.State.Selection.Envelopes) != 3 {
		t.Fatalf("поиск после перезапуска: %v", err)
	}
}

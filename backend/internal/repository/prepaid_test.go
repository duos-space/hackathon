package repository

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
	"github.com/go-sql-driver/mysql"
)

func prepaidDemo(t *testing.T) (Profile, []model.SavedTrip) {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	connector, err := mysql.NewConnector(cfg.MySQL)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { db.Close() })
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	c, err := catalog.LoadBundled(os.DirFS("../../../frontend/public"))
	if err != nil {
		t.Fatal(err)
	}
	input, err := os.ReadFile("../../../docs/api/fixtures/search.json")
	if err != nil {
		t.Fatal(err)
	}
	var search model.Search
	if err = json.Unmarshal(input, &search); err != nil {
		t.Fatal(err)
	}
	game := service.Adventure{Catalog: c}
	s := model.Session{CatalogVersion: c.CurrentVersion(), State: model.InitialState()}
	s.State, err = game.Search(t.Context(), s, search)
	if err != nil || len(s.State.Selection.Envelopes) != 3 {
		t.Fatalf("ожидались три направления демо: %v", err)
	}
	var trips []model.SavedTrip
	for _, envelope := range s.State.Selection.Envelopes {
		state, err := game.Reveal(s, envelope.ID)
		if err != nil {
			t.Fatal(err)
		}
		trips = append(trips, model.SavedTrip{Session: model.Session{CatalogVersion: s.CatalogVersion, State: state}})
	}
	return Profile{ctx: t.Context(), tx: tx, games: Sessions{ValidState: game.ValidState}}, trips
}

// Проверка стенда перед показом. Читает заказы одного владельца без записи и без сети провайдера.
func TestPreparedOrders(t *testing.T) {
	owner := os.Getenv("PREPAID_OWNER_ID")
	if owner == "" {
		t.Skip("для проверки стенда нужен PREPAID_OWNER_ID")
	}
	if !validProfileID(owner) {
		t.Fatal("неверный PREPAID_OWNER_ID")
	}
	p, trips := prepaidDemo(t)
	p.owner = owner
	for _, trip := range trips {
		if _, err := p.prepaid(trip); err != nil {
			t.Errorf("%s: %v", trip.Session.State.RouteID, err)
		}
	}
}

// Три подтверждения существуют только в откатываемой тестовой транзакции.
func TestMySQLPrepaid(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с миграциями")
	}
	p, trips := prepaidDemo(t)
	var err error
	p.owner, err = (Accounts{}).CreateAccount(p.ctx, p.tx, newID(), []byte("demo"), "user")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := p.tx.ExecContext(p.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	var group []checkout.Consent
	for i, id := range []string{"profile-1", "profile-2", "profile-3"} {
		authority := "representative"
		if i == 0 {
			authority = "self"
		}
		person := newID()
		exec("INSERT INTO travellers (id,owner_id,demo_profile_id) VALUES (?,?,?)", person, p.owner, id)
		group = append(group, checkout.Consent{TravellerID: person, DemoProfileID: id, Accepted: true, PolicyVersion: 1, Authority: authority})
	}
	want := map[string]string{}
	for _, trip := range trips {
		s := trip.Session
		raw, err := json.Marshal(s.State)
		if err != nil {
			t.Fatal(err)
		}
		id := newID()
		ticket := *s.State.Chosen.Envelopes[0].Trip
		ticket.OrderID = newID()
		want[s.State.RouteID] = ticket.OrderID
		if err = CreateOrder(p.ctx, p.tx, [32]byte{}, s.CatalogVersion, ticket); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO account_trips(id,account_id,revision,schema_version,catalog_version,state,order_id,order_status)
 VALUES (?,?,2,1,?,?,?,'draft')`, id, p.owner, s.CatalogVersion, raw, ticket.OrderID)
		if err = p.appendSnapshot(checkout.Snapshot{Trip: ticket}); err != nil {
			t.Fatal(err)
		}
		draft, err := p.loadOrder(ticket.OrderID)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := p.validateGroup(draft, group)
		if err != nil {
			t.Fatal(err)
		}
		ticket.Quote.Version++
		snapshot.Trip = ticket
		if err = p.saveGroup(id, snapshot); err != nil {
			t.Fatal(err)
		}
		if err = AppendQuote(p.ctx, p.tx, ticket); err != nil {
			t.Fatal(err)
		}
		if err = p.appendSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
		exec("UPDATE account_trips SET order_status='issuing' WHERE id=?", id)
		exec(`INSERT INTO payments(payment_id,provider_id,order_id,quote_version,amount_kopecks,status,verified_at,next_check)
 VALUES (?,?,?,2,?,'confirmed',UTC_TIMESTAMP(6),NULL)`, newID(), newID(), ticket.OrderID, ticket.Quote.TotalKopecks)
	}

	missing := func(profile Profile, trip model.SavedTrip) {
		t.Helper()
		if _, err := profile.prepaid(trip); !errors.Is(err, ErrDemoMissing) {
			t.Fatalf("ожидался отказ в автономном показе, получено %v", err)
		}
	}
	// После нового раскрытия должен вернуться исходный заказ без переноса в новую поездку.
	for _, trip := range trips {
		state, err := json.Marshal(trip.Session.State)
		if err != nil {
			t.Fatal(err)
		}
		trip.ID = newID()
		exec(`INSERT INTO account_trips(id,account_id,revision,schema_version,catalog_version,state)
 VALUES (?,?,2,1,?,?)`, trip.ID, p.owner, trip.Session.CatalogVersion, state)
		in := Agreement{TripID: trip.ID, Mode: "prepaid", Revision: 2, RouteVersion: trip.Session.CatalogVersion}
		key := newID()
		for range 2 {
			result, err := p.Agree(key, in)
			if err != nil {
				t.Fatal(err)
			}
			var view struct{ OrderID, TripID, Status string }
			if err = json.Unmarshal(result.(json.RawMessage), &view); err != nil {
				t.Fatal(err)
			}
			if view.OrderID != want[trip.Session.State.RouteID] || view.TripID == trip.ID || view.Status != "issuing" {
				t.Fatal("изменена привязка или выбран другой заказ")
			}
		}
	}
	trip := trips[0]
	foreign := p
	foreign.owner = newID()
	missing(foreign, trip)
	trip.OrderID = want[trips[1].Session.State.RouteID]
	missing(p, trip)
	trip.OrderID = ""
	trip.Session.CatalogVersion += "-other"
	missing(p, trip)
	trip = trips[0]
	search := &trip.Session.State.Chosen.Search
	search.Adults--
	missing(p, trip)
	search.Adults++
	search.Children--
	missing(p, trip)
	search.Children++
	date := search.DateTo
	search.DateTo = "2026-12-27"
	missing(p, trip)
	search.DateTo = date
	exec("UPDATE payments SET verified_at=NULL WHERE order_id=?", want[trip.Session.State.RouteID])
	missing(p, trip)
	exec("UPDATE payments SET verified_at=UTC_TIMESTAMP(6) WHERE order_id=?", want[trip.Session.State.RouteID])
	exec("UPDATE payments SET status='refund_pending' WHERE order_id=?", want[trip.Session.State.RouteID])
	missing(p, trip)
}

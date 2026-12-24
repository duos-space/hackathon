package repository

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/notification"
	"github.com/duos-space/hackathon/backend/internal/service"
	"github.com/go-sql-driver/mysql"
)

func prepaidDemo(t *testing.T) (Profile, []model.SavedTrip, service.Adventure) {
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
	// Уровень изоляции такой же, как при чтении профиля через HTTP.
	tx, err := db.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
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
	return Profile{ctx: t.Context(), tx: tx, games: Sessions{ValidState: game.ValidState}}, trips, game
}

func checkPreparedOrder(p Profile, trip model.SavedTrip) error {
	ref, err := p.prepaid(trip)
	if err != nil {
		return err
	}
	o, err := p.loadOrder(ref.(orderRef).OrderID)
	if err != nil {
		return err
	}
	if ready, err := p.fixtureReady(o); err != nil || ready {
		return err
	}
	// У заказа поставщика готовность вычисляется при сверке. Время
	// checked_at относится к расписанию, next_check - к часам стенда.
	var fresh bool
	err = p.tx.QueryRowContext(p.ctx, `SELECT EXISTS(
 SELECT 1 FROM boarding_checks b JOIN payments p USING(order_id,quote_version)
 WHERE b.order_id=? AND b.quote_version=? AND b.ready AND b.checked_at IS NOT NULL
 AND b.next_check>UTC_TIMESTAMP(6) AND p.status='confirmed' AND p.provider_id NOT LIKE 'fixture-%')`,
		o.OrderID, o.Trip.Quote.Version).Scan(&fresh)
	if err != nil {
		return err
	}
	issued, err := p.issuedAndPaid(o)
	if err != nil {
		return err
	}
	if !fresh || !issued {
		return errors.New("заказ оплачен, но поездку нельзя начать")
	}
	return nil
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
	p, trips, _ := prepaidDemo(t)
	p.owner = owner
	for _, trip := range trips {
		if err := checkPreparedOrder(p, trip); err != nil {
			t.Errorf("%s: %v", trip.Session.State.RouteID, err)
		}
	}
}

type prepaidOrderView struct {
	OrderID, TripID, Status string
	Quote                   checkout.Quote
	Readiness               checkout.Readiness
	Services                []struct {
		ServiceID, Status string
		Reservation       struct {
			Status    string
			ExpiresAt time.Time
		}
		Details struct{ Segments []struct{ Status string } }
	}
}

func (view prepaidOrderView) checkServices(t *testing.T, lines, segments int, deadline time.Time) {
	t.Helper()
	if len(view.Services) != lines {
		t.Fatal("неполный набор услуг демозаказа")
	}
	for _, item := range view.Services {
		status, reservation := "reserved", "held"
		if deadline.IsZero() {
			status, reservation = "issued", "consumed"
			if item.ServiceID == "hotel" {
				status = "booked"
			}
		}
		if item.Status != status || item.Reservation.Status != reservation || !item.Reservation.ExpiresAt.Equal(deadline) {
			t.Fatalf("демозаказ %s: услуга %s, резерв %s до %v", item.ServiceID, item.Status, item.Reservation.Status, item.Reservation.ExpiresAt)
		}
		if item.ServiceID != "hotel" && len(item.Details.Segments) != segments {
			t.Fatal("неполный маршрут билета")
		}
		for _, leg := range item.Details.Segments {
			if leg.Status != status {
				t.Fatalf("сегмент билета: %s вместо %s", leg.Status, status)
			}
		}
	}
}

// Три подтверждения существуют только в откатываемой тестовой транзакции.
func TestMySQLPrepaid(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с миграциями")
	}
	p, trips, game := prepaidDemo(t)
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
	want := prepareThree(t, p, trips)
	for _, trip := range trips {
		if err := checkPreparedOrder(p, trip); err != nil {
			t.Fatal(err)
		}
	}
	exec("SAVEPOINT boarding")
	id := want[trips[0].Session.State.RouteID]
	exec("DELETE FROM order_notifications WHERE order_id=? AND recipient_id=? AND event_id=?", id, p.owner, id+"-boarding")
	if err := checkPreparedOrder(p, trips[0]); !errors.Is(err, ErrDemoMissing) {
		t.Fatalf("локальный заказ без посадки не исключен из подбора: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT boarding")
	exec(`INSERT INTO boarding_checks(order_id,quote_version,ready,checked_at,next_check)
 VALUES (?,2,TRUE,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6)+INTERVAL 15 SECOND)`, id)
	if err := checkPreparedOrder(p, trips[0]); err == nil {
		t.Fatal("для локального заказа нельзя подменить событие посадки сверкой")
	}
	exec("UPDATE payments SET provider_id=? WHERE order_id=?", "test-"+newID(), id)
	if err := checkPreparedOrder(p, trips[0]); err != nil {
		t.Fatal("отклонена свежая сверка с поставщиком", err)
	}
	exec("UPDATE boarding_checks SET ready=FALSE WHERE order_id=?", id)
	if err := checkPreparedOrder(p, trips[0]); err == nil {
		t.Fatal("неподтвержденная посадка прошла проверку стенда")
	}
	exec("UPDATE boarding_checks SET ready=TRUE,next_check=UTC_TIMESTAMP(6) WHERE order_id=?", id)
	if err := checkPreparedOrder(p, trips[0]); err == nil {
		t.Fatal("устаревшая сверка прошла проверку стенда")
	}
	exec("ROLLBACK TO SAVEPOINT boarding")
	p.token = [32]byte([]byte(newID()))
	exec(`INSERT INTO account_sessions(token_hash,account_id,offline_binding,expires_at,idle_expires_at)
 VALUES (?,?,?,UTC_TIMESTAMP(6)+INTERVAL 1 HOUR,UTC_TIMESTAMP(6)+INTERVAL 1 HOUR)`, p.token[:], p.owner, newID())
	// В старых записях изменения расчета были null.
	exec("UPDATE checkout_versions SET snapshot=JSON_SET(snapshot,'$.Changes',NULL) WHERE order_id=?", want[trips[0].Session.State.RouteID])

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
		other := in
		other.RouteVersion += "-other"
		if _, err := p.agreePrepaid(newID(), other); !errors.Is(err, ErrDemoMissing) {
			t.Fatalf("неверный ответ на другую версию маршрута: %v", err)
		}
		key := newID()
		var view prepaidOrderView
		for range 2 {
			id, err := p.agreePrepaid(key, in)
			if err != nil {
				t.Fatal(err)
			}
			result, err := p.Order(id)
			if err != nil {
				t.Fatal(err)
			}
			if result["canCancel"] != false {
				t.Error("синтетический заказ должен запрещать отмену")
			}
			data, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(data, &view); err != nil {
				t.Fatal(err)
			}
			if view.Quote.Changes == nil || view.OrderID != want[trip.Session.State.RouteID] || view.TripID == trip.ID || view.Status != "complete" || !view.Readiness.CanStart || view.Readiness.Boarding != "event" || len(view.Readiness.Reasons) != 0 {
				t.Fatal("изменена привязка или выбран другой заказ")
			}
			route := trip.Session.State.Chosen.Envelopes[0].Trip
			view.checkServices(t, len(route.Quote.Lines), len(route.Segments), time.Time{})
		}
		// Восстанавливаем исходную поездку на новой сессии и запускаем игру
		// внутри откатываемой транзакции, без вызовов провайдера и поставщика.
		guest := [32]byte([]byte(newID()))
		initial, err := json.Marshal(model.InitialState())
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO adventures(session_hash,schema_version,catalog_version,state)
 VALUES (?,1,?,?)`, guest[:], trip.Session.CatalogVersion, initial)
		req := SelectionRequest{TripID: view.TripID, ExpectedAccountID: p.owner, Generation: newID()}
		if _, err := p.SelectTrip(newID(), guest, req, game); err != nil {
			t.Fatal(err)
		}
		resumed, err := p.games.read(p.ctx, p.tx, guest, p.token)
		if err != nil {
			t.Fatal(err)
		}
		if id, err := lockedTrip(p.ctx, p.tx, guest, p.token); err != nil || id != view.TripID {
			t.Fatalf("не восстановлена привязка поездки %s: %v", view.TripID, err)
		}
		started, err := service.Start(resumed)
		if err != nil || started.Stage != "travelling" || started.RouteID != trip.Session.State.RouteID || !game.ValidState(resumed.CatalogVersion, started) {
			t.Fatalf("не удалось начать поездку %s: %v", trip.Session.State.RouteID, err)
		}
		orderID := want[trip.Session.State.RouteID]
		for _, status := range []string{"issuing", "partial"} {
			exec("UPDATE account_trips SET order_status=? WHERE order_id=?", status, orderID)
			missing(p, trip)
		}
		exec("UPDATE account_trips SET order_status='complete' WHERE order_id=?", orderID)
		// Автономный заказ без внешней брони нельзя отменять.
		if err := p.CancelServices(newID(), Cancellation{OrderID: orderID, Version: 2, ServiceIDs: []string{"hotel"}}); !errors.Is(err, model.ErrActionUnavailable) {
			t.Fatalf("отмена без внешней брони: %v", err)
		}
		// У нулевой строки статус платежа остается confirmed даже после отмены.
		for _, status := range []string{"cancelling", "cancelled", "used"} {
			exec("UPDATE services SET status=? WHERE order_id=? AND service_id='ticket-slot-1'", status, orderID)
			if _, err := p.agreePrepaid(key, in); !errors.Is(err, ErrDemoMissing) {
				t.Fatalf("повтор вернул заказ с услугой %s: %v", status, err)
			}
		}
		// У частично использованного билета обратный участок все еще действует.
		exec("UPDATE services SET status='issued' WHERE order_id=? AND service_id='ticket-slot-1'", orderID)
		exec("UPDATE ticket_segments SET status='used' WHERE order_id=? AND service_id='ticket-slot-1' AND position=1", orderID)
		if _, err := p.agreePrepaid(key, in); !errors.Is(err, ErrDemoMissing) {
			t.Fatalf("повтор вернул заказ с использованным участком: %v", err)
		}
		exec("UPDATE ticket_segments SET status='issued' WHERE order_id=? AND service_id='ticket-slot-1' AND position=1", orderID)
		exec("UPDATE payments SET status='refund_pending' WHERE order_id=?", orderID)
		if _, err := p.agreePrepaid(key, in); !errors.Is(err, ErrDemoMissing) {
			t.Fatalf("повтор вернул заказ после начала возврата: %v", err)
		}
		exec("UPDATE payments SET status='confirmed' WHERE order_id=?", orderID)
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

func prepareThree(t *testing.T, p Profile, trips []model.SavedTrip) map[string]string {
	t.Helper()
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
		snapshot.BookingID = newID()
		snapshot.Changes = []string{}
		if err = p.saveGroup(id, snapshot); err != nil {
			t.Fatal(err)
		}
		if err = AppendQuote(p.ctx, p.tx, ticket); err != nil {
			t.Fatal(err)
		}
		if err = p.appendSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
		// Локальная бронь использует исходный срок расчета и не обращается к поставщику.
		exec(`INSERT INTO checkout_holds(booking_id,order_id,state,deadline)
 VALUES (?,?,'held',?)`, snapshot.BookingID, ticket.OrderID, ticket.ExpiresAt)
		if err = changeStatus(p.ctx, p.tx, ticket.OrderID, "reserved", ticket.ExpiresAt, ticket.Cancellation); err != nil {
			t.Fatal(err)
		}
		if err := setOrderStatus(p.ctx, p.tx, ticket.OrderID, "issuing"); err != nil {
			t.Fatal(err)
		}
		paymentID := newID()
		exec(`INSERT INTO payments(payment_id,provider_id,order_id,quote_version,amount_kopecks,status,verified_at,next_check)
 VALUES (?,?,?,2,?,'confirmed',UTC_TIMESTAMP(6),NULL)`, paymentID, "fixture-"+snapshot.BookingID, ticket.OrderID, ticket.Quote.TotalKopecks)
		op := operation{payment: paymentID}
		op.Key = paymentID
		if err = event(p.ctx, p.tx, op, "payment", "confirmed", "open_order"); err != nil {
			t.Fatal(err)
		}
		result, err := p.Order(ticket.OrderID)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var reserved prepaidOrderView
		if err = json.Unmarshal(data, &reserved); err != nil {
			t.Fatal(err)
		}
		if reserved.Status != "issuing" {
			t.Fatal("ожидалась выписка демозаказа")
		}
		reserved.checkServices(t, len(ticket.Quote.Lines), len(ticket.Segments), ticket.ExpiresAt)
		// Все задания завершаются до фиксации фикстур. Внешних броней нет.
		if err = enqueueIssuance(p.ctx, p.tx, snapshot, ticket.ExpiresAt); err != nil {
			t.Fatal(err)
		}
		for _, line := range ticket.Quote.Lines {
			var job issueJob
			if err = job.scan(p.tx.QueryRowContext(p.ctx, jobFields+"WHERE order_id=? AND service_id=?", ticket.OrderID, line.ServiceID)); err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO issuance_attempts(job_id,attempt,occurred_at,result)
 VALUES (?,0,UTC_TIMESTAMP(6),'confirmed')`, job.id)
			if err = job.confirm(p.ctx, p.tx, issuedService{number: "DEMO-" + job.id}); err != nil {
				t.Fatal(err)
			}
		}
		if err = notification.Record(p.ctx, p.tx, notification.Event{OrderID: ticket.OrderID, RecipientID: p.owner, EventID: ticket.OrderID + "-boarding", Type: "boarding", OccurredAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}

	if len(want) != 3 {
		t.Fatal("ожидались три разных маршрута")
	}
	return want
}

// Только отдельная локальная база фикстур. Никогда не меняем статус
// существующего заказа и не заменяем реальную проверку провайдера.
func TestPrepareOfflineFixtures(t *testing.T) {
	password := os.Getenv("TEST_PREPAID_PASSWORD")
	if password == "" {
		t.Skip("подготовка локального стенда отключена")
	}
	if os.Getenv("DB_HOST") != "127.0.0.1" || os.Getenv("DB_NAME") != "hackathon_prepaid_test" ||
		os.Getenv("TEST_MYSQL_SCHEMA") != "ready" || os.Getenv("YOOKASSA_SECRET_KEY") != "" ||
		!service.ValidCredentials("offline-demo", password) {
		t.Fatal("нужна отдельная локальная база hackathon_prepaid_test без ключа магазина")
	}
	p, trips, _ := prepaidDemo(t)
	var hash []byte
	err := p.tx.QueryRowContext(p.ctx, "SELECT id,password_hash FROM accounts WHERE login=? AND role='user' AND deleted_at IS NULL FOR UPDATE", "offline-demo").Scan(&p.owner, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		hash, err = service.PasswordHash(password)
		if err != nil {
			t.Fatal(err)
		}
		p.owner, err = (Accounts{}).CreateAccount(p.ctx, p.tx, "offline-demo", hash, "user")
		if err != nil {
			t.Fatal(err)
		}
		prepareThree(t, p, trips)
	} else if err != nil || !service.PasswordMatches(hash, password) {
		t.Fatal("не удалось открыть тестовый аккаунт")
	}
	for _, trip := range trips {
		if err := checkPreparedOrder(p, trip); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

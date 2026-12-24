package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/notification"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

// Продолжение TestMySQLCheckout после подтверждения оплаты. Имитируем
// только результат раздельной выписки, без внешних вызовов и списаний.
func checkBoarding(t *testing.T, db *sql.DB, c repository.Checkout, h *testHolds, id string, request func(string, string, string, string, int, any), now *time.Time, api http.Handler, total int64) {
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO payments(payment_id,order_id,quote_version,amount_kopecks,provider_id,status,verified_at,next_check)
 VALUES(?,?,4,?,?,'confirmed',UTC_TIMESTAMP(6),NULL)`, id, id, total, "test-"+id)
	defer exec("DELETE FROM payments WHERE order_id=?", id)
	path := "/orders/" + id
	start := func(code int) {
		t.Helper()
		var view service.View
		request("POST", "/adventure/start", `{"revision":5}`, "", code, &view)
		if code == 200 && (view.Stage != "travelling" || view.Position != 0 || view.Revision != 6) {
			t.Fatal("неверная позиция старта")
		}
	}
	start(409)
	issue := func(i, version int) {
		if err := h.issueOriginal(i, version); err != nil {
			t.Fatal(err)
		}
		s := &h.Services[i]
		if version == 1 {
			if s.ID == "hotel" {
				exec("UPDATE hotel_stays SET booking_number=? WHERE order_id=?", s.Number, id)
			} else {
				exec("UPDATE tickets SET ticket_number=? WHERE order_id=? AND service_id=?", s.Number, id, fmt.Sprint("ticket-slot-", i+1))
			}
		}
	}
	for i := range h.Services {
		issue(i, 1)
	}
	exec("UPDATE services SET status=IF(service_id='hotel','booked','issued') WHERE order_id=?", id)
	exec("UPDATE issuance_jobs SET phase='done',confirmed_at=UTC_TIMESTAMP(6) WHERE order_id=?", id)
	exec("UPDATE account_trips SET order_status='complete' WHERE order_id=?", id)
	game := &h.Services[0]
	dep := game.Segments[0].Departure
	*now = dep.Add(-time.Hour)
	c.Games.BoardingTime = func() time.Time { return *now }
	if err := c.CheckDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	document := func(v int) string {
		var key string
		err := db.QueryRowContext(t.Context(), `SELECT document_id FROM boarding_documents
            WHERE order_id=? AND service_id='ticket-slot-1' AND kind='receipt' AND version=?`, id, v).Scan(&key)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s/documents/%s/versions/%d", path, key, v)
	}
	type state struct {
		TripID, OrderID, Status string
		PaidKopecks             int64
		Readiness               checkout.Readiness
		Documents               []checkout.Document
		Notifications           []notification.Notification
		Services                []struct {
			ServiceID, Status, CaseID, Verification string
			Reservation                             struct {
				Status    string
				ExpiresAt *time.Time
			}
			Details struct{ Segments []struct{ Status string } }
		}
	}
	read := func() state {
		var o state
		request("GET", path, "", "", 200, &o)
		return o
	}
	early := read()
	for _, s := range early.Services {
		if s.Reservation.Status != "consumed" || s.Reservation.ExpiresAt != nil {
			t.Fatalf("после выписки у %s остался резерв %v", s.ServiceID, s.Reservation)
		}
	}
	if early.Readiness.CanStart || len(early.Documents) != 1 || early.Documents[0].Kind != "voucher" {
		t.Fatalf("до срока: %v, %d документов, %s", early.Readiness, len(early.Documents), game.Access)
	}
	// Сначала не подтвержден только отель. После своевременной SMS
	// общий сбой приближает срок того же обращения до ранней выдачи.
	hotel := &h.Services[len(h.Services)-1]
	hotel.Status = "cancelled"
	checkDeadline := func(remaining time.Duration) string {
		t.Helper()
		start := time.Now().UTC().Truncate(time.Microsecond)
		o := read()
		end := time.Now().UTC()
		var key string
		var at time.Time
		err := db.QueryRowContext(t.Context(), "SELECT case_id,deadline FROM boarding_cases WHERE active_order=?", id).Scan(&key, &at)
		if err != nil || at.Before(start.Add(remaining)) || at.After(end.Add(remaining)) {
			t.Fatalf("срок обращения %v, ожидалось через %v от фактической проверки: %v", at, remaining, err)
		}
		for _, n := range o.Notifications {
			if n.EventID == key+"-ticket" && n.Deadline != nil && n.Deadline.Equal(at) {
				return key
			}
		}
		t.Fatalf("в заказе нет уведомления со сроком обращения %v", at)
		return ""
	}
	key := checkDeadline(time.Hour)
	var ready bool
	if err := db.QueryRowContext(t.Context(), `SELECT d.due_at=n.occurred_at AND n.occurred_at=c.opened_at AND d.status='created'
        FROM boarding_cases c JOIN order_notifications n ON n.order_id=c.order_id AND n.event_id=CONCAT(c.case_id,'-ticket')
        JOIN notification_deliveries d ON d.notification_id=n.id AND d.channel='sms'
        WHERE c.case_id=?`, key).Scan(&ready); err != nil || !ready {
		t.Fatal("SMS должна быть готова сразу после открытия обращения", err)
	}
	exec(`UPDATE notification_deliveries d JOIN order_notifications n ON n.id=d.notification_id
        SET d.status='delivered',d.due_at=NULL WHERE n.order_id=? AND n.event_id=? AND d.channel='sms'`, id, key+"-ticket")
	h.scenario = "unknown"
	if checkDeadline(20*time.Minute) != key {
		t.Fatal("при переносе срока создано новое обращение")
	}
	var delivered bool
	if err := db.QueryRowContext(t.Context(), `SELECT n.manager_at IS NULL AND d.status='delivered' AND d.due_at IS NULL
        FROM order_notifications n JOIN notification_deliveries d ON n.id=d.notification_id
        WHERE n.order_id=? AND n.event_id=? AND d.channel='sms'`, id, key+"-ticket").Scan(&delivered); err != nil || !delivered {
		t.Fatal("после доставки SMS осталась задача на отправку или звонок", err)
	}
	h.scenario = ""
	hotel.Status = "booked"
	read()
	old := document(1)
	request("GET", old, "", "", 403, nil)
	*now = dep.Add(-40 * time.Minute)
	var content string
	request("GET", old, "", "", 200, &content)
	if content != game.Documents[0].Content {
		t.Fatal("изменен оригинал")
	}
	// Вторая сессия не наследует доступ по прямой ссылке.
	outsider := rand.Text()
	rawToken := make([]byte, 32)
	if _, err := rand.Read(rawToken); err != nil {
		t.Fatal(err)
	}
	cookie := base64.RawURLEncoding.EncodeToString(rawToken)
	token := sha256.Sum256([]byte(cookie))
	exec("INSERT INTO accounts(id,login,password_hash,role,permissions) VALUES (?,?,?,'user',JSON_ARRAY())", outsider, outsider, []byte{1})
	defer exec("DELETE FROM accounts WHERE id=?", outsider)
	exec(`INSERT INTO account_sessions(token_hash,account_id,offline_binding,expires_at,idle_expires_at)
        VALUES(?,?,?,UTC_TIMESTAMP(6)+INTERVAL 1 HOUR,UTC_TIMESTAMP(6)+INTERVAL 1 HOUR)`, token[:], outsider, rand.Text())
	defer exec("DELETE FROM account_sessions WHERE account_id=?", outsider)
	fileID := strings.Split(old, "/")[4]
	checkAccess := func(want error) {
		t.Helper()
		file, err := (repository.Billing{Checkout: c}).CheckedOrder(t.Context(), token, id, fileID, 1)
		if !errors.Is(err, want) || want == nil && file != content || want != nil && file != nil {
			t.Fatal("проверка прав на оригинал", err)
		}
	}
	checkAccess(model.ErrForbidden)
	exec("UPDATE accounts SET role='manager',permissions=JSON_ARRAY('view') WHERE id=?", outsider)
	checkAccess(model.ErrForbidden)
	exec("UPDATE accounts SET permissions=JSON_ARRAY('view','protected') WHERE id=?", outsider)
	checkAccess(nil)
	checkStaffCard(t, api, h, cookie, path, old, func(permissions string) {
		exec("UPDATE accounts SET permissions=? WHERE id=?", permissions, outsider)
	})
	exec("UPDATE accounts SET permissions=JSON_ARRAY('view') WHERE id=?", outsider)
	checkAccess(model.ErrForbidden)
	start(409)
	event := time.Now().UTC()
	game.Segments[0].BoardingAt = &event
	current := read()
	if r := current.Readiness; !r.CanStart || r.Boarding != "event" {
		t.Fatal("нет допуска", r)
	}
	// Новый ключ проверяет текущую бронь. Повтор возвращает тот же снимок
	// даже после сбоя поставщика, не создавая еще одну операцию.
	var trip service.TripView
	tripPath := "/trips/" + current.TripID
	request("GET", tripPath, "", "", 200, &trip)
	body := fmt.Sprintf(`{"revision":5,"routeVersion":%q,"mode":"checkout"}`, trip.Version)
	var agreed, replayed, unavailable state
	h.beforeLookup = func() { read() }
	request("POST", tripPath+"/orders", body, "issued", 200, &agreed)
	if current.PaidKopecks == 0 || len(current.Documents) != 4 || !reflect.DeepEqual(current, agreed) {
		t.Errorf("повторное согласование: оплата %d, документов %d, готовность %v", agreed.PaidKopecks, len(agreed.Documents), agreed.Readiness)
	}
	h.scenario = "unknown"
	h.beforeLookup = func() { t.Fatal("повтор с тем же ключом обратился к поставщику") }
	request("POST", tripPath+"/orders", body, "issued", 200, &replayed)
	h.beforeLookup = nil
	if !reflect.DeepEqual(agreed, replayed) {
		t.Error("изменен сохраненный ответ")
	}
	request("POST", tripPath+"/orders", body, "issued-failed", 200, &unavailable)
	if unavailable.PaidKopecks != current.PaidKopecks || unavailable.Readiness.CanStart || len(unavailable.Documents) != 0 || len(unavailable.Notifications) == 0 {
		t.Error("нет сверки с новым ключом после отказа поставщика")
	}
	start(409)
	request("GET", old, "", "", 403, nil)
	failed := read()
	// Первое обращение по отелю закрыто, второе открыто только один раз.
	support := 0
	for _, event := range failed.Notifications {
		if event.Kind == "support" {
			support++
		}
	}
	if failed.Readiness.CanStart || len(failed.Documents) != 0 || support != 2 || failed.Services[0].CaseID == "" {
		t.Fatal("нет предупреждения или повторное обращение")
	}
	var deadline, urgent, opened time.Time
	var escalated sql.NullTime
	err := db.QueryRowContext(t.Context(), `SELECT c.deadline,n.deadline,n.manager_at,c.opened_at
        FROM boarding_cases c JOIN order_notifications n ON n.order_id=c.order_id AND n.event_id=CONCAT(c.case_id,'-ticket')
        WHERE c.active_order=? AND n.event_type='ticket_problem'`, id).Scan(&deadline, &urgent, &escalated, &opened)
	if err != nil || !deadline.Equal(urgent) || !deadline.Equal(opened.Add(time.Microsecond)) || !escalated.Valid || !escalated.Time.Equal(opened) {
		t.Errorf("срок ранней выдачи %v, обращение %v, уведомление %v, эскалация %v: %v", *now, deadline, urgent, escalated, err)
	}
	request("GET", "/staff/cases", "", "", 403, nil)
	request("GET", "/staff/trips?period=current", "", "", 403, nil)
	cases, err := (repository.Issuance{Accounts: c.Accounts}).Cases(t.Context(), token, "")
	if err != nil || len(cases.Items) != 1 || cases.Items[0].ID != failed.Services[0].CaseID {
		t.Fatal("очередь поддержки", err)
	}
	h.scenario = ""
	issue(0, 2)
	request("GET", old, "", "", 403, nil)
	request("GET", document(2), "", "", 200, &content)
	if content != game.Documents[0].Content {
		t.Fatal("не выдан обмен")
	}
	start(409)
	*now = dep.Add(-20 * time.Minute)
	if r := read().Readiness; !r.CanStart || r.Boarding != "schedule" {
		t.Fatal("расписание", r)
	}
	usedLeg := &h.Services[1].Segments[0]
	usedLeg.BoardingAt = &event
	usedLeg.Status = "used"
	checkUsage := func(want string) {
		t.Helper()
		for _, item := range read().Services {
			if item.ServiceID != "ticket-slot-2" {
				continue
			}
			legs := item.Details.Segments
			if item.Verification != want || len(legs) != 2 || legs[0].Status != "used" || legs[1].Status == "used" {
				t.Errorf("использованный участок при %s: %v, %v", want, item.Verification, legs)
			}
			return
		}
		t.Fatal("нет второго билета")
	}
	checkUsage("valid")
	h.scenario = "unknown"
	checkUsage("unknown")
	h.scenario = ""
	h.Services[1].Segments[1].Status = "cancelled"
	checkUsage("invalid")
	start(409)
	h.Services[1].Segments[1].Status = "issued"
	for _, status := range []string{"waiting", "cancelling"} {
		exec("UPDATE services SET status=? WHERE order_id=? AND service_id='hotel'", status, id)
		start(409)
	}
	exec("UPDATE services SET status='booked' WHERE order_id=? AND service_id='hotel'", id)
	// Подтвержденное использование не требует обращения, старые файлы закрыты.
	hotel.Status = "used"
	other := &h.Services[2]
	other.Status = "used"
	for i := range other.Segments {
		other.Segments[i].BoardingAt = &event
		other.Segments[i].Status = "used"
	}
	used := read()
	for _, s := range used.Services {
		if (s.ServiceID == "hotel" || s.ServiceID == "ticket-slot-3") && (s.Status != "used" || s.CaseID != "" || s.Verification == "invalid") {
			t.Fatal("не учтено использование", s.ServiceID, s.Status, s.Verification)
		}
	}
	for _, d := range used.Documents {
		if d.ServiceID == "hotel" || d.ServiceID == "ticket-slot-3" {
			t.Fatal("выдан использованный документ")
		}
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM ticket_segments WHERE order_id=? AND service_id='ticket-slot-3' AND status='used'", id).Scan(&count); err != nil || count != len(other.Segments) {
		t.Fatal("не сохранены участки", err)
	}
	hotel.Status = "booked"
	if r := read().Readiness; !r.CanStart {
		t.Fatal("использование блокирует старт", r)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM services WHERE order_id=? AND status='used'", id).Scan(&count); err != nil || count != 2 {
		t.Fatal("устаревший ответ вернул услугу", err)
	}
	voucher := early.Documents[0]
	request("GET", fmt.Sprintf("%s/documents/%s/versions/%d", path, voucher.ID, voucher.Version), "", "", 403, nil)
	exec("UPDATE services SET status='cancelled' WHERE order_id=? AND service_id IN ('hotel','ticket-slot-1')", id)
	start(409)
	request("GET", document(2), "", "", 403, nil)
	exec("UPDATE services SET status='issued' WHERE order_id=? AND service_id='ticket-slot-1'", id)
	start(409)
	issue(0, 3)
	exec("UPDATE ticket_segments SET status='used' WHERE order_id=? AND position=1 AND service_id='ticket-slot-1'", id)
	start(409)
	exec("UPDATE ticket_segments SET status='issued' WHERE order_id=? AND position=1 AND service_id='ticket-slot-1'", id)
	// Новая проверка обязательна: при отказе источника не разрешаем старт.
	h.beforeLookup = func() {
		read()
		h.beforeLookup = func() { h.scenario = "unknown" }
	}
	start(409)
	if h.scenario != "unknown" {
		t.Fatal("не проверено повторно")
	}
	h.scenario = ""
	// Два конфликта подряд исчерпывают повтор и не меняют ревизию игры.
	h.beforeLookup = func() {
		read()
		h.beforeLookup = func() { read() }
	}
	start(409)
	h.beforeLookup = func() { read() }
	start(200)
	if read().Readiness.CanStart {
		t.Fatal("повторный старт разрешен")
	}
	for rev := 6; rev < 11; rev++ {
		request("POST", "/adventure/advance", fmt.Sprintf(`{"revision":%d}`, rev), "", 200, nil)
	}
	request("POST", "/adventure/finish", `{"revision":11}`, "", 200, nil)
	*now = dep.Add(time.Hour)
	h.Services[1].Segments[1].Status = "cancelled"
	due := func() {
		exec("UPDATE boarding_checks SET next_check=UTC_TIMESTAMP(6),checked_at=NULL WHERE order_id=?", id)
		if err := c.CheckDue(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	due()
	if err := db.QueryRow("SELECT COUNT(*) FROM boarding_cases WHERE active_order=? AND service_id='ticket-slot-2'", id).Scan(&count); err != nil || count != 1 {
		t.Fatal("нет обращения об обратном билете после финала", err)
	}
	exec("UPDATE services SET status='cancelled' WHERE order_id=? AND status='issued'", id)
	due()
	due()
	var stopped bool
	if err := db.QueryRow("SELECT checked_at IS NULL AND NOT EXISTS (SELECT 1 FROM boarding_cases WHERE active_order=?) FROM boarding_checks WHERE order_id=?", id, id).Scan(&stopped); err != nil || !stopped {
		t.Fatal("проверка завершенного заказа или незакрытое обращение", err)
	}
}

func staffReader(t *testing.T, api http.Handler, cookie string) func(string, int, any) string {
	t.Helper()
	return func(url string, want int, out any) string {
		t.Helper()
		r := httptest.NewRequest("GET", "https://test.local/api/v1"+url, nil)
		r.AddCookie(&http.Cookie{Name: "account_session", Value: cookie})
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d вместо %d", url, w.Code, want)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return w.Body.String()
	}
}

func checkStaffCard(t *testing.T, api http.Handler, h *testHolds, cookie, path, original string, permissions func(string)) {
	t.Helper()
	get := staffReader(t, api, cookie)
	search := "/staff/trips?period=current&orderId=" + strings.TrimPrefix(path, "/orders/")
	var page model.Page[service.TripSummary]
	get("/staff/trips?period=current&orderId=a%26b", 200, &page)
	if len(page.Items) != 0 {
		t.Fatal("не применен фильтр заказа")
	}
	get("/staff/trips?period=current", 200, nil)
	get(search, 200, &page)
	if len(page.Items) != 1 {
		t.Fatal("не найдена поездка")
	}
	tripURL := "/trips/" + page.Items[0].ID
	var trip service.TripView
	get(tripURL, 200, &trip)
	if path != "/orders/"+trip.OrderID || trip.Adventure.Route == nil {
		t.Fatal("не найдена карточка")
	}
	var card struct {
		Payment    repository.Payment
		Documents  []checkout.Document
		Passengers []checkout.Passenger
		Consents   []checkout.ConsentRecord
	}
	get(path, 200, &card)
	found := false
	for _, d := range card.Documents {
		url := fmt.Sprintf("%s/documents/%s/versions/%d", path, d.ID, d.Version)
		if url == original && get(url, 200, nil) == h.Services[0].Documents[0].Content {
			found = true
		}
	}
	if !found {
		t.Fatal("оригинал не доступен из карточки")
	}
	h.beforeLookup = func() { permissions(`["view"]`) }
	card.Payment = repository.Payment{}
	masked := get(path, 200, &card)
	if card.Payment.Status != "confirmed" || strings.Contains(masked, "checkoutUrl") {
		t.Fatal("нет статуса платежа без ссылки на оплату")
	}
	if len(card.Documents) != 0 || len(card.Consents) != 0 || len(card.Passengers) == 0 || card.Passengers[0].DisplayName != "Пассажир №1" || strings.Contains(masked, "ticketNumber") || strings.Contains(masked, "bookingNumber") {
		t.Fatal("нет маскирования после отзыва protected")
	}
	get(original, 403, nil)
	get(search+"&period=past", 422, nil)
	permissions(`[]`)
	for _, url := range []string{search, tripURL, path, original} {
		get(url, 403, nil)
	}
}

func (h *testHolds) issueOriginal(i, version int) error {
	s := &h.Services[i]
	s.Number = inventory.TicketNumber(h.RouteID, h.ID, s.ID, version)
	s.Status = "issued"
	kind := "receipt"
	if s.ID == "hotel" {
		s.Status = "booked"
		kind = "voucher"
	}
	for j := range s.Segments {
		s.Segments[j].Status = "issued"
		s.Segments[j].BoardingAt = nil
	}
	s.Documents = nil
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	s.Documents = []inventory.ServiceDocument{{ID: s.Number + "-" + kind, Kind: kind, Version: version, Content: "ДЕМО\n" + string(data)}}
	if s.Access == "boarding" {
		s.Documents = append(s.Documents, inventory.ServiceDocument{ID: s.Number + "-admission", Kind: "admission", Version: version, Content: "ДЕМО. Допуск " + s.Number})
	}
	return nil
}

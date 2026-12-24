package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestMySQLAccounts(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с миграциями")
	}
	db, offline := testDatabase(t)
	versions := bundledCatalog(t)
	h := routes(db, versions)
	ctx := t.Context()
	password := rand.Text()
	request := func(method, path, body, generation string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://test.local/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://test.local")
		if strings.HasSuffix(path, "/resume") || strings.HasSuffix(path, "/orders") {
			r.Header.Set("Idempotency-Key", rand.Text())
		}
		if generation != "" {
			r.Header.Set("X-Adventure-Generation", generation)
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	check := func(w *httptest.ResponseRecorder, status int) {
		t.Helper()
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), password) {
			t.Fatalf("ожидался безопасный HTTP %d, получен %d", status, w.Code)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	cookie := func(w *httptest.ResponseRecorder) *http.Cookie {
		t.Helper()
		check(w, 200)
		cookies := w.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatal("нет единственной cookie")
		}
		return cookies[0]
	}
	read := func(w *httptest.ResponseRecorder) model.AccountSession {
		t.Helper()
		check(w, 200)
		var s model.AccountSession
		if json.Unmarshal(w.Body.Bytes(), &s) != nil || s.Role != "user" || s.AccountID == "" || s.OfflineBinding == "" || s.Permissions == nil {
			t.Fatal("неверные данные входа")
		}
		return s
	}
	revealed := func() (*http.Cookie, string) {
		guest := request("GET", "/adventure", "", "")
		game := cookie(guest)
		key := sha256.Sum256([]byte(game.Value))
		exec(`UPDATE adventures SET revision=2,state=JSON_OBJECT('stage','revealed','position',0,'routeId','rail-south') WHERE session_hash=?`, key[:])
		return game, guest.Header().Get("X-Adventure-Generation")
	}
	removeGame := func(game *http.Cookie) {
		key := sha256.Sum256([]byte(game.Value))
		exec("DELETE FROM adventures WHERE session_hash=?", key[:])
	}
	game, gen := revealed()
	defer removeGame(game)
	credentials := func(name string, bind bool) string {
		extra := ""
		if bind {
			extra = `,"guestRevision":2`
		}
		return fmt.Sprintf(`{"login":"%s","password":"%s"%s}`, name, password, extra)
	}
	one, two := rand.Text(), rand.Text()
	defer func() {
		for _, name := range []string{one, two} {
			exec("DELETE FROM profile_operations WHERE owner_id IN (SELECT id FROM accounts WHERE login=?)", name)
			exec("DELETE FROM account_trips WHERE account_id IN (SELECT id FROM accounts WHERE login=?)", name)
			exec("DELETE FROM account_sessions WHERE account_id IN (SELECT id FROM accounts WHERE login=?)", name)
			exec("DELETE FROM accounts WHERE login=?", name)
		}
	}()
	check(request("GET", "/session", "", "", game), 401)
	check(request("POST", "/accounts", credentials(one, true), "", game), 409)
	check(request("POST", "/accounts", credentials(one, false), gen, game), 409)
	check(request("POST", "/accounts", credentials(one, true), gen+"X", game), 409)
	check(request("POST", "/accounts", strings.Replace(credentials(one, true), ":2}", ":1}", 1), gen, game), 409)
	// Устаревшая попытка не оставила занятого логина. Одна cookie не закрепляет выбор.
	for _, name := range []string{one, two} {
		w := request("POST", "/accounts", credentials(name, false), "", game)
		if read(w).TripID != "" {
			t.Fatal("игра захвачена без пары")
		}
	}
	check(request("POST", "/session", strings.Replace(credentials(one, false), password, "incorrect", 1), ""), 401)
	type result struct {
		name string
		w    *httptest.ResponseRecorder
	}
	done := make(chan result, 2)
	for _, name := range []string{one, two} {
		go func() { done <- result{name, request("POST", "/session", credentials(name, true), gen, game)} }()
	}
	win, lose := <-done, <-done
	if win.w.Code != 200 {
		win, lose = lose, win
	}
	check(lose.w, 403)
	if len(lose.w.Result().Cookies()) != 0 {
		t.Fatal("выдан токен после проигранной гонки")
	}
	s := read(win.w)
	if s.TripID == "" || s.ExpiresAt.Sub(s.IdleExpiresAt) != 6*24*time.Hour {
		t.Fatal("привязка или сроки пользователя")
	}
	old := cookie(win.w)
	if !old.HttpOnly || !old.Secure || old.SameSite != http.SameSiteLaxMode || old.Path != "/api/v1" || old.MaxAge <= 0 || old.Expires.IsZero() || strings.Contains(win.w.Body.String(), old.Value) {
		t.Fatal("параметры постоянной cookie")
	}
	// Если Set-Cookie потеряна, повтор с одной игровой cookie не возвращает поездку.
	lost := request("POST", "/session", credentials(win.name, true), gen, game)
	check(lost, 409)
	var conflict struct{ Code string }
	if json.Unmarshal(lost.Body.Bytes(), &conflict) != nil || conflict.Code != "revision_conflict" || len(lost.Result().Cookies()) != 0 {
		t.Fatal("повтор без cookie входа должен вернуть revision_conflict без выдачи сессии")
	}
	plain := request("POST", "/session", credentials(win.name, false), "", game)
	if account := read(plain); account.AccountID != s.AccountID || account.TripID != "" {
		t.Fatal("вход без выбора не должен привязывать игру")
	}
	blank := request("GET", "/adventure", "", "", game, cookie(plain))
	check(blank, 200)
	freshGame := replacementCookie(t, blank)
	defer removeGame(freshGame)
	if blank.Header().Get("X-Adventure-Session-Created") != "true" || !strings.Contains(blank.Body.String(), `"stage":"form"`) {
		t.Fatal("ожидалась новая форма для восстановления через список поездок")
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_trips WHERE account_id=?`, s.AccountID).Scan(&count); err != nil || count != 1 {
		t.Fatal("после потери ответа должна остаться одна поездка")
	}
	// С полученной cookie повтор разрешен и возвращает ту же поездку.
	again := request("POST", "/session", credentials(win.name, true), gen, game, old)
	active := cookie(again)
	session := read(again)
	if session.TripID != s.TripID || session.OfflineBinding == s.OfflineBinding || active.Value == old.Value {
		t.Fatal("повторная привязка или ротация")
	}
	check(request("GET", "/session", "", "", old), 401)
	check(request("GET", "/session", "", "", active, active), 401)
	// Новый сервер и сохраненная браузером cookie, без локального состояния.
	h = routes(db, versions)
	restored := read(request("GET", "/session", "", "", active))
	if restored.TripID != "" || read(request("GET", "/session", "", "", game, active)).TripID != s.TripID ||
		read(request("GET", "/session", "", "", game, cookie(plain))).TripID != "" ||
		read(request("GET", "/session", "", "", freshGame, active)).TripID != "" {
		t.Fatal("поездка должна быть доступна только с парой cookie текущего входа")
	}
	if !restored.IdleExpiresAt.Equal(session.IdleExpiresAt) || restored.OfflineBinding != session.OfflineBinding {
		t.Fatal("фоновое чтение изменило вход")
	}
	check(request("POST", "/session/activity", "{}", "", active), 422)
	updated := read(request("POST", "/session/activity", "", "", game, active))
	if updated.TripID != session.TripID {
		t.Fatal("продление входа потеряло привязку поездки")
	}
	if !updated.IdleExpiresAt.After(restored.IdleExpiresAt) || !updated.ExpiresAt.Equal(restored.ExpiresAt) {
		t.Fatal("неверное продление")
	}
	if read(request("POST", "/session/activity", "", "", active)).TripID != "" ||
		read(request("POST", "/session/activity", "", "", freshGame, active)).TripID != "" ||
		read(request("POST", "/session/activity", "", "", game, cookie(plain))).TripID != "" {
		t.Fatal("продление входа раскрыло поездку без пары cookie текущего входа")
	}
	other := cookie(request("POST", "/session", credentials(lose.name, false), ""))
	for _, auth := range []*http.Cookie{other, old} {
		check(request("POST", "/adventure/restart", `{"revision":2}`, gen, game, auth), 401)
		blank := request("GET", "/adventure", "", "", game, auth)
		check(blank, 200)
		fresh := replacementCookie(t, blank)
		defer removeGame(fresh)
		if blank.Header().Get("X-Adventure-Session-Created") != "true" || blank.Header().Get("X-Adventure-Trip") != "" || !strings.Contains(blank.Body.String(), `"stage":"form"`) {
			t.Fatal("чужая поездка раскрыта")
		}
	}
	check(request("GET", "/adventure", "", "", game, active), 200)
	path := "/trips/" + s.TripID
	check(request("GET", path, "", "", active), 200)
	check(request("GET", "/adventure/itinerary?revision=2", "", gen, game, active), 409)
	check(request("POST", path+"/orders", `{"revision":2,"routeVersion":"demo-v1","mode":"checkout"}`, "", active), 409)
	checkTrip := func(w *httptest.ResponseRecorder) {
		t.Helper()
		check(w, 200)
		if w.Header().Get("X-Adventure-Trip") != s.TripID || strings.Contains(w.Body.String(), s.TripID) {
			t.Fatal("нет привязки игры в заголовке или ID попал в тело")
		}
	}
	checkTrip(request("POST", "/adventure/start", `{"revision":2}`, gen, game, active))
	checkTrip(request("GET", "/adventure", "", "", game, active))
	check(request("POST", "/adventure/restart", `{"revision":3}`, gen, game, active), 200)
	if read(request("GET", "/session", "", "", game, active)).TripID != "" {
		t.Fatal("после сброса сессия по-прежнему указывает на поездку")
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_trips WHERE id=? AND account_id=?
 AND session_hash IS NULL AND revision=3 AND state->>'$.stage'='travelling'`, s.TripID, s.AccountID).Scan(&n); err != nil || n != 1 {
		t.Fatal("перезапуск потерял поездку")
	}
	for _, w := range []*httptest.ResponseRecorder{
		request("GET", path, "", "", active),
		request("POST", path+"/resume", fmt.Sprintf(`{"revision":4,"expectedAccountId":%q}`, s.AccountID), gen, game, active),
	} {
		check(w, 200)
		var data map[string]any
		if json.Unmarshal(w.Body.Bytes(), &data) != nil || data["gameOnly"] != true || data["itinerary"] != nil || data["orderId"] != nil || data["tripId"] != s.TripID {
			t.Fatal("старая игра потеряна или получила вымышленные условия")
		}
	}
	if read(request("GET", "/session", "", "", game, active)).TripID != s.TripID {
		t.Fatal("после продолжения сессия не указывает на выбранную поездку")
	}
	checkTrip(request("GET", "/adventure", "", "", game, active))
	check(request("POST", "/adventure/advance", `{"revision":5}`, gen, game, active), 200)
	exit := request("DELETE", "/session", "", "", active)
	check(exit, 204)
	if len(exit.Result().Cookies()) != 1 || exit.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("cookie не удалена")
	}
	check(request("GET", "/session", "", "", active), 401)
	// Браузер еще хранит игровую cookie. Повторный вход того же владельца
	// без выбора не должен оживлять команды другой вкладки.
	checkDetached := func(reason string) {
		t.Log("Смена сессии", reason)
		guest, generation := revealed()
		defer removeGame(guest)
		login := request("POST", "/session", credentials(win.name, true), generation, guest)
		bound := cookie(login)
		tripID := read(login).TripID
		cookies := []*http.Cookie{guest}
		switch reason {
		case "logout":
			check(request("DELETE", "/session", "", "", guest, bound), 204)
		case "expiry":
			token := sha256.Sum256([]byte(bound.Value))
			exec("UPDATE account_sessions SET idle_expires_at=UTC_TIMESTAMP(6) WHERE token_hash=?", token[:])
		case "switch":
			switched := cookie(request("POST", "/session", credentials(lose.name, false), "", guest, bound))
			cookies = append(cookies, switched)
		}
		fresh := cookie(request("POST", "/session", credentials(win.name, false), "", cookies...))
		stale := request("POST", "/adventure/start", `{"revision":2}`, generation, guest, fresh)
		var problem struct{ Code string }
		if stale.Code != 401 || json.Unmarshal(stale.Body.Bytes(), &problem) != nil || problem.Code != "session_required" {
			t.Fatalf("старая команда вернула %d вместо 401 session_required", stale.Code)
		}
		blank := request("GET", "/adventure", "", "", guest, fresh)
		check(blank, 200)
		next := replacementCookie(t, blank)
		defer removeGame(next)
		var view struct {
			Stage    string
			Revision uint64
		}
		newGeneration := blank.Header().Get("X-Adventure-Generation")
		if blank.Header().Get("X-Adventure-Session-Created") != "true" || newGeneration == "" || newGeneration == generation ||
			json.Unmarshal(blank.Body.Bytes(), &view) != nil || view.Stage != "form" || view.Revision != 0 {
			t.Fatal("не создана новая пустая игра")
		}
		// Нельзя вернуть доступ и повторной отправкой старой пары.
		check(request("POST", "/session", credentials(win.name, true), generation, guest, fresh), 409)
		check(request("GET", "/session", "", "", fresh), 200)
		var saved int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_trips WHERE id=? AND account_id=?
				AND revision=2 AND state->>'$.stage'='revealed'`, tripID, s.AccountID).Scan(&saved); err != nil || saved != 1 {
			t.Fatal("снимок владельца потерян или изменен")
		}
	}
	for _, reason := range []string{"logout", "expiry", "switch"} {
		checkDetached(reason)
	}
	// Удерживаем поездку, чтобы первый запрос остановился после блокировки игры.
	// SKIP LOCKED проверяет занятость существующих строк без ожидания InnoDB.
	waitLocked := func(query string, key any) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			var n int
			err := db.QueryRowContext(ctx, query+" FOR UPDATE SKIP LOCKED", key).Scan(&n)
			if err == sql.ErrNoRows {
				return
			}
			if err != nil || time.Now().After(deadline) {
				t.Fatalf("не дождались блокировки %s: %v", query, err)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	raceRestart := func(loginFirst bool) {
		guest, generation := revealed()
		defer removeGame(guest)
		body := credentials(win.name, true)
		initial := request("POST", "/session", body, generation, guest)
		auth, owner := cookie(initial), read(initial)
		barrier, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer barrier.Rollback()
		var n int
		if err := barrier.QueryRowContext(ctx, "SELECT 1 FROM account_trips WHERE id=? FOR UPDATE", owner.TripID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		login, reset := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
		rebind := func() { login <- request("POST", "/session", body, generation, guest, auth) }
		restart := func() { reset <- request("POST", "/adventure/restart", `{"revision":2}`, generation, guest, auth) }
		first, second := rebind, restart
		if !loginFirst {
			first, second = restart, rebind
		}
		go first()
		key := sha256.Sum256([]byte(guest.Value))
		waitLocked("SELECT 1 FROM adventures WHERE session_hash=?", key[:])
		token := sha256.Sum256([]byte(auth.Value))
		err = db.QueryRowContext(ctx, "SELECT 1 FROM account_sessions WHERE token_hash=? FOR UPDATE SKIP LOCKED", token[:]).Scan(&n)
		if err != sql.ErrNoRows {
			t.Errorf("игра заблокирована раньше сессии: %v", err)
		}
		go second()
		if !loginFirst {
			waitLocked("SELECT 1 FROM accounts WHERE id=?", owner.AccountID)
		}
		if err := barrier.Rollback(); err != nil {
			t.Fatal(err)
		}
		entry, command := <-login, <-reset
		if loginFirst {
			check(command, 401)
			if !strings.Contains(command.Body.String(), "session_required") {
				t.Fatal("сброс со старой парой cookie должен потребовать вход")
			}
			if read(entry).TripID != owner.TripID {
				t.Fatal("повторный вход изменил поездку")
			}
			check(request("GET", "/session", "", "", auth), 401)
			check(request("POST", "/adventure/start", `{"revision":2}`, generation, guest, cookie(entry)), 200)
		} else {
			check(command, 200)
			check(entry, 409)
			if len(entry.Result().Cookies()) != 0 || !strings.Contains(entry.Body.String(), "revision_conflict") {
				t.Fatal("после сброса вход со старой ревизией должен вернуть конфликт без ротации")
			}
			check(request("GET", "/session", "", "", auth), 200)
		}
	}
	raceRestart(true)
	raceRestart(false)
	otherKey := sha256.Sum256([]byte(other.Value))
	exec("UPDATE account_sessions SET idle_expires_at=UTC_TIMESTAMP(6) WHERE token_hash=?", otherKey[:])
	check(request("POST", "/session/activity", "", "", other), 401)
	db.SetMaxIdleConns(0)
	offline.Store(true)
	check(request("GET", "/session", "", "", other), 503)
	offline.Store(false)
}

// После нового раскрытия клиент выбирает оплаченный заказ и возвращается
// в исходную поездку. При перезагрузке у него остаются только cookie.
func checkPrepaidResume(t *testing.T, request func(string, string, string, string, int, any), holds *testHolds, tripID, orderID string) {
	t.Helper()
	var game, form, offers, revealed service.View
	request("GET", "/adventure", "", "", 200, &game)
	request("POST", "/adventure/restart", fmt.Sprintf(`{"revision":%d}`, game.Revision), "", 200, &form)
	var owner model.AccountSession
	request("GET", "/session", "", "", 200, &owner)
	if owner.AccountID == "" || owner.TripID != "" {
		t.Fatal("сброс не отвязал поездку от входа")
	}
	raw, err := os.ReadFile("../docs/api/fixtures/search.json")
	if err != nil {
		t.Fatal(err)
	}
	var search map[string]any
	if err = json.Unmarshal(raw, &search); err != nil {
		t.Fatal(err)
	}
	search["revision"] = form.Revision
	raw, err = json.Marshal(search)
	if err != nil {
		t.Fatal(err)
	}
	// В каталоге снова есть места для нового подбора. Бронь исходного заказа сохраняется.
	holds.held = false
	request("PUT", "/adventure/search", string(raw), "", 200, &offers)
	holds.held = true
	if len(offers.Offers) == 0 {
		t.Fatal("нет предложений для повторного раскрытия")
	}
	request("POST", "/adventure/reveal", fmt.Sprintf(`{"revision":%d,"offerId":%q}`, offers.Revision, offers.Offers[0].ID), "", 200, &revealed)
	selection := fmt.Sprintf(`{"revision":%d,"expectedAccountId":%q}`, revealed.Revision, owner.AccountID)
	var fresh, resumed service.TripView
	request("POST", "/trips", selection, "fresh", 200, &fresh)
	if fresh.ID == "" || fresh.ID == tripID || fresh.OrderID != "" {
		t.Fatal("повторное раскрытие не создало отдельную поездку")
	}
	var paid struct {
		OrderID, TripID string
		paidOrder
	}
	request("POST", "/trips/"+fresh.ID+"/orders", fmt.Sprintf(`{"revision":%d,"routeVersion":%q,"mode":"prepaid"}`, revealed.Revision, fresh.Version), "prepaid", 200, &paid)
	if paid.OrderID != orderID || paid.TripID != tripID || paid.Payment.Status != "confirmed" {
		t.Fatal("не найден исходный оплаченный заказ")
	}
	request("POST", "/trips/"+paid.TripID+"/resume", selection, "resume-paid", 200, &resumed)
	if resumed.ID != tripID || resumed.OrderID != orderID || resumed.Adventure.Revision <= revealed.Revision {
		t.Fatal("не восстановлена исходная поездка")
	}
	for range 2 {
		var current service.View
		request("GET", "/adventure", "", "", 200, &current)
		request("GET", fmt.Sprintf("/adventure/itinerary?revision=%d", current.Revision), "", "", 200, nil)
		var session model.AccountSession
		request("GET", "/session", "", "", 200, &session)
		if session.AccountID != owner.AccountID || session.TripID != tripID {
			t.Fatal("после resume сессия потеряла исходную поездку")
		}
		var trip service.TripView
		request("GET", "/trips/"+session.TripID, "", "", 200, &trip)
		if trip.ID != session.TripID || trip.OrderID != orderID || trip.Adventure.Revision != current.Revision {
			t.Fatal("утрачена привязка заказа к поездке")
		}
		var restored struct {
			OrderID, TripID string
			paidOrder
		}
		request("GET", "/orders/"+trip.OrderID, "", "", 200, &restored)
		if restored.OrderID != orderID || restored.TripID != tripID || restored.Payment.ID != paid.Payment.ID || restored.Payment.Status != "confirmed" {
			t.Fatal("заказ не восстановлен после перезагрузки")
		}
	}

	// Сведения об использовании появились у поставщика после последнего чтения заказа.
	event := time.Now().Add(-time.Minute)
	leg := &holds.Services[1].Segments[0]
	leg.BoardingAt, leg.Status = &event, "used"
	body := fmt.Sprintf(`{"revision":%d,"routeVersion":%q,"mode":"prepaid"}`, resumed.Adventure.Revision, resumed.Version)
	for range 2 {
		request("POST", "/trips/"+tripID+"/orders", body, "prepaid-used", 409, nil)
	}
}

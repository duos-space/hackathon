package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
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
	guest := request("GET", "/adventure", "", "")
	game := cookie(guest)
	key := sha256.Sum256([]byte(game.Value))
	defer exec("DELETE FROM adventures WHERE session_hash=?", key[:])
	gen := guest.Header().Get("X-Adventure-Generation")
	exec(`UPDATE adventures SET revision=2,state=JSON_OBJECT('stage','revealed','position',0,'routeId','rail-south') WHERE session_hash=?`, key[:])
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
	if !restored.IdleExpiresAt.Equal(session.IdleExpiresAt) || restored.OfflineBinding != session.OfflineBinding {
		t.Fatal("фоновое чтение изменило вход")
	}
	check(request("POST", "/session/activity", "{}", "", active), 422)
	updated := read(request("POST", "/session/activity", "", "", active))
	if !updated.IdleExpiresAt.After(restored.IdleExpiresAt) || !updated.ExpiresAt.Equal(restored.ExpiresAt) {
		t.Fatal("неверное продление")
	}
	other := cookie(request("POST", "/session", credentials(lose.name, false), ""))
	for _, auth := range []*http.Cookie{other, old} {
		check(request("POST", "/adventure/restart", `{"revision":2}`, gen, game, auth), 401)
		blank := request("GET", "/adventure", "", "", game, auth)
		fresh := cookie(blank)
		freshKey := sha256.Sum256([]byte(fresh.Value))
		defer exec("DELETE FROM adventures WHERE session_hash=?", freshKey[:])
		if blank.Header().Get("X-Adventure-Session-Created") != "true" || !strings.Contains(blank.Body.String(), `"stage":"form"`) {
			t.Fatal("чужая поездка раскрыта")
		}
	}
	check(request("GET", "/adventure", "", "", game, active), 200)
	path := "/trips/" + s.TripID
	check(request("GET", path, "", "", active), 200)
	check(request("GET", "/adventure/itinerary?revision=2", "", gen, game, active), 409)
	check(request("POST", path+"/orders", `{"revision":2,"routeVersion":"demo-v1","mode":"checkout"}`, "", active), 409)
	check(request("POST", "/adventure/start", `{"revision":2}`, gen, game, active), 200)
	check(request("POST", "/adventure/restart", `{"revision":3}`, gen, game, active), 200)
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
	check(request("POST", "/adventure/advance", `{"revision":5}`, gen, game, active), 200)
	exit := request("DELETE", "/session", "", "", active)
	check(exit, 204)
	if len(exit.Result().Cookies()) != 1 || exit.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("cookie не удалена")
	}
	check(request("GET", "/session", "", "", active), 401)
	otherKey := sha256.Sum256([]byte(other.Value))
	exec("UPDATE account_sessions SET idle_expires_at=UTC_TIMESTAMP(6) WHERE token_hash=?", otherKey[:])
	check(request("POST", "/session/activity", "", "", other), 401)
	db.SetMaxIdleConns(0)
	offline.Store(true)
	check(request("GET", "/session", "", "", other), 503)
	offline.Store(false)
}

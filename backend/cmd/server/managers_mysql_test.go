package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/gorilla/websocket"
)

func TestMySQLManagers(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с миграциями")
	}
	db, _ := testDatabase(t)
	h := routes(db, testVersions(t, "demo-v1"))
	const path = "/staff/managers"
	suffix, password := rand.Text(), rand.Text()
	credentials := func(role string) string {
		return fmt.Sprintf(`{"login":"%s-%s","password":"%s"}`, role, suffix, password)
	}
	request := func(method, endpoint string, cookie *http.Cookie, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://demo.test/api/v1"+endpoint, strings.NewReader(body))
		r.Header.Set("Origin", "https://demo.test")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	check := func(w *httptest.ResponseRecorder, status int, dest any) {
		t.Helper()
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" ||
			strings.Contains(w.Body.String(), password) || dest != nil && json.Unmarshal(w.Body.Bytes(), dest) != nil {
			t.Fatalf("получен HTTP %d, ожидался %d и безопасный ответ по контракту", w.Code, status)
		}
	}
	login := func(role string) *http.Cookie {
		t.Helper()
		w := request("POST", "/session", nil, "", credentials(role))
		var s model.AccountSession
		check(w, 200, &s)
		if s.ExpiresAt.Sub(s.IdleExpiresAt) != 8*time.Hour-15*time.Minute {
			t.Fatal("неверные сроки сотрудника")
		}
		if s.Role != role {
			t.Fatalf("ожидалась роль %s", role)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == "account_session" {
				return c
			}
		}
		t.Fatal("отсутствует cookie аккаунта")
		return nil
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	check(request("GET", path, nil, "", ""), 401, nil)
	var owner model.AccountSession
	check(request("POST", "/accounts", nil, "", credentials("supervisor")), 200, &owner)
	if owner.Role != "user" {
		t.Fatal("роль назначена по логину")
	}
	var manager repository.Manager
	defer func() {
		for _, id := range []string{owner.AccountID, manager.ID} {
			if id == "" {
				continue
			}
			exec("DELETE FROM manager_operations WHERE actor_id=?", id)
			exec("DELETE FROM manager_audit WHERE actor_id=?", id)
			exec("DELETE FROM account_sessions WHERE account_id=?", id)
			exec("DELETE FROM accounts WHERE id=?", id)
		}
	}()
	if createSupervisor(t.Context(), db, strings.NewReader(credentials("supervisor"))) == nil {
		t.Fatal("повышение роли через занятый логин")
	}
	exec("DELETE FROM account_sessions WHERE account_id=?", owner.AccountID)
	exec("DELETE FROM accounts WHERE id=?", owner.AccountID)
	if err := createSupervisor(t.Context(), db, strings.NewReader(credentials("supervisor"))); err != nil {
		t.Fatal("создание супервайзера")
	}
	if err := db.QueryRowContext(t.Context(), "SELECT id FROM accounts WHERE login=?", "supervisor-"+suffix).Scan(&owner.AccountID); err != nil {
		t.Fatal(err)
	}
	supervisor := login("supervisor")
	create := credentials("manager")
	check(request("POST", path, supervisor, "", create), 422, nil)
	check(request("POST", path, supervisor, "create", create), 200, &manager)
	if manager.ID == "" || manager.Version != 1 || manager.Permissions == nil || len(manager.Permissions) != 0 {
		t.Fatal("некорректное начальное состояние менеджера")
	}
	var replay repository.Manager
	check(request("POST", path, supervisor, "create", create), 200, &replay)
	if replay.ID != manager.ID {
		t.Fatal("повтор создал другого менеджера")
	}
	check(request("POST", path, supervisor, "create", strings.Replace(create, `"password":"`, `"password":"other-`, 1)), 409, nil)
	for cursor, endpoint := "", path; ; {
		var page repository.Managers
		check(request("GET", endpoint, supervisor, "", ""), 200, &page)
		if slices.ContainsFunc(page.Items, func(m repository.Manager) bool { return m.ID == manager.ID }) {
			break
		}
		if page.NextCursor <= cursor {
			t.Fatal("в списке нет созданного менеджера")
		}
		cursor = page.NextCursor
		endpoint = path + "?cursor=" + cursor
	}

	first, second := login("manager"), login("manager")
	remove := path + "/" + manager.ID
	// Новый ключ занят и при отказе. Его повтор не добавляет второй отказ в журнал.
	var problem struct{ Code string }
	expectConflict := func(w *httptest.ResponseRecorder) {
		t.Helper()
		problem.Code = ""
		check(w, 409, &problem)
		if problem.Code != "key_conflict" {
			t.Fatalf("ожидался key_conflict, получен %q", problem.Code)
		}
	}
	createConflicts := func() int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM manager_audit
			WHERE actor_id=? AND action='create' AND result='key_conflict'`, owner.AccountID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := createConflicts()
	for range 2 {
		expectConflict(request("POST", path, supervisor, "occupied", create))
	}
	if n := createConflicts() - before; n != 1 {
		t.Errorf("занятый логин: записей журнала %d вместо одной", n)
	}
	expectConflict(request("DELETE", remove, supervisor, "occupied", ""))
	expectConflict(request("POST", path, supervisor, "occupied", create))
	if createConflicts() != before+1 {
		t.Fatal("смена действия перезаписала исходный отказ")
	}
	for _, session := range []*http.Cookie{first, second} {
		check(request("GET", "/session", session, "", ""), 200, nil)
	}
	// Отказ в доступе к объекту также не освобождает ключ для другого действия.
	check(request("DELETE", path+"/"+owner.AccountID, supervisor, "missing", ""), 403, nil)
	expectConflict(request("DELETE", remove, supervisor, "missing", ""))
	check(request("DELETE", path+"/"+owner.AccountID, supervisor, "missing", ""), 403, nil)
	edit := path + "/" + manager.ID + "/permissions"
	const grant = `{"permissionsVersion":1,"permissions":["view","edit"]}`
	check(request("GET", path, first, "", ""), 403, nil)
	var denied int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM manager_audit
		WHERE actor_id=? AND created_at IS NOT NULL AND action='list'
		AND result='forbidden' AND manager_id IS NULL AND permissions IS NULL`, manager.ID).Scan(&denied); err != nil || denied != 1 {
		t.Errorf("ожидалась одна запись об отказе в чтении списка без данных менеджеров, получено %d, ошибка %v", denied, err)
	}
	check(request("PUT", edit, first, "self", grant), 403, nil)
	check(request("PUT", edit, supervisor, "invalid", `{"permissionsVersion":1,"permissions":["view","view"]}`), 422, nil)

	// Параллельная запись из двух вкладок с разными ключами одной версии.
	type attempt struct {
		key string
		*httptest.ResponseRecorder
	}
	done := make(chan attempt, 2)
	for _, key := range []string{"tab1", "tab2"} {
		go func() { done <- attempt{key, request("PUT", edit, supervisor, key, grant)} }()
	}
	success, conflict := <-done, <-done
	if success.Code == 409 {
		success, conflict = conflict, success
	}
	check(success.ResponseRecorder, 200, &replay)
	check(conflict.ResponseRecorder, 409, &problem)
	if replay.Version != 2 || problem.Code != "revision_conflict" {
		t.Fatal("нет защиты от устаревшей записи")
	}
	store := repository.Accounts{DB: db}
	open, closed := "open-"+suffix, "closed-"+suffix
	exec("INSERT INTO manager_case_assignments(case_id) VALUES (?)", open)
	defer exec("DELETE FROM manager_case_assignments WHERE case_id IN (?,?)", open, closed)
	assign := func(tx *sql.Tx, staff *model.AccountSession) error {
		_, err := tx.ExecContext(t.Context(), "UPDATE manager_case_assignments SET manager_id=? WHERE case_id=?", staff.AccountID, open)
		return err
	}
	for _, old := range []*http.Cookie{first, second} {
		oldToken := sha256.Sum256([]byte(old.Value))
		if err := store.WithStaffAccess(t.Context(), oldToken, "edit", assign); !errors.Is(err, model.ErrLoginRequired) {
			t.Error("старый токен получил расширенные права")
		}
		if w := request("GET", "/session", old, "", ""); w.Code != 401 {
			t.Errorf("старая сессия после выдачи прав вернула HTTP %d вместо 401", w.Code)
		}
	}
	first, second = login("manager"), login("manager")
	// Повтор уже выполненной выдачи не отзывает новые сессии менеджера.
	for _, original := range []attempt{success, conflict} {
		w := request("PUT", edit, supervisor, original.key, grant)
		if w.Code != original.Code || w.Body.String() != original.Body.String() {
			t.Fatal("повтор изменил результат одной из вкладок")
		}
	}
	var s model.AccountSession
	check(request("GET", "/session", first, "", ""), 200, &s)
	if !repository.Allowed(s, "edit") || repository.Allowed(s, "protected") {
		t.Fatal("ошибка проверки прав менеджера")
	}
	token := sha256.Sum256([]byte(first.Value))
	if err := store.WithStaffAccess(t.Context(), token, "edit", assign); err != nil {
		t.Fatal(err)
	}
	const revoke = `{"permissionsVersion":2,"permissions":["view"]}`
	for range 2 {
		check(request("PUT", edit, supervisor, "stale", grant), 409, &problem)
		if problem.Code != "revision_conflict" {
			t.Fatal("повтор запроса с устаревшей версией должен вернуть исходный конфликт")
		}
	}
	var conflicts int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM manager_audit WHERE actor_id=?
		AND manager_id=? AND action='permissions' AND result='revision_conflict'`, owner.AccountID, manager.ID).Scan(&conflicts); err != nil || conflicts != 2 {
		t.Errorf("ожидался один конфликт конкурирующих вкладок и один по ключу stale, получено %d", conflicts)
	}
	check(request("PUT", edit, supervisor, "stale", revoke), 409, &problem)
	if problem.Code != "key_conflict" {
		t.Fatal("измененная команда с прежним ключом после конфликта версии")
	}
	server := httptest.NewServer(h)
	defer server.Close()
	var channels []*websocket.Conn
	for _, auth := range []*http.Cookie{first, second} {
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/staff/access-events", http.Header{"Origin": {server.URL}, "Cookie": {"account_session=" + auth.Value}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetReadDeadline(time.Now().Add(4 * time.Second))
		var event struct{ Type, AccountID string }
		if conn.ReadJSON(&event) != nil || event.Type != "active" || event.AccountID != manager.ID {
			t.Fatal("нет активного канала менеджера")
		}
		channels = append(channels, conn)
	}
	check(request("PUT", edit, supervisor, "revoke", revoke), 200, &replay)
	check(request("PUT", edit, supervisor, "revoke", revoke), 200, &replay)
	if replay.Version != 3 {
		t.Fatal("повтор увеличил версию")
	}
	check(request("PUT", edit, supervisor, "revoke", grant), 409, nil)
	for _, conn := range channels {
		var event struct{ Type string }
		if conn.ReadJSON(&event) != nil || event.Type != "revoked" {
			t.Fatal("нет отзыва в открытой вкладке")
		}
	}
	if err := store.WithStaffAccess(t.Context(), token, "edit", assign); !errors.Is(err, model.ErrForbidden) {
		t.Fatal("запись после отзыва")
	}
	for _, c := range []*http.Cookie{first, second} {
		check(request("GET", "/session", c, "", ""), 200, &s)
		if !repository.Allowed(s, "view") || repository.Allowed(s, "edit") {
			t.Fatal("отзыв не применен к открытой сессии")
		}
	}

	exec("INSERT INTO manager_case_assignments(case_id,manager_id,closed_at) VALUES (?,?,UTC_TIMESTAMP(6))", closed, manager.ID)
	check(request("DELETE", remove, first, "remove", ""), 403, nil)
	check(request("DELETE", remove, supervisor, "remove", ""), 204, nil)
	check(request("DELETE", remove, supervisor, "remove", ""), 204, nil)
	for _, c := range []*http.Cookie{first, second} {
		check(request("GET", "/session", c, "", ""), 401, nil)
	}
	check(request("POST", "/session", nil, "", create), 401, nil)
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM manager_case_assignments
        WHERE (case_id=? AND manager_id IS NULL) OR (case_id=? AND manager_id=?)`, open, closed, manager.ID).Scan(&n); err != nil || n != 2 {
		t.Fatal("неверное назначение открытого или закрытого обращения")
	}
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM manager_audit
        WHERE actor_id=? AND manager_id=? AND result='ok'`, owner.AccountID, manager.ID).Scan(&n); err != nil || n != 4 {
		t.Fatal("каждое изменение должно попасть в журнал один раз")
	}
}

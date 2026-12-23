package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

// При замене гостевой сессии вместе с новым токеном приходят удаления старых cookie.
func replacementCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	var active *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name != "adventure_session" {
			t.Fatal("при замене игровой сессии затронута посторонняя cookie")
		}
		if c.Path != "/api/v1" && c.MaxAge < 0 {
			continue
		}
		if active != nil || c.Path != "/api/v1" || c.MaxAge < 0 || c.Value == "" {
			t.Fatal("ожидалась одна действующая игровая cookie на /api/v1")
		}
		active = c
	}
	if active == nil {
		t.Fatal("нет новой игровой cookie")
	}
	return active
}

func bundledCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	t.Chdir("../..") // Сервер запускается из backend.
	versions, err := loadCatalog()
	if err != nil || !versions.Ready() {
		t.Fatalf("каталог сборки недоступен: %v", err)
	}
	return versions
}

func TestBundledCatalog(t *testing.T) {
	versions := bundledCatalog(t)
	demo, _ := testdata.Fixture(t)
	version, err := versions.Version("demo-v1")
	if err != nil || !reflect.DeepEqual(version.Dictionaries(), demo.Dictionaries) {
		t.Fatal("справочники demo-v1 не соответствуют контракту формы")
	}
	if len(version.Offers()) < 3 {
		t.Fatal("в сборке недостаточно предложений для демонстрации")
	}
}

// Сохраняем реальный каталог начальной сессии, даже если его справочники
// отличаются от синтетических данных в testVersions.
func withNextVersion(t *testing.T, pinned string) *catalog.Catalog {
	t.Helper()
	raw, err := os.ReadFile("internal/catalog/data/" + pinned + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var d testdata.Dataset
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	old := testdata.Files(t, d)
	d.Dictionaries.CatalogVersion = "test-next"
	if pinned == d.Dictionaries.CatalogVersion {
		d.Dictionaries.CatalogVersion = "test-alternate"
	}
	files := testdata.Files(t, d)
	files[pinned+".json"] = old[pinned+".json"]
	versions, err := catalog.Load(files, os.DirFS("../frontend/public"))
	if err != nil {
		t.Fatal(err)
	}
	return versions
}

// Только на отдельной тестовой MySQL с примененной миграцией.
// Все записи этого теста ограничены созданным им случайным ключом.
func TestMySQLSessions(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с таблицей adventures")
	}
	db, offline := testDatabase(t)
	versions := bundledCatalog(t)
	pinned := versions.CurrentVersion()
	demo, err := versions.Dictionaries(pinned)
	if err != nil {
		t.Fatal(err)
	}
	h := routes(db, versions)
	ready := httptest.NewRecorder()
	h.ServeHTTP(ready, httptest.NewRequest("GET", "/health", nil))
	if ready.Code != http.StatusOK {
		t.Fatalf("с каталогом сборки GET /health вернул %d", ready.Code)
	}
	var generation string
	request := func(cookie *http.Cookie, body string) *httptest.ResponseRecorder {
		const url = "https://demo.test/api/v1/adventure"
		r := httptest.NewRequest("GET", url, nil)
		if body != "" {
			r = httptest.NewRequest("POST", url+"/restart", strings.NewReader(body))
			r.Header.Set("Origin", "https://demo.test")
			r.Header.Set("X-Adventure-Generation", generation)
			r.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	check := func(w *httptest.ResponseRecorder, status int, code string, revision uint64) {
		t.Helper()
		var data struct {
			Code             string
			Stage            string
			Revision         *uint64
			Position         *int
			Offers, Passport []any
			Dictionaries     model.Dictionaries
		}
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" ||
			json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Code != code {
			t.Fatalf("получен %d вместо %d (%s)", w.Code, status, code)
		}
		if status == 200 && (data.Stage != "form" || data.Revision == nil || *data.Revision != revision ||
			data.Position == nil || *data.Position != 0 || data.Offers == nil || len(data.Offers) != 0 ||
			data.Passport == nil || len(data.Passport) != 0 || !reflect.DeepEqual(data.Dictionaries, demo)) {
			t.Fatalf("ожидалась пустая форма ревизии %d", revision)
		}
		if status != 200 && w.Header().Get("Set-Cookie") != "" {
			t.Fatal("ошибка заменила сессию")
		}
	}

	first := request(nil, "")
	check(first, 200, "", 0)
	generation = first.Header().Get("X-Adventure-Generation")
	cookies := first.Result().Cookies()
	if generation == "" || len(cookies) != 1 || first.Header().Get("X-Adventure-Session-Created") != "true" {
		t.Fatal("нет сессионной cookie или признака создания сессии")
	}
	cookie := cookies[0]
	key := sha256.Sum256([]byte(cookie.Value))
	ctx := t.Context()
	t.Cleanup(func() {
		offline.Store(false)
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := db.ExecContext(cleanup, "DELETE FROM adventures WHERE session_hash = ?", key[:]); err != nil {
			t.Error("не удалось убрать тестовую сессию")
		}
	})
	versions = withNextVersion(t, pinned)
	h = routes(db, versions)
	again := request(cookie, "")
	check(again, 200, "", 0)
	if again.Header().Get("X-Adventure-Generation") != generation || again.Header().Get("Set-Cookie") != "" || again.Header().Get("X-Adventure-Session-Created") != "" || again.Body.String() != first.Body.String() {
		t.Fatal("повторное чтение изменило сессию")
	}
	const restart = `{"revision":0}`
	check(request(nil, restart), 401, "session_required", 0)
	unknown := &http.Cookie{Name: cookie.Name, Value: strings.Repeat("A", 43)}
	check(request(unknown, restart), 401, "session_required", 0)

	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { <-start; responses <- request(cookie, restart) }()
	}
	close(start)
	a, b := <-responses, <-responses
	if a.Code == 409 {
		a, b = b, a
	}
	check(a, 200, "", 1)
	check(b, 409, "revision_conflict", 0)
	check(request(cookie, restart), 409, "revision_conflict", 0)
	check(request(cookie, ""), 200, "", 1)

	db.SetMaxIdleConns(0)
	offline.Store(true)
	check(request(cookie, `{"revision":1}`), 503, "unavailable", 0)
	check(request(cookie, ""), 503, "unavailable", 0)
	offline.Store(false)
	check(request(cookie, ""), 200, "", 1)
	db.SetMaxIdleConns(5)

	// Тестовый каталог позволяет проверить сохранение и сброс непустого маршрута
	// независимо от готовности подбора и игровых обработчиков.
	trip := model.State{Stage: "travelling", Position: 3, RouteID: "test"}
	store := repository.Sessions{
		DB: db, CatalogVersion: versions.CurrentVersion(),
		ValidState: func(id string, state model.State) bool {
			return id == pinned && (reflect.DeepEqual(state, model.InitialState()) || reflect.DeepEqual(state, trip))
		},
	}
	_, err = store.Change(ctx, key, [32]byte{}, 1, func(model.Session) (model.State, error) { return trip, nil })
	if err != nil {
		t.Fatal("не удалось сохранить маршрут")
	}
	_, err = store.Change(ctx, key, [32]byte{}, 2, func(model.Session) (model.State, error) { return model.InitialState(), model.ErrActionUnavailable })
	if !errors.Is(err, model.ErrActionUnavailable) {
		t.Fatal("ожидалась отмена недоступного действия")
	}
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	_, err = store.Change(cancelled, key, [32]byte{}, 2, func(model.Session) (model.State, error) {
		cancel()
		return model.InitialState(), nil
	})
	if err == nil {
		t.Fatal("отмена запроса не остановила запись")
	}
	saved, err := store.Read(ctx, key, [32]byte{})
	if err != nil || saved.CatalogVersion != pinned || !reflect.DeepEqual(saved.State, trip) || saved.Revision != 2 {
		t.Fatal("откат не сохранил поездку")
	}
	reset, err := store.Change(ctx, key, [32]byte{}, 2, model.Restart)
	if err != nil || reset.CatalogVersion != pinned || !reflect.DeepEqual(reset.State, model.InitialState()) || reset.Revision != 3 {
		t.Fatal("поездка не очищена")
	}
	check(request(cookie, ""), 200, "", 3)

	h = routes(db, testVersions(t, versions.CurrentVersion()))
	check(request(cookie, ""), 503, "unavailable", 0)
	check(request(cookie, `{"revision":3}`), 503, "unavailable", 0)
	h = routes(db, versions)
	check(request(cookie, ""), 200, "", 3)

	const maxRevision = 1<<53 - 1
	if _, err := db.ExecContext(ctx, "UPDATE adventures SET revision = ? WHERE session_hash = ?", maxRevision-1, key[:]); err != nil {
		t.Fatal("не удалось подготовить граничную ревизию")
	}
	check(request(cookie, `{"revision":9007199254740990}`), 200, "", maxRevision)
	check(request(cookie, `{"revision":9007199254740991}`), 503, "unavailable", 0)
	check(request(cookie, ""), 200, "", maxRevision)
	if _, err := db.ExecContext(ctx, "UPDATE adventures SET revision = ? WHERE session_hash = ?", maxRevision+1, key[:]); err != nil {
		t.Fatal("не удалось подготовить недопустимую ревизию")
	}
	check(request(cookie, ""), 503, "unavailable", 0)
	check(request(cookie, restart), 503, "unavailable", 0)
	if _, err := db.ExecContext(ctx, "UPDATE adventures SET revision = 3 WHERE session_hash = ?", key[:]); err != nil {
		t.Fatal("не удалось восстановить тестовую ревизию")
	}

	// Фиксируем маршрут и ID первой точки независимо от текущего демокаталога.
	h = routes(db, testVersions(t, pinned))
	for _, tc := range []struct {
		schema         int
		catalog, state string
	}{
		{2, pinned, `{"stage":"form","position":0}`},
		{1, "unknown", `{"stage":"form","position":0}`},
		{1, pinned, `{"stage":"form","position":null}`},
		{1, pinned, `{"stage":"form","position":0,"unknown":true}`},
		{1, pinned, `{"stage":"form","position":4}`},
		{1, pinned, `{"stage":"travelling","routeId":"rail-south","position":1,"results":{"tula-0":{"attempts":1,"Result":"correct"}}}`},
		{1, pinned, `{"stage":"travelling","routeId":"rail-south","position":1,"results":{"tula-0":{"Attempts":1,"result":"correct"}}}`},
		{1, pinned, `{"stage":"travelling","routeId":"rail-south","position":1,"results":{"tula-0":{"attempts":1,"result":"incorrect","Result":"correct"}}}`},
	} {
		_, err = db.ExecContext(ctx, `UPDATE adventures SET schema_version=?, catalog_version=?, state=? WHERE session_hash=?`, tc.schema, tc.catalog, tc.state, key[:])
		if err != nil {
			t.Fatal("не удалось подготовить запись")
		}
		check(request(cookie, ""), 503, "unavailable", 0)
		check(request(cookie, `{"revision":3}`), 503, "unavailable", 0)
		var unchanged bool
		err = db.QueryRowContext(ctx, `SELECT revision = 3 AND schema_version = ? AND catalog_version = ?
			AND state = CAST(? AS JSON) FROM adventures WHERE session_hash = ?`, tc.schema, tc.catalog, tc.state, key[:]).Scan(&unchanged)
		if err != nil || !unchanged {
			t.Fatal("запись не сохранилась без изменений")
		}
	}
}

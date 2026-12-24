package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

type testStore struct {
	key      [32]byte
	tripID   string
	creates  int
	changes  int
	revision uint64
	state    model.State
	err      error
}

func (s *testStore) Create(_ context.Context, key [32]byte) (model.Session, error) {
	s.creates++
	s.key = key
	return model.Session{CatalogVersion: "demo-v1", State: model.InitialState()}, s.err
}

func (s *testStore) Read(_ context.Context, key [32]byte, _ [32]byte) (model.Session, error) {
	if key != s.key {
		return model.Session{}, model.ErrSessionRequired
	}
	return model.Session{CatalogVersion: "demo-v1", State: s.state, Revision: s.revision, TripID: s.tripID}, s.err
}

func (s *testStore) Change(_ context.Context, key [32]byte, _ [32]byte, rev uint64, apply model.Command) (model.Session, error) {
	s.changes++
	if key != s.key {
		return model.Session{}, model.ErrSessionRequired
	}
	if s.err != nil {
		return model.Session{}, s.err
	}
	next, err := apply(model.Session{CatalogVersion: "demo-v1", State: s.state})
	if err == nil {
		s.state = next
		s.revision = rev + 1
	}
	return model.Session{CatalogVersion: "demo-v1", State: next, Revision: rev + 1, TripID: s.tripID}, err
}

func testAdventure(t *testing.T, store SessionStore) http.Handler {
	t.Helper()
	d, public := testdata.Fixture(t)
	c, err := catalog.Load(testdata.Files(t, d), public)
	if err != nil {
		t.Fatal(err)
	}
	return Adventure{Store: store, Game: service.Adventure{Catalog: c}}.Handler()
}

const path = "/api/v1/adventure"

func send(t *testing.T, h http.Handler, r *http.Request, status int, code string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("неверный ответ, статус %d вместо %d", w.Code, status)
	}
	created := w.Header().Get("X-Adventure-Session-Created")
	if r.Method == http.MethodGet && status == http.StatusOK && w.Header().Get("Set-Cookie") != "" {
		if created != "true" {
			t.Fatal("нет признака новой гостевой сессии")
		}
	} else if created != "" {
		t.Fatal("лишний признак создания гостевой сессии")
	}
	if code != "" {
		var e apiError
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Code != code || e.Message == "" ||
			(status == 422 && e.Fields["body"] == "") || (status != 422 && e.Fields != nil) ||
			w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("некорректная ошибка %s", code)
		}
	}
	return w
}

func TestAdventureTripHeader(t *testing.T) {
	for _, tripID := range []string{"", "trip-01"} {
		want := tripID
		if want == "" {
			want = "guest"
		}
		t.Run(want, func(t *testing.T) {
			store := &testStore{tripID: tripID, revision: 2, state: model.State{Stage: "revealed", RouteID: "rail-south"}}
			h := testAdventure(t, store)
			first := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
			cookie := first.Result().Cookies()[0]
			check := func(action, body, header string, status int) {
				t.Helper()
				method := "GET"
				if action != "" {
					method = "POST"
				}
				r := httptest.NewRequest(method, "https://demo.test"+path+action, strings.NewReader(body))
				r.AddCookie(cookie)
				r.Header.Set("Origin", "https://demo.test")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set(generationHeader, first.Header().Get(generationHeader))
				w := send(t, h, r, status, "")
				if got := w.Header().Get("X-Adventure-Trip"); got != header || strings.Contains(w.Body.String(), "trip-01") {
					t.Fatalf("%s %s: X-Adventure-Trip=%q, ожидалось %q, ID в теле запрещен", method, action, got, header)
				}
			}
			check("", "", "", 200)
			check("/start", `{"revision":2}`, want, 200)
			check("", "", want, 200)
			check("/advance", `{"revision":3}`, "", 200)
			store.state = model.State{Stage: "finished", RouteID: "rail-south", Position: 5}
			check("", "", want, 200)
			store.err = errors.New("private")
			check("", "", "", 503)
			check("/start", `{"revision":4}`, "", 503)
		})
	}
}

func TestHeadDoesNotCreateSession(t *testing.T) {
	store := &testStore{}
	h := testAdventure(t, store)
	for _, cookie := range []string{"", "invalid", strings.Repeat("A", 43)} {
		r := httptest.NewRequest(http.MethodHead, path, nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		}
		w := send(t, h, r, http.StatusOK, "")
		if store.creates != 0 || store.changes != 0 || w.Header().Get("Set-Cookie") != "" || w.Body.Len() != 0 {
			t.Fatal("HEAD должен вернуть только заголовки без записи сессии")
		}
	}
}

func TestSessionCookie(t *testing.T) {
	for _, tc := range []struct {
		url, forwarded string
		secure         bool
	}{
		{"http://demo.test", "", false},
		{"https://demo.test", "", true},
		{"http://demo.test", "https", true},
	} {
		store := &testStore{revision: 7, state: model.InitialState()}
		h := testAdventure(t, store)
		r := httptest.NewRequest("GET", tc.url+path, nil)
		r.Header.Set("X-Forwarded-Proto", tc.forwarded)
		w := send(t, h, r, 200, "")
		cookies := w.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatal("ожидалась одна cookie")
		}
		c := cookies[0]
		if c.Name != sessionCookie || !c.HttpOnly || c.Secure != tc.secure || c.SameSite != http.SameSiteLaxMode ||
			c.Path != "/api/v1" || c.Domain != "" || len(c.Value) != 43 || strings.Contains(w.Body.String(), c.Value) ||
			store.key != sha256.Sum256([]byte(c.Value)) {
			t.Fatal("ошибка параметров cookie или хеша")
		}
		r.AddCookie(c)
		w = send(t, h, r, 200, "")
		if w.Header().Get("Set-Cookie") != "" || !strings.Contains(w.Body.String(), `"revision":7`) {
			t.Fatal("повторный GET заменил сессию")
		}
		store.err = errors.New("private")
		send(t, h, r, 503, "unavailable")
		send(t, h, httptest.NewRequest("GET", path, nil), 503, "unavailable")
	}
}

func TestSessionDuplicateCookies(t *testing.T) {
	store := &testStore{revision: 7, state: model.InitialState()}
	h := testAdventure(t, store)
	const endpoint = "https://demo.test" + path
	u, _ := url.Parse(endpoint)
	jar, _ := cookiejar.New(nil)
	first := send(t, h, httptest.NewRequest("GET", endpoint, nil), 200, "")
	jar.SetCookies(u, first.Result().Cookies())
	key := store.key
	for _, extra := range []string{"/", "/api", "/api/v1/"} {
		jar.SetCookies(u, []*http.Cookie{{Name: sessionCookie, Value: strings.Repeat("A", 43), Path: extra}})
		read := func() *http.Request {
			r := httptest.NewRequest("GET", endpoint, nil)
			for _, c := range jar.Cookies(u) {
				r.AddCookie(c)
			}
			return r
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, read())
		if w.Code != 401 || w.Header().Get("X-Adventure-Session-Created") != "" || store.key != key {
			t.Fatal("неоднозначная cookie привела к выбору или созданию сессии")
		}
		jar.SetCookies(u, w.Result().Cookies())
		restored := send(t, h, read(), 200, "")
		if store.key != key || !strings.Contains(restored.Body.String(), `"revision":7`) {
			t.Fatal("после удаления лишней cookie потерян прогресс")
		}
	}
}

func TestOfferDuplicateCookies(t *testing.T) {
	for _, tc := range []struct{ method, command string }{{"PUT", "/search"}, {"POST", "/reveal"}} {
		t.Run(tc.command, func(t *testing.T) {
			store := &testStore{}
			h := testAdventure(t, store)
			for _, source := range []string{"https://other.test", "https://demo.test"} {
				r := httptest.NewRequest(tc.method, "https://demo.test"+path+tc.command, nil)
				r.Header.Set("Origin", source)
				r.AddCookie(&http.Cookie{Name: sessionCookie, Value: strings.Repeat("A", 43)})
				r.AddCookie(&http.Cookie{Name: sessionCookie, Value: strings.Repeat("B", 43)})
				w := send(t, h, r, 401, "")
				cleared := map[string]bool{}
				for _, cookie := range w.Result().Cookies() {
					cleared[cookie.Path] = cookie.MaxAge < 0
				}
				if source == "https://other.test" {
					if len(cleared) != 0 {
						t.Fatal("чужой источник изменил cookie")
					}
				} else if !cleared[path+"/"] || !cleared[path+tc.command] || cleared["/api/v1"] {
					t.Fatal("не очищены дубликаты на путях команды или удалена основная cookie")
				}
				if store.changes != 0 {
					t.Fatal("команда с дубликатом cookie дошла до записи")
				}
			}
		})
	}
}

func TestRestartDuplicateCookies(t *testing.T) {
	trip := model.State{Stage: "travelling", RouteID: "rail-south", Position: 2}
	checkCommandDuplicateCookies(t, "POST", "/restart", `{"revision":7}`, trip, "form", 0)
}

func demoSearchBody(t *testing.T, revision int) string {
	t.Helper()
	d, _ := testdata.Fixture(t)
	body, err := json.Marshal(struct {
		Revision int `json:"revision"`
		model.Search
	}{revision, d.Demo})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestSearchDuplicateCookies(t *testing.T) {
	checkCommandDuplicateCookies(t, "PUT", "/search", demoSearchBody(t, 7), model.InitialState(), "offers", 0)
}

func TestAdvanceDuplicateCookies(t *testing.T) {
	trip := model.State{Stage: "travelling", RouteID: "rail-south", Position: 2}
	checkCommandDuplicateCookies(t, "POST", "/advance", `{"revision":7}`, trip, "travelling", 3)
}

func checkCommandDuplicateCookies(t *testing.T, method, action, body string, initial model.State, stage string, position int) {
	t.Helper()
	const origin = "https://demo.test"
	for _, extra := range []string{"/", path + "/", path + action} {
		t.Run(extra, func(t *testing.T) {
			store := &testStore{state: initial, revision: 7}
			h := testAdventure(t, store)
			jar, _ := cookiejar.New(nil)
			var generation string
			request := func(r *http.Request, status int, code string) *httptest.ResponseRecorder {
				t.Helper()
				for _, cookie := range jar.Cookies(r.URL) {
					r.AddCookie(cookie)
				}
				w := send(t, h, r, status, code)
				jar.SetCookies(r.URL, w.Result().Cookies())
				return w
			}
			read := func() service.View {
				t.Helper()
				w := request(httptest.NewRequest("GET", origin+path, nil), 200, "")
				generation = w.Header().Get(generationHeader)
				var view service.View
				if generation == "" || json.Unmarshal(w.Body.Bytes(), &view) != nil {
					t.Fatal("не получены метка и состояние сессии")
				}
				return view
			}
			command := func(source string, status int, code string) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequest(method, origin+path+action, strings.NewReader(body))
				if source != "" {
					r.Header.Set("Origin", source)
				}
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set(generationHeader, generation)
				return request(r, status, code)
			}
			read()
			key, original := store.key, generation
			before := read()
			if before.Revision != 7 || before.Stage != initial.Stage || before.Position != initial.Position {
				t.Fatal("не получено исходное состояние перед командой")
			}
			u, _ := url.Parse(origin + path + action)
			jar.SetCookies(u, []*http.Cookie{{Name: sessionCookie, Value: strings.Repeat("A", 43), Path: extra}})
			command("", 401, "session_required")
			command("https://other.test", 401, "session_required")
			rejected := command(origin, 401, "")
			var failure apiError
			if json.Unmarshal(rejected.Body.Bytes(), &failure) != nil || failure.Code != "session_required" ||
				store.changes != 0 || len(jar.Cookies(u)) != 1 {
				t.Fatal("ожидался отказ без записи с удалением лишней cookie")
			}
			restored := read()
			if store.creates != 1 || store.key != key || generation != original || restored.Revision != before.Revision ||
				restored.Stage != before.Stage || restored.Position != before.Position {
				t.Fatal("не восстановлена исходная сессия")
			}
			retried := command(origin, 200, "")
			var after service.View
			if store.changes != 1 || json.Unmarshal(retried.Body.Bytes(), &after) != nil ||
				after.Revision != 8 || after.Stage != stage || after.Position != position {
				t.Fatal("повторное действие должно выполнить команду ровно один раз")
			}
		})
	}
}

func TestRestartValidation(t *testing.T) {
	const valid = `{"revision":0}`
	store := &testStore{state: model.State{Stage: "travelling", Position: 3, RouteID: "internal"}}
	h := testAdventure(t, store)
	first := send(t, h, httptest.NewRequest("GET", path, nil), 200, "")
	cookie := first.Result().Cookies()[0]
	request := func(body string) *http.Request {
		r := httptest.NewRequest("POST", "https://demo.test"+path+"/restart", strings.NewReader(body))
		r.Header.Set("Origin", "https://demo.test")
		r.Header.Set("Content-Type", "application/json; charset=UTF-8")
		r.AddCookie(cookie)
		r.Header.Set("X-Adventure-Generation", first.Header().Get("X-Adventure-Generation"))
		return r
	}
	for _, body := range []string{"", "null", "{}", "[]", `{"revision":null}`, `{"revision":-1}`,
		`{"revision":9007199254740992}`, `{"revision":0.5}`, `{"revision":"0"}`, `{"revision":18446744073709551616}`, `{"REVISION":0}`,
		`{"revision":0,"revision":1}`, `{"revision":0,"private":1}`, `{"revision":0,`, valid + "{}", valid + "x",
		valid + strings.Repeat(" ", maxCommandBytes-len(valid)+1)} {
		send(t, h, request(body), 422, "validation_error")
	}
	for _, tc := range []struct{ header, value string }{
		{"Origin", "https://demo.test.evil"}, {"Origin", "http://demo.test"}, {"Origin", "https://demo.test:8443"},
		{"Origin", "null"}, {"Origin", ""}, {"Sec-Fetch-Site", "cross-site"}, {"Content-Type", "text/plain"}, {"Content-Type", ""},
	} {
		r := request(valid)
		r.Header.Set(tc.header, tc.value)
		send(t, h, r, 422, "validation_error")
	}
	r := request(valid)
	r.Header.Del("Origin")
	send(t, h, r, 422, "validation_error")
	for _, token := range []string{"", "bad"} {
		r := request(valid)
		r.Header.Del("Cookie")
		if token != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		}
		send(t, h, r, 401, "session_required")
	}
	if store.changes != 0 {
		t.Fatal("невалидная команда попала в транзакцию")
	}
	tag := first.Header().Get("X-Adventure-Generation")
	if len(tag) != 43 || tag == cookie.Value {
		t.Fatal("некорректная метка сессии")
	}
	for _, values := range [][]string{nil, {""}, {"other"}, {tag, tag}} {
		stale := request(valid)
		stale.Header.Del("X-Adventure-Generation")
		for _, value := range values {
			stale.Header.Add("X-Adventure-Generation", value)
		}
		send(t, h, stale, 409, "revision_conflict")
		if store.state.Stage != "travelling" {
			t.Fatal("перезапуск с неверной меткой изменил поездку")
		}
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	send(t, h, r, 200, "")
	w := send(t, h, request(valid+strings.Repeat(" ", maxCommandBytes-len(valid))), 200, "")
	if !strings.Contains(w.Body.String(), `"stage":"form"`) || !strings.Contains(w.Body.String(), `"revision":1`) || strings.Contains(w.Body.String(), "internal") {
		t.Fatal("перезапуск не очистил поездку")
	}
	store.err = model.ErrActionUnavailable
	send(t, h, request(valid), 409, "action_unavailable")
}

func (s *testStore) ReadTrip(ctx context.Context, key, token [32]byte) (model.SavedTrip, error) {
	session, err := s.Read(ctx, key, token)
	return model.SavedTrip{Session: session}, err
}

func TestSessionReplacementFailure(t *testing.T) {
	store := &testStore{err: errors.New("private")}
	get := httptest.NewRequest("GET", path, nil)
	get.AddCookie(&http.Cookie{Name: sessionCookie, Value: strings.Repeat("A", 43)})
	send(t, testAdventure(t, store), get, 503, "unavailable")
	if store.creates != 1 {
		t.Fatal("ожидалась попытка заменить отсутствующую сессию")
	}
}

func TestFirstSearchAfterSessionReplacement(t *testing.T) {
	const origin = "https://demo.test"
	for _, oldPath := range []string{"/", "/api", "/api/", "/api/v1", "/api/v1/", path} {
		t.Run(oldPath, func(t *testing.T) {
			store := &testStore{state: model.InitialState()}
			h := testAdventure(t, store)
			jar, _ := cookiejar.New(nil)
			get := httptest.NewRequest("GET", origin+path, nil)
			jar.SetCookies(get.URL, []*http.Cookie{{Name: sessionCookie, Value: strings.Repeat("A", 43), Path: oldPath}})
			for _, c := range jar.Cookies(get.URL) {
				get.AddCookie(c)
			}
			if _, ok := sessionKey(get); !ok {
				t.Fatal("ожидалась одна корректная cookie отсутствующей сессии")
			}
			restored := send(t, h, get, 200, "")
			jar.SetCookies(get.URL, restored.Result().Cookies())
			search := httptest.NewRequest("PUT", origin+path+"/search", strings.NewReader(demoSearchBody(t, 0)))
			search.Header.Set("Origin", origin)
			search.Header.Set("Content-Type", "application/json")
			search.Header.Set(generationHeader, restored.Header().Get(generationHeader))
			for _, c := range jar.Cookies(search.URL) {
				search.AddCookie(c)
			}
			send(t, h, search, 200, "")
			if store.creates != 1 || store.changes != 1 || store.state.Stage != "offers" || store.revision != 1 {
				t.Fatal("первый поиск должен сохранить анкету в новой сессии")
			}
		})
	}
}

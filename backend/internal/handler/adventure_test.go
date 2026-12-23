package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

type testStore struct {
	key     [32]byte
	changes int
	state   model.State
	err     error
}

func (s *testStore) Create(_ context.Context, key [32]byte) (model.Session, error) {
	s.key = key
	return model.Session{CatalogVersion: "demo-v1", State: model.InitialState()}, s.err
}

func (s *testStore) Read(_ context.Context, key [32]byte) (model.Session, error) {
	if key != s.key {
		return model.Session{}, model.ErrSessionRequired
	}
	return model.Session{CatalogVersion: "demo-v1", State: model.InitialState(), Revision: 7}, s.err
}

func (s *testStore) Change(_ context.Context, key [32]byte, rev uint64, apply model.Command) (model.Session, error) {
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
	}
	return model.Session{CatalogVersion: "demo-v1", State: next, Revision: rev + 1}, err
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

func TestSessionCookie(t *testing.T) {
	for _, tc := range []struct {
		url, forwarded string
		secure         bool
	}{
		{"http://demo.test", "", false},
		{"https://demo.test", "", true},
		{"http://demo.test", "https", true},
	} {
		store := &testStore{}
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

func TestRestartValidation(t *testing.T) {
	const valid = `{"revision":0}`
	store := &testStore{state: model.State{Stage: "travelling", Position: 3, RouteID: "internal"}}
	h := testAdventure(t, store)
	cookie := send(t, h, httptest.NewRequest("GET", path, nil), 200, "").Result().Cookies()[0]
	request := func(body string) *http.Request {
		r := httptest.NewRequest("POST", "https://demo.test"+path+"/restart", strings.NewReader(body))
		r.Header.Set("Origin", "https://demo.test")
		r.Header.Set("Content-Type", "application/json; charset=UTF-8")
		r.AddCookie(cookie)
		return r
	}
	for _, body := range []string{"", "null", "{}", "[]", `{"revision":null}`, `{"revision":-1}`,
		`{"revision":0.5}`, `{"revision":"0"}`, `{"revision":18446744073709551616}`, `{"REVISION":0}`,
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
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	send(t, h, r, 200, "")
	w := send(t, h, request(valid+strings.Repeat(" ", maxCommandBytes-len(valid))), 200, "")
	if !strings.Contains(w.Body.String(), `"stage":"form"`) || !strings.Contains(w.Body.String(), `"revision":1`) || strings.Contains(w.Body.String(), "internal") {
		t.Fatal("перезапуск не очистил поездку")
	}
	store.err = model.ErrActionUnavailable
	send(t, h, request(valid), 409, "action_unavailable")
}

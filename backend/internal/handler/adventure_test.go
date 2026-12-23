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

	"github.com/duos-space/hackathon/backend/internal/model"
)

type testStore struct {
	key      [32]byte
	changes  int
	revision uint64
	err      error
}

func (s *testStore) Create(_ context.Context, key [32]byte) (model.Session, error) {
	s.key = key
	return model.Session{State: model.InitialState()}, s.err
}

func (s *testStore) Read(_ context.Context, key [32]byte) (model.Session, error) {
	if key != s.key {
		return model.Session{}, model.ErrSessionRequired
	}
	return model.Session{State: model.InitialState(), Revision: s.revision}, s.err
}

func (s *testStore) Change(_ context.Context, key [32]byte, rev uint64, apply model.Command) (model.Session, error) {
	s.changes++
	if key != s.key {
		return model.Session{}, model.ErrSessionRequired
	}
	if s.err != nil {
		return model.Session{}, s.err
	}
	next, err := apply(model.State{Stage: "travelling", Position: 3, RouteID: "internal"})
	if err == nil {
		s.revision = rev + 1
	}
	return model.Session{State: next, Revision: s.revision}, err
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
		h := Adventure{Store: store}.Handler()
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
		store.revision = 7
		w = send(t, h, r, 200, "")
		if w.Header().Get("Set-Cookie") != "" || !strings.Contains(w.Body.String(), `"revision":7`) {
			t.Fatal("повторный GET заменил сессию")
		}
		store.err = errors.New("private")
		send(t, h, r, 503, "unavailable")
		send(t, h, httptest.NewRequest("GET", path, nil), 503, "unavailable")
	}
}

func TestSessionHeadAndDuplicateCookies(t *testing.T) {
	store := &testStore{}
	h := Adventure{Store: store}.Handler()
	const endpoint = "https://demo.test" + path
	head := httptest.NewRecorder()
	h.ServeHTTP(head, httptest.NewRequest("HEAD", endpoint, nil))
	if head.Code != 405 || head.Header().Get("Allow") != "GET" || len(head.Result().Cookies()) != 0 ||
		head.Header().Get("X-Adventure-Session-Created") != "" || store.key != ([32]byte{}) {
		t.Fatal("HEAD не должен создавать сессию")
	}

	u, _ := url.Parse(endpoint)
	jar, _ := cookiejar.New(nil)
	first := send(t, h, httptest.NewRequest("GET", endpoint, nil), 200, "")
	jar.SetCookies(u, first.Result().Cookies())
	key := store.key
	store.revision = 7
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

func TestRestartDuplicateCookies(t *testing.T) {
	const origin = "https://demo.test"
	readURL, _ := url.Parse(origin + path)
	commandURL, _ := url.Parse(origin + path + "/restart")
	for _, extra := range []string{path + "/", path + "/restart"} {
		t.Run(extra, func(t *testing.T) {
			store := &testStore{}
			h := Adventure{Store: store}.Handler()
			jar, _ := cookiejar.New(nil)
			first := send(t, h, httptest.NewRequest("GET", readURL.String(), nil), 200, "")
			jar.SetCookies(readURL, first.Result().Cookies())
			key := store.key
			restart := func(body string) *http.Request {
				r := httptest.NewRequest("POST", commandURL.String(), strings.NewReader(body))
				r.Header.Set("Origin", origin)
				r.Header.Set("Content-Type", "application/json")
				for _, c := range jar.Cookies(commandURL) {
					r.AddCookie(c)
				}
				return r
			}
			send(t, h, restart(`{"revision":0}`), 200, "")
			jar.SetCookies(commandURL, []*http.Cookie{{Name: sessionCookie, Value: strings.Repeat("A", 43), Path: extra}})
			const body = `{"revision":1}`
			foreign := restart(body)
			foreign.Header.Set("Origin", "https://other.test")
			send(t, h, foreign, 401, "session_required")

			w := httptest.NewRecorder()
			h.ServeHTTP(w, restart(body))
			var e apiError
			if w.Code != 401 || json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Code != "session_required" ||
				w.Header().Get("X-Adventure-Session-Created") != "" || store.changes != 1 {
				t.Fatal("команда с двумя cookie должна вернуть 401 без изменения сессии")
			}
			jar.SetCookies(commandURL, w.Result().Cookies())
			read := httptest.NewRequest("GET", readURL.String(), nil)
			for _, c := range jar.Cookies(readURL) {
				read.AddCookie(c)
			}
			restored := send(t, h, read, 200, "")
			if store.key != key || restored.Header().Get("Set-Cookie") != "" || !strings.Contains(restored.Body.String(), `"revision":1`) {
				t.Fatal("при восстановлении потеряна прежняя сессия")
			}
			retried := send(t, h, restart(body), 200, "")
			if store.changes != 2 || !strings.Contains(retried.Body.String(), `"revision":2`) {
				t.Fatal("повторный перезапуск должен увеличить ревизию до 2")
			}
		})
	}
}

func TestRestartValidation(t *testing.T) {
	const valid = `{"revision":0}`
	store := &testStore{}
	h := Adventure{Store: store}.Handler()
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

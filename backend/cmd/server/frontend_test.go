package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestFrontend(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":       {Data: []byte("<html>demo</html>")},
		"assets/app.js":    {Data: []byte("app()")},
		"postcards/p1.svg": {Data: []byte("<svg/>")},
	}
	h := withFrontend(routes(nil, nil), dist)
	for _, tc := range []struct {
		method, target string
		status         int
		body           string
	}{
		{"GET", "/", 200, "<html>demo</html>"},
		{"GET", "/?search", 200, "<html>demo</html>"},
		{"GET", "/trip/1", 200, "<html>demo</html>"},
		{"HEAD", "/trip/1", 200, ""},
		{"GET", "/assets/app.js?v=1", 200, "app()"},
		{"GET", "/postcards/p1.svg", 200, "<svg/>"},
		{"GET", "/missing.ico", 404, ""},
		{"GET", "/assets/", 404, ""},
		{"GET", "/postcards/missing", 404, ""},
		{"GET", "/.env", 404, ""},
		{"GET", "/../server", 404, ""},
		{"POST", "/trip", 405, ""},
		{"GET", "/api", 404, ""},
		{"GET", "/api/v2/missing", 404, ""},
		{"GET", "/api/v1/missing", 404, ""},
		{"HEAD", "/api/v1/adventure", 200, ""},
		{"POST", "/api/v1/adventure", 405, ""},
		{"POST", "/health", 405, ""},
		{"GET", "/health/missing", 404, ""},
	} {
		t.Run(tc.method+" "+tc.target, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, nil))
			if w.Code != tc.status || (tc.status == 200 && w.Body.String() != tc.body) {
				t.Errorf("получили %d %q, ожидали %d %q", w.Code, w.Body, tc.status, tc.body)
			}
			if tc.status >= 400 && strings.Contains(w.Header().Get("Content-Type"), "text/html") {
				t.Error("ошибка подменена страницей приложения")
			}
		})
	}
}

func TestFrontendPreservesUnavailable(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"code":"unavailable"}`))
	})
	h := withFrontend(api, fstest.MapFS{"index.html": {Data: []byte("demo")}})
	for _, target := range []string{"/health", "/api/v1/adventure"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		if w.Code != 503 || w.Body.String() != `{"code":"unavailable"}` || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %q", target, w.Code, w.Body)
		}
	}
}

func TestFrontendBrowserPolicy(t *testing.T) {
	h := withFrontend(routes(nil, nil), fstest.MapFS{
		"index.html":      {Data: []byte("<html>demo</html>")},
		"offline-sw.js":   {Data: []byte("self.clients.claim()")},
		"assets/app.js":   {Data: []byte("app()")},
		"postcards/p.svg": {Data: []byte("<svg/>")},
	})
	for _, target := range []string{"/?search", "/trip/1", "/offline-sw.js", "/assets/app.js", "/postcards/p.svg"} {
		t.Run(target, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
			if w.Code != http.StatusOK || w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("статус %d, заголовки %v", w.Code, w.Header())
			}
			if target == "/assets/app.js" || target == "/postcards/p.svg" {
				return
			}
			if w.Header().Get("Cache-Control") != "no-cache" {
				t.Error("оболочка должна проверять обновления")
			}
			if target == "/offline-sw.js" {
				return
			}
			if w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("X-Frame-Options") != "DENY" {
				t.Error("нет защиты адреса страницы или запрета встраивания")
			}
			csp := strings.Split(w.Header().Get("Content-Security-Policy"), "; ")
			for _, directive := range []string{"default-src 'self'", "script-src 'self'", "base-uri 'none'", "object-src 'none'", "frame-ancestors 'none'", "frame-src 'self' blob:", "form-action 'self'"} {
				if !slices.Contains(csp, directive) {
					t.Errorf("отсутствует директива %q", directive)
				}
			}
		})
	}
}

package main

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Карта использует координаты в style, документы открываются в iframe через Blob.
// Скрипты и сетевые запросы разрешены только с адреса самого приложения.
const pagePolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; frame-src 'self' blob:; frame-ancestors 'none'; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'"

// withFrontend оставляет обработку служебных путей, включая 404 и 405, исходному роутеру.
func withFrontend(api http.Handler, dist fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		section, _, _ := strings.Cut(name, "/")
		if section == "api" || section == "health" {
			api.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		name = strings.TrimSuffix(name, "/")
		if name != "" && (!fs.ValidPath(name) || name == "." || strings.Contains(name, "\\")) {
			http.NotFound(w, r)
			return
		}
		if section != "assets" && section != "postcards" && path.Ext(name) == "" {
			name = "index.html"
		}
		info, err := fs.Stat(dist, name)
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if name == "index.html" || name == "offline-sw.js" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if name == "index.html" {
			w.Header().Set("Content-Security-Policy", pagePolicy)
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "no-referrer")
		}
		http.ServeFileFS(w, r, dist, name)
	})
}

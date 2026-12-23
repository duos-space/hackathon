package main

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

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
		http.ServeFileFS(w, r, dist, name)
	})
}

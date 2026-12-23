package handler

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/duos-space/hackathon/backend/internal/model"
)

const maxCommandBytes = 16 << 10

func sameOrigin(r *http.Request) bool {
	sites := r.Header.Values("Sec-Fetch-Site")
	if len(sites) > 1 || len(sites) == 1 && sites[0] != "same-origin" {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return len(sites) == 1
	}
	scheme := "http://"
	if secure(r) {
		scheme = "https://"
	}
	return len(origins) == 1 && strings.EqualFold(origins[0], scheme+r.Host)
}

// Для команды без параметров разрешен ровно один ключ revision, без повторов и null.
func readRevision(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || len(r.Header.Values("Content-Type")) != 1 ||
		(params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		return 0, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCommandBytes)
	d := json.NewDecoder(r.Body)
	open, err := d.Token()
	if err != nil || open != json.Delim('{') {
		return 0, false
	}
	key, err := d.Token()
	if err != nil || key != "revision" {
		return 0, false
	}
	var revision *uint64
	if d.Decode(&revision) != nil || revision == nil {
		return 0, false
	}
	closeToken, err := d.Token()
	if err != nil || closeToken != json.Delim('}') {
		return 0, false
	}
	_, err = d.Token()
	return *revision, err == io.EOF
}

func (a Adventure) command(apply model.Command) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := sessionKey(r)
		if !ok {
			if len(r.CookiesNamed(sessionCookie)) > 1 && sameOrigin(r) {
				clearDuplicateCookies(w, r)
			}
			a.respond(w, model.Session{}, model.ErrSessionRequired)
			return
		}
		if !sameOrigin(r) {
			invalidBody(w, "Запрос должен быть отправлен с текущего сайта.")
			return
		}
		revision, ok := readRevision(w, r)
		if !ok {
			invalidBody(w, "Передайте JSON с целой неотрицательной ревизией.")
			return
		}
		session, err := a.Store.Change(r.Context(), key, revision, apply)
		a.respond(w, session, err)
	}
}

func invalidBody(w http.ResponseWriter, message string) {
	writeJSON(w, 422, apiError{Code: "validation_error", Message: "Проверьте запрос.", Fields: map[string]string{"body": message}})
}

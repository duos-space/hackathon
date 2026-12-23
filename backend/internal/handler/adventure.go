package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

const sessionCookie = "adventure_session"

type SessionStore interface {
	Create(context.Context, [32]byte) (model.Session, error)
	Read(context.Context, [32]byte) (model.Session, error)
	Change(context.Context, [32]byte, uint64, model.Command) (model.Session, error)
}

type Adventure struct {
	Store        SessionStore
	Dictionaries func(string) (model.Dictionaries, error)
}

func (a Adventure) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/adventure", a.get)
	// Без отдельного маршрута ServeMux направит HEAD в GET и создаст сессию.
	mux.HandleFunc("HEAD /api/v1/adventure", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /api/v1/adventure/restart", a.command(model.Restart))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func secure(r *http.Request) bool {
	// На стендах внешний прокси завершает TLS и перезаписывает X-Forwarded-Proto.
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func sessionKey(r *http.Request) ([32]byte, bool) {
	cookies := r.CookiesNamed(sessionCookie)
	if len(cookies) != 1 {
		return [32]byte{}, false
	}
	token := cookies[0].Value
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return [32]byte{}, false
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(token); err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256([]byte(token)), true
}

// Браузер не передает пути cookie. Сохраняем /api/v1 и удаляем
// остальные перекрывающие пути без выбора токена по порядку.
func clearDuplicateCookies(w http.ResponseWriter, r *http.Request) {
	paths := []string{"/", "/api", "/api/", "/api/v1/", "/api/v1/adventure"}
	if r.Method == http.MethodPost {
		paths = append(paths, "/api/v1/adventure/", "/api/v1/adventure/restart")
	}
	for _, path := range paths {
		http.SetCookie(w, &http.Cookie{
			Name: sessionCookie, Path: path, MaxAge: -1,
			HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode,
		})
	}
}

func (a Adventure) get(w http.ResponseWriter, r *http.Request) {
	if len(r.CookiesNamed(sessionCookie)) > 1 {
		clearDuplicateCookies(w, r)
		a.respond(w, model.Session{}, model.ErrSessionRequired)
		return
	}
	if key, ok := sessionKey(r); ok {
		session, err := a.Store.Read(r.Context(), key)
		if !errors.Is(err, model.ErrSessionRequired) {
			a.respond(w, session, err)
			return
		}
	}
	var random [32]byte
	rand.Read(random[:])
	token := base64.RawURLEncoding.EncodeToString(random[:])
	session, err := a.Store.Create(r.Context(), sha256.Sum256([]byte(token)))
	if err == nil {
		w.Header().Set("X-Adventure-Session-Created", "true")
		http.SetCookie(w, &http.Cookie{
			Name: sessionCookie, Value: token, Path: "/api/v1",
			HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode,
		})
	}
	a.respond(w, session, err)
}

type apiError struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func (a Adventure) respond(w http.ResponseWriter, session model.Session, err error) {
	var dictionaries model.Dictionaries
	if err == nil {
		dictionaries, err = a.Dictionaries(session.CatalogVersion)
	}
	switch {
	case errors.Is(err, model.ErrSessionRequired):
		writeJSON(w, 401, apiError{Code: "session_required", Message: "Сессия потеряна. Обновите страницу."})
	case errors.Is(err, model.ErrRevisionConflict):
		writeJSON(w, 409, apiError{Code: "revision_conflict", Message: "Состояние изменилось. Обновите страницу."})
	case errors.Is(err, model.ErrActionUnavailable):
		writeJSON(w, 409, apiError{Code: "action_unavailable", Message: "Действие недоступно. Обновите страницу."})
	case err != nil:
		writeJSON(w, 503, apiError{Code: "unavailable", Message: "Сервис временно недоступен"})
	default:
		// Не сериализуем внутренний снимок и ключ сессии в публичный ответ.
		writeJSON(w, 200, map[string]any{
			"stage": session.State.Stage, "position": session.State.Position, "revision": session.Revision,
			"offers": []any{}, "passport": []any{}, "dictionaries": dictionaries,
		})
	}
}

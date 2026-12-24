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
	"github.com/duos-space/hackathon/backend/internal/service"
)

const sessionCookie = "adventure_session"
const generationHeader = "X-Adventure-Generation"

// Публичная метка стабильна для всех вкладок и экземпляров сервера.
// Метка не раскрывает клиентскому коду значение HttpOnly cookie и ключ строки MySQL.
func generation(key [32]byte) string {
	digest := sha256.Sum256(key[:])
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

type SessionStore interface {
	Create(context.Context, [32]byte) (model.Session, error)
	Read(context.Context, [32]byte, [32]byte) (model.Session, error)
	ReadTrip(context.Context, [32]byte, [32]byte) (model.SavedTrip, error)
	Change(context.Context, [32]byte, [32]byte, uint64, model.Command) (model.Session, error)
}

type Adventure struct {
	Store SessionStore
	Game  service.Adventure
}

func (a Adventure) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/adventure", a.get)
	mux.HandleFunc("GET /api/v1/adventure/itinerary", a.itinerary)
	// Без отдельного маршрута ServeMux направит HEAD в GET и создаст сессию.
	mux.HandleFunc("HEAD /api/v1/adventure", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /api/v1/adventure/restart", a.command(revisionOnly(model.Restart)))
	mux.HandleFunc("PUT /api/v1/adventure/search", a.command(a.search))
	mux.HandleFunc("GET /api/v1/adventure/peek", a.peek)
	mux.HandleFunc("POST /api/v1/adventure/back", a.command(a.back))
	mux.HandleFunc("POST /api/v1/adventure/reveal", a.command(a.reveal))
	mux.HandleFunc("POST /api/v1/adventure/start", a.command(revisionOnly(service.Start)))
	mux.HandleFunc("POST /api/v1/adventure/advance", a.command(revisionOnly(service.Advance)))
	mux.HandleFunc("POST /api/v1/adventure/answer", a.command(a.answer))
	mux.HandleFunc("POST /api/v1/adventure/finish", a.command(revisionOnly(service.Finish)))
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
	return cookieKey(r, sessionCookie)
}

func cookieKey(r *http.Request, name string) ([32]byte, bool) {
	cookies := r.CookiesNamed(name)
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
func clearOverlappingCookies(w http.ResponseWriter, r *http.Request) {
	paths := []string{"/", "/api", "/api/", "/api/v1/", "/api/v1/adventure"}
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		paths = append(paths, "/api/v1/adventure/", r.URL.EscapedPath())
	}
	for _, path := range paths {
		http.SetCookie(w, &http.Cookie{
			Name: sessionCookie, Path: path, MaxAge: -1,
			HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode,
		})
	}
}

func (a Adventure) get(w http.ResponseWriter, r *http.Request) {
	cookies := r.CookiesNamed(sessionCookie)
	if len(cookies) > 1 {
		clearOverlappingCookies(w, r)
		adventureError(w, model.ErrSessionRequired)
		return
	}
	if key, ok := sessionKey(r); ok {
		session, err := a.Store.Read(r.Context(), key, accountToken(r))
		if !errors.Is(err, model.ErrSessionRequired) {
			if err == nil {
				w.Header().Set(generationHeader, generation(key))
			}
			a.respond(w, session, err, true)
			return
		}
	}
	var random [32]byte
	rand.Read(random[:])
	token := base64.RawURLEncoding.EncodeToString(random[:])
	key := sha256.Sum256([]byte(token))
	session, err := a.Store.Create(r.Context(), key)
	if err == nil {
		w.Header().Set(generationHeader, generation(key))
		w.Header().Set("X-Adventure-Session-Created", "true")
		http.SetCookie(w, &http.Cookie{
			Name: sessionCookie, Value: token, Path: "/api/v1",
			HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode,
		})
		if len(cookies) == 1 {
			clearOverlappingCookies(w, r)
		}
	}
	a.respond(w, session, err, true)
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

func (a Adventure) respond(w http.ResponseWriter, session model.Session, err error, includeTrip bool) {
	if err != nil {
		adventureError(w, err)
		return
	}
	view, err := a.Game.View(session)
	if err != nil {
		adventureError(w, err)
		return
	}
	if includeTrip && (view.Stage == "travelling" || view.Stage == "finished") {
		id := session.TripID
		if id == "" {
			id = "guest"
		}
		w.Header().Set("X-Adventure-Trip", id)
	}
	writeJSON(w, 200, view)
}

func adventureError(w http.ResponseWriter, err error) {
	var fields service.ValidationError
	switch {
	case errors.Is(err, model.ErrSessionRequired):
		writeJSON(w, 401, apiError{Code: "session_required", Message: "Сессия потеряна. Обновите страницу."})
	case errors.Is(err, model.ErrRevisionConflict):
		writeJSON(w, 409, apiError{Code: "revision_conflict", Message: "Состояние изменилось. Обновите страницу."})
	case errors.Is(err, model.ErrActionUnavailable):
		writeJSON(w, 409, apiError{Code: "action_unavailable", Message: "Действие недоступно. Обновите страницу."})
	case errors.As(err, &fields):
		writeJSON(w, 422, apiError{Code: "validation_error", Message: "Проверьте запрос.", Fields: fields})
	default:
		writeJSON(w, 503, apiError{Code: "unavailable", Message: "Сервис временно недоступен"})
	}
}

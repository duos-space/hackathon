package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/payments"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

const accountCookie = "account_session"

type Accounts struct {
	Supplier checkout.Supplier
	Provider payments.Provider
	Wake     chan<- struct{}
	Game     service.Adventure
	Store    repository.Accounts
	Events   *AccessEvents
}

func (a Accounts) Register(root *http.ServeMux) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/accounts", a.login(true))
	mux.HandleFunc("POST /api/v1/session", a.login(false))
	mux.HandleFunc("GET /api/v1/session", a.session)
	mux.HandleFunc("POST /api/v1/session/activity", a.session)
	mux.HandleFunc("DELETE /api/v1/session", a.session)
	a.registerManagers(mux)
	supplier, _ := a.Supplier.(repository.Issuer)
	queue := repository.Issuance{Accounts: a.Store, Supplier: supplier}
	registerCases(mux, "/api/v1/staff/cases", queue.Cases, queue.HandleCase)
	registerCases(mux, "/api/v1/staff/payment-cases", a.Store.PaymentCases, a.Store.HandlePaymentCase)
	a.registerProfile(mux)
	mux.HandleFunc("POST /api/v1/trips/{tripId}/orders", a.order)
	mux.HandleFunc("GET /api/v1/orders/{orderId}", a.order)
	mux.HandleFunc("GET /api/v1/orders/{orderId}/documents/{documentId}/versions/{version}", a.document)
	mux.HandleFunc("POST /api/v1/orders/{orderId}/refresh", a.order)
	mux.HandleFunc("POST /api/v1/orders/{orderId}/cancellations", a.order)
	mux.HandleFunc("POST /api/v1/orders/{orderId}/payments", a.order)
	root.HandleFunc("GET /api/v1/staff/access-events", a.accessEvents)
	if a.Provider != nil {
		root.HandleFunc("POST /api/v1/payments/notifications", a.paymentNotification)
	}
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" && r.Method != "HEAD" && !sameOrigin(r) {
			accountError(w, model.ErrForbidden)
			return
		}
		timeout := 5 * time.Second
		if strings.HasPrefix(r.URL.Path, "/api/v1/staff/cases/") {
			timeout = 8 * time.Second
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
	for _, path := range []string{
		"/api/v1/staff/trips", "/api/v1/orders/", "/api/v1/checkout", "/api/v1/travellers", "/api/v1/travellers/", "/api/v1/trips", "/api/v1/trips/",
		"/api/v1/accounts", "/api/v1/session", "/api/v1/session/activity", "/api/v1/staff/managers", "/api/v1/staff/managers/", "/api/v1/staff/cases", "/api/v1/staff/cases/",
		"/api/v1/staff/payment-cases", "/api/v1/staff/payment-cases/",
	} {
		root.Handle(path, serve)
	}
}

func accountToken(r *http.Request) [32]byte {
	token, _ := cookieKey(r, accountCookie)
	return token
}

func noBody(r *http.Request) bool { return r.ContentLength == 0 && len(r.TransferEncoding) == 0 }

func operationKey(r *http.Request) (string, error) {
	values := r.Header.Values("Idempotency-Key")
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" || len(values[0]) > 128 {
		return "", model.ErrInvalidInput
	}
	return values[0], nil
}

func decodeAccount(w http.ResponseWriter, r *http.Request, fields parameters, optional ...string) error {
	if len(readCommand(w, r, fields, optional...)) != 0 {
		return model.ErrInvalidInput
	}
	return nil
}

func setAccountCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	age := -1
	if token != "" {
		age = int(time.Until(expires).Round(time.Second) / time.Second)
	}
	http.SetCookie(w, &http.Cookie{Name: accountCookie, Value: token, Path: "/api/v1", HttpOnly: true,
		Secure: secure(r), SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: age})
}

func (a Accounts) login(register bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		in := repository.Login{Register: register, Previous: accountToken(r)}
		err := decodeAccount(w, r, parameters{"login": &in.Name, "password": &in.Password, "guestRevision": &in.Revision}, "guestRevision")
		if err != nil || !service.ValidCredentials(in.Name, in.Password) || len(r.CookiesNamed(accountCookie)) > 1 {
			accountError(w, model.ErrInvalidInput)
			return
		}
		headers := r.Header.Values(generationHeader)
		if in.Revision != nil || len(headers) > 0 {
			key, ok := sessionKey(r)
			if !ok || in.Revision == nil || len(headers) != 1 || headers[0] != generation(key) {
				accountError(w, model.ErrRevisionConflict)
				return
			}
			in.Guest = key
		}
		var random [32]byte
		rand.Read(random[:])
		token := base64.RawURLEncoding.EncodeToString(random[:])
		in.Token = sha256.Sum256([]byte(token))
		session, err := a.Store.Login(r.Context(), in)
		if err != nil {
			accountError(w, err)
			return
		}
		if in.Previous != ([32]byte{}) {
			a.Events.RevokeSession(in.Previous)
		}
		setAccountCookie(w, r, token, session.ExpiresAt)
		writeJSON(w, 200, session)
	}
}

func (a Accounts) session(w http.ResponseWriter, r *http.Request) {
	if !noBody(r) {
		accountError(w, model.ErrInvalidInput)
		return
	}
	token := accountToken(r)
	guest, _ := sessionKey(r)
	var s model.AccountSession
	var err error
	switch r.Method {
	case "DELETE":
		err = a.Store.Logout(r.Context(), token)
		if err == nil || errors.Is(err, model.ErrLoginRequired) {
			setAccountCookie(w, r, "", time.Unix(1, 0).UTC())
			a.Events.RevokeSession(token)
		}
		if err == nil {
			w.WriteHeader(204)
			return
		}
	case "POST":
		s, err = a.Store.Activity(r.Context(), token, guest)
	default:
		s, err = a.Store.SessionForGame(r.Context(), token, guest)
	}
	if err != nil {
		accountError(w, err)
		return
	}
	writeJSON(w, 200, s)
}

func accountError(w http.ResponseWriter, err error) {
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case errors.Is(err, model.ErrLoginRequired):
		writeJSON(w, 401, apiError{Code: "login_required", Message: "Войдите в аккаунт."})
	case errors.Is(err, model.ErrInvalidCredentials):
		writeJSON(w, 401, apiError{Code: "invalid_credentials", Message: "Проверьте логин и пароль."})
	case errors.Is(err, model.ErrForbidden):
		writeJSON(w, 403, apiError{Code: "forbidden", Message: "Нет доступа."})
	case errors.Is(err, model.ErrQuoteChanged):
		writeJSON(w, 409, apiError{Code: "quote_changed", Message: "Условия изменились. Обновите заказ или подберите поездку заново."})
	case errors.Is(err, repository.ErrDemoMissing):
		writeJSON(w, 409, apiError{Code: "demo_order_missing", Message: "Нет подходящего оплаченного тестового заказа."})
	case errors.Is(err, model.ErrKeyConflict):
		writeJSON(w, 409, apiError{Code: "key_conflict", Message: "Запись с таким ключом уже существует."})
	case errors.Is(err, model.ErrInvalidInput):
		invalidBody(w, "Проверьте параметры запроса.")
	default:
		Adventure{}.respond(w, model.Session{}, err)
	}
}

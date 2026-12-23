package supplier

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

func Handler(db *sql.DB, token, adminToken string) http.Handler {
	return store{db, time.Now}.handler(token, adminToken)
}

func (s store) handler(token, adminToken string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/routes/{route}", s.route)
	mux.HandleFunc("PUT /v1/routes/{route}/scenario", s.route)
	mux.HandleFunc("GET /v1/routes/{route}/operations/{key}", s.command)
	mux.HandleFunc("POST /v1/routes/{route}/operations/{key}", s.command)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		auth := []byte(r.Header.Get("Authorization"))
		app := token != "" && subtle.ConstantTimeCompare([]byte("Bearer "+token), auth) == 1
		admin := adminToken != "" && adminToken != token && subtle.ConstantTimeCompare([]byte("Bearer "+adminToken), auth) == 1
		if !app && !admin {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"code":"unauthorized"}`)
			return
		}
		// Изменение условий и имитация сбоев доступны только оператору демо.
		if !admin && (r.Method == http.MethodPut || r.Header.Get("X-Demo-Fault") != "") {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"code":"forbidden"}`)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 9*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil && dec.Decode(new(any)) == io.EOF
}

func respond(w http.ResponseWriter, v any, err error) {
	if err != nil {
		status := http.StatusConflict
		switch err {
		case errInvalid:
			status = http.StatusBadRequest
		case errMissing:
			status = http.StatusNotFound
		case errRefused:
			status = http.StatusServiceUnavailable
		case errChanged, errUnavailable, errState, errConflict:
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"code":"unavailable"}`)
			return
		}
		w.WriteHeader(status)
		v = map[string]string{"code": err.Error()}
	}
	json.NewEncoder(w).Encode(v)
}

func (s store) route(w http.ResponseWriter, r *http.Request) {
	var change struct {
		Scenario string `json:"scenario"`
	}
	if r.Method == http.MethodPut {
		if !decode(w, r, &change) {
			respond(w, nil, errInvalid)
			return
		}
		switch change.Scenario {
		case "normal", "price", "seat", "room":
		default:
			respond(w, nil, errInvalid)
			return
		}
	}
	inv, err := s.query(r.Context(), r.PathValue("route"), change.Scenario)
	respond(w, inv, err)
}

func (s store) command(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !validID.MatchString(key) {
		respond(w, nil, errInvalid)
		return
	}
	var c *Command
	fault := r.Header.Get("X-Demo-Fault")
	if r.Method == http.MethodPost {
		c = new(Command)
		if !decode(w, r, c) || !c.valid() {
			respond(w, nil, errInvalid)
			return
		}
	}
	switch fault {
	case "delay":
		select {
		case <-r.Context().Done():
			return
		case <-time.After(6 * time.Second):
		}
	case "refuse", "lost":
		if c == nil {
			respond(w, nil, errInvalid)
			return
		}
	case "":
	default:
		respond(w, nil, errInvalid)
		return
	}
	b, err := s.operation(r.Context(), r.PathValue("route"), key, c, fault == "refuse")
	if err == nil && fault == "lost" {
		// Закрыть HTTP-поток после COMMIT, без ложного ответа об отказе.
		panic(http.ErrAbortHandler)
	}
	respond(w, b, err)
}

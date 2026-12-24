package handler

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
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

// Каждая команда объявляет точные имена полей. По умолчанию все они обязательны.
type parameters map[string]any

type action struct {
	apply      model.Command
	beforeLock bool
	optional   []string
}

func revisionOnly(command model.Command) func(context.Context, parameters) action {
	return func(context.Context, parameters) action { return action{apply: command} }
}

func (a Adventure) search(ctx context.Context, fields parameters) action {
	var s model.Search
	fields["originCityId"] = &s.OriginCityID
	fields["dateFrom"] = &s.DateFrom
	fields["dateTo"] = &s.DateTo
	fields["durationDays"] = &s.DurationDays
	fields["budgetRub"] = &s.BudgetRub
	fields["adults"] = &s.Adults
	fields["children"] = &s.Children
	fields["maxTravelMinutes"] = &s.MaxTravelMinutes
	fields["transport"] = &s.Transport
	fields["excludedCityIds"] = &s.ExcludedCityIDs
	fields["visitedCityIds"] = &s.VisitedCityIDs
	fields["mood"] = &s.Mood
	return action{
		beforeLock: true,
		optional:   []string{"mood"},
		apply:      func(session model.Session) (model.State, error) { return a.Game.Search(ctx, session, s) },
	}
}

func (a Adventure) reveal(_ context.Context, fields parameters) action {
	var id string
	fields["offerId"] = &id
	return action{apply: func(session model.Session) (model.State, error) { return a.Game.Reveal(session, id) }}
}

func (a Adventure) answer(_ context.Context, fields parameters) action {
	var pointID string
	var ids []string
	fields["pointId"] = &pointID
	fields["answerIds"] = &ids
	return action{apply: func(session model.Session) (model.State, error) { return a.Game.Answer(session, pointID, ids) }}
}

func readCommand(w http.ResponseWriter, r *http.Request, fields parameters, optional ...string) service.ValidationError {
	invalid := service.ValidationError{"body": "Передайте один JSON-объект с полями команды."}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || len(r.Header.Values("Content-Type")) != 1 ||
		(params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		return invalid
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCommandBytes)
	return readFields(r.Body, fields, optional...)
}

func readFields(body io.Reader, fields parameters, optional ...string) service.ValidationError {
	invalid := service.ValidationError{"body": "Передайте один JSON-объект с полями команды."}
	d := json.NewDecoder(body)
	open, err := d.Token()
	if err != nil || open != json.Delim('{') {
		return invalid
	}
	problems := service.ValidationError{}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil {
			return invalid
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || !utf8.Valid(value) {
			return invalid
		}
		if string(value) == "null" || json.Unmarshal(value, fields[name]) != nil {
			problems[name] = "Проверьте тип и значение поля."
		}
		delete(fields, name)
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return invalid
	}
	if _, err := d.Token(); err != io.EOF {
		return invalid
	}
	for _, key := range optional {
		delete(fields, key)
	}
	for key := range fields {
		problems[key] = "Заполните поле."
	}
	if problems["revision"] != "" {
		problems["body"] = "Передайте целую неотрицательную ревизию."
	}
	return problems
}

func (a Adventure) command(prepare func(context.Context, parameters) action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := sessionKey(r)
		if !ok {
			if len(r.CookiesNamed(sessionCookie)) > 1 && sameOrigin(r) {
				clearOverlappingCookies(w, r)
			}
			adventureError(w, model.ErrSessionRequired)
			return
		}
		if !sameOrigin(r) {
			invalidBody(w, "Запрос должен быть отправлен с текущего сайта.")
			return
		}
		var revision uint64
		fields := parameters{"revision": &revision}
		cmd := prepare(r.Context(), fields)
		if problems := readCommand(w, r, fields, cmd.optional...); len(problems) > 0 {
			adventureError(w, problems)
			return
		}
		if revision > model.MaxRevision {
			const message = "Ревизия не должна превышать 9007199254740991."
			adventureError(w, service.ValidationError{"revision": message, "body": message})
			return
		}
		// После смены общей cookie ревизии двух разных поездок могут совпасть.
		// Проверяем метку под блокировкой после проверки существования сессии.
		values := r.Header.Values(generationHeader)
		if cmd.beforeLock {
			// Вызов поставщика не удерживает транзакцию. Change повторно проверяет
			// ревизию после получения блокировки, в том числе после перезапуска игры.
			current, err := a.Store.Read(r.Context(), key, accountToken(r))
			if err != nil {
				adventureError(w, err)
				return
			}
			if current.Revision != revision || len(values) != 1 || values[0] != generation(key) {
				adventureError(w, model.ErrRevisionConflict)
				return
			}
			next, err := cmd.apply(current)
			if err != nil {
				adventureError(w, err)
				return
			}
			cmd.apply = func(s model.Session) (model.State, error) {
				if s.CatalogVersion != current.CatalogVersion {
					return model.State{}, model.ErrRevisionConflict
				}
				return next, nil
			}
		}
		session, err := a.Store.Change(r.Context(), key, accountToken(r), revision, func(s model.Session) (model.State, error) {
			if len(values) != 1 || values[0] != generation(key) {
				return model.State{}, model.ErrRevisionConflict
			}
			return cmd.apply(s)
		})
		a.respond(w, session, err, r.Pattern == "POST /api/v1/adventure/start")
	}
}

func invalidBody(w http.ResponseWriter, message string) {
	writeJSON(w, 422, apiError{Code: "validation_error", Message: "Проверьте запрос.", Fields: map[string]string{"body": message}})
}

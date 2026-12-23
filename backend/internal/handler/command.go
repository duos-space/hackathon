package handler

import (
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

// Каждая команда объявляет обязательные поля и их точные имена.
type parameters map[string]any

func revisionOnly(command model.Command) func(parameters) model.Command {
	return func(parameters) model.Command { return command }
}

func (a Adventure) search(fields parameters) model.Command {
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
	return func(session model.Session) (model.State, error) { return a.Game.Search(session, s) }
}

func (a Adventure) reveal(fields parameters) model.Command {
	var id string
	fields["offerId"] = &id
	return func(session model.Session) (model.State, error) { return a.Game.Reveal(session, id) }
}

func (a Adventure) answer(fields parameters) model.Command {
	var pointID string
	var ids []string
	fields["pointId"] = &pointID
	fields["answerIds"] = &ids
	return func(session model.Session) (model.State, error) { return a.Game.Answer(session, pointID, ids) }
}

func readCommand(w http.ResponseWriter, r *http.Request, fields parameters, revision *uint64) service.ValidationError {
	fields["revision"] = revision
	invalid := service.ValidationError{"body": "Передайте один JSON-объект с полями команды."}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || len(r.Header.Values("Content-Type")) != 1 ||
		(params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		return invalid
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCommandBytes)
	d := json.NewDecoder(r.Body)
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
	for key := range fields {
		problems[key] = "Заполните поле."
	}
	if *revision > model.MaxRevision {
		problems["revision"] = "Ревизия не должна превышать 9007199254740991."
		problems["body"] = problems["revision"]
	} else if problems["revision"] != "" {
		problems["body"] = "Передайте целую неотрицательную ревизию."
	}
	return problems
}

func (a Adventure) command(prepare func(parameters) model.Command) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.rejectDuplicateCookies(w, r) {
			return
		}
		key, ok := sessionKey(r)
		if !ok {
			a.respond(w, model.Session{}, model.ErrSessionRequired)
			return
		}
		if !sameOrigin(r) {
			invalidBody(w, "Запрос должен быть отправлен с текущего сайта.")
			return
		}
		var revision uint64
		fields := parameters{}
		apply := prepare(fields)
		if problems := readCommand(w, r, fields, &revision); len(problems) > 0 {
			a.respond(w, model.Session{}, problems)
			return
		}
		// После смены общей cookie ревизии двух разных поездок могут совпасть.
		// Проверяем метку под блокировкой после проверки существования сессии.
		values := r.Header.Values(generationHeader)
		session, err := a.Store.Change(r.Context(), key, revision, func(s model.Session) (model.State, error) {
			if len(values) != 1 || values[0] != generation(key) {
				return model.State{}, model.ErrRevisionConflict
			}
			return apply(s)
		})
		a.respond(w, session, err)
	}
}

func invalidBody(w http.ResponseWriter, message string) {
	writeJSON(w, 422, apiError{Code: "validation_error", Message: "Проверьте запрос.", Fields: map[string]string{"body": message}})
}

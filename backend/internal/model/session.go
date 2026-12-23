package model

import (
	"bytes"
	"encoding/json"
	"errors"
)

var (
	ErrSessionRequired   = errors.New("сессия не найдена")
	ErrRevisionConflict  = errors.New("ревизия изменилась")
	ErrActionUnavailable = errors.New("действие недоступно")
	ErrInvalidState      = errors.New("неподдерживаемое состояние приключения")
)

type Envelope struct {
	ID             string `json:"id"`
	CatalogOfferID string `json:"catalogOfferId"`
}

type Selection struct {
	Search    Search     `json:"search"`
	Envelopes []Envelope `json:"envelopes"`
}

type TaskResult struct {
	Attempts int    `json:"attempts"`
	Result   string `json:"result"`
}

// State хранит только изменяемую часть игры. Ревизия и версии лежат в столбцах MySQL.
type State struct {
	Selection *Selection            `json:"selection,omitempty"`
	Stage     string                `json:"stage"`
	Position  int                   `json:"position"`
	RouteID   string                `json:"routeId,omitempty"`
	Results   map[string]TaskResult `json:"results,omitempty"`
}

func InitialState() State {
	return State{Stage: "form"}
}

// DecodeState проверяет обязательные поля и не дает потерять неизвестные данные
// при чтении более новой записи старой сборкой. MySQL хранит JSON с уникальными ключами.
func DecodeState(data []byte) (State, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields["stage"] == nil || fields["position"] == nil {
		return State{}, ErrInvalidState
	}
	for key, value := range fields {
		if string(value) == "null" || (key != "stage" && key != "position" && key != "routeId" && key != "selection" && key != "results") {
			return State{}, ErrInvalidState
		}
	}
	var state State
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&state) != nil || (fields["routeId"] != nil && state.RouteID == "") {
		return State{}, ErrInvalidState
	}
	if raw := fields["selection"]; raw != nil && !validSelectionFields(raw) {
		return State{}, ErrInvalidState
	}
	if raw := fields["results"]; raw != nil {
		var results map[string]map[string]json.RawMessage
		if json.Unmarshal(raw, &results) != nil {
			return State{}, ErrInvalidState
		}
		for _, result := range results {
			if !exactFields(result, "attempts", "result") {
				return State{}, ErrInvalidState
			}
		}
	}
	return state, nil
}

// encoding/json сопоставляет поля структур без учета регистра. В MySQL
// ключи result и Result различны, и при перезаписи один из них потеряется.
func exactFields(object map[string]json.RawMessage, names ...string) bool {
	if len(object) != len(names) {
		return false
	}
	for _, name := range names {
		if raw := object[name]; raw == nil || string(raw) == "null" {
			return false
		}
	}
	return true
}

func validSelectionFields(raw json.RawMessage) bool {
	var selection, search map[string]json.RawMessage
	var envelopes []map[string]json.RawMessage
	if json.Unmarshal(raw, &selection) != nil || !exactFields(selection, "search", "envelopes") ||
		json.Unmarshal(selection["search"], &search) != nil ||
		!exactFields(search, "originCityId", "dateFrom", "dateTo", "durationDays", "budgetRub", "adults",
			"children", "maxTravelMinutes", "transport", "excludedCityIds", "visitedCityIds", "mood") ||
		json.Unmarshal(selection["envelopes"], &envelopes) != nil {
		return false
	}
	for _, envelope := range envelopes {
		if !exactFields(envelope, "id", "catalogOfferId") {
			return false
		}
	}
	return true
}

// MaxRevision совпадает с Number.MAX_SAFE_INTEGER в клиенте.
const MaxRevision = 1<<53 - 1

type Session struct {
	CatalogVersion string
	Revision       uint64
	State          State
}

// Command выполняется под блокировкой строки. Ошибка отменяет всю команду.
type Command func(Session) (State, error)

func Restart(Session) (State, error) {
	return InitialState(), nil
}

package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrSessionRequired   = errors.New("сессия не найдена")
	ErrQuoteChanged      = errors.New("версия расчета изменилась")
	ErrRevisionConflict  = errors.New("ревизия изменилась")
	ErrActionUnavailable = errors.New("действие недоступно")
	ErrInvalidState      = errors.New("неподдерживаемое состояние приключения")
)

type Envelope struct {
	Trip           *Trip  `json:"trip,omitempty"`
	ID             string `json:"id"`
	CatalogOfferID string `json:"catalogOfferId"`
}

type Selection struct {
	// Для старых выдач число доступных поездок на момент поиска неизвестно.
	OfferCount *int       `json:"offerCount,omitempty"`
	WithQuotes bool       `json:"withQuotes,omitempty"`
	Search     Search     `json:"search"`
	Envelopes  []Envelope `json:"envelopes"`
}

type TaskResult struct {
	Attempts int    `json:"attempts"`
	Result   string `json:"result"`
}

// Номер шага определяется его местом в конце пройденного пути.
// У старых поездок до обновления могло не быть журнала.
type Step struct {
	Revision   uint64    `json:"revision"`
	OccurredAt time.Time `json:"occurredAt"`
}

// State хранит только изменяемую часть игры. Ревизия и версии лежат в столбцах MySQL.
type State struct {
	PreviousOffers *Selection            `json:"previousOffers,omitempty"`
	Selection      *Selection            `json:"selection,omitempty"`
	Chosen         *Selection            `json:"chosen,omitempty"`
	Stage          string                `json:"stage"`
	Position       int                   `json:"position"`
	Steps          []Step                `json:"steps,omitempty"`
	RouteID        string                `json:"routeId,omitempty"`
	Results        map[string]TaskResult `json:"results,omitempty"`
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
		if string(value) == "null" || (key != "stage" && key != "position" && key != "routeId" && key != "selection" && key != "previousOffers" && key != "chosen" && key != "results" && key != "steps") {
			return State{}, ErrInvalidState
		}
	}
	var state State
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&state) != nil || (fields["routeId"] != nil && state.RouteID == "") {
		return State{}, ErrInvalidState
	}
	if len(state.Steps) > state.Position || len(state.Steps) > RoutePointCount {
		return State{}, ErrInvalidState
	}
	var previous uint64
	for _, step := range state.Steps {
		if step.Revision <= previous || step.Revision > MaxRevision || step.OccurredAt.IsZero() {
			return State{}, ErrInvalidState
		}
		previous = step.Revision
	}
	// При декодировании структуры encoding/json не различает регистр ключей.
	// Не принимаем чужое поле за результат задания даже при наличии обоих вариантов.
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
	if state.Selection != nil && state.Chosen != nil {
		return State{}, ErrInvalidState
	}
	for name, selection := range map[string]*Selection{"selection": state.Selection, "chosen": state.Chosen, "previousOffers": state.PreviousOffers} {
		if selection == nil {
			continue
		}
		if !validSelectionFields(fields[name]) {
			return State{}, ErrInvalidState
		}
		for _, e := range selection.Envelopes {
			if t := e.Trip; t != nil && t.LegacySlots != nil {
				if t.Slots != nil {
					return State{}, ErrInvalidState
				}
				t.Slots, t.LegacySlots = t.LegacySlots, nil
			}
		}
	}
	// До разделения выдачи и выбранной поездки раскрытие оставляло один конверт в selection.
	if state.Stage == "revealed" && state.Selection != nil {
		state.Chosen, state.Selection = state.Selection, nil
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
	if json.Unmarshal(raw, &selection) != nil {
		return false
	}
	for _, optional := range []string{"withQuotes", "offerCount"} {
		if string(selection[optional]) == "null" {
			return false
		}
		delete(selection, optional)
	}
	if !exactFields(selection, "search", "envelopes") ||
		json.Unmarshal(selection["search"], &search) != nil ||
		!exactFields(search, "originCityId", "dateFrom", "dateTo", "durationDays", "budgetRub", "adults",
			"children", "maxTravelMinutes", "transport", "excludedCityIds", "visitedCityIds", "mood") ||
		json.Unmarshal(selection["envelopes"], &envelopes) != nil {
		return false
	}
	for _, envelope := range envelopes {
		if string(envelope["trip"]) == "null" {
			return false
		}
		delete(envelope, "trip")
		if !exactFields(envelope, "id", "catalogOfferId") {
			return false
		}
	}
	return true
}

// MaxRevision совпадает с Number.MAX_SAFE_INTEGER в клиенте.
const MaxRevision = 1<<53 - 1

type Session struct {
	TripID         string `json:"-"`
	CatalogVersion string
	Revision       uint64
	State          State
}

// DecodeStateAtRevision сверяет журнал с ревизией строки. У старых игр
// возможен только хвост журнала, а ответы между шагами увеличивают ревизию.
func DecodeStateAtRevision(data []byte, revision uint64) (State, error) {
	state, err := DecodeState(data)
	if err != nil || revision > MaxRevision || (len(state.Steps) > 0 && state.Steps[len(state.Steps)-1].Revision > revision) {
		return State{}, ErrInvalidState
	}
	return state, nil
}

// Command задает переход состояния. Ошибка отменяет всю команду.
type Command func(Session) (State, error)

func Restart(Session) (State, error) {
	return InitialState(), nil
}

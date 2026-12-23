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
	Selection *Selection            `json:"selection,omitempty"`
	Chosen    *Selection            `json:"chosen,omitempty"`
	Stage     string                `json:"stage"`
	Position  int                   `json:"position"`
	Steps     []Step                `json:"steps,omitempty"`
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
		if string(value) == "null" || (key != "stage" && key != "position" && key != "routeId" && key != "selection" && key != "chosen" && key != "results" && key != "steps") {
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
	for _, step := range state.Steps {
		if step.Revision == 0 || step.OccurredAt.IsZero() {
			return State{}, ErrInvalidState
		}
	}
	// При декодировании структуры encoding/json не различает регистр ключей.
	// Не принимаем чужое поле за результат задания даже при наличии обоих вариантов.
	if raw := fields["results"]; raw != nil {
		var results map[string]map[string]json.RawMessage
		if json.Unmarshal(raw, &results) != nil {
			return State{}, ErrInvalidState
		}
		for _, result := range results {
			if len(result) != 2 || result["attempts"] == nil || result["result"] == nil {
				return State{}, ErrInvalidState
			}
		}
	}
	// Ноль детей допустим, но пропуск поля или null не равны нулю.
	if state.Selection != nil && state.Chosen != nil {
		return State{}, ErrInvalidState
	}
	for name, selection := range map[string]*Selection{"selection": state.Selection, "chosen": state.Chosen} {
		if selection == nil {
			continue
		}
		var saved struct {
			Search struct {
				Children *int `json:"children"`
			} `json:"search"`
		}
		if json.Unmarshal(fields[name], &saved) != nil || saved.Search.Children == nil {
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

type Session struct {
	CatalogVersion string
	Revision       uint64
	State          State
}

// Command задает переход состояния. Ошибка отменяет всю команду.
type Command func(Session) (State, error)

func Restart(Session) (State, error) {
	return InitialState(), nil
}

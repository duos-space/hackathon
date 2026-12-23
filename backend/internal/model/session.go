package model

import (
	"encoding/json"
	"errors"
)

var (
	ErrSessionRequired   = errors.New("сессия не найдена")
	ErrRevisionConflict  = errors.New("ревизия изменилась")
	ErrActionUnavailable = errors.New("действие недоступно")
	ErrInvalidState      = errors.New("неподдерживаемое состояние приключения")
)

// State хранит только изменяемую часть игры. Ревизия и версии лежат в столбцах MySQL.
type State struct {
	Stage    string `json:"stage"`
	Position int    `json:"position"`
	RouteID  string `json:"routeId,omitempty"`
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
		if string(value) == "null" || (key != "stage" && key != "position" && key != "routeId") {
			return State{}, ErrInvalidState
		}
	}
	var state State
	if json.Unmarshal(data, &state) != nil || (fields["routeId"] != nil && state.RouteID == "") {
		return State{}, ErrInvalidState
	}
	return state, nil
}

type Session struct {
	Revision uint64
	State    State
}

// Command выполняется под блокировкой строки. Ошибка отменяет всю команду.
type Command func(State) (State, error)

func Restart(State) (State, error) {
	return InitialState(), nil
}

type Choice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type Dictionaries struct {
	CatalogVersion string   `json:"catalogVersion"`
	Cities         []Choice `json:"cities"`
	OriginCityIDs  []string `json:"originCityIds"`
	Transports     []Choice `json:"transports"`
	Moods          []Choice `json:"moods"`
}

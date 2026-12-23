package service

import (
	"maps"
	"slices"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func (a Adventure) Answer(session model.Session, pointID string, ids []string) (model.State, error) {
	state := session.State
	if state.Stage != "travelling" {
		return model.State{}, model.ErrActionUnavailable
	}
	v, err := a.Catalog.Version(session.CatalogVersion)
	if err != nil {
		return model.State{}, err
	}
	route, err := v.Route(state.RouteID)
	if err != nil {
		return model.State{}, err
	}
	index := slices.IndexFunc(route.Points, func(p model.CatalogPoint) bool { return p.PointID == pointID })
	if index < 0 {
		return model.State{}, ValidationError{"pointId": "Укажите точку текущего маршрута."}
	}
	previous := state.Results[pointID]
	if index >= state.Position || previous.Result == "correct" {
		return model.State{}, model.ErrActionUnavailable
	}

	result, err := checkAnswer(route.Points[index].Task, ids)
	if err != nil {
		return model.State{}, err
	}
	// Снимок до команды остается неизменным и при откате записи.
	results := make(map[string]model.TaskResult, len(state.Results)+1)
	maps.Copy(results, state.Results)
	results[pointID] = model.TaskResult{Attempts: previous.Attempts + 1, Result: result}
	state.Results = results
	return state, nil
}

func checkAnswer(task model.CatalogTask, ids []string) (string, error) {
	if len(ids) == 0 || (task.Type == "single" && len(ids) != 1) ||
		(task.Type == "order" && len(ids) != len(task.Options)) {
		return "", ValidationError{"answerIds": "Проверьте количество вариантов ответа."}
	}
	remaining := make(map[string]bool, len(task.Options))
	for _, option := range task.Options {
		remaining[option.ID] = true
	}
	for _, id := range ids {
		if !remaining[id] {
			return "", ValidationError{"answerIds": "Выберите варианты этого задания без повторов."}
		}
		delete(remaining, id)
	}

	if task.Type == "multiple" {
		// При равных размерах множеств достаточно проверить, что выбраны все эталонные ID.
		if len(ids) != len(task.Answer) {
			return "incorrect", nil
		}
		for _, id := range task.Answer {
			if remaining[id] {
				return "incorrect", nil
			}
		}
		return "correct", nil
	}
	if slices.Equal(ids, task.Answer) {
		return "correct", nil
	}
	return "incorrect", nil
}

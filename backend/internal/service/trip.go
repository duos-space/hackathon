package service

import "github.com/duos-space/hackathon/backend/internal/model"

func Start(session model.Session) (model.State, error) {
	state := session.State
	if state.Stage != "revealed" {
		return model.State{}, model.ErrActionUnavailable
	}
	state.Stage = "travelling"
	state.PreviousOffers = nil
	state.Position = 0
	return state, nil
}

func Advance(session model.Session) (model.State, error) {
	state := session.State
	if state.Stage != "travelling" || state.Position >= model.RoutePointCount {
		return model.State{}, model.ErrActionUnavailable
	}
	state.Position++
	return state, nil
}

func Finish(session model.Session) (model.State, error) {
	state := session.State
	if state.Stage != "travelling" || state.Position != model.RoutePointCount {
		return model.State{}, model.ErrActionUnavailable
	}
	state.Stage = "finished"
	return state, nil
}

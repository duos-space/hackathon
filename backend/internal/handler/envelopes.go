package handler

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// Подсматривание не фиксирует выбор и не раскрывает маршрут или соседние конверты.
func (a Adventure) peek(w http.ResponseWriter, r *http.Request) {
	key, ok := sessionKey(r)
	if !ok {
		adventureError(w, model.ErrSessionRequired)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	revision, parseErr := strconv.ParseUint(q.Get("revision"), 10, 64)
	if err != nil || parseErr != nil || revision > model.MaxRevision || len(q) != 2 ||
		len(q["revision"]) != 1 || len(q["offerId"]) != 1 || !noBody(r) {
		invalidBody(w, "Укажите ревизию и один конверт.")
		return
	}
	session, err := a.Store.Read(r.Context(), key, accountToken(r))
	if err != nil {
		adventureError(w, err)
		return
	}
	if session.Revision != revision || len(r.Header.Values(generationHeader)) != 1 || r.Header.Get(generationHeader) != generation(key) {
		adventureError(w, model.ErrRevisionConflict)
		return
	}
	next, err := a.Game.Reveal(session, q.Get("offerId"))
	if err != nil {
		adventureError(w, err)
		return
	}
	session.State = next
	view, err := a.Game.View(session)
	if err != nil {
		adventureError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"destination": view.Route.Destination})
}

func (a Adventure) back(ctx context.Context, _ parameters) action {
	return action{beforeLock: true, apply: func(session model.Session) (model.State, error) {
		if session.State.Stage != "revealed" {
			return model.State{}, model.ErrActionUnavailable
		}
		if previous := session.State.PreviousOffers; previous != nil {
			return model.State{Stage: "offers", Selection: previous}, nil
		}
		// Старые сессии сохранили только выбранный конверт и анкету.
		selected := session.State.Chosen
		if selected == nil {
			return model.State{}, model.ErrActionUnavailable
		}
		session.State = model.InitialState()
		return a.Game.Search(ctx, session, selected.Search)
	}}
}

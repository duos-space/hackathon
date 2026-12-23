package handler

import (
	"net/http"
	"net/url"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func (a Accounts) registerProfile(mux *http.ServeMux) {
	for _, route := range []string{
		"GET /api/v1/checkout",
		"GET /api/v1/travellers", "POST /api/v1/travellers",
		"PUT /api/v1/travellers/{travellerId}", "DELETE /api/v1/travellers/{travellerId}",
		"GET /api/v1/trips", "GET /api/v1/trips/{tripId}", "POST /api/v1/trips", "POST /api/v1/trips/{tripId}/resume",
	} {
		mux.HandleFunc(route, a.profile)
	}
}

func (a Accounts) profile(w http.ResponseWriter, r *http.Request) {
	var result any
	err := a.Store.WithProfile(r.Context(), accountToken(r), func(p repository.Profile) error {
		var err error
		if r.Method == "GET" || r.Method == "HEAD" {
			result, err = a.readProfile(r, p)
		} else {
			result, err = a.writeProfile(w, r, p)
		}
		return err
	})
	if err != nil {
		accountError(w, err)
		return
	}
	if r.Method == "DELETE" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a Accounts) readProfile(r *http.Request, p repository.Profile) (any, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || !noBody(r) {
		return nil, model.ErrInvalidInput
	}
	for name, values := range q {
		trips := r.URL.Path == "/api/v1/trips"
		allowed := name == "period" && trips || name == "cursor" && (trips || r.URL.Path == "/api/v1/travellers")
		if !allowed || len(values) != 1 || values[0] == "" {
			return nil, model.ErrInvalidInput
		}
	}
	switch r.URL.Path {
	case "/api/v1/checkout":
		return service.Checkout(), nil
	case "/api/v1/travellers":
		return p.Travellers(q.Get("cursor"))
	case "/api/v1/trips":
		return p.Trips(q.Get("period"), q.Get("cursor"), a.Game)
	default:
		t, err := p.Trip(r.PathValue("tripId"))
		if err != nil {
			return nil, err
		}
		return a.Game.TripSnapshot(t)
	}
}

func (a Accounts) writeProfile(w http.ResponseWriter, r *http.Request, p repository.Profile) (any, error) {
	key, err := operationKey(r)
	if err != nil || r.URL.RawQuery != "" {
		return nil, model.ErrInvalidInput
	}
	if r.URL.Path == "/api/v1/trips" || r.PathValue("tripId") != "" {
		guest, ok := sessionKey(r)
		if !ok {
			return nil, model.ErrSessionRequired
		}
		in := repository.SelectionRequest{TripID: r.PathValue("tripId")}
		if err := decodeAccount(w, r, parameters{"revision": &in.Revision, "expectedAccountId": &in.ExpectedAccountID}); err != nil {
			return nil, err
		}
		values := r.Header.Values(generationHeader)
		if len(values) == 1 && values[0] == generation(guest) {
			in.Generation = values[0]
		}
		return p.SelectTrip(key, guest, in, a.Game)
	}
	id := r.PathValue("travellerId")
	var profileID string
	if r.Method == "DELETE" {
		if !noBody(r) {
			return nil, model.ErrInvalidInput
		}
	} else if err := decodeAccount(w, r, parameters{"demoProfileId": &profileID}); err != nil {
		return nil, err
	}
	return p.Once(key, []string{r.Method, id, profileID}, func() (any, error) {
		return p.ChangeTraveller(r.Method, id, profileID)
	})
}

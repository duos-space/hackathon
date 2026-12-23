package handler

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

func (a Adventure) itinerary(w http.ResponseWriter, r *http.Request) {
	key, ok := sessionKey(r)
	if !ok {
		accountError(w, model.ErrSessionRequired)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	revision, e := strconv.ParseUint(q.Get("revision"), 10, 64)
	if err != nil || e != nil || len(q) != 1 || len(q["revision"]) != 1 || !noBody(r) {
		accountError(w, model.ErrInvalidInput)
		return
	}
	trip, err := a.Store.ReadTrip(r.Context(), key, accountToken(r))
	if err != nil {
		accountError(w, err)
		return
	}
	s := trip.Session
	if len(r.Header.Values(generationHeader)) != 1 || r.Header.Get(generationHeader) != generation(key) || revision != s.Revision {
		accountError(w, model.ErrRevisionConflict)
		return
	}
	if s.State.Stage != "revealed" || s.State.Chosen == nil {
		accountError(w, model.ErrActionUnavailable)
		return
	}
	view, err := a.Game.TripSnapshot(trip)
	if err != nil {
		accountError(w, err)
		return
	}
	writeJSON(w, 200, view.Itinerary)
}

func (a Accounts) order(w http.ResponseWriter, r *http.Request) {
	result, err := a.orderCommand(w, r)
	if err != nil {
		accountError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (a Accounts) orderCommand(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, model.ErrInvalidInput
	}
	token, id, ctx := accountToken(r), r.PathValue("orderId"), r.Context()
	var result any
	if r.Method != "POST" {
		if !noBody(r) {
			return nil, model.ErrInvalidInput
		}
		c := repository.Checkout{Accounts: a.Store, Supplier: a.Supplier}
		return c.CheckedOrder(ctx, token, id, "", 0)
	}
	key, err := operationKey(r)
	if err != nil {
		return nil, err
	}
	if trip := r.PathValue("tripId"); trip != "" {
		in := repository.Agreement{TripID: trip}
		if err = decodeAccount(w, r, parameters{"routeVersion": &in.RouteVersion, "revision": &in.Revision, "mode": &in.Mode}); err != nil {
			return nil, err
		}
		err = a.Store.WithProfile(ctx, token, func(p repository.Profile) error {
			var e error
			result, e = p.Agree(key, in)
			return e
		})
		return result, err
	}
	c := repository.Checkout{Accounts: a.Store, Game: a.Game, Supplier: a.Supplier}
	if strings.HasSuffix(r.URL.Path, "/payments") {
		var in checkout.Approval
		if err = decodeAccount(w, r, parameters{"quoteVersion": &in.Version, "totalKopecks": &in.Total, "currency": &in.Currency}); err != nil {
			return nil, err
		}
		if in.Version == 0 || in.Version > 1<<53-1 || in.Total <= 0 || in.Total > 1<<53-1 || in.Currency != "RUB" {
			return nil, model.ErrInvalidInput
		}
		return c.Approve(ctx, token, key, id, in, a.Payment)
	}
	in := repository.Refresh{OrderID: id}
	if err = decodeAccount(w, r, parameters{"quoteVersion": &in.Version, "consents": &in.Consents}); err != nil {
		return nil, err
	}
	if in.Version == 0 || in.Version > 1<<53-1 {
		return nil, model.ErrInvalidInput
	}
	return c.Refresh(ctx, token, key, in)
}

func (a Accounts) document(w http.ResponseWriter, r *http.Request) {
	v := r.PathValue("version")
	version, err := strconv.Atoi(v)
	if !noBody(r) || r.URL.RawQuery != "" || err != nil || version <= 0 || strconv.Itoa(version) != v {
		accountError(w, model.ErrInvalidInput)
		return
	}
	c := repository.Checkout{Accounts: a.Store, Supplier: a.Supplier}
	file, err := c.CheckedOrder(r.Context(), accountToken(r), r.PathValue("orderId"), r.PathValue("documentId"), version)
	if err != nil {
		accountError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="document.txt"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write([]byte(file.(string)))
}

func (a Accounts) boardingCases(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || !noBody(r) || len(q) > 0 && (len(q) != 1 || len(q["cursor"]) != 1 || q.Get("cursor") == "") {
		accountError(w, model.ErrInvalidInput)
		return
	}
	cases, err := a.Store.BoardingCases(r.Context(), accountToken(r), q.Get("cursor"))
	if err != nil {
		accountError(w, err)
		return
	}
	writeJSON(w, 200, cases)
}

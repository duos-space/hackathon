package handler

import (
	"encoding/json"
	"io"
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
	c := repository.Checkout{Accounts: a.Store, Game: a.Game, Supplier: a.Supplier}
	billing := repository.Billing{Checkout: c, Provider: a.Provider}
	if r.Method != "POST" {
		if !noBody(r) {
			return nil, model.ErrInvalidInput
		}
		result, err := billing.CheckedOrder(ctx, token, id, "", 0)
		if err == nil {
			a.wakeBilling()
		}
		return result, err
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
		return billing.Agree(ctx, token, key, in)
	}
	if strings.HasSuffix(r.URL.Path, "/cancellations") {
		in := repository.Cancellation{OrderID: id}
		if err = decodeAccount(w, r, parameters{"quoteVersion": &in.Version, "serviceIds": &in.ServiceIDs}); err != nil {
			return nil, err
		}
		if err = in.Validate(); err != nil {
			return nil, err
		}
		err = a.Store.WithProfile(ctx, token, func(p repository.Profile) error {
			return p.CancelServices(key, in)
		})
		if err != nil {
			return nil, err
		}
		// После фиксации отмены сверяем остальные услуги вне транзакции.
		return billing.CheckedOrder(ctx, token, id, "", 0)
	}
	if strings.HasSuffix(r.URL.Path, "/payments") {
		var in checkout.Approval
		if err = decodeAccount(w, r, parameters{"quoteVersion": &in.Version, "totalKopecks": &in.Total, "currency": &in.Currency}); err != nil {
			return nil, err
		}
		if in.Version == 0 || in.Version > 1<<53-1 || in.Total <= 0 || in.Total > 1<<53-1 || in.Currency != "RUB" {
			return nil, model.ErrInvalidInput
		}
		return billing.Start(ctx, token, key, id, in)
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

// Недоверенное уведомление может только разбудить обработчик уже созревших
// операций. ID, суммы и статусы в нем никогда не используются как доказательство.
func (a Accounts) paymentNotification(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	var in struct{ Type, Event string }
	if err != nil || json.Unmarshal(raw, &in) != nil || in.Type != "notification" ||
		(in.Event != "payment.succeeded" && in.Event != "payment.canceled" && in.Event != "refund.succeeded") {
		accountError(w, model.ErrInvalidInput)
		return
	}
	a.wakeBilling()
	w.WriteHeader(http.StatusOK)
}

func (a Accounts) wakeBilling() {
	select {
	case a.Wake <- struct{}{}:
	default:
	}
}

func (a Accounts) document(w http.ResponseWriter, r *http.Request) {
	v := r.PathValue("version")
	version, err := strconv.Atoi(v)
	if !noBody(r) || r.URL.RawQuery != "" || err != nil || version <= 0 || strconv.Itoa(version) != v {
		accountError(w, model.ErrInvalidInput)
		return
	}
	c := repository.Checkout{Accounts: a.Store, Supplier: a.Supplier}
	file, err := repository.Billing{Checkout: c}.CheckedOrder(r.Context(), accountToken(r), r.PathValue("orderId"), r.PathValue("documentId"), version)
	if err != nil {
		accountError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="document.txt"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write([]byte(file.(string)))
}

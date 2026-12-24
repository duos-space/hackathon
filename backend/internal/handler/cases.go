package handler

import (
	"context"
	"net/http"
	"net/url"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

func registerCaseList[Page any](mux *http.ServeMux, path string,
	list func(context.Context, [32]byte, string) (Page, error),
) {
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || !noBody(r) || len(query) != 0 && (len(query) != 1 || len(query["cursor"]) != 1 || query.Get("cursor") == "") {
			accountError(w, model.ErrInvalidInput)
			return
		}
		page, err := list(r.Context(), accountToken(r), query.Get("cursor"))
		if err != nil {
			accountError(w, err)
			return
		}
		writeJSON(w, 200, page)
	})
}

func (a Accounts) registerCases(mux *http.ServeMux) {
	supplier, _ := a.Supplier.(repository.Issuer)
	queue := repository.Issuance{Accounts: a.Store, Supplier: supplier}
	const cases = "/api/v1/staff/cases"
	const paymentCases = "/api/v1/staff/payment-cases"
	registerCaseList(mux, cases, queue.Cases)
	registerCaseList(mux, paymentCases, a.Store.PaymentCases)
	mux.HandleFunc("POST "+cases+"/{caseId}/actions", func(w http.ResponseWriter, r *http.Request) {
		bindings := r.Header.Values("X-Expected-Session-Binding")
		if len(bindings) != 1 || bindings[0] == "" {
			accountError(w, model.ErrRevisionConflict)
			return
		}
		key, err := operationKey(r)
		var action string
		var checkOnly *bool
		if err != nil || r.URL.RawQuery != "" || decodeAccount(w, r, parameters{"action": &action, "checkOnly": &checkOnly}, "checkOnly") != nil ||
			(checkOnly != nil && (!*checkOnly || (action != "clarify" && action != "issue"))) {
			accountError(w, model.ErrInvalidInput)
			return
		}
		item, err := queue.HandleCase(r.Context(), accountToken(r), bindings[0], key, r.PathValue("caseId"), action, checkOnly != nil)
		if err != nil {
			accountError(w, err)
			return
		}
		writeJSON(w, 200, item)
	})
	mux.HandleFunc("POST "+paymentCases+"/{caseId}/actions", func(w http.ResponseWriter, r *http.Request) {
		key, err := operationKey(r)
		var action string
		if err != nil || r.URL.RawQuery != "" || decodeAccount(w, r, parameters{"action": &action}) != nil {
			accountError(w, model.ErrInvalidInput)
			return
		}
		item, err := a.Store.HandlePaymentCase(r.Context(), accountToken(r), key, r.PathValue("caseId"), action)
		if err != nil {
			accountError(w, err)
			return
		}
		writeJSON(w, 200, item)
	})
}

package handler

import (
	"net/http"
	"net/url"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

func (a Accounts) cases(w http.ResponseWriter, r *http.Request) {
	supplier, _ := a.Supplier.(repository.Issuer)
	queue := repository.Issuance{Accounts: a.Store, Supplier: supplier}
	if r.Method != "POST" {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || !noBody(r) || len(query) != 0 && (len(query) != 1 || len(query["cursor"]) != 1 || query.Get("cursor") == "") {
			accountError(w, model.ErrInvalidInput)
			return
		}
		page, err := queue.Cases(r.Context(), accountToken(r), query.Get("cursor"))
		if err != nil {
			accountError(w, err)
			return
		}
		writeJSON(w, 200, page)
		return
	}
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
}

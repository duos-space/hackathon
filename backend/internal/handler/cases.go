package handler

import (
	"context"
	"net/http"
	"net/url"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func registerCases[Page, Item any](mux *http.ServeMux, path string,
	list func(context.Context, [32]byte, string) (Page, error),
	handle func(context.Context, [32]byte, string, string, string) (Item, error),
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
	mux.HandleFunc("POST "+path+"/{caseId}/actions", func(w http.ResponseWriter, r *http.Request) {
		key, err := operationKey(r)
		var action string
		if err != nil || r.URL.RawQuery != "" || decodeAccount(w, r, parameters{"action": &action}) != nil {
			accountError(w, model.ErrInvalidInput)
			return
		}
		item, err := handle(r.Context(), accountToken(r), key, r.PathValue("caseId"), action)
		if err != nil {
			accountError(w, err)
			return
		}
		writeJSON(w, 200, item)
	})
}

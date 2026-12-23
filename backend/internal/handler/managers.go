package handler

import (
	"net/http"
	"net/url"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func (a Accounts) registerManagers(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/staff/managers", a.managers)
	mux.HandleFunc("POST /api/v1/staff/managers", a.managerCommand("create"))
	mux.HandleFunc("PUT /api/v1/staff/managers/{managerId}/permissions", a.managerCommand("permissions"))
	mux.HandleFunc("DELETE /api/v1/staff/managers/{managerId}", a.managerCommand("remove"))
}

func (a Accounts) managers(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || !noBody(r) || len(query) != 0 && (len(query) != 1 || len(query["cursor"]) != 1 || query.Get("cursor") == "") {
		accountError(w, model.ErrInvalidInput)
		return
	}
	page, err := a.Store.Managers(r.Context(), accountToken(r), query.Get("cursor"))
	if err != nil {
		accountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a Accounts) managerCommand(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, err := operationKey(r)
		if err != nil {
			accountError(w, err)
			return
		}
		c := repository.ManagerChange{Action: action, ID: r.PathValue("managerId")}
		switch action {
		case "create":
			if err := decodeAccount(w, r, parameters{"login": &c.Login, "password": &c.Password}); err != nil {
				accountError(w, err)
				return
			}
			if !service.ValidCredentials(c.Login, c.Password) {
				accountError(w, model.ErrInvalidInput)
				return
			}
		case "permissions":
			if err := decodeAccount(w, r, parameters{"permissions": &c.Permissions, "permissionsVersion": &c.Version}); err != nil {
				accountError(w, err)
				return
			}
			if !c.Valid() {
				accountError(w, model.ErrInvalidInput)
				return
			}
		case "remove":
			if !noBody(r) {
				accountError(w, model.ErrInvalidInput)
				return
			}
		}
		manager, changed, err := a.Store.ChangeManager(r.Context(), accountToken(r), key, c)
		if err != nil {
			accountError(w, err)
			return
		}
		if changed && action != "create" {
			a.Events.RevokeAccount(manager.ID)
		}
		if action == "remove" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, manager)
	}
}

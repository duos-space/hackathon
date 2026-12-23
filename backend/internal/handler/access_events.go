package handler

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/gorilla/websocket"
)

type staffWatch struct {
	id    string
	token [32]byte
}

// AccessEvents объединяет служебные вкладки одного процесса. После фиксации
// изменений отменяем и ожидание, и выполняющуюся проверку сессии.
type AccessEvents struct {
	mu      sync.Mutex
	watches map[*staffWatch]context.CancelFunc
}

func (e *AccessEvents) register(watch *staffWatch, cancel context.CancelFunc) func() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.watches == nil {
		e.watches = make(map[*staffWatch]context.CancelFunc)
	}
	e.watches[watch] = cancel
	return func() {
		e.mu.Lock()
		delete(e.watches, watch)
		e.mu.Unlock()
	}
}

func (e *AccessEvents) RevokeAccount(id string) {
	e.revoke(func(w *staffWatch) bool { return w.id == id })
}

func (e *AccessEvents) RevokeSession(token [32]byte) {
	e.revoke(func(w *staffWatch) bool { return w.token == token })
}

func (e *AccessEvents) revoke(matches func(*staffWatch) bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for watch, cancel := range e.watches {
		if matches(watch) {
			cancel()
		}
	}
}

func (a Accounts) accessEvents(w http.ResponseWriter, r *http.Request) {
	a.Events.serve(w, r, a.Store.Session)
}

type sessionLookup func(context.Context, [32]byte) (model.AccountSession, error)

func (e *AccessEvents) serve(w http.ResponseWriter, r *http.Request, lookup sessionLookup) {
	w.Header().Set("Cache-Control", "no-store")
	if len(r.Header.Values("Origin")) != 1 || !sameOrigin(r) {
		accountError(w, model.ErrForbidden)
		return
	}
	token := accountToken(r)
	if token == ([32]byte{}) {
		accountError(w, model.ErrLoginRequired)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	read := func() (model.AccountSession, error) {
		check, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		return lookup(check, token)
	}
	initial, err := read()
	if err != nil {
		accountError(w, err)
		return
	}
	if initial.Role != "manager" && initial.Role != "supervisor" {
		accountError(w, model.ErrForbidden)
		return
	}
	if !initial.Active(time.Now()) {
		accountError(w, model.ErrLoginRequired)
		return
	}

	upgrade := websocket.Upgrader{HandshakeTimeout: 3 * time.Second}
	conn, err := upgrade.Upgrade(w, r, w.Header())
	if err != nil {
		return
	}
	defer conn.Close()
	unregister := e.register(&staffWatch{id: initial.AccountID, token: token}, cancel)
	defer unregister()

	// Входящих команд нет. Чтение обрабатывает ping и обнаруживает уход вкладки.
	go func() {
		conn.SetReadLimit(1024)
		_, _, _ = conn.NextReader()
		cancel()
	}()

	// Между проверкой до 101 и регистрацией права могли измениться.
	for ctx.Err() == nil {
		current, err := read()
		delay := min(5*time.Second, time.Until(current.IdleExpiresAt), time.Until(current.ExpiresAt))
		if err != nil || ctx.Err() != nil || delay <= 0 ||
			current.AccountID != initial.AccountID || current.Role != initial.Role ||
			current.OfflineBinding != initial.OfflineBinding || current.PermissionsVersion != initial.PermissionsVersion {
			break
		}
		nextCheck := time.Now().Add(delay)
		conn.SetWriteDeadline(time.Now().Add(min(delay, time.Second)))
		if err := conn.WriteJSON(map[string]string{
			"type": "active", "accountId": current.AccountID, "offlineBinding": current.OfflineBinding,
		}); err != nil {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Until(nextCheck)):
		}
	}
	deadline := time.Now().Add(time.Second)
	conn.SetWriteDeadline(deadline)
	conn.WriteJSON(map[string]string{"type": "revoked"})
	conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, ""), deadline)
}

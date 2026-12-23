package handler

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
	"github.com/gorilla/websocket"
)

type PositionStore interface {
	Authenticate(context.Context, [32]byte) error
	Load(context.Context, [32]byte, string) (model.Session, time.Time, error)
}

type Positions struct {
	Store PositionStore
	Game  service.Adventure
}

type subscription struct {
	TripID string
	After  int
}

const maxFrame = 1024

func subscribe(raw []byte) (subscription, error) {
	var s subscription
	var kind string
	problems := readFields(bytes.NewReader(raw), parameters{"type": &kind, "tripId": &s.TripID, "after": &s.After})
	if len(problems) != 0 || kind != "subscribe" || s.TripID == "" || strings.TrimSpace(s.TripID) != s.TripID || len(s.TripID) > 128 || s.After < 0 || s.After > model.RoutePointCount {
		return subscription{}, model.ErrActionUnavailable
	}
	return s, nil
}

type position struct {
	Type     string `json:"type"`
	TripID   string `json:"tripId"`
	Sequence int    `json:"sequence"`
	model.Step
	Position    int              `json:"position"`
	PointID     string           `json:"pointId"`
	Coordinates model.Coordinate `json:"coordinates"`
}

type snapshot struct {
	TripID       string          `json:"tripId"`
	RouteVersion string          `json:"routeVersion"`
	Revision     uint64          `json:"revision"`
	Sequence     int             `json:"sequence"`
	UpdatedAt    time.Time       `json:"updatedAt"`
	Map          *model.RouteMap `json:"map"`
	steps        []model.Step
}

func (p Positions) snapshot(ctx context.Context, token [32]byte, id string) (snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if len(id) > 128 || strings.TrimSpace(id) != id {
		return snapshot{}, model.ErrSessionRequired
	}
	s, updated, err := p.Store.Load(ctx, token, id)
	if err != nil {
		return snapshot{}, err
	}
	view, err := p.Game.View(s)
	if err != nil || view.Map == nil || len(view.Map.Points) != model.RoutePointCount {
		return snapshot{}, model.ErrInvalidState
	}
	return snapshot{id, s.CatalogVersion, s.Revision, s.State.Position, updated, view.Map, s.State.Steps}, nil
}

// Перечитываем зафиксированный снимок и проверяем доступ перед каждым
// кадром, включая догоняющую доставку. Нельзя додумывать пропущенные шаги.
func (p Positions) next(ctx context.Context, token [32]byte, sub subscription) (*position, error) {
	s, err := p.snapshot(ctx, token, sub.TripID)
	if err != nil {
		return nil, err
	}
	if sub.After == s.Sequence {
		return nil, nil
	}
	offset := sub.After - (s.Sequence - len(s.steps))
	if offset < 0 || offset >= len(s.steps) {
		return nil, model.ErrActionUnavailable
	}
	point := s.Map.Points[sub.After]
	return &position{"position", s.TripID, sub.After + 1, s.steps[offset], sub.After + 1, point.PointID, point.Coordinate}, nil
}

func (p Positions) authorize(w http.ResponseWriter, r *http.Request) ([32]byte, bool) {
	token, ok := cookieKey(r, "account_session")
	if !ok {
		writeJSON(w, 401, apiError{Code: "login_required", Message: "Войдите в аккаунт."})
		return token, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := p.Store.Authenticate(ctx, token); err != nil {
		if errors.Is(err, model.ErrSessionRequired) {
			writeJSON(w, 401, apiError{Code: "login_required", Message: "Войдите в аккаунт."})
		} else {
			Adventure{}.respond(w, model.Session{}, err)
		}
		return token, false
	}
	return token, true
}

func (p Positions) Snapshot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := p.authorize(w, r)
	if !ok {
		return
	}
	s, err := p.snapshot(r.Context(), token, r.PathValue("tripId"))
	if errors.Is(err, model.ErrSessionRequired) {
		writeJSON(w, 403, apiError{Code: "forbidden", Message: "Нет доступа."})
		return
	}
	if err != nil {
		Adventure{}.respond(w, model.Session{}, err)
		return
	}
	writeJSON(w, 200, s)
}

func (p Positions) Socket(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("Origin") == "" || !sameOrigin(r) {
		w.WriteHeader(403)
		return
	}
	token, ok := p.authorize(w, r)
	if !ok {
		return
	}
	upgrader := websocket.Upgrader{HandshakeTimeout: 3 * time.Second}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(maxFrame)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, raw, err := conn.ReadMessage()
	sub, parseErr := subscribe(raw)
	if err != nil || kind != websocket.TextMessage || parseErr != nil {
		closeSocket(conn, model.ErrActionUnavailable)
		return
	}
	// Читающая сторона обрабатывает pong и замечает закрытие даже на стоянке.
	done := make(chan error, 1)
	refresh := func(string) error { return conn.SetReadDeadline(time.Now().Add(45 * time.Second)) }
	refresh("")
	conn.SetPongHandler(refresh)
	go func() {
		_, _, err := conn.ReadMessage()
		done <- err
	}()
	poll := time.NewTicker(time.Second)
	ping := time.NewTicker(20 * time.Second)
	defer poll.Stop()
	defer ping.Stop()
	for {
		event, err := p.next(r.Context(), token, sub)
		if err != nil {
			closeSocket(conn, err)
			return
		}
		if event != nil {
			conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if conn.WriteJSON(event) != nil {
				return
			}
			sub.After = event.Sequence
			continue
		}
		select {
		case err := <-done:
			if err == nil {
				closeSocket(conn, model.ErrActionUnavailable)
			}
			return
		case <-r.Context().Done():
			return
		case <-ping.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(3*time.Second)) != nil {
				return
			}
		case <-poll.C:
		}
	}
}

func closeSocket(conn *websocket.Conn, err error) {
	code := websocket.CloseInternalServerErr
	if errors.Is(err, model.ErrSessionRequired) || errors.Is(err, model.ErrActionUnavailable) {
		code = websocket.ClosePolicyViolation
	}
	conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
}

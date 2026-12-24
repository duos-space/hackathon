package handler

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
)

type Delivery interface {
	Send(context.Context, string, []byte) error
	Disconnect(context.Context, string) error
}

type TripGateway struct {
	Positions
	Connections repository.Connections
	Client      Delivery
	Secret      string
}

const gatewayEvent = "X-Yc-Apigateway-Websocket-Event-Type"
const gatewayID = "X-Yc-Apigateway-Websocket-Connection-Id"
const gatewayKey = "X-Trip-Gateway-Key"

var connectionID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,50}$`)

func validGatewayRequest(r *http.Request, secret string) bool {
	return len(secret) >= 32 && len(r.Header.Values(gatewayKey)) == 1 &&
		subtle.ConstantTimeCompare([]byte(secret), []byte(r.Header.Get(gatewayKey))) == 1 &&
		len(r.Header.Values(gatewayEvent)) == 1 && len(r.Header.Values(gatewayID)) == 1 &&
		connectionID.MatchString(r.Header.Get(gatewayID))
}

func gatewayOrigin(r *http.Request) bool {
	return len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") == "https://nomads.devs.li"
}

func (g TripGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get(gatewayID)
	if !validGatewayRequest(r, g.Secret) {
		w.WriteHeader(403)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var err error
	switch r.Header.Get(gatewayEvent) {
	case "CONNECT":
		if !gatewayOrigin(r) {
			w.WriteHeader(403)
			return
		}
		token, ok := g.authorize(w, r)
		if !ok {
			return
		}
		err = g.Connections.Connect(ctx, id, token)
	case "MESSAGE":
		err = g.bind(ctx, id, r)
		if err != nil {
			g.close(ctx, id)
		}
	case "DISCONNECT":
		err = g.Connections.Delete(ctx, id)
	default:
		w.WriteHeader(400)
		return
	}
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case errors.Is(err, model.ErrActionUnavailable), errors.Is(err, model.ErrSessionRequired):
		w.WriteHeader(403)
	default:
		w.WriteHeader(503)
	}
}

func (g TripGateway) bind(ctx context.Context, id string, r *http.Request) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxFrame+1))
	if err != nil || len(raw) > maxFrame || r.Header.Get("Content-Type") != "application/json" {
		return model.ErrActionUnavailable
	}
	sub, err := subscribe(raw)
	if err != nil {
		return err
	}
	token, err := g.Connections.Pending(ctx, id)
	if err != nil {
		return err
	}
	if _, err = g.next(ctx, token, sub); err != nil {
		return err
	}
	return g.Connections.Bind(ctx, id, sub.TripID, sub.After)
}

func (g TripGateway) close(ctx context.Context, id string) {
	// Даже если Send исчерпал тайм-аут, сохранить запрет на повтор кадра.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	started, err := g.Connections.BeginClose(save, id)
	if err != nil {
		log.Print("Не удалось сохранить закрытие WSS")
	}
	if started || err != nil {
		g.disconnect(ctx, id)
	}
}

func (g TripGateway) disconnect(ctx context.Context, id string) {
	if err := g.Client.Disconnect(ctx, id); err != nil {
		log.Print("Не удалось закрыть соединение WSS")
		return
	}
	if err := g.Connections.Delete(ctx, id); err != nil {
		log.Print("Не удалось удалить привязку WSS")
	}
}

func (g TripGateway) deliver(ctx context.Context) (bool, error) {
	row, err := g.Connections.Claim(ctx)
	if err != nil || row == nil {
		return false, err
	}
	if row.Closing {
		if row.Expired {
			return true, g.Connections.Delete(ctx, row.ID)
		}
		g.disconnect(ctx, row.ID)
		return true, nil
	}
	if row.Expired || row.TripID == "" {
		g.close(ctx, row.ID)
		return true, nil
	}
	event, err := g.next(ctx, row.Token, subscription{row.TripID, row.Delivered})
	if err != nil {
		g.close(ctx, row.ID)
		return true, nil
	}
	delivered := row.Delivered
	if event != nil {
		frame, err := json.Marshal(event)
		if err == nil {
			err = g.Client.Send(ctx, row.ID, frame)
		}
		if err != nil {
			// Не повторяем Send с неопределенным исходом в том же соединении.
			g.close(ctx, row.ID)
			return true, err
		}
		delivered = event.Sequence
	}
	err = g.Connections.Confirm(ctx, row, delivered)
	if err != nil {
		g.close(ctx, row.ID)
	}
	return true, err
}

func (g TripGateway) Run(ctx context.Context) {
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		busy, err := g.deliver(attempt)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Print("Сбой доставки WSS")
		}
		if !busy || err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

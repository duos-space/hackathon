package handler

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

func (a Accounts) StaffGateway(ctx context.Context, secret string, client Delivery) http.Handler {
	return a.Events.gateway(ctx, secret, client, a.Store.Session)
}

func (e *AccessEvents) gateway(server context.Context, secret string, client Delivery, lookup sessionLookup) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !validGatewayRequest(r, secret) {
			w.WriteHeader(403)
			return
		}
		id := r.Header.Get(gatewayID)
		switch r.Header.Get(gatewayEvent) {
		case "CONNECT":
			if !gatewayOrigin(r) {
				w.WriteHeader(403)
				return
			}
		case "DISCONNECT", "MESSAGE":
			e.mu.Lock()
			for watch := range e.watches {
				if watch.connection == id {
					watch.disconnect()
					delete(e.watches, watch)
				}
			}
			e.mu.Unlock()
			if r.Header.Get(gatewayEvent) == "MESSAGE" {
				// Служебный канал не принимает команды.
				closeStaffConnection(server, client, id)
				w.WriteHeader(403)
				return
			}
			w.WriteHeader(200)
			return
		default:
			w.WriteHeader(400)
			return
		}

		watch, initial := authorizeStaff(w, r, lookup)
		if watch == nil {
			return
		}
		// Вкладка живет дольше запроса CONNECT. Различаем закрытие вкладки
		// и отзыв доступа, при котором по открытому каналу еще нужен revoked.
		lifetime, disconnect := context.WithCancel(server)
		watch.connection, watch.disconnect = id, disconnect
		ctx, cancel := context.WithCancel(lifetime)
		unregister := e.register(watch, cancel)
		if unregister == nil {
			cancel()
			disconnect()
			w.WriteHeader(409)
			return
		}
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		done := r.Context().Done()
		go func() {
			defer disconnect()
			defer cancel()
			defer func() {
				unregister()
				if lifetime.Err() == nil {
					closeStaffConnection(server, client, id)
				}
			}()
			// Шлюз открывает сокет после успешного ответа интеграции. Даем ему
			// время завершить 101, прежде чем повторно проверить права и отправить кадр.
			select {
			case <-done:
			case <-lifetime.Done():
				return
			}
			select {
			case <-time.After(250 * time.Millisecond):
			case <-lifetime.Done():
				return
			}
			send := func(parent context.Context, deadline time.Time, frame map[string]string) error {
				data, err := json.Marshal(frame)
				if err != nil {
					return err
				}
				delivery, stop := context.WithDeadline(parent, deadline)
				defer stop()
				return client.Send(delivery, id, data)
			}
			revoked := watch.stream(ctx, lookup, initial, send)
			if lifetime.Err() != nil {
				return
			}
			if revoked {
				_ = send(lifetime, time.Now().Add(3*time.Second), map[string]string{"type": "revoked"})
			}
		}()
	})
}

func closeStaffConnection(server context.Context, client Delivery, id string) {
	ctx, cancel := context.WithTimeout(server, 3*time.Second)
	defer cancel()
	if err := client.Disconnect(ctx, id); err != nil {
		log.Print("Не удалось закрыть служебное соединение WSS")
	}
}

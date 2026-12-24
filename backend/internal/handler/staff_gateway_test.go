package handler

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

type staffDelivery struct {
	frames chan []byte
	closed chan string
	fail   bool
}

func (d staffDelivery) Send(ctx context.Context, id string, frame []byte) error {
	if d.fail {
		return errors.New("ошибка доставки")
	}
	select {
	case d.frames <- append([]byte(id+" "), frame...):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (d staffDelivery) Disconnect(ctx context.Context, id string) error {
	select {
	case d.closed <- id:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (d staffDelivery) expect(t *testing.T, id string, want map[string]string) {
	t.Helper()
	select {
	case raw := <-d.frames:
		gotID, frame, _ := strings.Cut(string(raw), " ")
		var got map[string]string
		if json.Unmarshal([]byte(frame), &got) != nil || gotID != id || !maps.Equal(got, want) {
			t.Fatalf("неверный кадр %s", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("нет кадра")
	}
}
func (d staffDelivery) expectClose(t *testing.T, id string) {
	t.Helper()
	select {
	case got := <-d.closed:
		if got != id {
			t.Fatalf("закрыта чужая вкладка %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("нет закрытия")
	}
}
func staffRequest(event, id string) *http.Request {
	r := httptest.NewRequest("POST", "https://nomads.devs.li/api/internal/staff/access-events", nil)
	r.Header.Set(gatewayID, id)
	r.Header.Set(gatewayKey, strings.Repeat("k", 32))
	r.Header.Set(gatewayEvent, event)
	if event == "CONNECT" {
		r.Header.Set("Origin", "https://nomads.devs.li")
		r.AddCookie(&http.Cookie{Name: accountCookie, Value: strings.Repeat("A", 43)})
	}
	return r
}
func callStaff(t *testing.T, h http.Handler, r *http.Request, status int) {
	t.Helper()
	w := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	h.ServeHTTP(w, r.WithContext(ctx))
	if w.Code != status {
		t.Fatalf("получен %d вместо %d", w.Code, status)
	}
}
func TestStaffGatewayHandshake(t *testing.T) {
	var events AccessEvents
	s := staffSession()
	g := events.gateway(t.Context(), strings.Repeat("k", 32), staffDelivery{}, func(context.Context, [32]byte) (model.AccountSession, error) { return s, nil })
	for _, header := range []string{gatewayKey, gatewayID, gatewayEvent, "Origin", "Cookie"} {
		for _, duplicate := range []bool{false, true} {
			r := staffRequest("CONNECT", "tab")
			if duplicate {
				r.Header.Add(header, r.Header.Get(header))
			} else {
				r.Header.Del(header)
			}
			status := 403
			if header == "Cookie" {
				status = 401
			}
			callStaff(t, g, r, status)
		}
	}
	r := staffRequest("CONNECT", "tab")
	r.Header.Set("Origin", "https://other.test")
	callStaff(t, g, r, 403)
	callStaff(t, g, staffRequest("CONNECT", "../bad"), 403)
	callStaff(t, g, staffRequest("INVALID", "tab"), 400)
	s.Role = "user"
	callStaff(t, g, staffRequest("CONNECT", "tab"), 403)
	s.Role = "manager"
	s.IdleExpiresAt = time.Now()
	callStaff(t, g, staffRequest("CONNECT", "tab"), 401)
}
func TestStaffGatewayTabs(t *testing.T) {
	var events AccessEvents
	d := staffDelivery{frames: make(chan []byte, 4), closed: make(chan string, 4)}
	g := events.gateway(t.Context(), strings.Repeat("k", 32), d, func(context.Context, [32]byte) (model.AccountSession, error) { return staffSession(), nil })
	callStaff(t, g, staffRequest("CONNECT", "first"), 200)
	callStaff(t, g, staffRequest("CONNECT", "first"), 409)
	callStaff(t, g, staffRequest("CONNECT", "second"), 200)
	callStaff(t, g, staffRequest("DISCONNECT", "first"), 200)
	callStaff(t, g, staffRequest("DISCONNECT", "first"), 200)
	d.expect(t, "second", map[string]string{"type": "active", "accountId": "manager-1", "offlineBinding": "binding"})
	events.RevokeAccount("manager-1")
	d.expect(t, "second", map[string]string{"type": "revoked"})
	d.expectClose(t, "second")
}
func TestStaffGatewayFailClosed(t *testing.T) {
	for _, tc := range []string{"permissions", "message", "send"} {
		t.Run(tc, func(t *testing.T) {
			var events AccessEvents
			d := staffDelivery{frames: make(chan []byte, 4), closed: make(chan string, 4), fail: tc == "send"}
			calls := 0
			g := events.gateway(t.Context(), strings.Repeat("k", 32), d, func(context.Context, [32]byte) (model.AccountSession, error) {
				calls++
				s := staffSession()
				if tc == "permissions" && calls > 1 {
					s.PermissionsVersion++
				}
				return s, nil
			})
			callStaff(t, g, staffRequest("CONNECT", "tab"), 200)
			if tc == "message" {
				callStaff(t, g, staffRequest("MESSAGE", "tab"), 403)
			}
			if tc == "permissions" {
				d.expect(t, "tab", map[string]string{"type": "revoked"})
			}
			d.expectClose(t, "tab")
			if len(d.frames) > 0 {
				t.Fatal("ушел лишний кадр")
			}
			events.mu.Lock()
			defer events.mu.Unlock()
			if len(events.watches) != 0 {
				t.Fatal("сохранилась подписка")
			}
		})
	}
}

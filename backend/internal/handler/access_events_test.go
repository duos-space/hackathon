package handler

import (
	"context"
	"crypto/sha256"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/gorilla/websocket"
)

func staffSession() model.AccountSession {
	return model.AccountSession{Role: "manager", AccountID: "manager-1", OfflineBinding: "binding", PermissionsVersion: 1,
		IdleExpiresAt: time.Now().Add(time.Minute), ExpiresAt: time.Now().Add(time.Hour)}
}

func dialEvents(t *testing.T, server *httptest.Server, token string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/staff/access-events",
		http.Header{"Origin": {server.URL}, "Cookie": {"account_session=" + token}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	return c
}

func checkEvent(t *testing.T, c *websocket.Conn, expected map[string]string) {
	t.Helper()
	var fields map[string]string
	if err := c.ReadJSON(&fields); err != nil || !maps.Equal(fields, expected) {
		t.Fatalf("кадр %v, ошибка %v", fields, err)
	}
	if expected["type"] == "revoked" {
		if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
			t.Fatalf("ожидалось закрытие 1008, получено %v", err)
		}
	}
}

func TestAccessEventsHandshake(t *testing.T) {
	var events AccessEvents
	for _, tc := range []struct {
		name    string
		origins []string
		cookie  bool
		role    string
		status  int
	}{
		{"no origin", nil, true, "manager", 403},
		{"cross origin", []string{"https://other.test"}, true, "manager", 403},
		{"duplicate origin", []string{"https://demo.test", "https://demo.test"}, true, "manager", 403},
		{"no cookie", []string{"https://demo.test"}, false, "manager", 401},
		{"revoked", []string{"https://demo.test"}, true, "", 401},
		{"expired", []string{"https://demo.test"}, true, "manager", 401},
		{"user", []string{"https://demo.test"}, true, "user", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "https://demo.test/api/v1/staff/access-events", nil)
			r.Header["Origin"] = tc.origins
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			if tc.cookie {
				r.AddCookie(&http.Cookie{Name: "account_session", Value: strings.Repeat("A", 43)})
			}
			w := httptest.NewRecorder()
			events.serve(w, r, func(context.Context, [32]byte) (model.AccountSession, error) {
				if tc.role == "" {
					return model.AccountSession{}, model.ErrLoginRequired
				}
				return model.AccountSession{Role: tc.role}, nil
			})
			if w.Code != tc.status {
				t.Fatalf("получен статус %d вместо %d", w.Code, tc.status)
			}
		})
	}
}

func TestAccessEventsRevokeInFlight(t *testing.T) {
	var events AccessEvents
	checking := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		initial := true
		events.serve(w, r, func(ctx context.Context, _ [32]byte) (model.AccountSession, error) {
			if initial {
				initial = false
				return staffSession(), nil
			}
			close(checking)
			<-ctx.Done()
			return model.AccountSession{}, ctx.Err()
		})
	}))
	defer server.Close()
	c := dialEvents(t, server, strings.Repeat("A", 43))
	select {
	case <-checking:
	case <-time.After(time.Second):
		t.Fatal("нет повторной проверки после открытия канала")
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	events.RevokeAccount("manager-1")
	checkEvent(t, c, map[string]string{"type": "revoked"})
}

func TestAccessEventsRevocation(t *testing.T) {
	var events AccessEvents
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		events.serve(w, r, func(context.Context, [32]byte) (model.AccountSession, error) { return staffSession(), nil })
	}))
	defer server.Close()
	first := strings.Repeat("A", 43)
	second := strings.Repeat("B", 42) + "A"
	one, two, three := dialEvents(t, server, first), dialEvents(t, server, second), dialEvents(t, server, second)
	for _, c := range []*websocket.Conn{one, two, three} {
		checkEvent(t, c, map[string]string{"type": "active", "accountId": "manager-1", "offlineBinding": "binding"})
	}
	revoked := map[string]string{"type": "revoked"}
	events.RevokeSession(sha256.Sum256([]byte(first)))
	checkEvent(t, one, revoked)
	events.mu.Lock()
	remaining := 0
	for watch := range events.watches {
		if watch.token == sha256.Sum256([]byte(second)) {
			remaining++
		}
	}
	events.mu.Unlock()
	if remaining != 2 {
		t.Fatalf("у второй сессии осталось вкладок %d", remaining)
	}
	events.RevokeAccount("manager-1")
	checkEvent(t, two, revoked)
	checkEvent(t, three, revoked)
}

func TestAccessEventsRecheck(t *testing.T) {
	for _, tc := range []string{"change during upgrade", "idle expiry"} {
		t.Run(tc, func(t *testing.T) {
			var events AccessEvents
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls := 0
				events.serve(w, r, func(context.Context, [32]byte) (model.AccountSession, error) {
					calls++
					s := staffSession()
					if calls == 2 && tc == "change during upgrade" {
						s.PermissionsVersion++
					}
					if calls == 2 {
						s.IdleExpiresAt = time.Now().Add(100 * time.Millisecond)
					}
					if calls > 2 {
						return model.AccountSession{}, model.ErrLoginRequired
					}
					return s, nil
				})
			}))
			defer server.Close()
			c := dialEvents(t, server, strings.Repeat("A", 43))
			if tc == "idle expiry" {
				checkEvent(t, c, map[string]string{"type": "active", "accountId": "manager-1", "offlineBinding": "binding"})
			}
			checkEvent(t, c, map[string]string{"type": "revoked"})
		})
	}
}

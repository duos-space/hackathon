package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/handler"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
	"github.com/gorilla/websocket"
)

type fakeDelivery struct {
	sent           chan string
	closed         chan string
	failSend       atomic.Bool
	failDisconnect atomic.Bool
}

func (f *fakeDelivery) Send(_ context.Context, id string, frame []byte) error {
	f.sent <- id + ":" + strings.TrimSpace(string(frame))
	if f.failSend.Swap(false) {
		return errors.New("сбой Send")
	}
	return nil
}

func (f *fakeDelivery) Disconnect(_ context.Context, id string) error {
	fail := f.failDisconnect.Swap(false)
	f.closed <- id
	if fail {
		return errors.New("сбой Disconnect")
	}
	return nil
}

func TestMySQLTripEvents(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL")
	}
	db, _ := testDatabase(t)
	versions := bundledCatalog(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var busy bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM trip_connections)").Scan(&busy); err != nil || busy {
		t.Fatal("для проверки нужна пустая таблица trip_connections на одноразовой БД")
	}
	ownerID, otherID, tripID := rand.Text(), rand.Text(), rand.Text()
	for _, id := range []string{ownerID, otherID} {
		exec("INSERT INTO accounts(id,login,password_hash,role,permissions) VALUES(?,?,RANDOM_BYTES(32),'user',JSON_ARRAY())", id, id)
		defer db.Exec("DELETE FROM accounts WHERE id=?", id)
	}
	token := func() (string, [32]byte) {
		b := make([]byte, 32)
		rand.Read(b)
		v := base64.RawURLEncoding.EncodeToString(b)
		return v, sha256.Sum256([]byte(v))
	}
	owner, hash := token()
	other, otherHash := token()
	guest, key := token()
	exec(`INSERT INTO adventures(session_hash,revision,schema_version,catalog_version,state)
 VALUES(?,3,1,'demo-v1','{"stage":"travelling","routeId":"rail-north","position":0}')`, key[:])
	defer db.Exec("DELETE FROM adventures WHERE session_hash=?", key[:])
	exec(`INSERT INTO account_trips(id,account_id,session_hash,schema_version,revision,catalog_version,state,updated_at)
 SELECT ?,?,session_hash,schema_version,revision,catalog_version,state,updated_at FROM adventures WHERE session_hash=?`, tripID, ownerID, key[:])
	defer db.Exec("DELETE FROM account_trips WHERE id=?", tripID)
	const sessionSQL = `INSERT INTO account_sessions(token_hash,account_id,trip_id,offline_binding,expires_at,idle_expires_at)
 VALUES(?,?,?,?,UTC_TIMESTAMP()+INTERVAL 1 DAY,UTC_TIMESTAMP()+INTERVAL 1 HOUR)`
	exec(sessionSQL, hash[:], ownerID, tripID, rand.Text())
	defer db.Exec("DELETE FROM account_sessions WHERE account_id IN (?,?)", ownerID, otherID)
	exec(sessionSQL, otherHash[:], otherID, nil, rand.Text())
	h := withTripEvents(t.Context(), routes(db, versions), db, versions, "", handler.Accounts{})
	server := httptest.NewServer(h)
	defer server.Close()
	dial := func(cookie, origin string, status int) *websocket.Conn {
		t.Helper()
		headers := http.Header{"Origin": {origin}, "Cookie": {"account_session=" + cookie}}
		ws, resp, err := websocket.DefaultDialer.Dial("ws"+server.URL[4:]+"/api/v1/trip-events", headers)
		if resp == nil || resp.StatusCode != status {
			t.Fatalf("handshake: %v, ожидался %d", err, status)
		}
		resp.Body.Close()
		if ws != nil {
			t.Cleanup(func() { ws.Close() })
			ws.SetReadDeadline(time.Now().Add(6 * time.Second))
		}
		return ws
	}
	dial("", server.URL, 401)
	dial(owner, "https://other.invalid", 403)
	subscribe := func(after int) string {
		return fmt.Sprintf(`{"type":"subscribe","tripId":"%s","after":%d}`, tripID, after)
	}
	sub := subscribe(0)
	send := func(ws *websocket.Conn, msg string) {
		t.Helper()
		if err := ws.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	denied := func(ws *websocket.Conn) {
		t.Helper()
		if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, 1008) {
			t.Fatalf("ожидалось закрытие 1008, получили %v", err)
		}
	}
	foreign := dial(other, server.URL, 101)
	send(foreign, sub)
	denied(foreign)
	ws := dial(owner, server.URL, 101)
	send(ws, sub)
	generation := sha256.Sum256(key[:])
	advance := func(rev, status int) {
		t.Helper()
		req := httptest.NewRequest("POST", "https://demo.test/api/v1/adventure/advance", strings.NewReader(fmt.Sprintf(`{"revision":%d}`, rev)))
		req.Header.Set("Origin", "https://demo.test")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Adventure-Generation", base64.RawURLEncoding.EncodeToString(generation[:]))
		req.AddCookie(&http.Cookie{Name: "adventure_session", Value: guest})
		req.AddCookie(&http.Cookie{Name: "account_session", Value: owner})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("advance %d: %d", rev, w.Code)
		}
	}
	read := func(ws *websocket.Conn, i int) string {
		t.Helper()
		_, raw, err := ws.ReadMessage()
		var event struct {
			Type, TripID, PointID        string
			Sequence, Position, Revision int
			OccurredAt                   time.Time
			Coordinates                  model.Coordinate
		}
		if err != nil || json.Unmarshal(raw, &event) != nil || event.Type != "position" || event.TripID != tripID || event.Sequence != i || event.Position != i || event.Revision != i+3 || event.PointID != fmt.Sprint("p", i) || event.OccurredAt.IsZero() || event.Coordinates.Lat < 50 {
			t.Fatalf("неверное событие %d: %+v, %v", i, event, err)
		}
		return strings.TrimSpace(string(raw))
	}
	advance(3, 200)
	advance(3, 409)
	read(ws, 1)
	ws.Close()
	advance(4, 200)
	snapshot := func(account string, status int) int {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/trips/"+tripID+"/position", nil)
		req.AddCookie(&http.Cookie{Name: "account_session", Value: account})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("снимок: %d", w.Code)
		}
		if status != 200 {
			return 0
		}
		var s struct {
			Sequence int
			Map      model.RouteMap
		}
		if json.Unmarshal(w.Body.Bytes(), &s) != nil || len(s.Map.Points) != 5 || len(s.Map.Line) != 6 || strings.Contains(w.Body.String(), "story") {
			t.Fatal("неверный снимок")
		}
		return s.Sequence
	}
	snapshot(other, 403)
	if snapshot(owner, 200) != 2 {
		t.Fatal("потерян второй шаг")
	}
	for rev := 5; rev <= 7; rev++ {
		advance(rev, 200)
	}
	ws = dial(owner, server.URL, 101)
	send(ws, subscribe(2))
	read(ws, 3)
	read(ws, 4)
	last := read(ws, 5)
	exec("UPDATE account_sessions SET idle_expires_at=UTC_TIMESTAMP(6) WHERE token_hash=?", hash[:])
	denied(ws)
	snapshot(owner, 401)
	exec("UPDATE account_sessions SET idle_expires_at=UTC_TIMESTAMP(6)+INTERVAL 1 HOUR WHERE token_hash=?", hash[:])

	client := &fakeDelivery{sent: make(chan string, 6), closed: make(chan string, 6)}
	gw := handler.TripGateway{Positions: handler.Positions{Store: repository.Positions{DB: db}, Game: service.Adventure{Catalog: versions}},
		Connections: repository.Connections{DB: db}, Client: client, Secret: strings.Repeat("k", 32)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); gw.Run(ctx) }()
	defer func() { cancel(); <-done }()
	id := rand.Text()
	defer db.Exec("DELETE FROM trip_connections WHERE connection_id=?", id)
	call := func(event, body, secret string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/internal/trip-events", strings.NewReader(body))
		r.Header.Set("Origin", "https://nomads.devs.li")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Trip-Gateway-Key", secret)
		r.Header.Set("X-Yc-Apigateway-Websocket-Event-Type", event)
		r.Header.Set("X-Yc-Apigateway-Websocket-Connection-Id", id)
		if event == "CONNECT" {
			r.AddCookie(&http.Cookie{Name: "account_session", Value: owner})
		}
		w := httptest.NewRecorder()
		gw.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d вместо %d", event, w.Code, status)
		}
	}
	call("CONNECT", "", "", 403)
	call("CONNECT", "", gw.Secret, 200)
	call("MESSAGE", subscribe(4), gw.Secret, 200)
	select {
	case frame := <-client.sent:
		if frame != id+":"+last {
			t.Fatal("при повторной доставке изменилось событие")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("шлюз не получил позицию")
	}
	call("DISCONNECT", "", gw.Secret, 200)
	call("DISCONNECT", "", gw.Secret, 200)
	call("CONNECT", "", gw.Secret, 200)
	exec("UPDATE trip_connections SET expires_at=UTC_TIMESTAMP(6),next_poll=UTC_TIMESTAMP(6) WHERE connection_id=?", id)
	select {
	case <-client.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("потеря DISCONNECT оставила привязку")
	}

	id = rand.Text()
	defer db.Exec("DELETE FROM trip_connections WHERE connection_id=?", id)
	client.failSend.Store(true)
	client.failDisconnect.Store(true)
	call("CONNECT", "", gw.Secret, 200)
	call("MESSAGE", subscribe(4), gw.Secret, 200)
	waitClose := func() {
		t.Helper()
		select {
		case got := <-client.closed:
			if got != id {
				t.Fatal("закрытие чужого соединения")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("нет попытки Disconnect")
		}
	}
	waitClose()
	var closing, paused bool
	if err := db.QueryRow("SELECT closing,next_poll>UTC_TIMESTAMP(6) FROM trip_connections WHERE connection_id=?", id).Scan(&closing, &paused); err != nil || !closing || !paused {
		t.Fatalf("после ошибки Disconnect нужна привязка на повтор с паузой: %v", err)
	}
	waitRemoved := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			var exists bool
			if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM trip_connections WHERE connection_id=?)", id).Scan(&exists); err != nil {
				t.Fatal(err)
			}
			if !exists {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("осталась привязка закрытого соединения")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	// Повторное сообщение не возвращает соединение в рассылку.
	call("MESSAGE", sub, gw.Secret, 403)
	// Сделать повтор доступным без ожидания всей паузы.
	exec("UPDATE trip_connections SET next_poll=UTC_TIMESTAMP(6) WHERE connection_id=?", id)
	waitClose()
	waitRemoved()
	if len(client.sent) != 1 || <-client.sent != id+":"+last {
		t.Fatal("ожидался ровно один Send перед двумя попытками Disconnect")
	}
	// После выхода до подписки первый Disconnect не дошел до шлюза.
	client.failDisconnect.Store(true)
	call("CONNECT", "", gw.Secret, 200)
	logout := httptest.NewRequest("DELETE", "https://demo.test/api/v1/session", nil)
	logout.Header.Set("Origin", "https://demo.test")
	logout.AddCookie(&http.Cookie{Name: "account_session", Value: owner})
	response := httptest.NewRecorder()
	h.ServeHTTP(response, logout)
	if response.Code != http.StatusNoContent {
		t.Fatalf("выход: %d", response.Code)
	}
	call("MESSAGE", sub, gw.Secret, 403)
	waitClose()
	// Сдвигаем оба срока, сохраняя их реальное соотношение.
	exec("UPDATE trip_connections SET next_poll=next_poll-INTERVAL 16 SECOND,expires_at=expires_at-INTERVAL 16 SECOND WHERE connection_id=?", id)
	waitClose()
	waitRemoved()
	if len(client.sent) != 0 || len(client.closed) != 0 {
		t.Fatal("после выхода нужен только один повтор Disconnect")
	}

	// Отдельно проверяем окончательное истечение срока при отказе шлюза.
	owner, hash = token()
	exec(sessionSQL, hash[:], ownerID, tripID, rand.Text())
	client.failDisconnect.Store(true)
	call("CONNECT", "", gw.Secret, 200)
	call("MESSAGE", "{}", gw.Secret, 403)
	waitClose()
	call("MESSAGE", sub, gw.Secret, 403)
	exec("UPDATE trip_connections SET expires_at=UTC_TIMESTAMP(6),next_poll=UTC_TIMESTAMP(6) WHERE connection_id=?", id)
	waitRemoved()
	if len(client.closed) != 0 || len(client.sent) != 0 {
		t.Fatal("продолжение доставки после истечения срока закрытия")
	}
}

func TestInternalEventRoutes(t *testing.T) {
	// Обработчики должны отклонить отсутствие ключа до обращения к БД.
	// Фоновая доставка в этом тесте не запускается.
	ctx, stop := context.WithCancel(t.Context())
	stop()
	for _, key := range []string{"", strings.Repeat("k", 32)} {
		api := withTripEvents(ctx, http.NotFoundHandler(), nil, nil, key, handler.Accounts{Events: &handler.AccessEvents{}})
		for _, path := range []string{"/api/internal/trip-events", "/api/internal/staff/access-events"} {
			w := httptest.NewRecorder()
			api.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
			want := http.StatusForbidden
			if key == "" {
				want = http.StatusNotFound
			}
			if w.Code != want {
				t.Fatalf("%s: получен %d вместо %d", path, w.Code, want)
			}
		}
	}
}

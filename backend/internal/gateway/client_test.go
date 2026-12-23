package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebSocketAPI(t *testing.T) {
	c := New()
	const frame = `{"type":"position","sequence":1}`
	var sent, closed int
	status := 200
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		body := "{}"
		code := 200
		if r.URL.String() == metadata {
			if r.Method != "GET" || r.Header.Get("Metadata-Flavor") != "Google" || r.Header.Get("Authorization") != "" {
				t.Fatal("запрос к метаданным")
			}
			body = `{"access_token":"dummy"}`
		} else {
			if r.Header.Get("Authorization") != "Bearer dummy" {
				t.Fatal("нет авторизации")
			}
			code = status
			switch r.Method + " " + r.URL.String() {
			case "POST " + connections + "abc:send":
				var msg struct {
					Data []byte
					Type string
				}
				if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Type != "TEXT" || string(msg.Data) != frame {
					t.Fatal("изменен кадр")
				}
				sent++
			case "DELETE " + connections + "abc":
				closed++
			default:
				t.Fatal("неверный метод или адрес")
			}
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if c.Send(t.Context(), "abc", []byte(frame)) != nil || c.Disconnect(t.Context(), "abc") != nil || sent != 1 || closed != 1 {
		t.Fatal("не выполнены Send и Disconnect")
	}
	status = 403
	if c.Send(t.Context(), "abc", []byte(frame)) == nil {
		t.Fatal("отказ принят за подтверждение доставки")
	}
	status = 404
	if c.Disconnect(t.Context(), "abc") != nil {
		t.Fatal("повторное закрытие")
	}
}

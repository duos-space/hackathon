package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHealthRejectsPost(t *testing.T) {
	w := httptest.NewRecorder()
	routes(nil, nil).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/health", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /health = %d, ожидался 405", w.Code)
	}
}

func TestShutdownFinishesRequest(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	finish := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-finish:
			io.WriteString(w, "ok")
		case <-r.Context().Done():
		}
	})
	done := make(chan error, 1)
	go func() { done <- serve(ctx, listener, h) }()
	response := make(chan string, 1)
	go func() {
		client := &http.Client{Timeout: 4 * time.Second}
		resp, err := client.Get("http://" + listener.Addr().String())
		if err != nil {
			response <- err.Error()
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		response <- string(body)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("запрос не начался")
	}
	cancel()
	select {
	case <-done:
		t.Fatal("сервер остановился до завершения запроса")
	case <-time.After(50 * time.Millisecond):
		close(finish)
	}
	if got := <-response; got != "ok" {
		t.Fatalf("ответ при остановке: %q", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

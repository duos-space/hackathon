package main

import (
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
)

func checkConflict(t *testing.T, w *httptest.ResponseRecorder, want string) {
	t.Helper()
	var problem struct {
		Code string `json:"code"`
	}
	if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != want ||
		w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("ожидается HTTP 409 %s без смены сессии, получен HTTP %d", want, w.Code)
	}
}

// Обе команды готовы до старта. Индекс победителя определяет ожидаемое
// состояние независимо от порядка завершения запросов.
func raceCommands(t *testing.T, first, second func() *httptest.ResponseRecorder) (int, *httptest.ResponseRecorder) {
	t.Helper()
	var responses [2]*httptest.ResponseRecorder
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for i, send := range []func() *httptest.ResponseRecorder{first, second} {
		ready.Add(1)
		done.Go(func() {
			ready.Done()
			<-start
			responses[i] = send()
		})
	}
	ready.Wait()
	close(start)
	done.Wait()

	winner := 0
	if responses[1].Code == 200 {
		winner = 1
	}
	if responses[winner].Code != 200 {
		t.Fatalf("нет успешной команды, статусы %d и %d", responses[0].Code, responses[1].Code)
	}
	checkConflict(t, responses[1-winner], "revision_conflict")
	return winner, responses[winner]
}

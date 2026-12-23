package repository

import (
	"testing"
	"time"
)

func TestRetryDeadline(t *testing.T) {
	now := time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		attempt, elapsed, deadline int
		want                       bool
	}{
		{1, 0, 55, true}, {1, 0, 56, true}, {1, 0, 57, false},
		{1, 1, 56, true}, {1, 1, 57, false}, {1, 2, 57, true},
		{4, 5, 34, true}, {4, 5, 35, false}, {5, 10, 21, true}, {5, 10, 22, false},
	} {
		j := issueJob{attempt: tc.attempt, runAt: now.Add(time.Second << (tc.attempt - 1)), deadline: now.Add(time.Duration(tc.deadline) * time.Second)}
		if got := j.urgent(now.Add(time.Duration(tc.elapsed) * time.Second)); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestRecoverFirstAttempt(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		phase   string
		seconds int
		want    string
	}{
		{"ready", 0, "check"}, {"ready", 30, "first"},
		// Прерванная попытка и пять повторов занимают 6*5 + 31 секунду.
		{"running", 30, "check"}, {"running", 61, "check"}, {"running", 62, "retry"},
	} {
		j := issueJob{phase: tc.phase, deadline: now.Add(time.Duration(tc.seconds) * time.Second)}
		if got := j.mode(now); got != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}

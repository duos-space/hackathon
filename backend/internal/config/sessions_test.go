package config

import (
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestSessionLimits(t *testing.T) {
	defaults := DefaultLimits()
	if defaults.User != (Limits{168 * time.Hour, 24 * time.Hour}) || defaults.Staff != (Limits{8 * time.Hour, 15 * time.Minute}) {
		t.Fatal("сроки по умолчанию")
	}
	for _, limits := range []Limits{defaults.User, defaults.Staff} {
		start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		s := model.AccountSession{ExpiresAt: start.Add(limits.Absolute)}
		s.Extend(start, limits.Idle)
		if !s.Active(start.Add(limits.Idle-time.Nanosecond)) || s.Active(start.Add(limits.Idle)) {
			t.Fatal("граница бездействия")
		}
		s.Extend(start.Add(-time.Second), limits.Idle)
		if !s.IdleExpiresAt.Equal(start.Add(limits.Idle)) {
			t.Fatal("срок уменьшился")
		}
		for now := start; now.Before(s.ExpiresAt); now = now.Add(limits.Idle / 2) {
			s.Extend(now, limits.Idle)
		}
		if !s.IdleExpiresAt.Equal(s.ExpiresAt) || s.Active(s.ExpiresAt) || !s.Active(s.ExpiresAt.Add(-time.Nanosecond)) {
			t.Fatal("абсолютная граница")
		}
	}
	t.Setenv("USER_SESSION_TTL", "2h")
	t.Setenv("USER_SESSION_IDLE", "30m")
	t.Setenv("STAFF_SESSION_TTL", "1h")
	t.Setenv("STAFF_SESSION_IDLE", "60s")
	cfg, err := LoadLimits()
	if err != nil || cfg.User != (Limits{2 * time.Hour, 30 * time.Minute}) || cfg.Staff != (Limits{time.Hour, time.Minute}) {
		t.Fatal("настроенные сроки не применены")
	}
	for _, value := range []string{"0s", "-1s", "0.1s", "60"} {
		t.Setenv("STAFF_SESSION_IDLE", value)
		if _, err := LoadLimits(); err == nil {
			t.Fatalf("принят срок %s", value)
		}
	}
}

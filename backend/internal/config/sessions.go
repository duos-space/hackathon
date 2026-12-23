package config

import (
	"fmt"
	"os"
	"time"
)

type Limits struct{ Absolute, Idle time.Duration }
type SessionLimits struct{ User, Staff Limits }

func DefaultLimits() SessionLimits {
	return SessionLimits{User: Limits{7 * 24 * time.Hour, 24 * time.Hour}, Staff: Limits{8 * time.Hour, 15 * time.Minute}}
}

func LoadLimits() (SessionLimits, error) {
	s := DefaultLimits()
	for name, dst := range map[string]*time.Duration{
		"USER_SESSION_TTL": &s.User.Absolute, "USER_SESSION_IDLE": &s.User.Idle,
		"STAFF_SESSION_TTL": &s.Staff.Absolute, "STAFF_SESSION_IDLE": &s.Staff.Idle,
	} {
		if raw, ok := os.LookupEnv(name); ok {
			d, err := time.ParseDuration(raw)
			if err != nil || d < time.Second || d%time.Second != 0 {
				return s, fmt.Errorf("%s должен задавать положительное целое число секунд с единицей времени", name)
			}
			*dst = d
		}
	}
	return s, nil
}

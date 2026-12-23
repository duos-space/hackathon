package model

import (
	"errors"
	"time"
)

var (
	ErrLoginRequired      = errors.New("требуется вход")
	ErrInvalidCredentials = errors.New("неверные учетные данные")
	ErrForbidden          = errors.New("доступ запрещен")
	ErrKeyConflict        = errors.New("конфликт ключа операции")
	ErrInvalidInput       = errors.New("некорректный запрос")
)

type AccountSession struct {
	AccountID          string    `json:"accountId"`
	DisplayName        string    `json:"displayName"`
	Role               string    `json:"role"`
	Permissions        []string  `json:"permissions"`
	PermissionsVersion uint64    `json:"-"`
	OfflineBinding     string    `json:"offlineBinding"`
	ExpiresAt          time.Time `json:"expiresAt"`
	IdleExpiresAt      time.Time `json:"idleExpiresAt"`
	TripID             string    `json:"tripId,omitempty"`
}

func (s AccountSession) Active(now time.Time) bool {
	return now.Before(s.ExpiresAt) && now.Before(s.IdleExpiresAt)
}

func (s *AccountSession) Extend(now time.Time, idle time.Duration) {
	next := now.Add(idle)
	if next.After(s.ExpiresAt) {
		next = s.ExpiresAt
	}
	if next.After(s.IdleExpiresAt) {
		s.IdleExpiresAt = next
	}
}

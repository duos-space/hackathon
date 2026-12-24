package repository

import (
	"errors"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestCaseRejectsChangedSessionBeforeReplay(t *testing.T) {
	current := &model.AccountSession{AccountID: "manager", OfflineBinding: "current"}
	for _, action := range []string{"issue", "refund", "call", "close", "clarify"} {
		command := caseCommand{action: action, binding: "previous"}
		// При смене входа даже чтение журнала по ключу недопустимо.
		replay, err := command.checkAndReplay(t.Context(), nil, current)
		if replay || !errors.Is(err, model.ErrRevisionConflict) {
			t.Fatalf("не отклонено действие %s от прежней сессии", action)
		}
	}
}

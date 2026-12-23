package repository

import (
	"slices"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestManagerPermissions(t *testing.T) {
	rights := []string{"view", "edit", "protected", "issue", "reissue", "cancel", "refund"}
	if !slices.Equal(rights, AllPermissions()) {
		t.Fatal("права расходятся с контрактом")
	}
	for _, want := range rights {
		if !Allowed(model.AccountSession{Role: "supervisor"}, want) || Allowed(model.AccountSession{Role: "user", Permissions: rights}, want) {
			t.Fatalf("роль не учтена для %q", want)
		}
		for mask := 0; mask < 1<<len(rights); mask++ {
			actor := model.AccountSession{Role: "manager"}
			for i, p := range rights {
				if mask&(1<<i) != 0 {
					actor.Permissions = append(actor.Permissions, p)
				}
			}
			expected := mask&1 != 0 && slices.Contains(actor.Permissions, want)
			if Allowed(actor, want) != expected {
				t.Fatalf("запрос %q с правами %v", want, actor.Permissions)
			}
		}
	}
	if Allowed(model.AccountSession{Role: "supervisor"}, "admin") {
		t.Fatal("неизвестное действие разрешено")
	}
}

func TestManagerGrants(t *testing.T) {
	for _, g := range []Grants{
		{nil, 1}, {[]string{}, 0}, {[]string{"view"}, 1 << 53}, {[]string{"issue", "edit", "issue"}, 1}, {[]string{"admin"}, 1},
	} {
		if g.Valid() {
			t.Fatalf("ошибочный набор принят: %v", g)
		}
	}
	for _, p := range [][]string{{}, {"view"}, {"edit"}, AllPermissions()} {
		if !(Grants{p, 1}).Valid() {
			t.Fatalf("допустимый набор отклонен: %v", p)
		}
	}
}

package checkout

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestConsentStrictJSON(t *testing.T) {
	const head = `{"travellerId":"t","demoProfileId":"profile-1","policyVersion":1,"authority":"self"`
	var c Consent
	if err := json.Unmarshal([]byte(head+`,"accepted":true}`), &c); err != nil || !c.Accepted {
		t.Fatal("Корректное согласие отклонено", err)
	}
	for _, tail := range []string{
		`}`, `,"accepted":null}`, `,"Accepted":true}`, `,"accepted":"true"}`,
		`,"accepted":false,"\u0061ccepted":true}`, `,"accepted":true,"document":"test"}`,
	} {
		if json.Unmarshal([]byte(head+tail), &c) == nil {
			t.Errorf("Принят некорректный JSON %s", tail)
		}
	}
}

func TestConsentSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 10, 0, 0, time.FixedZone("MSK", 3*3600))
	slots := []model.Slot{{ID: "slot-1"}, {ID: "slot-2"}, {ID: "slot-3", Child: true}}
	travellers := map[string]string{"t1": "profile-1", "t2": "profile-2", "t3": "profile-3"}
	consents := []Consent{
		{"t3", "profile-3", 1, "representative", true},
		{"t2", "profile-2", 1, "representative", true},
		{"t1", "profile-1", 1, "self", true},
	}
	p, records, err := ValidateConsents("owner", travellers, slots, consents, now)
	if err != nil || len(p) != 3 || len(records) != 3 {
		t.Fatal("Нет полного снимка", err)
	}
	for i, id := range []string{"slot-3", "slot-1", "slot-2"} {
		c, r := consents[i], records[i]
		if p[i].PassengerID != id || r.PassengerID != id || r.TravellerID != c.TravellerID ||
			r.DemoProfileID != c.DemoProfileID || r.Authority != c.Authority || r.GrantedBy != "owner" ||
			r.PolicyVersion != service.PolicyVersion || r.Purpose != service.PolicyPurpose || r.GrantedAt != now.UTC() {
			t.Errorf("Некорректная запись для места %s", id)
		}
	}
	raw, err := json.Marshal([]any{service.Checkout(), p, records})
	if err != nil || strings.Contains(string(raw), "+7") || strings.Contains(string(raw), "0000 000") {
		t.Fatal("Проверьте отсутствие реквизитов в ответе", err)
	}
}

func TestRejectInvalidConsent(t *testing.T) {
	travellers := map[string]string{"t1": "profile-1", "t2": "profile-2", "t3": "profile-3", "t4": "profile-4", "t5": "profile-5", "duplicate": "profile-1"}
	slots := []model.Slot{{ID: "a"}, {ID: "b"}}
	for _, tc := range []struct {
		consent Consent
		field   string
	}{
		{Consent{"t2", "profile-2", 1, "representative", false}, "accepted"},
		{Consent{"t2", "profile-2", 2, "representative", true}, "policyVersion"},
		{Consent{"t2", "profile-2", 1, "self", true}, "authority"},
		{Consent{"t3", "profile-3", 1, "representative", true}, "demoProfileId"},
		{Consent{"t4", "profile-4", 1, "representative", true}, "demoProfileId"},
		{Consent{"t5", "profile-5", 1, "representative", true}, "demoProfileId"},
		{Consent{"duplicate", "profile-1", 1, "self", true}, "demoProfileId"},
		{Consent{"t1", "profile-2", 1, "representative", true}, ""},
		{Consent{"deleted", "profile-2", 1, "representative", true}, ""},
	} {
		cs := []Consent{{"t1", "profile-1", 1, "self", true}, tc.consent}
		p, r, err := ValidateConsents("owner", travellers, slots, cs, time.Now())
		if p != nil || r != nil || err == nil {
			t.Fatalf("При ошибке остались данные группы для %s", tc.consent.TravellerID)
		}
		if tc.field == "" {
			if !errors.Is(err, model.ErrRevisionConflict) {
				t.Error("Подмену или удаление профиля нужно отличать от ошибки ввода", err)
			}
		} else if fields, ok := err.(service.ValidationError); !ok || fields["consents[1]."+tc.field] == "" {
			t.Error("Нет указания поля", tc.field, err)
		}
	}
	if _, _, err := ValidateConsents("owner", travellers, slots, nil, time.Now()); err == nil {
		t.Error("Группа без согласий")
	}
}

func TestDemoDocumentAndPhone(t *testing.T) {
	for _, bad := range []string{"", "000 000001", "0000 00000X", "0000 0000001"} {
		if passportFormat.MatchString(bad) {
			t.Error("Принят неверный формат паспорта")
		}
	}
	for _, code := range []int{200, 495, 599, 810, 818, 820, 831, 880, 900, 999} {
		if !russianPhone(fmt.Sprintf("+7%03d0000000", code)) {
			t.Error("Отклонен код РФ", code)
		}
	}
	for _, code := range []int{0, 100, 199, 600, 701, 799, 800, 819, 822, 830, 832, 849, 876, 881, 899} {
		if russianPhone(fmt.Sprintf("+7%03d0000000", code)) {
			t.Error("Принят общий, резервный или чужой код", code)
		}
	}
	for _, bad := range []string{"+7", "+7200000000", "72000000001", "+7200000000X", "+720000000010"} {
		if russianPhone(bad) {
			t.Error("Принят неверный формат телефона")
		}
	}
}

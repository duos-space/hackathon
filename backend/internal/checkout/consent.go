// Package checkout проверяет условия оформления демонстрационного заказа.
package checkout

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

type Consent struct {
	TravellerID   string `json:"travellerId"`
	DemoProfileID string `json:"demoProfileId"`
	PolicyVersion uint64 `json:"policyVersion"`
	Authority     string `json:"authority"`
	Accepted      bool   `json:"accepted"`
}

// Вложенные объекты, как и сама команда, допускают только обязательные
// поля в точном регистре и без повторов, включая ключи с JSON-экранированием.
func (c *Consent) UnmarshalJSON(data []byte) error {
	var value Consent
	fields := map[string]any{
		"travellerId": &value.TravellerID, "demoProfileId": &value.DemoProfileID,
		"policyVersion": &value.PolicyVersion, "authority": &value.Authority, "accepted": &value.Accepted,
	}
	invalid := errors.New("проверьте поля согласия")
	d := json.NewDecoder(bytes.NewReader(data))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return invalid
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil {
			return invalid
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || string(raw) == "null" || json.Unmarshal(raw, fields[name]) != nil {
			return invalid
		}
		delete(fields, name)
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || len(fields) != 0 {
		return invalid
	}
	*c = value
	return nil
}

type Passenger struct {
	PassengerID string `json:"passengerId"`
	DisplayName string `json:"displayName"`
	Category    string `json:"category"`
}

type ConsentRecord struct {
	PassengerID   string    `json:"passengerId"`
	TravellerID   string    `json:"travellerId"`
	DemoProfileID string    `json:"demoProfileId"`
	PolicyVersion uint64    `json:"policyVersion"`
	Purpose       string    `json:"purpose"`
	GrantedAt     time.Time `json:"grantedAt"`
	GrantedBy     string    `json:"grantedBy"`
	Authority     string    `json:"authority"`
}

var (
	passportFormat = regexp.MustCompile(`^[0-9]{4} [0-9]{6}$`)
	phoneFormat    = regexp.MustCompile(`^\+7[0-9]{10}$`)
)

// Только исключительные диапазоны РФ. Общие коды требуют дополнительных
// сведений об операторе, которых в тестовых профилях нет.
// https://www.itu.int/dms_pub/itu-t/opb/sp/T-SP-OB.1341-2026-OAS-PDF-E.pdf#page=7
func russianPhone(phone string) bool {
	if !phoneFormat.MatchString(phone) {
		return false
	}
	code, _ := strconv.Atoi(phone[2:5])
	for _, r := range [][2]int{
		{200, 599}, {810, 818}, {820, 821}, {831, 831}, {833, 836}, {840, 848}, {850, 851},
		{855, 857}, {860, 863}, {865, 867}, {869, 869}, {871, 873}, {877, 880}, {900, 999},
	} {
		if code >= r[0] && code <= r[1] {
			return true
		}
	}
	return false
}

// Только синтетические данные. Один и тот же демонабор воспроизводится
// независимо внутри каждого аккаунта. У первой записи есть право на личное
// согласие, у второй и третьей подтверждены полномочия представителя.
type credentials struct {
	number, phone, authority string
}

var demoCredentials = map[string]credentials{
	"profile-1": {"0000 000001", "+79000000000", "self"},
	"profile-2": {"0000 000002", "+72000000002", "representative"},
	"profile-3": {"0000 000003", "+72000000003", "representative"},
	"profile-4": {"", "+72000000004", "representative"},
	"profile-5": {"0000 000005", "+77000000005", "representative"},
}

// ValidateConsents принимает актуальные пары путешественник-профиль,
// прочитанные под блокировкой для владельца заказа.
func ValidateConsents(owner string, travellers map[string]string, slots []model.Slot, consents []Consent, now time.Time) ([]Passenger, []ConsentRecord, error) {
	if owner == "" || now.IsZero() || len(slots) == 0 {
		return nil, nil, model.ErrInvalidState
	}
	if len(consents) != len(slots) {
		return nil, nil, service.ValidationError{"consents": "Получите отдельное согласие для каждого пассажира."}
	}
	byCategory := map[string][]string{}
	ids := map[string]bool{}
	for _, slot := range slots {
		if slot.ID == "" || ids[slot.ID] {
			return nil, nil, model.ErrInvalidState
		}
		ids[slot.ID] = true
		category := "adult"
		if slot.Child {
			category = "child"
		}
		byCategory[category] = append(byCategory[category], slot.ID)
	}
	var passengers []Passenger
	var records []ConsentRecord
	seen := map[string]bool{}
	for i, c := range consents {
		invalid := func(field, message string) error {
			return service.ValidationError{fmt.Sprintf("consents[%d].%s", i, field): message}
		}
		p, err := service.DemoProfile(c.DemoProfileID)
		data := demoCredentials[c.DemoProfileID]
		switch {
		case c.TravellerID == "" || c.DemoProfileID == "":
			return nil, nil, invalid("travellerId", "Выберите путешественника из списка.")
		case travellers[c.TravellerID] != c.DemoProfileID:
			return nil, nil, model.ErrRevisionConflict
		case err != nil || seen[c.DemoProfileID]:
			return nil, nil, invalid("demoProfileId", "Выберите уникальный тестовый профиль.")
		case len(byCategory[p.Category]) == 0:
			return nil, nil, invalid("demoProfileId", "Проверьте число взрослых и детей в группе.")
		case p.Document != "ru_internal_passport" || !passportFormat.MatchString(data.number):
			return nil, nil, invalid("demoProfileId", "Нужен тестовый внутренний паспорт РФ.")
		case p.Phone != "ru" || !russianPhone(data.phone):
			return nil, nil, invalid("demoProfileId", "Нужен тестовый номер из российского диапазона.")
		case !c.Accepted:
			return nil, nil, invalid("accepted", "Для оформления нужно согласие пассажира.")
		case c.PolicyVersion != service.PolicyVersion:
			return nil, nil, invalid("policyVersion", "Получите согласие на действующие условия.")
		case c.Authority == "" || c.Authority != data.authority:
			return nil, nil, invalid("authority", "Полномочия на согласие не подтверждены.")
		}
		seen[c.DemoProfileID] = true
		id := byCategory[p.Category][0]
		byCategory[p.Category] = byCategory[p.Category][1:]
		passengers = append(passengers, Passenger{id, p.Name, p.Category})
		records = append(records, ConsentRecord{
			PassengerID: id, TravellerID: c.TravellerID, DemoProfileID: c.DemoProfileID,
			PolicyVersion: c.PolicyVersion, Purpose: service.PolicyPurpose, GrantedAt: now.UTC(),
			GrantedBy: owner, Authority: c.Authority,
		})
	}
	return passengers, records, nil
}

// Contact возвращает только проверенный демономер самого покупателя.
func (s Snapshot) Contact(owner string) string {
	for _, c := range s.Consents {
		if c.GrantedBy == owner && c.Authority == "self" && !c.GrantedAt.IsZero() && demoCredentials[c.DemoProfileID].authority == "self" {
			phone := demoCredentials[c.DemoProfileID].phone
			if strings.HasPrefix(phone, "+79") && russianPhone(phone) {
				return phone
			}
		}
	}
	return ""
}

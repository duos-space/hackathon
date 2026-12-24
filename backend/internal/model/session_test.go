package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDecodeStateNestedFields(t *testing.T) {
	offers, err := json.Marshal(State{Stage: "offers", Selection: &Selection{
		Search:    Search{ExcludedCityIDs: []string{}, VisitedCityIDs: []string{}},
		Envelopes: []Envelope{{ID: "a", CatalogOfferID: "b"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	trip := `{"stage":"travelling","position":1,"routeId":"rail","results":{"P1":{"result":"correct","attempts":1}}}`
	for _, valid := range []string{string(offers), trip} {
		if _, err := DecodeState([]byte(valid)); err != nil {
			t.Fatal("отклонены корректные поля снимка")
		}
	}
	for _, tc := range []struct{ data, field, replacement string }{
		{string(offers), `"search":`, `"Search":`},
		{string(offers), `"search":`, `"offerCount":null,"search":`},
		{string(offers), `"search":`, `"OfferCount":1,"search":`},
		{string(offers), `"id":"a"`, `"trip":null,"id":"a"`},
		{string(offers), `"children":0`, `"Children":1,"children":0`},
		{string(offers), `"children":0`, `"children":null`},
		{string(offers), `"children":0,`, ""},
		{string(offers), `"id":"a"`, `"ID":"c","id":"a"`},
		{trip, `"attempts":1`, `"Attempts":1`},
		{trip, `"result":"correct"`, `"result":"correct","Result":"incorrect"`},
		{trip, `"attempts":1`, `"attempts":null`},
	} {
		damaged := strings.Replace(tc.data, tc.field, tc.replacement, 1)
		if _, err := DecodeState([]byte(damaged)); err != ErrInvalidState {
			t.Errorf("не отклонена подмена поля %s", tc.field)
		}
	}
}

func TestDecodeStateAtRevision(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name      string
		revisions []uint64
		valid     bool
	}{
		{"legacy", nil, true}, {"partial", []uint64{7}, true}, {"answers", []uint64{5, 8}, true},
		{"future", []uint64{7, 10}, false}, {"duplicate", []uint64{7, 7}, false}, {"backwards", []uint64{8, 7}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := State{Stage: "travelling", RouteID: "rail", Position: 2}
			for _, revision := range tc.revisions {
				s.Steps = append(s.Steps, Step{Revision: revision, OccurredAt: now})
			}
			raw, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeStateAtRevision(raw, 9); (err == nil) != tc.valid {
				t.Fatalf("ревизии %v, ошибка %v", tc.revisions, err)
			}
		})
	}
}

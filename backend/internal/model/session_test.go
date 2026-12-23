package model

import (
	"encoding/json"
	"strings"
	"testing"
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

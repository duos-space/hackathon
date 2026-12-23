package handler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestSubscription(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/api/fixtures/mvp/subscribe.json")
	if err != nil {
		t.Fatal(err)
	}
	if sub, err := subscribe(raw); err != nil || sub.TripID != "trip-01" || sub.After != 0 {
		t.Fatal("отказ в подписке по контракту")
	}
	for _, bad := range []string{
		`{"type":"subscribe","tripId":"x"}`,
		`{"type":"subscribe","tripId":"x","after":null}`,
		`{"type":"subscribe","tripId":"x","after":1,"after":0}`,
		`{"type":"subscribe","tripId":"x","after":1,"owner":"y"}`,
		`{"type":"subscribe","tripId":"","after":1}`,
		`{"type":"subscribe","tripId":"x","after":-1}`,
		`{"type":"subscribe","tripId":"x","after":6}`,
		`{"type":"subscribe","tripId":"x","after":0}{}`,
		`{"type":"position","tripId":"x","after":1}`,
	} {
		if _, err := subscribe([]byte(bad)); err == nil {
			t.Errorf("принято %s", bad)
		}
	}
}

type recordedTrip struct{ model.Session }

func (r recordedTrip) Authenticate(context.Context, [32]byte) error { return nil }
func (r recordedTrip) Load(context.Context, [32]byte, string) (model.Session, time.Time, error) {
	return r.Session, time.Now(), nil
}

func TestPositionHistory(t *testing.T) {
	d, assets := testdata.Fixture(t)
	c, err := catalog.Load(testdata.Files(t, d), assets)
	if err != nil {
		t.Fatal(err)
	}
	var raw model.Step
	if json.Unmarshal([]byte(`{"revision":8,"occurredAt":"2026-12-24T08:01:00+03:00"}`), &raw) != nil {
		t.Fatal("время события")
	}
	trip := recordedTrip{model.Session{Revision: 9, CatalogVersion: c.CurrentVersion(), State: model.State{Stage: "travelling", RouteID: d.Routes[0].ID, Position: 2, Steps: []model.Step{raw}}}}
	p := Positions{Store: trip, Game: service.Adventure{Catalog: c}}
	next := func(after int) (*position, error) {
		return p.next(t.Context(), [32]byte{}, subscription{"trip-01", after})
	}
	for _, after := range []int{0, 3} {
		if _, err := next(after); !errors.Is(err, model.ErrActionUnavailable) {
			t.Fatal("нужна повторная сверка")
		}
	}
	if v, err := next(1); err != nil || v.Sequence != 2 || v.Step != raw || v.PointID != d.Routes[0].Points[1].PointID {
		t.Fatal("потеря события после обновления")
	}
	if v, err := next(2); err != nil || v != nil {
		t.Fatal("повтор уже подтвержденного события")
	}
	for _, bad := range []string{
		`{"stage":"travelling","position":1,"steps":[{}]}`,
		`{"stage":"travelling","position":0,"steps":[{"revision":1,"occurredAt":"2026-12-24T08:01:00Z"}]}`,
	} {
		if _, err := model.DecodeState([]byte(bad)); err == nil {
			t.Fatal("поврежденный журнал принят")
		}
	}
}

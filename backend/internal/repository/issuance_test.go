package repository

import (
	"context"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestRetryDeadline(t *testing.T) {
	now := time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		attempt, elapsed, deadline int
		want                       bool
	}{
		{1, 0, 55, true}, {1, 0, 56, true}, {1, 0, 57, false},
		{1, 1, 56, true}, {1, 1, 57, false}, {1, 2, 57, true},
		{4, 5, 34, true}, {4, 5, 35, false}, {5, 10, 21, true}, {5, 10, 22, false},
	} {
		j := issueJob{attempt: tc.attempt, runAt: now.Add(time.Second << (tc.attempt - 1)), deadline: now.Add(time.Duration(tc.deadline) * time.Second)}
		if got := j.urgent(now.Add(time.Duration(tc.elapsed) * time.Second)); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestIssueDeadline(t *testing.T) {
	msk := time.FixedZone("MSK", 3*60*60)
	departure := time.Date(2026, 12, 24, 8, 0, 0, 0, msk)
	for _, hour := range []int{14, 17} {
		now := time.Date(2026, 12, 24, hour, 0, 0, 0, msk)
		trip := model.Trip{ExpiresAt: now.Add(15 * time.Minute), Segments: []model.Segment{{Departure: departure}}}
		for _, tc := range []struct{ schedule, want time.Time }{
			{departure.Add(-20 * time.Minute), trip.ExpiresAt},
			{departure.Add(-time.Minute), now.Add(time.Minute)},
			{departure, now},
			{now, departure},
		} {
			if got := issueDeadline(trip, now, tc.schedule); !got.Equal(tc.want) {
				t.Errorf("показ %s, время расписания %s: срок %s вместо %s", now, tc.schedule, got, tc.want)
			}
		}
	}
}

func TestRecoverFirstAttempt(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		phase   string
		seconds int
		want    string
	}{
		{"ready", 0, "check"}, {"ready", 30, "first"},
		// Прерванная попытка и пять повторов занимают 6*5 + 31 секунду.
		{"running", 30, "check"}, {"running", 61, "check"}, {"running", 62, "retry"},
	} {
		j := issueJob{phase: tc.phase, deadline: now.Add(time.Duration(tc.seconds) * time.Second)}
		if got := j.mode(now); got != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}

type deadlineIssuer struct{ deadline time.Time }

func (s *deadlineIssuer) IssueService(ctx context.Context, _ model.Trip, _, _, _, _, _ string) (string, error) {
	s.deadline, _ = ctx.Deadline()
	return "", ctx.Err()
}

func TestContactDeadline(t *testing.T) {
	supplier := &deadlineIssuer{}
	q := Issuance{Supplier: supplier}
	j := issueJob{deadline: time.Now().Add(time.Second), snapshot: &checkout.Snapshot{}}
	for _, mode := range []string{"first", "retry", "clarify"} {
		q.contact(t.Context(), j, mode, "remind")
		if !supplier.deadline.Equal(j.deadline) {
			t.Errorf("%s: срок запроса %s, срок выписки %s", mode, supplier.deadline, j.deadline)
		}
	}
	j.deadline = time.Now().Add(-time.Second)
	q.contact(t.Context(), j, "check", "")
	if !supplier.deadline.After(time.Now()) {
		t.Fatal("проверка прежней операции недоступна после срока выписки")
	}
}

type consumedIssuer struct{ number string }

func (s consumedIssuer) IssueService(context.Context, model.Trip, string, string, string, string, string) (string, error) {
	return "", &inventory.FullUse{Number: s.number}
}

func TestContactAfterFullUse(t *testing.T) {
	for _, tc := range []struct {
		id, number, result string
		used               int
	}{{"ticket-slot-1", "ticket-1", "confirmed", 2}, {"hotel", "voucher-1", "confirmed", 0}, {"hotel", "", "unknown", 0}} {
		j := issueJob{service: tc.id, snapshot: &checkout.Snapshot{Trip: model.Trip{Segments: make([]model.Segment, 2)}}}
		q := Issuance{Supplier: consumedIssuer{tc.number}}
		ticket, result := q.contact(t.Context(), j, "check", "")
		if result != tc.result || ticket.number != tc.number || ticket.consumed != (tc.result == "confirmed") || ticket.used != tc.used {
			t.Errorf("сверка %s: %+v, %s", tc.id, ticket, result)
		}
	}
}

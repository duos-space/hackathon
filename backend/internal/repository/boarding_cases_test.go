package repository

import (
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestBoardingCaseDeadline(t *testing.T) {
	out := time.Date(2026, 12, 24, 8, 0, 0, 0, time.FixedZone("MSK", 3*3600))
	back := out.Add(2 * 24 * time.Hour)
	release := out.Add(-40 * time.Minute)
	for _, tc := range []struct {
		name, access, verification string
		now, want                  time.Time
		used, immediate            bool
	}{
		{"unknown", "early", "unknown", out.Add(-time.Hour), release, false, false},
		{"invalid", "early", "invalid", release.Add(-time.Second), release, false, false},
		{"at release", "early", "unknown", release, release.Add(time.Microsecond), false, true},
		{"after release", "early", "invalid", out.Add(-time.Minute), out.Add(-time.Minute + time.Microsecond), false, true},
		{"used outbound", "early", "unknown", out, back.Add(-40 * time.Minute), true, false},
		{"used before scheduled departure", "early", "unknown", out.Add(-5 * time.Minute), back.Add(-40 * time.Minute), true, false},
		{"hotel only", "early", "valid", release, out, false, false},
		{"ordinary", "boarding", "unknown", release, out, false, false},
		{"legacy early", "", "unknown", out.Add(-time.Hour), release, false, false},
		{"no safe deadline", "immediate", "invalid", release, release.Add(time.Microsecond), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trip := model.Trip{Access: tc.access, EarlyDisclosure: tc.access != "boarding",
				Segments: []model.Segment{{Departure: out}, {Departure: back}}}
			check := checkout.Inspection{CheckedAt: tc.now, FailedService: "hotel", Services: map[string]checkout.Check{
				"hotel":         {Status: "booked", Verification: "invalid"},
				"ticket-slot-1": {Status: "issued", Verification: tc.verification, UsedSegments: []bool{tc.used, false}},
				"ticket-slot-2": {Status: "cancelled", Verification: "pending"},
			}}
			for _, offset := range []time.Duration{-72 * time.Hour, 0, 72 * time.Hour} {
				got, immediate := boardingDeadline(trip, check, tc.now.Add(offset))
				want := tc.want.Add(offset)
				if !got.Equal(want) || got.Location() != time.UTC || immediate != tc.immediate {
					t.Fatalf("срок %s, немедленно %t, ожидался %s, немедленно %t", got, immediate, want, tc.immediate)
				}
			}
		})
	}
}

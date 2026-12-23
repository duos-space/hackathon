package inventory

import (
	"encoding/json"
	"testing"
	"time"
)

func TestIssuedServices(t *testing.T) {
	for _, route := range []string{"rail-south", "rail-north", "rail-east"} {
		trip, b := demoReservation(t, route)
		trip.ExpiresAt = b.ExpiresAt
		now := b.ExpiresAt.Add(time.Hour)
		for i := range b.Services {
			s := &b.Services[i]
			s.Number = TicketNumber(route, b.ID, s.ID, 1)
			s.Status = "issued"
			kind := "receipt"
			if s.ID == "hotel" {
				s.Status = "booked"
				kind = "voucher"
			}
			for k := range s.Segments {
				s.Segments[k].Status = "issued"
			}
			data, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			s.Documents = []ServiceDocument{{s.Number + "-" + kind, kind, 1, "ДЕМО\n" + string(data)}}
			if s.Access == "boarding" {
				s.Documents = append(s.Documents, ServiceDocument{s.Number + "-admission", "admission", 1, "ДЕМО. Допуск " + s.Number})
			}
		}
		b.Services[0].Segments[0].BoardingAt = &now
		b.Services[0].Segments[0].Status = "used"
		if valid := b.VerifiedServices(trip, b.ID, now); len(valid) != 3 {
			t.Fatalf("%s: подтверждено %d услуг", route, len(valid))
		}
		data, _ := json.Marshal(b)
		for name, change := range map[string]func(*ReservedService){
			"seat":      func(s *ReservedService) { s.Segments[0].Seat = "чужое место" },
			"passenger": func(s *ReservedService) { s.Passenger = "a2" },
			"carrier":   func(s *ReservedService) { s.Carrier = "другой" },
			"number":    func(s *ReservedService) { s.Number += "-v2" },
			"file":      func(s *ReservedService) { s.Documents[0].Content = "" },
			"version":   func(s *ReservedService) { s.Documents[0].Version++ },
			"return":    func(s *ReservedService) { s.Segments[1].Status = "cancelled" },
			"time":      func(s *ReservedService) { s.Segments[1].Departure = s.Segments[1].Departure.Add(time.Minute) },
			"missing":   func(s *ReservedService) { s.Segments = s.Segments[:1] },
			"status":    func(s *ReservedService) { s.Status = "refunded" },
		} {
			var bad Booking
			if err := json.Unmarshal(data, &bad); err != nil {
				t.Fatal(err)
			}
			change(&bad.Services[0])
			if _, ok := bad.VerifiedServices(trip, b.ID, now)["ticket-slot-1"]; ok {
				t.Fatal(route, name)
			}
		}
		b.Services[2].Nights[1].Date = "2027-01-01"
		if _, ok := b.VerifiedServices(trip, b.ID, now)["hotel"]; ok {
			t.Fatal("дата брони")
		}
	}
}

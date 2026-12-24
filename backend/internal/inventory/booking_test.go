package inventory

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func demoReservation(t *testing.T, route string) (model.Trip, Booking) {
	t.Helper()
	options, _ := Demo(t.Context(), route)
	o := options[0]
	// Для проверок клиентского протокола поезд еще не отправился.
	years := time.Now().Year() + 1 - o.Segments[0].Departure.Year()
	for i := range o.Segments {
		o.Segments[i].Departure = o.Segments[i].Departure.AddDate(years, 0, 0)
		o.Segments[i].Arrival = o.Segments[i].Arrival.AddDate(years, 0, 0)
	}
	for i := range o.Nights {
		date, err := time.Parse(time.DateOnly, o.Nights[i].Date)
		if err != nil {
			t.Fatal(err)
		}
		o.Nights[i].Date = date.AddDate(years, 0, 0).Format(time.DateOnly)
	}
	trip := model.Trip{RouteID: route, SupplierVersion: o.Version, Access: o.Access, EarlyDisclosure: o.Access != "boarding", Hotel: "Демо-отель", Room: "101", Slots: []model.Slot{{ID: "slot-1"}, {ID: "slot-3", Child: true}}}
	b := Booking{ID: "hold-1", RouteID: route, Demo: true, Version: o.Version, ExpiresAt: time.Now().UTC().Add(time.Minute)}
	ids := []string{"a1", "a3"}
	for i, id := range ids {
		ticket := ReservedService{ID: "ticket-" + id, Price: []*int64{o.Adult, o.Child}[i], Passenger: id, Status: "reserved", Carrier: "Демо-перевозчик", Access: o.Access}
		for _, l := range o.Segments {
			if i == 0 {
				trip.Segments = append(trip.Segments, model.Segment{ID: l.ID, Kind: l.Kind, Number: l.Number, From: l.From, To: l.To, Departure: l.Departure, Arrival: l.Arrival, Seats: map[string]string{"slot-1": "1", "slot-3": "3"}})
			}
			l.Kind = ""
			ticket.Segments = append(ticket.Segments, ReservedSegment{Leg: l, Seat: id[1:], Status: "reserved"})
		}
		if o.Access == "early" {
			required := o.Segments[0].Departure.Add(-30 * time.Minute)
			ticket.RequiredAt = &required
		}
		b.Services = append(b.Services, ticket)
	}
	var total int64
	room := ReservedService{ID: "hotel", Guests: ids, Status: "reserved", Property: trip.Hotel, Access: "voucher", Price: &total}
	rate := o.NightRates[1].Price
	for _, n := range o.Nights {
		trip.Nights = append(trip.Nights, model.Night{Date: n.Date, RateKopecks: *rate})
		room.Nights = append(room.Nights, ReservedNight{Date: n.Date, Price: rate, Room: trip.Room})
		total += *rate
	}
	b.Services = append(b.Services, room)
	var err error
	trip.Quote, err = trip.CalculateQuote(2, map[string]int64{"ticket-slot-1": *o.Adult, "ticket-slot-3": *o.Child}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return trip, b
}

func TestValidateBooking(t *testing.T) {
	for _, route := range []string{"rail-north", "rail-south", "rail-east"} {
		trip, b := demoReservation(t, route)
		if err := b.Validate(trip, b.ExpiresAt.Add(-time.Nanosecond)); err != nil {
			t.Fatal(route, err)
		}
		if err := b.Validate(trip, b.ExpiresAt); err != model.ErrQuoteChanged {
			t.Fatal("разрешена просроченная бронь", err)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*Booking)
		want   error
	}{
		{"version", func(b *Booking) { b.Version++ }, model.ErrQuoteChanged},
		{"missing", func(b *Booking) { b.Services = b.Services[:2] }, ErrUnavailable},
		{"duplicate", func(b *Booking) { b.Services[0] = b.Services[1] }, ErrUnavailable},
		{"unknown", func(b *Booking) { b.Services[0].Status = "unknown" }, ErrUnavailable},
		{"cancelled", func(b *Booking) { b.Services[1].Segments[1].Status = "cancelled" }, model.ErrQuoteChanged},
		{"price", func(b *Booking) { *b.Services[1].Price++ }, model.ErrQuoteChanged},
		{"seat", func(b *Booking) { b.Services[1].Segments[1].Seat = "2" }, model.ErrQuoteChanged},
		{"schedule", func(b *Booking) { l := &b.Services[0].Segments[1]; l.Arrival = l.Arrival.UTC() }, model.ErrQuoteChanged},
		{"access", func(b *Booking) { b.Services[0].RequiredAt = nil }, ErrUnavailable},
		{"changed access time", func(b *Booking) { v := b.Services[0].RequiredAt.Add(time.Minute); b.Services[0].RequiredAt = &v }, model.ErrQuoteChanged},
		{"missing guests", func(b *Booking) { b.Services[2].Guests = nil }, ErrUnavailable},
		{"incomplete guests", func(b *Booking) { b.Services[2].Guests = []string{"a1"} }, ErrUnavailable},
		{"empty guest", func(b *Booking) { b.Services[2].Guests[1] = "" }, ErrUnavailable},
		{"guest", func(b *Booking) { b.Services[2].Guests[1] = "a2" }, model.ErrQuoteChanged},
		{"room", func(b *Booking) { b.Services[2].Nights[1].Room = "102" }, model.ErrQuoteChanged},
		{"night", func(b *Booking) { b.Services[2].Nights[0].Price = nil }, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trip, b := demoReservation(t, "rail-north")
			tc.change(&b)
			if err := b.Validate(trip, time.Now()); err != tc.want {
				t.Fatalf("получено %v, ожидалось %v", err, tc.want)
			}
		})
	}
}

func TestReleaseAfterLostReply(t *testing.T) {
	trip, b := demoReservation(t, "rail-south")
	token := strings.Repeat("x", 32)
	keys := map[string]string{}
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/v1/routes/rail-south/operations/") {
			t.Error("неверная авторизация или путь")
			w.WriteHeader(403)
			return
		}
		key := path.Base(r.URL.Path)
		if r.Method == http.MethodGet {
			if key == "missing" {
				w.WriteHeader(404)
				w.Write([]byte(`{"code":"not_found"}`))
				return
			}
			json.NewEncoder(w).Encode(b)
			return
		}
		var c bookingCommand
		if json.NewDecoder(r.Body).Decode(&c) != nil {
			t.Error("неверный JSON")
			return
		}
		switch c.Action {
		case "reserve":
			if key != b.ID || !slices.Equal(c.Passengers, []string{"a1", "a3"}) || c.Version != b.Version || !c.Hotel {
				t.Error("неверный состав заказа")
			}
			panic(http.ErrAbortHandler)
		case "cancel":
			if c.BookingID != b.ID || !supplierID.MatchString(key) || keys[key] != "" {
				t.Error("неверный ключ отмены")
			}
			keys[key] = c.ServiceID
			for i, s := range b.Services {
				if s.ID == c.ServiceID {
					b.Services[i].Status = "cancelled"
				}
			}
			panic(http.ErrAbortHandler)
		default:
			t.Error("неизвестная команда")
		}
	}))
	defer server.Close()
	client, err := NewReservations(server.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Reserve(t.Context(), b.ID, trip); err != ErrUnavailable {
		t.Fatal("потеря ответа", err)
	}
	found, err := client.Lookup(t.Context(), trip.RouteID, b.ID)
	if err != nil || found.Validate(trip, time.Now()) != nil {
		t.Fatal("сверка", err)
	}
	for _, key := range []string{b.ID, b.ID, "missing"} {
		if err := client.Release(t.Context(), trip.RouteID, key, trip.Slots); err != nil {
			t.Fatal("отмена", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 3 {
		t.Fatal("не все услуги отменены ровно один раз")
	}
}

func TestReservationsWithoutSupplier(t *testing.T) {
	c, err := NewReservations("", "")
	if err != nil {
		t.Fatal(err)
	}
	trip, b := demoReservation(t, "rail-east")
	if _, err := c.Reserve(t.Context(), b.ID, trip); err != ErrUnavailable {
		t.Fatal("оплата без поставщика", err)
	}
}

func TestReleaseRequiresAllServices(t *testing.T) {
	for _, tc := range []struct {
		name        string
		first, last []ReservedService
		cancel      string
	}{
		{"partial cancellation", []ReservedService{{ID: "ticket-a1", Status: "cancelled"}}, nil, ""},
		{"partial reservation", []ReservedService{{ID: "ticket-a3", Status: "reserved"}}, []ReservedService{{ID: "ticket-a3", Status: "cancelled"}}, "ticket-a3"},
		{"duplicate", []ReservedService{{ID: "ticket-a1", Status: "cancelled"}, {ID: "hotel", Status: "expired"}, {ID: "hotel", Status: "expired"}}, nil, ""},
		{"other passenger", []ReservedService{{ID: "ticket-a1", Status: "cancelled"}, {ID: "ticket-a2", Status: "reserved"}, {ID: "hotel", Status: "expired"}}, nil, ""},
		{"incomplete verification", []ReservedService{{ID: "ticket-a1", Status: "expired"}, {ID: "ticket-a3", Status: "cancelled"}, {ID: "hotel", Status: "reserved"}}, []ReservedService{{ID: "hotel", Status: "cancelled"}}, "hotel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trip, b := demoReservation(t, "rail-south")
			var mu sync.Mutex
			services := tc.first
			var cancelled []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == http.MethodPost {
					var cmd bookingCommand
					if json.NewDecoder(r.Body).Decode(&cmd) != nil || cmd.Action != "cancel" || cmd.BookingID != b.ID {
						t.Error("неверная отмена")
					}
					cancelled = append(cancelled, cmd.ServiceID)
					services = tc.last
				}
				reply := b
				reply.Services = services
				json.NewEncoder(w).Encode(reply)
			}))
			defer server.Close()
			client, err := NewReservations(server.URL, strings.Repeat("x", 32))
			if err != nil {
				t.Fatal(err)
			}
			if err := client.Release(t.Context(), trip.RouteID, b.ID, trip.Slots); err != ErrUnavailable {
				t.Fatalf("ожидалась повторная сверка, получено %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.cancel == "" && len(cancelled) != 0 || tc.cancel != "" && !slices.Equal(cancelled, []string{tc.cancel}) {
				t.Errorf("ошибочный состав отмены %v", cancelled)
			}
		})
	}
}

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

	"github.com/duos-space/hackathon/backend/internal/model"
)

func issueReply(b Booking, index int) {
	s := &b.Services[index]
	s.Number = "DEMO-" + b.RouteID + "-" + b.ID + "-" + s.ID
	kind := "receipt"
	s.Status = "issued"
	for i := range s.Segments {
		s.Segments[i].Status = s.Status
	}
	if s.ID == "hotel" {
		s.Status, kind = "booked", "voucher"
	}
	raw, _ := json.Marshal(s)
	s.Documents = []ServiceDocument{{s.Number + "-" + kind, kind, 1, "ДЕМО\n" + string(raw)}}
	if s.Access == "boarding" {
		s.Documents = append(s.Documents, ServiceDocument{s.Number + "-admission", "admission", 1, "ДЕМО. Допуск " + s.Number})
	}
}

func TestIssueService(t *testing.T) {
	for _, tc := range []struct {
		name, mode, scenario string
		want                 []string
		err                  error
	}{
		{"retry", "retry", "", []string{"issue", "hold-1", "remind", "issue"}, nil},
		{"lost reply", "retry", "already", []string{"issue"}, nil},
		{"issued by manager", "retry", "manual", []string{"issue", "hold-1"}, nil},
		{"manual reminder", "clarify", "", []string{"issue", "hold-1", "remind"}, ErrNotIssued},
		{"manual verification", "check", "", []string{"issue", "hold-1"}, ErrNotIssued},
		{"missing status", "retry", "unknown", []string{"issue"}, ErrUnavailable},
		{"different booking", "retry", "foreign", []string{"issue"}, ErrUnavailable},
		{"invalid document", "retry", "invalid", []string{"issue"}, ErrUnavailable},
		{"cancelled", "retry", "cancelled", []string{"issue", "hold-1"}, ErrUnavailable},
		{"different passenger", "retry", "passenger", []string{"issue", "hold-1"}, ErrUnavailable},
		{"refused reminder", "retry", "refuse", []string{"issue", "hold-1", "remind"}, ErrNotIssued},
		{"changed before issue", "first", "changed", []string{"issue"}, model.ErrQuoteChanged},
		{"first refused", "first", "refuse", []string{"issue"}, ErrNotIssued},
		{"first", "first", "", []string{"issue"}, nil},
		{"unknown mode", "other", "", nil, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trip, b := demoReservation(t, "rail-south")
			trip.ExpiresAt = b.ExpiresAt
			token := strings.Repeat("x", 32)
			var calls []string
			var mu sync.Mutex
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				k := path.Base(r.URL.Path)
				calls = append(calls, k)
				if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != "/v1/routes/rail-south/operations/"+k {
					t.Error("путь или авторизация")
				}
				if r.Method == http.MethodGet && k == "issue" {
					switch tc.scenario {
					case "already":
						issueReply(b, 1)
					case "unknown":
						w.WriteHeader(503)
						return
					case "foreign":
						b.ID = "other"
						issueReply(b, 1)
					case "invalid":
						issueReply(b, 1)
						b.Services[1].Documents[0].Content = "ДЕМО\n{}"
					default:
						w.WriteHeader(404)
						w.Write([]byte(`{"code":"not_found"}`))
						return
					}
				} else if r.Method == http.MethodGet && k == "hold-1" {
					switch tc.scenario {
					case "manual":
						issueReply(b, 1)
					case "cancelled":
						b.Services[1].Status = "cancelled"
					case "passenger":
						b.Services[1].Passenger = "a2"
					}
				} else if r.Method == http.MethodPost && (k == "issue" || k == "remind") {
					var cmd bookingCommand
					if json.NewDecoder(r.Body).Decode(&cmd) != nil || cmd.Action != k || cmd.BookingID != b.ID || cmd.ServiceID != "ticket-a3" {
						t.Error("команда поставщику")
					}
					if tc.scenario == "changed" {
						w.WriteHeader(http.StatusConflict)
						w.Write([]byte(`{"code":"quote_changed"}`))
						return
					}
					if tc.scenario == "refuse" {
						w.WriteHeader(503)
						w.Write([]byte(`{"code":"refused"}`))
						return
					}
					if k == "issue" {
						issueReply(b, 1)
					}
				} else {
					t.Error("лишний запрос")
				}
				json.NewEncoder(w).Encode(b)
			}))
			defer server.Close()
			c, err := NewReservations(server.URL, token)
			if err != nil {
				t.Fatal(err)
			}
			number, err := c.IssueService(t.Context(), trip, "hold-1", "ticket-slot-3", "issue", "remind", tc.mode)
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(calls, tc.want) || err != tc.err || err == nil && number != "DEMO-rail-south-hold-1-ticket-a3" || err != nil && number != "" {
				t.Fatalf("запросы %v, номер %q, ошибка %v", calls, number, err)
			}
		})
	}
}

func TestIssueHotel(t *testing.T) {
	trip, b := demoReservation(t, "rail-north")
	trip.ExpiresAt = b.ExpiresAt
	issueReply(b, 2)
	ref := issueRef{trip: trip, guests: []string{"a1", "a3"}, service: "hotel", remote: "hotel"}
	if number, err := ref.inspect(b); err != nil || number != "DEMO-rail-north-hold-1-hotel" {
		t.Fatal("бронь отеля", number, err)
	}
	b.Services[2].Nights[0].Room = "102"
	if _, err := ref.inspect(b); err != ErrUnavailable {
		t.Fatal("номер отеля изменился")
	}
}

func TestUnissuedRequiresCompleteBooking(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Booking)
		want   bool
	}{
		{"reserved", func(*Booking) {}, true},
		{"lost reply", func(b *Booking) { issueReply(*b, 1) }, false},
		{"missing service", func(b *Booking) { b.Services = b.Services[:2] }, false},
		{"duplicate segment", func(b *Booking) { b.Services[0].Segments[1] = b.Services[0].Segments[0] }, false},
		{"wrong passenger", func(b *Booking) { b.Services[0].Passenger = b.Services[1].Passenger }, false},
		{"missing hotel details", func(b *Booking) { b.Services[2].Nights, b.Services[2].Guests = nil, nil }, false},
		{"duplicate night", func(b *Booking) { b.Services[2].Nights[1] = b.Services[2].Nights[0] }, false},
		{"wrong guest", func(b *Booking) { b.Services[2].Guests[1] = "a1" }, false},
		{"inactive", func(b *Booking) {
			for i := range b.Services {
				s := &b.Services[i]
				s.Status = "expired"
				for j := range s.Segments {
					s.Segments[j].Status = s.Status
				}
			}
			b.Services[2].Status = "cancelled"
		}, true},
		{"missing segment", func(b *Booking) { b.Services[0].Segments = nil }, false},
		{"issued segment", func(b *Booking) { b.Services[0].Segments[0].Status = "issued" }, false},
		{"number", func(b *Booking) { b.Services[2].Number = "issued" }, false},
		{"another version", func(b *Booking) { b.Version++ }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trip, b := demoReservation(t, "rail-south")
			trip.ExpiresAt = b.ExpiresAt
			tc.change(&b)
			if b.Unissued(trip) != tc.want {
				t.Fatal("ошибка сверки перед возвратом")
			}
		})
	}
}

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
)

func issueReply(b Booking, index int) {
	s := &b.Services[index]
	s.Status = "issued"
	for i := range s.Segments {
		s.Segments[i].Status = s.Status
	}
	if s.ID == "hotel" {
		s.Status = "booked"
	}
	issueReplyDocuments(b, index, 1)
}

func issueReplyDocuments(b Booking, index, version int) {
	s := &b.Services[index]
	s.Number = TicketNumber(b.RouteID, b.ID, s.ID, version)
	s.Documents = nil
	kind := "receipt"
	if s.ID == "hotel" {
		kind = "voucher"
	}
	raw, _ := json.Marshal(s)
	s.Documents = []ServiceDocument{{s.Number + "-" + kind, kind, version, "ДЕМО\n" + string(raw)}}
	if s.Access == "boarding" {
		s.Documents = append(s.Documents, ServiceDocument{s.Number + "-admission", "admission", version, "ДЕМО. Допуск " + s.Number})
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
		{"lost reply after boarding", "retry", "boarding", []string{"issue"}, nil},
		{"lost reply after exchange", "retry", "exchange", []string{"issue"}, nil},
		{"exchange after partial use", "retry", "partial-exchange", []string{"issue"}, nil},
		{"mixed document versions", "retry", "mixed", []string{"issue"}, ErrUnavailable},
		{"partial retry", "retry", "partial", []string{"issue"}, nil},
		{"partial clarify", "clarify", "partial", []string{"issue"}, nil},
		{"partial check", "check", "partial", []string{"issue"}, nil},
		{"partial invalid document", "retry", "partial-invalid", []string{"issue"}, ErrUnavailable},
		{"reserved after boarding", "retry", "boarded-reservation", []string{"issue", "hold-1"}, ErrUnavailable},
		{"used without boarding", "retry", "missing-boarding", []string{"issue"}, ErrUnavailable},
		{"future boarding", "retry", "future-boarding", []string{"issue"}, ErrUnavailable},
		{"out of order use", "retry", "out-of-order", []string{"issue"}, ErrUnavailable},
		{"issued by manager", "retry", "manual", []string{"issue", "hold-1"}, nil},
		{"manual reminder", "clarify", "", []string{"issue", "hold-1", "remind"}, ErrNotIssued},
		{"manual verification", "check", "", []string{"issue", "hold-1"}, ErrNotIssued},
		{"missing status", "retry", "unknown", []string{"issue"}, ErrUnavailable},
		{"different booking", "retry", "foreign", []string{"issue"}, ErrUnavailable},
		{"invalid document", "retry", "invalid", []string{"issue"}, ErrUnavailable},
		{"cancelled", "retry", "cancelled", []string{"issue", "hold-1"}, ErrUnavailable},
		{"different passenger", "retry", "passenger", []string{"issue", "hold-1"}, ErrUnavailable},
		{"refused reminder", "retry", "refuse", []string{"issue", "hold-1", "remind"}, ErrNotIssued},
		{"recover issued on first attempt", "first", "recover", []string{"issue", "hold-1"}, nil},
		{"recover partial on first attempt", "first", "partial", []string{"issue", "hold-1"}, nil},
		{"reject invalid original on first attempt", "first", "invalid", []string{"issue", "hold-1"}, ErrUnavailable},
		{"changed before issue", "first", "changed", []string{"issue", "hold-1"}, ErrUnissuedReleased},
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
					case "exchange", "mixed":
						issueReply(b, 1)
						issueReplyDocuments(b, 1, 2)
						if tc.scenario == "mixed" {
							b.Services[1].Documents[1].Version = 1
						}
					case "partial", "partial-exchange", "partial-invalid", "out-of-order":
						issueReply(b, 1)
						segment := 0
						if tc.scenario == "out-of-order" {
							segment = 1
						}
						now := time.Now().UTC()
						b.Services[1].Segments[segment].BoardingAt = &now
						b.Services[1].Segments[segment].Status = "used"
						if tc.scenario == "partial-exchange" {
							issueReplyDocuments(b, 1, 2)
						}
						if tc.scenario == "partial-invalid" {
							b.Services[1].Documents[0].Content = "ДЕМО\n{}"
						}
					case "missing-boarding":
						issueReply(b, 1)
						b.Services[1].Segments[0].Status = "used"
					case "future-boarding":
						issueReply(b, 1)
						future := time.Now().UTC().Add(time.Hour)
						b.Services[1].Segments[0].BoardingAt = &future
					case "boarding":
						issueReply(b, 1)
						now := time.Now().UTC()
						b.Services[1].Segments[0].BoardingAt = &now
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
					case "boarded-reservation":
						now := time.Now().UTC()
						b.Services[1].Segments[0].BoardingAt = &now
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
						for i := range b.Services {
							s := &b.Services[i]
							s.Status = "cancelled"
							for j := range s.Segments {
								s.Segments[j].Status = s.Status
							}
						}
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
						switch tc.scenario {
						case "recover", "partial", "invalid":
							if tc.scenario == "partial" {
								now := time.Now().UTC()
								b.Services[1].Segments[0].BoardingAt = &now
								b.Services[1].Segments[0].Status = "used"
							}
							if tc.scenario == "invalid" {
								b.Services[1].Documents[0].Content = "ДЕМО\n{}"
							}
							panic(http.ErrAbortHandler)
						}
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
			wantNumber := "DEMO-rail-south-hold-1-ticket-a3"
			if tc.scenario == "exchange" || tc.scenario == "partial-exchange" {
				wantNumber += "-v2"
			}
			if tc.scenario == "partial" || tc.scenario == "partial-exchange" {
				partial, ok := err.(*PartialUse)
				if !ok || partial.Number != wantNumber || partial.Used != 1 || number != "" || !slices.Equal(calls, tc.want) {
					t.Fatalf("сверка частично использованного билета: %v, %q, %v", calls, number, err)
				}
				return
			}
			if !slices.Equal(calls, tc.want) || err != tc.err || err == nil && number != wantNumber || err != nil && number != "" {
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

func TestReconcileUnissuedBooking(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Booking)
		want   error
	}{
		{"released", func(*Booking) {}, ErrUnissuedReleased},
		{"duplicate segment", func(b *Booking) { b.Services[0].Segments[1] = b.Services[0].Segments[0] }, ErrUnavailable},
		{"wrong passenger", func(b *Booking) { b.Services[0].Passenger = b.Services[1].Passenger }, ErrUnavailable},
		{"missing hotel details", func(b *Booking) { b.Services[2].Nights, b.Services[2].Guests = nil, nil }, ErrUnavailable},
		{"duplicate night", func(b *Booking) { b.Services[2].Nights[1] = b.Services[2].Nights[0] }, ErrUnavailable},
		{"wrong guest", func(b *Booking) { b.Services[2].Guests[1] = "a1" }, ErrUnavailable},
		{"missing price", func(b *Booking) { b.Services[2].Price = nil }, ErrUnavailable},
		{"missing", func(b *Booking) { b.Services = b.Services[:2] }, ErrUnavailable},
		{"different revision", func(b *Booking) { b.Version++ }, ErrUnavailable},
		{"issued then cancelled", func(b *Booking) { b.Services[0].Number = "DEMO-1" }, ErrUnavailable},
		{"document remains", func(b *Booking) { b.Services[0].Documents = []ServiceDocument{{ID: "d"}} }, ErrUnavailable},
		{"still reserved", func(b *Booking) { b.Services[2].Status = "reserved" }, ErrUnavailable},
		{"expired", func(b *Booking) { b.Services[2].Status = "expired" }, ErrUnissuedReleased},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trip, b := demoReservation(t, "rail-south")
			trip.ExpiresAt = b.ExpiresAt
			for i := range b.Services {
				s := &b.Services[i]
				s.Status = "cancelled"
				for n := range s.Segments {
					s.Segments[n].Status = "cancelled"
				}
			}
			tc.change(&b)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && path.Base(r.URL.Path) == "lost" {
					panic(http.ErrAbortHandler)
				}
				if r.Method != "GET" {
					t.Error("повторная выписка при восстановлении")
				}
				if path.Base(r.URL.Path) == "issue" {
					w.WriteHeader(404)
					w.Write([]byte(`{"code":"not_found"}`))
					return
				}
				json.NewEncoder(w).Encode(b)
			}))
			defer server.Close()
			c, err := NewReservations(server.URL, strings.Repeat("x", 32))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.IssueService(t.Context(), trip, b.ID, "ticket-slot-3", "issue", "remind", "check"); err != tc.want {
				t.Fatalf("неверный результат сверки %v", err)
			}
			if _, err = c.IssueService(t.Context(), trip, b.ID, "ticket-slot-3", "lost", "remind", "first"); err != tc.want {
				t.Fatalf("неверный результат сверки после обрыва POST %v", err)
			}
		})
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

func TestRecoverFullyUsedService(t *testing.T) {
	for _, tc := range []struct {
		id    string
		index int
	}{{"ticket-slot-3", 1}, {"hotel", 2}} {
		t.Run(tc.id, func(t *testing.T) {
			trip, b := demoReservation(t, "rail-south")
			trip.ExpiresAt = b.ExpiresAt
			issueReply(b, tc.index)
			s := &b.Services[tc.index]
			s.Status = "used"
			now := time.Now().UTC()
			for i := range s.Segments {
				s.Segments[i].Status = "used"
				s.Segments[i].BoardingAt = &now
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || path.Base(r.URL.Path) != "issue" {
					t.Error("вместо сверки прежней выписки вызвана новая операция")
					http.Error(w, "", http.StatusBadRequest)
					return
				}
				json.NewEncoder(w).Encode(b)
			}))
			defer server.Close()
			c, err := NewReservations(server.URL, strings.Repeat("t", 32))
			if err != nil {
				t.Fatal(err)
			}
			number, err := c.IssueService(t.Context(), trip, b.ID, tc.id, "issue", "remind", "retry")
			full, ok := err.(*FullUse)
			if !ok || full.Number != s.Number || number != "" {
				t.Fatalf("сверка использованной услуги: %q, %v", number, err)
			}
			// Даже при подтвержденном использовании обязателен действительный оригинал.
			ref := issueRef{trip: trip, guests: []string{"a1", "a3"}, service: tc.id, remote: s.ID, slot: "slot-3"}
			invalid := b
			invalid.Services = slices.Clone(b.Services)
			invalid.Services[tc.index].Documents = nil
			if _, err := ref.inspect(invalid); err != ErrUnavailable {
				t.Fatalf("услуга без оригинала: %v", err)
			}
		})
	}
}

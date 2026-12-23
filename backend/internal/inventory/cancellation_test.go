package inventory

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestCancelServiceLateIssue(t *testing.T) {
	trip, b := demoReservation(t, "rail-south")
	trip.ExpiresAt = b.ExpiresAt.Truncate(time.Microsecond)
	var mu sync.Mutex
	var keys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		key := path.Base(r.URL.Path)
		if r.Method == http.MethodGet {
			if key != b.ID {
				t.Error("сверка по чужому ключу")
			}
			json.NewEncoder(w).Encode(b)
			return
		}
		var cmd bookingCommand
		if json.NewDecoder(r.Body).Decode(&cmd) != nil || cmd.Action != "cancelPaid" ||
			cmd.ServiceID != "ticket-a3" || cmd.BookingID != b.ID || cmd.Version != b.Version {
			t.Error("неверная адресная отмена")
		}
		keys = append(keys, key)
		// Первая попытка не прошла, но за это время завершилась выписка.
		status := "cancelled"
		if len(keys) == 1 {
			status = "issued"
			b.Services[1].Number = "DEMO"
		}
		b.Services[1].Status = status
		for i := range b.Services[1].Segments {
			b.Services[1].Segments[i].Status = status
		}
		panic(http.ErrAbortHandler)
	}))
	defer server.Close()
	client, err := NewReservations(server.URL, strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []error{ErrUnavailable, nil, nil} {
		if err := client.CancelService(t.Context(), trip, b.ID, "ticket-slot-3"); err != want {
			t.Fatalf("отмена после выписки %v, ожидалось %v", err, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 2 || keys[0] != keys[1] || keys[0] == b.ID {
		t.Fatal("ошибка повторной отмены", keys)
	}
}

func TestCancelServiceVerification(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		change       func(*Booking)
		want         error
	}{
		{"used hotel", "hotel", func(b *Booking) { b.Services[2].Status = "used" }, model.ErrActionUnavailable},
		{"used segment", "ticket-slot-1", func(b *Booking) {
			s := &b.Services[0]
			s.Number = "DEMO"
			s.Status = "issued"
			s.Segments[0].Status = "used"
			s.Segments[1].Status = "issued"
		}, model.ErrActionUnavailable},
		{"wrong passenger", "ticket-slot-2", func(*Booking) {}, model.ErrInvalidState},
		{"missing", "hotel", func(b *Booking) { b.Services = b.Services[:2] }, ErrUnavailable},
		{"duplicate", "hotel", func(b *Booking) { b.Services[0] = b.Services[2] }, ErrUnavailable},
		{"version", "hotel", func(b *Booking) { b.Version++ }, ErrUnavailable},
		{"expiry", "hotel", func(b *Booking) { b.ExpiresAt = b.ExpiresAt.Add(time.Second) }, ErrUnavailable},
		{"date", "hotel", func(b *Booking) { b.Services[2].Nights[0].Date = "" }, ErrUnavailable},
		{"departure", "ticket-slot-1", func(b *Booking) { b.Services[0].Segments[0].Departure = time.Time{} }, ErrUnavailable},
		{"inconsistent", "ticket-slot-1", func(b *Booking) { b.Services[0].Status = "cancelled" }, ErrUnavailable},
		{"unknown", "hotel", func(b *Booking) { b.Services[2].Status = "unknown" }, ErrUnavailable},
		{"expired", "hotel", func(b *Booking) { b.Services[2].Status = "expired"; b.Services = b.Services[2:] }, nil},
		{"cancelled with active voucher", "hotel", func(b *Booking) {
			issueReply(*b, 2)
			b.Services[2].Status = "cancelled"
		}, ErrUnavailable},
		{"expired with document", "hotel", func(b *Booking) {
			b.Services[2].Status = "expired"
			b.Services[2].Documents = []ServiceDocument{{ID: "voucher"}}
		}, ErrUnavailable},
		{"already cancelled", "hotel", func(b *Booking) { b.Services[2].Status = "cancelled" }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trip, b := demoReservation(t, "rail-south")
			trip.ExpiresAt = b.ExpiresAt
			tc.change(&b)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("неожиданная попытка отмены")
				}
				json.NewEncoder(w).Encode(b)
			}))
			defer server.Close()
			client, err := NewReservations(server.URL, strings.Repeat("x", 32))
			if err != nil {
				t.Fatal(err)
			}
			if err := client.CancelService(t.Context(), trip, b.ID, tc.target); !errors.Is(err, tc.want) {
				t.Fatalf("получено %v, ожидалось %v", err, tc.want)
			}
		})
	}
}

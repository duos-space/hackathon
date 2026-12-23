package inventory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"

	"github.com/duos-space/hackathon/backend/internal/model"
)

type Reservations struct {
	endpoint *url.URL
	token    string
	client   http.Client
}

// Локальный снимок поддерживает подбор, но не подтверждает резервы.
func NewReservations(address, token string) (*Reservations, error) {
	u, err := endpoint(address, token)
	if err != nil {
		return nil, err
	}
	return &Reservations{endpoint: u, token: token, client: supplierClient()}, nil
}

var (
	supplierID            = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
	errMissingReservation = errors.New("резерв не найден")
)

type bookingCommand struct {
	Action     string   `json:"action"`
	Version    uint64   `json:"version,omitempty"`
	Passengers []string `json:"passengers,omitempty"`
	Hotel      bool     `json:"hotel,omitempty"`
	BookingID  string   `json:"bookingId,omitempty"`
	ServiceID  string   `json:"serviceId,omitempty"`
}

func (c *Reservations) operation(ctx context.Context, route, key string, command *bookingCommand) (Booking, error) {
	want := key
	if command != nil && command.BookingID != "" {
		want = command.BookingID
	}
	return c.bookingOperation(ctx, route, key, want, command)
}

// У операции выписки ключ отличается от идентификатора исходной брони.
func (c *Reservations) bookingOperation(ctx context.Context, route, key, want string, command *bookingCommand) (Booking, error) {
	if c == nil || c.endpoint == nil || !supplierID.MatchString(route) || !supplierID.MatchString(key) {
		return Booking{}, ErrUnavailable
	}
	method := http.MethodGet
	var body io.Reader
	if command != nil {
		method = http.MethodPost
		data, err := json.Marshal(command)
		if err != nil {
			return Booking{}, ErrUnavailable
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint.JoinPath("v1/routes", route, "operations", key).String(), body)
	if err != nil {
		return Booking{}, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if command != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return Booking{}, ErrUnavailable
	}
	defer resp.Body.Close()
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return Booking{}, ErrUnavailable
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(raw, &failure) == nil {
			if resp.StatusCode == http.StatusNotFound && failure.Code == "not_found" && command == nil {
				return Booking{}, errMissingReservation
			}
			if command != nil && (command.Action == "issue" || command.Action == "remind") &&
				resp.StatusCode == http.StatusServiceUnavailable && failure.Code == "refused" {
				return Booking{}, ErrNotIssued
			}
			if resp.StatusCode == http.StatusConflict && (failure.Code == "quote_changed" || failure.Code == "sold_out") {
				return Booking{}, model.ErrQuoteChanged
			}
		}
		return Booking{}, ErrUnavailable
	}
	var b Booking
	if json.Unmarshal(raw, &b) != nil || !b.Demo || b.ID != want || b.RouteID != route || len(b.Services) == 0 {
		return Booking{}, ErrUnavailable
	}
	return b, nil
}

// #53 принимает условные места группы. Профили пассажиров не передаются.
func supplierPassengers(slots []model.Slot) ([]string, error) {
	var ids []string
	seen := map[string]bool{}
	for _, slot := range slots {
		var id string
		switch slot.ID {
		case "slot-1", "a1":
			id = "a1"
		case "slot-2", "a2":
			id = "a2"
		case "slot-3", "a3":
			id = "a3"
		default:
			return nil, model.ErrInvalidState
		}
		if seen[id] || slot.Child != (id == "a3") {
			return nil, model.ErrInvalidState
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if !seen["a1"] {
		return nil, model.ErrInvalidState
	}
	return ids, nil
}

func (c *Reservations) Reserve(ctx context.Context, key string, t model.Trip) (Booking, error) {
	ids, err := supplierPassengers(t.Slots)
	if err != nil {
		return Booking{}, err
	}
	return c.operation(ctx, t.RouteID, key, &bookingCommand{Action: "reserve", Version: t.SupplierVersion, Passengers: ids, Hotel: true})
}

func (c *Reservations) Lookup(ctx context.Context, route, key string) (Booking, error) {
	b, err := c.operation(ctx, route, key, nil)
	if errors.Is(err, errMissingReservation) {
		return Booking{}, model.ErrQuoteChanged
	}
	return b, err
}

// При частичном ответе можно снимать известные резервы, но завершать
// обработку можно только после сверки всего состава заказа.
func (b Booking) pendingRelease(expected map[string]bool) (pending []string, complete bool) {
	seen := map[string]bool{}
	for _, s := range b.Services {
		if !expected[s.ID] || seen[s.ID] {
			return nil, false
		}
		seen[s.ID] = true
		switch s.Status {
		case "cancelled", "expired":
		case "reserved":
			pending = append(pending, s.ID)
		default:
			// Не отменяем уже выписанный заказ.
			return nil, false
		}
	}
	return pending, len(seen) == len(expected)
}

// Release сверяет именно операцию reserve. Потеря ответа отмены не мешает
// освободить остальные услуги и проверить результат по исходному ключу.
func (c *Reservations) Release(ctx context.Context, route, key string, slots []model.Slot) error {
	ids, err := supplierPassengers(slots)
	if err != nil {
		return err
	}
	expected := map[string]bool{"hotel": true}
	for _, id := range ids {
		expected["ticket-"+id] = true
	}
	b, err := c.operation(ctx, route, key, nil)
	if errors.Is(err, errMissingReservation) {
		return nil
	}
	if err != nil {
		return err
	}
	pending, complete := b.pendingRelease(expected)
	if len(pending) > 0 {
		for _, id := range pending {
			cancelKey := fmt.Sprintf("%x", sha256.Sum256([]byte("cancel:"+key+":"+id)))
			_, _ = c.operation(ctx, route, cancelKey, &bookingCommand{Action: "cancel", BookingID: key, ServiceID: id})
		}
		b, err = c.Lookup(ctx, route, key)
		if err != nil {
			return err
		}
		pending, complete = b.pendingRelease(expected)
	}
	if !complete || len(pending) != 0 {
		return ErrUnavailable
	}
	return nil
}

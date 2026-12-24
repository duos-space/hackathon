package inventory

import (
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// У симулятора единый срок резерва на весь комплект. Цены указаны без
// сборов Туту. Указатели отличают отсутствие ставки от нулевой ставки.
type Booking struct {
	Demo      bool              `json:"demo"`
	ID        string            `json:"bookingId"`
	RouteID   string            `json:"routeId"`
	Version   uint64            `json:"version"`
	ExpiresAt time.Time         `json:"expiresAt"`
	Services  []ReservedService `json:"services"`
}

type ServiceDocument struct {
	ID      string `json:"documentId"`
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	Content string `json:"content"`
}

type ReservedService struct {
	ID         string            `json:"serviceId"`
	Price      *int64            `json:"baseKopecks"`
	Status     string            `json:"status"`
	Access     string            `json:"access"`
	Passenger  string            `json:"passengerId,omitempty"`
	Carrier    string            `json:"carrier,omitempty"`
	Segments   []ReservedSegment `json:"segments,omitempty"`
	Property   string            `json:"property,omitempty"`
	Guests     []string          `json:"guestIds,omitempty"`
	Nights     []ReservedNight   `json:"nights,omitempty"`
	RequiredAt *time.Time        `json:"requiredAt,omitempty"`
	Number     string            `json:"number,omitempty"`
	Documents  []ServiceDocument `json:"documents,omitempty"`
	Reminders  []time.Time       `json:"reminders,omitempty"`
}

type ReservedSegment struct {
	BoardingAt *time.Time `json:"boardingAt,omitempty"`
	Leg
	Seat   string `json:"seat"`
	Status string `json:"status"`
}

type ReservedNight struct {
	Room  string `json:"room"`
	Date  string `json:"date"`
	Price *int64 `json:"rateKopecks"`
}

func reservationStatus(status string) error {
	switch status {
	case "reserved":
		return nil
	case "expired", "cancelled", "issued", "booked", "used":
		return model.ErrQuoteChanged
	default:
		return ErrUnavailable
	}
}

// Unissued подтверждает отсутствие выписки по всему исходному комплекту.
// Просроченные резервы допустимы, неполный или противоречивый ответ - нет.
func (b Booking) Unissued(t model.Trip) bool {
	return b.ExpiresAt.Truncate(time.Microsecond).Equal(t.ExpiresAt.Truncate(time.Microsecond)) &&
		b.validate(t, time.Time{}, true) == nil
}

// Validate сверяет снимок с версией заказа до оплаты или первой выписки.
// Актуальность условий маршрута проверяется отдельно по инвентарю #53.
func (b Booking) Validate(t model.Trip, now time.Time) error {
	return b.validate(t, now, false)
}

func (b Booking) validate(t model.Trip, now time.Time, allowInactive bool) error {
	if !b.Demo || !supplierID.MatchString(b.ID) || b.RouteID != t.RouteID || b.Version == 0 || b.ExpiresAt.IsZero() ||
		len(b.Services) != len(t.Slots)+1 {
		return ErrUnavailable
	}
	if b.Version != t.SupplierVersion || (!allowInactive && !now.Before(b.ExpiresAt)) {
		return model.ErrQuoteChanged
	}
	ids, err := supplierPassengers(t.Slots)
	if err != nil || !t.ValidQuote() || len(t.Segments) < 2 {
		return model.ErrInvalidState
	}
	bases := map[string]int64{}
	for _, line := range t.Quote.Lines {
		bases[line.ServiceID] = line.BaseKopecks
	}
	seen := map[string]bool{}
	for _, s := range b.Services {
		if seen[s.ID] || s.Price == nil || s.Access == "" || len(s.Documents) != 0 || s.Number != "" {
			return ErrUnavailable
		}
		seen[s.ID] = true
		inactive := s.Status == "expired" || s.Status == "cancelled"
		if err := reservationStatus(s.Status); err != nil && !(allowInactive && inactive) {
			return err
		}
		id := s.ID
		if s.ID == "hotel" {
			if err := s.checkHotel(t, ids); err != nil {
				return err
			}
		} else {
			index := slices.Index(ids, s.Passenger)
			if index < 0 || s.ID != "ticket-"+s.Passenger {
				return ErrUnavailable
			}
			slot := t.Slots[index].ID
			id = "ticket-" + slot
			if err := s.checkTicket(t, slot); err != nil {
				return err
			}
		}
		if base, ok := bases[id]; !ok || base != *s.Price {
			return model.ErrQuoteChanged
		}
	}
	return nil
}

func (s ReservedService) checkHotel(t model.Trip, ids []string) error {
	if s.Access != "voucher" || s.Passenger != "" || s.Property == "" || len(s.Nights) == 0 || len(s.Nights) != len(t.Nights) || len(s.Segments) != 0 ||
		len(s.Guests) < len(ids) || slices.Contains(s.Guests, "") {
		return ErrUnavailable
	}
	if s.Property != t.Hotel || !slices.Equal(s.Guests, ids) {
		return model.ErrQuoteChanged
	}
	seen := map[string]bool{}
	for i, n := range s.Nights {
		if seen[n.Date] {
			return ErrUnavailable
		}
		seen[n.Date] = true
		if n.Price == nil || n.Room == "" || n.Date == "" {
			return ErrUnavailable
		}
		if n.Room != t.Room || n.Date != t.Nights[i].Date || *n.Price != t.Nights[i].RateKopecks {
			return model.ErrQuoteChanged
		}
	}
	return nil
}

func (s ReservedService) checkTicket(t model.Trip, slot string) error {
	if s.Access == "early" && (s.RequiredAt == nil || s.RequiredAt.IsZero()) {
		return ErrUnavailable
	}
	for _, leg := range s.Segments {
		if leg.Status != s.Status {
			if err := reservationStatus(leg.Status); err != nil {
				return err
			}
			return model.ErrQuoteChanged
		}
		if leg.BoardingAt != nil {
			return ErrUnavailable
		}
	}
	return s.checkRoute(t, slot)
}

// У выписанного билета использованные участки идут подряд с начала
// маршрута. После последнего участка вся услуга переходит в used.
func (s ReservedService) usedSegments() (int, error) {
	used := 0
	for i, leg := range s.Segments {
		if leg.Status == "used" {
			if used != i || (s.Status != "issued" && s.Status != "used") {
				return 0, ErrUnavailable
			}
			used++
		} else if leg.Status != s.Status {
			return 0, ErrUnavailable
		}
	}
	if len(s.Segments) == 0 || (used == len(s.Segments)) != (s.Status == "used") {
		return 0, ErrUnavailable
	}
	return used, nil
}

func (s ReservedService) checkRoute(t model.Trip, slot string) error {
	if s.Carrier == "" || len(s.Guests) != 0 || s.Property != "" || len(s.Segments) != len(t.Segments) || len(s.Nights) != 0 ||
		(s.Access != "early" && s.Access != "immediate" && s.Access != "boarding") {
		return ErrUnavailable
	}
	if s.Carrier != "Демо-перевозчик" || (t.Access != "" && s.Access != t.Access) || t.EarlyDisclosure != (s.Access != "boarding") {
		return model.ErrQuoteChanged
	}
	if s.Access == "early" && s.RequiredAt != nil && !s.RequiredAt.IsZero() {
		if !s.RequiredAt.Equal(t.Segments[0].Departure.Add(-30 * time.Minute)) {
			return model.ErrQuoteChanged
		}
	}
	seen := map[string]bool{}
	for i, l := range s.Segments {
		if seen[l.ID] {
			return ErrUnavailable
		}
		seen[l.ID] = true
		if l.ID == "" || l.From == "" || l.To == "" || l.Number == "" || l.Seat == "" || l.Departure.IsZero() || l.Arrival.IsZero() {
			return ErrUnavailable
		}
		kind := l.Kind
		if kind == "" {
			kind = "rail"
		}
		leg := t.Segments[i]
		if l.ID != leg.ID || kind != leg.Kind || l.From != leg.From || l.To != leg.To || l.Number != leg.Number || l.Seat != leg.Seats[slot] ||
			!sameLocalTime(l.Departure, leg.Departure) || !sameLocalTime(l.Arrival, leg.Arrival) {
			return model.ErrQuoteChanged
		}
	}
	return nil
}

func sameLocalTime(a, b time.Time) bool {
	_, left := a.Zone()
	_, right := b.Zone()
	return left == right && a.Equal(b)
}

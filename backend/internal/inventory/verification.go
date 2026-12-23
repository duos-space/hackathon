package inventory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/pricing"
)

// VerifiedServices возвращает только подтвержденные услуги. Проверка не
// зависит от срока резерва, который после выписки уже мог истечь.
func (b Booking) VerifiedServices(t model.Trip, bookingID string, now time.Time) map[string]ReservedService {
	ids, err := supplierPassengers(t.Slots)
	if err != nil || !b.Demo || !supplierID.MatchString(bookingID) || b.ID != bookingID || b.RouteID != t.RouteID ||
		b.Version != t.SupplierVersion || b.ExpiresAt.IsZero() || !b.ExpiresAt.Truncate(time.Microsecond).Equal(t.ExpiresAt.Truncate(time.Microsecond)) ||
		len(t.Segments) < 2 || len(b.Services) > len(ids)+1 {
		return nil
	}
	services := map[string]ReservedService{}
	seen := map[string]bool{}
	for _, s := range b.Services {
		if seen[s.ID] {
			return nil
		}
		seen[s.ID] = true
		id := s.ID
		kind := "voucher"
		if id == "hotel" {
			if s.Status != "booked" && s.Status != "used" || s.checkHotel(t, ids) != nil {
				continue
			}
		} else {
			i := slices.Index(ids, s.Passenger)
			if i < 0 || id != "ticket-"+s.Passenger {
				continue
			}
			slot := t.Slots[i].ID
			if s.checkRoute(t, slot) != nil || !s.validLegs(now) {
				continue
			}
			id = "ticket-" + slot
			kind = "receipt"
			if len(s.Documents) > 0 && s.Documents[0].Kind == "coupon" {
				kind = "coupon"
			}
		}
		line := slices.IndexFunc(t.Quote.Lines, func(l pricing.Line) bool { return l.ServiceID == id })
		if line < 0 || s.Price == nil || *s.Price != t.Quote.Lines[line].BaseKopecks || !s.originalsMatch(b, kind) {
			continue
		}
		services[id] = s
	}
	return services
}

func (s ReservedService) validLegs(now time.Time) bool {
	remaining := false
	for _, l := range s.Segments {
		if l.BoardingAt != nil && (l.BoardingAt.IsZero() || l.BoardingAt.After(now) || remaining) {
			return false
		}
		switch l.Status {
		case "used":
			if remaining || l.BoardingAt == nil {
				return false
			}
		case "issued":
			remaining = true
		default:
			return false
		}
	}
	return remaining && s.Status == "issued" || !remaining && s.Status == "used"
}

// Оригинал симулятора содержит снимок на момент выписки. После выдачи
// меняются только посадка и использование, в том числе до обмена.
func (s ReservedService) originalsMatch(b Booking, kind string) bool {
	docs := s.Documents
	if len(docs) == 0 {
		return false
	}
	d := docs[0]
	number := TicketNumber(b.RouteID, b.ID, s.ID, d.Version)
	if d.Version < 1 || d.Version > 9999 || s.Number != number || len(number) > 64 || d.ID != number+"-"+kind || d.Kind != kind {
		return false
	}
	if s.Access == "boarding" {
		if len(docs) != 2 || docs[1] != (ServiceDocument{number + "-admission", "admission", d.Version, "ДЕМО. Допуск " + number}) {
			return false
		}
	} else if len(docs) != 1 {
		return false
	}
	raw, ok := strings.CutPrefix(d.Content, "ДЕМО\n")
	var file ReservedService
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if !ok || !json.Valid([]byte(raw)) || dec.Decode(&file) != nil || len(file.Segments) != len(s.Segments) {
		return false
	}
	s.Documents = nil
	s.Segments = slices.Clone(s.Segments)
	if kind == "voucher" {
		s.Status = "booked"
	} else {
		s.Status = "issued"
	}
	for i, l := range file.Segments {
		if l.Status == "used" && d.Version > 1 && s.Segments[i].Status == "used" {
			continue
		}
		if l.Status != "issued" || l.BoardingAt != nil {
			return false
		}
		s.Segments[i].Status = "issued"
		s.Segments[i].BoardingAt = nil
	}
	// Сравниваем локальное представление времени, а не указатели на time.Location.
	original, e1 := json.Marshal(file)
	current, e2 := json.Marshal(s)
	return e1 == nil && e2 == nil && bytes.Equal(original, current)
}

func TicketNumber(route, booking, service string, version int) string {
	number := "DEMO-" + route + "-" + booking + "-" + service
	if version > 1 {
		number += fmt.Sprintf("-v%d", version)
	}
	return number
}

// TicketVersion распознает только номер той же брони и услуги.
// Ноль означает, что сохраненный номер нельзя использовать для обмена.
func TicketVersion(route, booking, service, number string) int {
	base := TicketNumber(route, booking, service, 1)
	if number == base {
		return 1
	}
	suffix, ok := strings.CutPrefix(number, base+"-v")
	if !ok {
		return 0
	}
	version, err := strconv.Atoi(suffix)
	if err != nil || version < 2 || version > 9999 || strconv.Itoa(version) != suffix {
		return 0
	}
	return version
}

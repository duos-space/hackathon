package supplier

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"time"
)

var (
	errInvalid     = errors.New("invalid_request")
	errMissing     = errors.New("not_found")
	errConflict    = errors.New("key_conflict")
	errState       = errors.New("invalid_state")
	errChanged     = errors.New("quote_changed")
	errUnavailable = errors.New("sold_out")
	errRefused     = errors.New("refused")
	validID        = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
)

type Command struct {
	Action     string   `json:"action"`
	Version    uint64   `json:"version,omitempty"`
	Passengers []string `json:"passengers,omitempty"`
	Hotel      bool     `json:"hotel,omitempty"`
	BookingID  string   `json:"bookingId,omitempty"`
	ServiceID  string   `json:"serviceId,omitempty"`
	SegmentID  string   `json:"segmentId,omitempty"`
}

func (c Command) valid() bool {
	if c.Action == "reserve" {
		if c.Version == 0 || c.BookingID != "" || c.ServiceID != "" || c.SegmentID != "" {
			return false
		}
		adult := false
		for n, id := range c.Passengers {
			if slices.Contains(c.Passengers[:n], id) {
				return false
			}
			switch id {
			case "a1", "a2":
				adult = true
			case "a3":
			default:
				return false
			}
		}
		return adult
	}
	if !validID.MatchString(c.BookingID) || !validID.MatchString(c.ServiceID) || c.Hotel || c.Passengers != nil {
		return false
	}
	if c.Action == "cancelPaid" {
		return c.Version != 0 && c.SegmentID == ""
	}
	if c.Version != 0 {
		return false
	}
	switch c.Action {
	case "board", "use":
		if c.ServiceID != "hotel" {
			return c.SegmentID == "leg-1" || c.SegmentID == "leg-2"
		}
		return c.Action == "use" && c.SegmentID == ""
	case "exchange":
		return c.ServiceID != "hotel" && c.SegmentID == ""
	case "issue", "cancel", "remind":
		return c.SegmentID == ""
	}
	return false
}

type Booking struct {
	Demo      bool      `json:"demo"`
	ID        string    `json:"bookingId"`
	RouteID   string    `json:"routeId"`
	Version   uint64    `json:"version"`
	ExpiresAt time.Time `json:"expiresAt"`
	Services  []Service `json:"services"`
}

type Service struct {
	ID               string      `json:"serviceId"`
	Price            int         `json:"baseKopecks"`
	Status           string      `json:"status"`
	Passenger        string      `json:"passengerId,omitempty"`
	Carrier          string      `json:"carrier,omitempty"`
	Segments         []Segment   `json:"segments,omitempty"`
	Property         string      `json:"property,omitempty"`
	Guests           []string    `json:"guestIds,omitempty"`
	Nights           []Night     `json:"nights,omitempty"`
	Access           string      `json:"access"`
	RequiredAt       *time.Time  `json:"requiredAt,omitempty"`
	Number           string      `json:"number,omitempty"`
	Documents        []Document  `json:"documents,omitempty"`
	PaidCancellation bool        `json:"paidCancellation,omitempty"`
	Reminders        []time.Time `json:"reminders,omitempty"`
}

type Segment struct {
	Leg
	Seat       string     `json:"seat"`
	Status     string     `json:"status"`
	BoardingAt *time.Time `json:"boardingAt,omitempty"`
}

type Night struct {
	Room  string `json:"room"`
	Date  string `json:"date"`
	Price int    `json:"rateKopecks"`
}

type Document struct {
	ID      string `json:"documentId"`
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	Content string `json:"content"`
}

func (s *Service) status(state string) {
	s.Status = state
	for j := range s.Segments {
		s.Segments[j].Status = state
	}
}

func (b *Booking) expire(now time.Time) {
	if now.Before(b.ExpiresAt) {
		return
	}
	for j := range b.Services {
		if b.Services[j].Status == "reserved" {
			b.Services[j].status("expired")
		}
	}
}

// Проверяем комплект под блокировкой маршрута. После первой выписки
// номер остается в истории даже при отмене уже оформленной услуги.
func (b Booking) checkFirstIssue(version uint64) error {
	if slices.ContainsFunc(b.Services, func(s Service) bool { return s.Number != "" }) {
		return nil
	}
	if b.Version != version {
		return errChanged
	}
	for _, s := range b.Services {
		if s.Status != "reserved" && !(s.Status == "cancelled" && s.PaidCancellation) {
			return errState
		}
	}
	return nil
}

// Документы одной версии содержат только снимок услуги на момент оформления.
// Номер строится от исходных идентификаторов, без цепочки прошлых суффиксов.
func (b Booking) issueDocuments(s *Service, version int) error {
	s.Number = "DEMO-" + b.RouteID + "-" + b.ID + "-" + s.ID
	if version > 1 {
		s.Number += "-v" + strconv.Itoa(version)
	}
	s.Documents = nil
	content, err := json.Marshal(s)
	if err != nil {
		return err
	}
	kind := "receipt"
	if s.ID == "hotel" {
		kind = "voucher"
	}
	s.Documents = []Document{{s.Number + "-" + kind, kind, version, "ДЕМО\n" + string(content)}}
	if s.Access == "boarding" {
		s.Documents = append(s.Documents, Document{s.Number + "-admission", "admission", version, "ДЕМО. Допуск " + s.Number})
	}
	return nil
}

func (b *Booking) apply(c Command, now time.Time, version uint64) error {
	for j := range b.Services {
		s := &b.Services[j]
		if s.ID != c.ServiceID {
			continue
		}
		switch c.Action {
		case "cancel", "cancelPaid":
			if c.Action == "cancelPaid" && c.Version != b.Version {
				return errChanged
			}
			// Повтор не превращает потерю резерва до оплаты в отмену после нее.
			if s.Status == "cancelled" {
				return nil
			}
			if s.Status == "used" || s.Status == "expired" {
				return errState
			}
			for _, leg := range s.Segments {
				if leg.Status == "used" {
					return errState
				}
			}
			s.PaidCancellation = c.Action == "cancelPaid"
			s.status("cancelled")
			s.Documents = nil
		case "remind":
			if s.Status != "reserved" {
				return errState
			}
			s.Reminders = append(s.Reminders, now)
		case "issue":
			if err := b.checkFirstIssue(version); err != nil {
				return err
			}
			if s.Status != "reserved" {
				return errState
			}
			if s.ID == "hotel" {
				s.status("booked")
			} else {
				s.status("issued")
			}
			return b.issueDocuments(s, 1)
		case "exchange":
			// Для 32-значного bookingId оставляем в номере билета до четырех цифр версии.
			if s.Status != "issued" || len(s.Documents) == 0 || s.Documents[0].Version < 1 || s.Documents[0].Version >= 9999 {
				return errState
			}
			for i := range s.Segments {
				if s.Segments[i].Status == "issued" {
					s.Segments[i].BoardingAt = nil
				}
			}
			return b.issueDocuments(s, s.Documents[0].Version+1)
		case "board", "use":
			if s.Status == "booked" && c.Action == "use" {
				s.Status = "used"
				return nil
			}
			if s.Status != "issued" {
				return errState
			}
			for k := range s.Segments {
				leg := &s.Segments[k]
				if leg.Status == "used" {
					continue
				}
				if leg.ID != c.SegmentID {
					return errState
				}
				if c.Action == "board" {
					if leg.BoardingAt == nil {
						leg.BoardingAt = &now
					}
				} else {
					if leg.BoardingAt == nil {
						return errState
					}
					leg.Status = "used"
					if k == len(s.Segments)-1 {
						s.Status = "used"
					}
				}
				return nil
			}
			return errState
		default:
			return errInvalid
		}
		return nil
	}
	return errMissing
}

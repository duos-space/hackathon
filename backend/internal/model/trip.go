package model

import (
	"maps"
	"reflect"
	"time"

	"github.com/duos-space/hackathon/backend/internal/pricing"
)

// Trip хранится на сервере. До раскрытия из него видны только цена и время в пути.
type Trip struct {
	OrderID, RouteID, OfferID, Cancellation, Hotel, Room string
	SupplierVersion                                      uint64
	Access, Tariff                                       string
	ExpiresAt                                            time.Time
	Slots                                                []Slot
	// Старые снимки хранили места группы под именем Passengers.
	LegacySlots     []Slot `json:"Passengers,omitempty"`
	Segments        []Segment
	Nights          []Night
	Quote           pricing.Quote
	EarlyDisclosure bool
	TravelMinutes   int
}

type Slot struct {
	ID    string
	Child bool
}

type Segment struct {
	ID, Kind, From, To, Number string
	Departure, Arrival         time.Time
	Seats                      map[string]string
}

type Night struct {
	Date        string
	RateKopecks int64
}

// IssueDeadline ограничивает оплату и выписку первым отправлением или окончанием брони.
func (t Trip) IssueDeadline() time.Time {
	deadline := t.ExpiresAt
	for _, leg := range t.Segments {
		if leg.Departure.Before(deadline) {
			deadline = leg.Departure
		}
	}
	return deadline
}

// CalculateQuote учитывает билет один раз, а номер по числу занятых ночей.
func (t Trip) CalculateQuote(version uint64, bases map[string]int64, charges []pricing.Adjustment) (pricing.Quote, error) {
	if len(bases) != len(t.Slots) || len(t.Slots) == 0 || len(t.Nights) == 0 {
		return pricing.Quote{}, pricing.ErrInvalidQuote
	}
	for _, p := range t.Slots {
		if _, ok := bases["ticket-"+p.ID]; !ok {
			return pricing.Quote{}, pricing.ErrInvalidQuote
		}
	}
	var room int64
	for _, n := range t.Nights {
		if n.RateKopecks < 0 || n.RateKopecks > (1<<53-1)-room {
			return pricing.Quote{}, pricing.ErrInvalidQuote
		}
		room += n.RateKopecks
	}
	bases = maps.Clone(bases)
	bases["hotel"] = room
	return pricing.CalculateVersion(version, bases, charges)
}

// ValidQuote сверяет итог и распределение по исходным тарифам до записи.
func (t Trip) ValidQuote() bool {
	bases := map[string]int64{}
	for _, line := range t.Quote.Lines {
		if line.ServiceID != "hotel" {
			bases[line.ServiceID] = line.BaseKopecks
		}
	}
	q, err := t.CalculateQuote(t.Quote.Version, bases, t.Quote.Adjustments)
	return err == nil && reflect.DeepEqual(q, t.Quote)
}

package checkout

import (
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/pricing"
)

type Event struct {
	ServiceID string    `json:"serviceId,omitempty"`
	Status    string    `json:"status"`
	Time      time.Time `json:"occurredAt"`
}

type Quote struct {
	pricing.Quote
	Changes    []string   `json:"changes"`
	ValidUntil *time.Time `json:"validUntil,omitempty"`
}

type object = map[string]any

// View отдает только публичные поля заказа. Ключ поставщика и реквизиты
// профилей не входят в проекцию.
func (s Snapshot) View(tripID, status string, history []Event) map[string]any {
	t := s.Trip
	quote := Quote{Quote: t.Quote, Changes: s.Changes}
	if quote.Changes == nil {
		quote.Changes = []string{}
	}
	reservation := object{"status": "pending"}
	if status == "reserved" || status == "paying" || status == "issuing" {
		if deadline := t.IssueDeadline(); time.Now().Before(deadline) {
			quote.ValidUntil = &deadline
			reservation = object{"status": "held", "expiresAt": t.ExpiresAt}
		} else {
			reservation = object{"status": "expired"}
			if status == "reserved" {
				status = "draft"
			}
		}
	}
	state := "draft"
	if quote.ValidUntil != nil {
		state = "reserved"
	}
	if status == "cancelled" {
		state = "cancelled"
		reservation = object{"status": "released"}
	}
	serviceState := state
	if status == "issuing" {
		serviceState = "issuing"
		state = "reserved"
	}
	services := []object{}
	gameLeg := ""
	for _, line := range t.Quote.Lines {
		access := t.Access
		if access == "" {
			access = "boarding"
			if t.EarlyDisclosure {
				access = "early"
			}
		}
		item := object{"serviceId": line.ServiceID, "cancellationTerms": t.Cancellation, "tariff": t.Tariff,
			"status": serviceState, "reservation": reservation, "verification": "pending", "retries": 0, "access": access}
		if t.Tariff == "" {
			item["tariff"] = "Демо"
		}
		if line.ServiceID == "hotel" {
			guests := []string{}
			for _, slot := range t.Slots {
				guests = append(guests, slot.ID)
			}
			nights := []object{}
			for _, n := range t.Nights {
				nights = append(nights, object{"room": t.Room, "date": n.Date, "rateKopecks": n.RateKopecks})
			}
			item["details"] = object{"property": t.Hotel, "guestIds": guests, "nights": nights}
			item["access"] = "voucher"
		} else {
			slot := strings.TrimPrefix(line.ServiceID, "ticket-")
			legs := []object{}
			for _, l := range t.Segments {
				kind := l.Kind
				if kind == "rail" {
					kind = "train"
					if gameLeg == "" {
						gameLeg = l.ID
					}
				}
				legs = append(legs, object{"segmentId": l.ID, "number": l.Number, "transport": kind,
					"from": l.From, "to": l.To, "departure": l.Departure, "arrival": l.Arrival, "fromZone": l.Departure.Format("-07:00"),
					"toZone": l.Arrival.Format("-07:00"), "seat": l.Seats[slot], "status": state})
			}
			item["details"] = object{"passengerId": slot, "carrier": "Демо-перевозчик", "segments": legs}
			if access == "early" {
				item["requiredAt"] = t.Segments[0].Departure.Add(-30 * time.Minute)
			}
		}
		services = append(services, item)
	}
	result := object{"orderId": t.OrderID, "tripId": tripID, "status": status, "quote": quote, "passengers": s.Passengers,
		"consents": s.Consents, "services": services, "gameServiceId": "ticket-" + t.Slots[0].ID, "gameSegmentId": gameLeg,
		"documents": []object{}, "refunds": []object{}, "paidKopecks": 0, "refundedKopecks": 0, "balanceKopecks": 0,
		"readiness":     object{"canStart": false, "boarding": "closed", "reasons": []string{"service_pending"}},
		"notifications": []object{}, "history": history}
	if status == "paying" {
		result["acceptedVersion"] = t.Quote.Version
	}
	return result
}

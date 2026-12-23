package checkout

import (
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
)

type Document struct {
	ID          string    `json:"documentId"`
	ServiceID   string    `json:"serviceId"`
	PassengerID string    `json:"passengerId"`
	Kind        string    `json:"kind"`
	Version     int       `json:"version"`
	CheckedAt   time.Time `json:"checkedAt"`
	Content     string    `json:"-"`
}

type Readiness struct {
	CanStart bool     `json:"canStart"`
	Boarding string   `json:"boarding"`
	Reasons  []string `json:"reasons"`
}

type Inspection struct {
	Readiness     Readiness
	CheckedAt     time.Time
	Documents     []Document
	FailedService string
	Services      map[string]Check
}

type Check struct {
	Status, Verification string
	Remote               inventory.ReservedService
	UsedSegments         []bool
}

// У демоперевозчика посадка начинается за 20 минут до отправления.
// VerifiedServices уже отсеял будущие события симулятора по реальным
// часам. Расписание может быть остановлено раньше события для показа.
func boarding(leg inventory.ReservedSegment, now time.Time) string {
	if leg.BoardingAt != nil && !leg.BoardingAt.IsZero() {
		return "event"
	}
	if !leg.Departure.IsZero() && !now.Before(leg.Departure.Add(-20*time.Minute)) {
		return "schedule"
	}
	return "closed"
}

func EarlyRelease(requiredAt time.Time) time.Time {
	return requiredAt.Add(-10 * time.Minute)
}

func Available(s inventory.ReservedService, kind string, now time.Time) bool {
	if kind == "admission" || kind == "voucher" || s.Access == "immediate" {
		return true
	}
	if s.Access == "early" && (s.RequiredAt == nil || !now.Before(EarlyRelease(*s.RequiredAt))) {
		return true
	}
	return len(s.Segments) > 0 && boarding(s.Segments[0], now) != "closed"
}

func (s Snapshot) Inspect(checks map[string]Check, stage, status string, now time.Time) Inspection {
	result := Inspection{Services: checks, CheckedAt: now, Documents: []Document{}}
	r := Readiness{Boarding: "closed", Reasons: []string{}}
	if stage != "revealed" {
		r.Reasons = append(r.Reasons, "already_started")
	}
	pending := status != "complete" && status != "partial" || len(checks) != len(s.Trip.Quote.Lines)
	for _, line := range s.Trip.Quote.Lines {
		c := checks[line.ServiceID]
		if c.Status == "cancelled" || c.Status == "used" {
			continue
		}
		if c.Status != "issued" && c.Status != "booked" || c.Verification == "pending" {
			pending = true
		}
		if (c.Verification == "unknown" || c.Verification == "invalid") && result.FailedService == "" {
			result.FailedService = line.ServiceID
		}
	}
	if pending {
		r.Reasons = append(r.Reasons, "service_pending")
	}
	if result.FailedService != "" {
		r.Reasons = append(r.Reasons, "verification_failed")
	}
	reason := "game_ticket_invalid"
	game := checks["ticket-"+s.Trip.Slots[0].ID]
	if game.Verification == "valid" && game.Status == "issued" {
		for i, l := range s.Trip.Segments {
			if l.Kind != "rail" {
				continue
			}
			if i < len(game.Remote.Segments) && game.Remote.Segments[i].Status == "issued" {
				reason = "boarding_closed"
				r.Boarding = boarding(game.Remote.Segments[i], now)
			}
			break
		}
	}
	if r.Boarding == "closed" {
		r.Reasons = append(r.Reasons, reason)
	}
	r.CanStart = len(r.Reasons) == 0
	result.Readiness = r
	return result
}

func (r Inspection) Apply(view map[string]any) {
	view["readiness"] = r.Readiness
	view["documents"] = r.Documents
	if _, accepted := view["acceptedVersion"]; !accepted {
		view["acceptedVersion"] = view["quote"].(Quote).Version
	}
	for _, item := range view["services"].([]object) {
		c := r.Services[item["serviceId"].(string)]
		if c.Status == "" {
			continue
		}
		item["status"] = c.Status
		// Допуск к выписке сам по себе не расходует резерв услуги.
		switch c.Status {
		case "issued", "booked", "used":
			item["reservation"] = object{"status": "consumed"}
		case "cancelled":
			item["reservation"] = object{"status": "released"}
			c.Verification = "invalid"
		case "cancelling":
			item["reservation"] = object{"status": "releasing"}
		case "waiting":
			continue
		}
		item["verification"] = c.Verification
		if c.Verification != "pending" {
			item["checkedAt"] = r.CheckedAt
		}
		details := item["details"].(object)
		if legs, ok := details["segments"].([]object); ok {
			for i, l := range legs {
				switch {
				case l["status"] == "used" || i < len(c.UsedSegments) && c.UsedSegments[i]:
					l["status"] = "used"
				case c.Status == "cancelled" || c.Status == "used":
					l["status"] = c.Status
				case c.Verification == "valid":
					l["status"] = c.Remote.Segments[i].Status
				}
			}
		}
		if c.Verification != "valid" {
			continue
		}
		if c.Remote.Access == "voucher" {
			details["bookingNumber"] = c.Remote.Number
		} else {
			details["ticketNumber"] = c.Remote.Number
			if c.Remote.Access == "early" && (c.Remote.RequiredAt == nil || c.Remote.RequiredAt.IsZero()) {
				delete(item, "requiredAt")
				item["access"] = "immediate"
			}
		}
	}
}

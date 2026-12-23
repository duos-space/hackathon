package inventory

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// PartialUse означает отказ в отмене билета с действующим продолжением.
// У симулятора участки используются строго по порядку.
type PartialUse struct {
	Number string
	Used   int
}

func (e *PartialUse) Error() string { return "часть билета уже использована" }
func (e *PartialUse) Unwrap() error { return model.ErrActionUnavailable }

// CancelService отменяет одну строку проверенного оплаченного комплекта.
// Источником результата служит актуальная бронь, в том числе при потере ответа POST.
func (c *Reservations) CancelService(ctx context.Context, trip model.Trip, bookingID, serviceID string) error {
	ids, err := supplierPassengers(trip.Slots)
	if err != nil {
		return err
	}
	target, slot := "hotel", ""
	if serviceID != "hotel" {
		for i, p := range trip.Slots {
			if serviceID == "ticket-"+p.ID {
				target, slot = "ticket-"+ids[i], p.ID
				break
			}
		}
		if slot == "" {
			return model.ErrInvalidState
		}
	}
	check := func() (bool, error) {
		b, err := c.operation(ctx, trip.RouteID, bookingID, nil)
		if err != nil || b.Version != trip.SupplierVersion || b.Version == 0 || b.ExpiresAt.IsZero() ||
			!b.ExpiresAt.Truncate(time.Microsecond).Equal(trip.ExpiresAt.Truncate(time.Microsecond)) {
			return false, ErrUnavailable
		}
		var service *ReservedService
		for i, s := range b.Services {
			if s.ID == target {
				if service != nil {
					return false, ErrUnavailable
				}
				service = &b.Services[i]
			}
		}
		if service == nil {
			return false, ErrUnavailable
		}
		return service.cancellationState(trip, ids, slot)
	}
	if done, err := check(); err != nil || done {
		return err
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte("cancelPaid:"+bookingID+":"+target)))
	_, _ = c.operation(ctx, trip.RouteID, key, &bookingCommand{
		Action: "cancelPaid", Version: trip.SupplierVersion, BookingID: bookingID, ServiceID: target,
	})
	done, err := check()
	if err != nil {
		return err
	}
	if !done {
		return ErrUnavailable
	}
	return nil
}

// Не требуем активного резерва или успешной выписки соседних услуг.
func (s ReservedService) cancellationState(t model.Trip, ids []string, slot string) (bool, error) {
	used := 0
	if s.ID == "hotel" {
		if s.checkHotel(t, ids) != nil || s.Status == "issued" {
			return false, ErrUnavailable
		}
	} else {
		if s.Passenger == "" || s.ID != "ticket-"+s.Passenger || len(s.Segments) == 0 || s.checkRoute(t, slot) != nil || s.Status == "booked" {
			return false, ErrUnavailable
		}
		for i, leg := range s.Segments {
			if leg.Status == "used" {
				if used != i || (s.Status != "issued" && s.Status != "used") {
					return false, ErrUnavailable
				}
				used++
			} else if leg.Status != s.Status {
				return false, ErrUnavailable
			}
		}
	}
	if s.Status == "used" {
		if used != len(s.Segments) {
			return false, ErrUnavailable
		}
		return false, model.ErrActionUnavailable
	}
	if used > 0 {
		if used == len(s.Segments) || s.Number == "" || len(s.Number) > 64 {
			return false, ErrUnavailable
		}
		return false, &PartialUse{Number: s.Number, Used: used}
	}
	if s.Status == "expired" && s.Number != "" {
		return false, ErrUnavailable
	}
	switch s.Status {
	case "cancelled", "expired":
		return true, nil
	case "reserved", "issued", "booked":
		return false, nil
	default:
		return false, ErrUnavailable
	}
}

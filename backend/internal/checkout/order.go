package checkout

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

type Supplier interface {
	Reserve(context.Context, string, model.Trip) (inventory.Booking, error)
	Lookup(context.Context, string, string) (inventory.Booking, error)
	Release(context.Context, string, string, []model.Slot) error
}

type Snapshot struct {
	Trip       model.Trip
	BookingID  string
	Passengers []Passenger
	Consents   []ConsentRecord
	Changes    []string
}

type Approval struct {
	Version  uint64 `json:"quoteVersion"`
	Total    int64  `json:"totalKopecks"`
	Currency string `json:"currency"`
}

func (s Snapshot) Matches(a Approval) bool {
	q := s.Trip.Quote
	return q.Version == a.Version && q.TotalKopecks == a.Total && q.Currency == a.Currency
}

func (s Snapshot) Difference(old Snapshot) []string {
	a, b := old.Trip, s.Trip
	changes := []string{"Обновлен срок брони"}
	if a.Quote.TotalKopecks != b.Quote.TotalKopecks {
		changes = append(changes, fmt.Sprintf("Итого в копейках было %d, стало %d", a.Quote.TotalKopecks, b.Quote.TotalKopecks))
	}
	if !slices.Equal(a.Quote.Lines, b.Quote.Lines) || !slices.Equal(a.Nights, b.Nights) {
		changes = append(changes, "Изменилась стоимость услуг")
	}
	if !reflect.DeepEqual(a.Quote.Adjustments, b.Quote.Adjustments) {
		changes = append(changes, "Изменились сборы или скидки")
	}
	if a.Tariff != b.Tariff {
		changes = append(changes, "Изменился тариф")
	}
	if a.Cancellation != b.Cancellation {
		changes = append(changes, "Изменились условия отмены")
	}
	if a.Access != b.Access {
		changes = append(changes, "Изменился порядок доступа к билетам")
	}
	if !slices.EqualFunc(s.Consents, old.Consents, func(a, b ConsentRecord) bool {
		return a.TravellerID == b.TravellerID && a.DemoProfileID == b.DemoProfileID
	}) {
		changes = append(changes, "Обновлен состав пассажиров")
	}
	return changes
}

// Verify повторно проверяет сохраненные данные, без подмены пассажира
// измененной записью в личном списке. Действует и перед первой выпиской.
func (s Snapshot) Verify(ctx context.Context, game service.Adventure, supplier Supplier, owner string, session model.Session) error {
	t := s.Trip
	if s.BookingID == "" || !time.Now().Before(t.IssueDeadline()) || session.State.Chosen == nil {
		return model.ErrQuoteChanged
	}
	if supplier == nil {
		return inventory.ErrUnavailable
	}
	pairs := map[string]string{}
	var input []Consent
	for _, c := range s.Consents {
		if c.GrantedAt.IsZero() || c.GrantedBy != owner || c.Purpose != service.PolicyPurpose {
			return model.ErrQuoteChanged
		}
		pairs[c.TravellerID] = c.DemoProfileID
		input = append(input, Consent{c.TravellerID, c.DemoProfileID, c.PolicyVersion, c.Authority, true})
	}
	passengers, records, err := ValidateConsents(owner, pairs, t.Slots, input, time.Now())
	if err != nil || !slices.Equal(passengers, s.Passengers) {
		return model.ErrQuoteChanged
	}
	for i, c := range records {
		if c.PassengerID != s.Consents[i].PassengerID {
			return model.ErrQuoteChanged
		}
	}
	booking, err := supplier.Lookup(ctx, t.RouteID, s.BookingID)
	if err != nil {
		return err
	}
	if err = booking.Validate(t, time.Now()); err != nil {
		return err
	}
	if booking.ID != s.BookingID || !booking.ExpiresAt.UTC().Truncate(time.Microsecond).Equal(t.ExpiresAt) {
		return model.ErrQuoteChanged
	}
	next, err := game.Requote(ctx, session.CatalogVersion, session.State.Chosen.Search, t, true)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(t.Quote, next.Quote) || !slices.Equal(t.Nights, next.Nights) ||
		t.Cancellation != next.Cancellation || t.Tariff != next.Tariff || t.Access != next.Access || !time.Now().Before(t.IssueDeadline()) {
		return model.ErrQuoteChanged
	}
	return nil
}

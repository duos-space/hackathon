package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// ErrUnissuedReleased означает, что в проверенной версии не выписано
// ни одной услуги и у поставщика не осталось действующих резервов.
var ErrUnissuedReleased = errors.New("комплект снят до первой выписки")

var ErrNotIssued = errors.New("поставщик не оформил услугу")

type ServiceDocument struct {
	ID      string `json:"documentId"`
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	Content string `json:"content"`
}

// IssueService использует один ключ выписки на весь срок обработки услуги.
// Повтор допускается только после подтверждения отсутствия операции и
// действующего резерва. Одна граница времени действует на все запросы.
func (c *Reservations) IssueService(ctx context.Context, t model.Trip, bookingID, serviceID, operationKey, reminderKey, mode string) (string, error) {
	ids, err := supplierPassengers(t.Slots)
	if err != nil || !t.ValidQuote() || t.ExpiresAt.IsZero() || len(t.Segments) < 2 ||
		!supplierID.MatchString(bookingID) || !supplierID.MatchString(operationKey) || bookingID == operationKey {
		return "", ErrUnavailable
	}
	if mode != "first" && mode != "retry" && mode != "clarify" && mode != "check" {
		return "", ErrUnavailable
	}
	if (mode == "retry" || mode == "clarify") && (!supplierID.MatchString(reminderKey) || reminderKey == operationKey || reminderKey == bookingID) {
		return "", ErrUnavailable
	}
	ref := issueRef{trip: t, guests: ids, service: serviceID}
	if serviceID == "hotel" {
		ref.remote = serviceID
	} else {
		for i, slot := range t.Slots {
			if serviceID == "ticket-"+slot.ID {
				ref.remote = "ticket-" + ids[i]
				ref.slot = slot.ID
			}
		}
		if ref.remote == "" {
			return "", ErrUnavailable
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	send := func(key, action string) (Booking, error) {
		post := ctx
		if action == "issue" {
			// Даже после долгой проверки резерва оставляем время на контрольный
			// GET в пределах той же попытки, без повторной команды выписки.
			deadline, _ := ctx.Deadline()
			var stop context.CancelFunc
			post, stop = context.WithTimeout(ctx, time.Until(deadline)/2)
			defer stop()
		}
		b, err := c.operation(post, t.RouteID, key, &bookingCommand{Action: action, BookingID: bookingID, ServiceID: ref.remote})
		if errors.Is(err, ErrNotIssued) {
			return Booking{}, ErrNotIssued
		}
		if err != nil {
			// При обрыве ответа поставщик мог снять комплект до выдачи
			// первого номера. Как и при 409, одного сбоя для возврата мало.
			if action == "issue" {
				current, lookupErr := c.operation(ctx, t.RouteID, bookingID, nil)
				if lookupErr == nil && ref.released(current) {
					return Booking{}, ErrUnissuedReleased
				}
			}
			return Booking{}, ErrUnavailable
		}
		return b, nil
	}
	if mode != "first" {
		b, err := c.bookingOperation(ctx, t.RouteID, operationKey, bookingID, nil)
		if err == nil {
			return ref.inspect(b)
		}
		if !errors.Is(err, errMissingReservation) {
			return "", ErrUnavailable
		}
		b, err = c.operation(ctx, t.RouteID, bookingID, nil)
		if err != nil {
			return "", ErrUnavailable
		}
		number, err := ref.inspect(b)
		if mode == "check" || !errors.Is(err, ErrNotIssued) || !time.Now().Before(t.ExpiresAt) {
			return number, err
		}
		b, err = send(reminderKey, "remind")
		if err != nil {
			return "", err
		}
		number, err = ref.inspect(b)
		if mode == "clarify" || !errors.Is(err, ErrNotIssued) {
			return number, err
		}
	}
	if !time.Now().Before(t.ExpiresAt) {
		return "", ErrNotIssued
	}
	b, err := send(operationKey, "issue")
	if err != nil {
		return "", err
	}
	return ref.inspect(b)
}

type issueRef struct {
	trip                  model.Trip
	guests                []string
	service, remote, slot string
}

// Снимок симулятора под блокировкой маршрута охватывает и те операции,
// чей ответ не дошел до исполнителя. При отмене выданный номер сохраняется.
func (r issueRef) released(b Booking) bool {
	if b.Version != r.trip.SupplierVersion || !b.ExpiresAt.Truncate(time.Microsecond).Equal(r.trip.ExpiresAt.Truncate(time.Microsecond)) {
		return false
	}
	expected := map[string]bool{"hotel": true}
	for _, id := range r.guests {
		expected["ticket-"+id] = true
	}
	pending, complete := b.pendingRelease(expected)
	if !complete || len(pending) != 0 {
		return false
	}
	for _, s := range b.Services {
		if s.Number != "" || len(s.Documents) != 0 {
			return false
		}
		slot := ""
		if s.ID != "hotel" {
			i := slices.Index(r.guests, s.Passenger)
			if i < 0 {
				return false
			}
			slot = r.trip.Slots[i].ID
		}
		if done, err := s.cancellationState(r.trip, r.guests, slot); err != nil || !done {
			return false
		}
	}
	return true
}

func (r issueRef) inspect(b Booking) (string, error) {
	if r.released(b) {
		return "", ErrUnissuedReleased
	}
	t := r.trip
	if b.Version != t.SupplierVersion || !b.ExpiresAt.Truncate(time.Microsecond).Equal(t.ExpiresAt.Truncate(time.Microsecond)) {
		return "", ErrUnavailable
	}
	var s *ReservedService
	for i := range b.Services {
		if b.Services[i].ID == r.remote {
			if s != nil {
				return "", ErrUnavailable
			}
			s = &b.Services[i]
		}
	}
	if s == nil || s.Price == nil {
		return "", ErrUnavailable
	}
	for _, line := range t.Quote.Lines {
		if line.ServiceID == r.service && *s.Price != line.BaseKopecks {
			return "", ErrUnavailable
		}
	}
	used := 0
	state, kind := "issued", "receipt"
	if r.remote == "hotel" {
		state, kind = "booked", "voucher"
		if s.checkHotel(t, r.guests) != nil {
			return "", ErrUnavailable
		}
	} else {
		if "ticket-"+s.Passenger != r.remote || s.checkRoute(t, r.slot) != nil {
			return "", ErrUnavailable
		}
		var err error
		used, err = s.usedSegments()
		if err != nil {
			return "", err
		}
	}
	if s.Status == "reserved" && s.Number == "" && len(s.Documents) == 0 {
		return "", ErrNotIssued
	}
	want := "DEMO-" + b.RouteID + "-" + b.ID + "-" + r.remote
	if s.Status != state || s.Number != want || !s.validDocuments(kind) {
		return "", ErrUnavailable
	}
	if used > 0 {
		return "", &PartialUse{Number: s.Number, Used: used}
	}
	return s.Number, nil
}

// Документ симулятора #53 содержит снимок услуги до добавления файлов.
// Содержимое проверяется только в памяти и не попадает в очередь.
func (s ReservedService) validDocuments(kind string) bool {
	docs := s.Documents
	s.Documents = nil
	// Посадка и использование участков могли произойти после формирования оригинала.
	s.Segments = slices.Clone(s.Segments)
	for i := range s.Segments {
		s.Segments[i].BoardingAt = nil
		s.Segments[i].Status = "issued"
	}
	if s.Access == "boarding" {
		if len(docs) != 2 || docs[1] != (ServiceDocument{s.Number + "-admission", "admission", 1, "ДЕМО. Допуск " + s.Number}) {
			return false
		}
	} else if len(docs) != 1 {
		return false
	}
	d := docs[0]
	raw, ok := strings.CutPrefix(d.Content, "ДЕМО\n")
	var snapshot ReservedService
	return ok && d.Version == 1 && d.Kind == kind && d.ID == s.Number+"-"+kind &&
		json.Unmarshal([]byte(raw), &snapshot) == nil && reflect.DeepEqual(snapshot, s)
}

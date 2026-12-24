package repository

import (
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// Для автономного заказа нет брони у поставщика. Те же условия
// обязательны и для карточки, и для команды старта.
func (p Profile) fixtureReady(o order) (bool, error) {
	if o.OrderStatus != "complete" || o.Session.State.Stage != "revealed" {
		return false, nil
	}
	var ready bool
	err := p.tx.QueryRowContext(p.ctx, `SELECT EXISTS(
 SELECT 1 FROM payments p JOIN order_notifications n USING(order_id)
 WHERE p.order_id=? AND p.quote_version=? AND p.amount_kopecks=?
 AND p.status='confirmed' AND p.verified_at IS NOT NULL AND p.provider_id LIKE 'fixture-%'
 AND (?='' OR p.provider_id=CONCAT('fixture-',?))
 AND NOT EXISTS (SELECT 1 FROM boarding_checks b WHERE b.order_id=p.order_id)
 AND n.recipient_id=? AND n.event_id=CONCAT(p.order_id,'-boarding') AND n.event_type='boarding' AND n.active
 AND NOT EXISTS (SELECT 1 FROM services s WHERE s.order_id=p.order_id AND s.status NOT IN ('issued','booked'))
 AND NOT EXISTS (SELECT 1 FROM ticket_segments t WHERE t.order_id=p.order_id AND t.status<>'issued')
 FOR SHARE)`, o.OrderID, o.Trip.Quote.Version, o.Trip.Quote.TotalKopecks, o.BookingID, o.BookingID, p.owner).Scan(&ready)
	if err != nil || !ready {
		return false, err
	}
	return p.issuedAndPaid(o)
}

// Используем исходные tripId и orderId. Перенос игры требует отдельного
// resume с проверкой поколения, привязки и ревизии активной игры.
func (p Profile) prepaid(t model.SavedTrip) (any, error) {
	s := t.Session
	choice := s.State.Chosen
	if choice == nil || len(choice.Envelopes) != 1 {
		return nil, ErrDemoMissing
	}
	search := choice.Search
	var fixture bool
	var id string
	// Сначала блокируем поездки владельца. При обходе от платежей
	// MySQL может захватить заказ другого пользователя во время его оформления.
	err := p.tx.QueryRowContext(p.ctx, `SELECT STRAIGHT_JOIN o.order_id, p.provider_id LIKE 'fixture-%'
 FROM account_trips t FORCE INDEX (trip_page)
 JOIN orders o ON o.order_id=t.order_id AND o.catalog_version=t.catalog_version
 JOIN payments p ON p.order_id=o.order_id
 JOIN quotes q ON q.order_id=p.order_id AND q.quote_version=p.quote_version
 WHERE t.account_id=? AND t.past=0 AND t.catalog_version=? AND o.route_id=? AND o.offer_id=?
 AND (?='' OR t.order_id=?)
 AND t.state->>'$.stage'='revealed' AND t.state->>'$.routeId'=o.route_id
 AND t.state->>'$.chosen.search.originCityId'=? AND t.state->>'$.chosen.search.transport'=?
 AND t.state->>'$.chosen.search.dateFrom'=? AND t.state->>'$.chosen.search.dateTo'=?
 AND t.state->>'$.chosen.search.adults'=? AND t.state->>'$.chosen.search.children'=?
 AND t.order_status='complete'
 AND p.status='confirmed' AND p.provider_id<>'' AND p.verified_at IS NOT NULL
 AND p.amount_kopecks=q.total_kopecks AND q.total_kopecks>0 AND q.currency='RUB'
 AND NOT EXISTS (SELECT 1 FROM services s WHERE s.order_id=o.order_id
    AND s.status IN ('cancelling','cancelled','used') FOR SHARE)
 AND NOT EXISTS (SELECT 1 FROM ticket_segments ts WHERE ts.order_id=o.order_id AND ts.status='used' FOR SHARE)
 AND NOT EXISTS (SELECT 1 FROM quotes newer WHERE newer.order_id=q.order_id AND newer.quote_version>q.quote_version)
 ORDER BY p.created_at DESC, o.order_id LIMIT 1 FOR SHARE`,
		p.owner, s.CatalogVersion, s.State.RouteID, choice.Envelopes[0].CatalogOfferID, t.OrderID, t.OrderID,
		search.OriginCityID, search.Transport, search.DateFrom, search.DateTo, search.Adults, search.Children).Scan(&id, &fixture)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDemoMissing
	}
	if err != nil {
		return nil, err
	}
	if fixture {
		o, err := p.loadOrder(id)
		if err != nil {
			return nil, err
		}
		ready, err := p.fixtureReady(o)
		if err != nil {
			return nil, err
		}
		if !ready {
			return nil, ErrDemoMissing
		}
	}
	return orderRef{OrderID: id}, nil
}

func (p Profile) agreePrepaid(key string, in Agreement) (string, error) {
	replay := true
	raw, err := p.Once(key, in, func() (any, error) {
		replay = false
		t, err := p.agreementTrip(in)
		if err != nil {
			return nil, err
		}
		return p.prepaid(t)
	})
	if err != nil {
		return "", err
	}
	var ref orderRef
	// У ранее записанных команд orderId есть в полном снимке заказа.
	if json.Unmarshal(raw, &ref) != nil || !validProfileID(ref.OrderID) {
		return "", model.ErrInvalidState
	}
	if replay {
		if err := p.validatePrepaid(in, ref.OrderID); err != nil {
			return "", err
		}
	}
	return ref.OrderID, nil
}

func (p Profile) validatePrepaid(in Agreement, id string) error {
	t, err := p.Trip(in.TripID)
	if err != nil {
		return err
	}
	if t.Session.CatalogVersion != in.RouteVersion || t.OrderID != "" && t.OrderID != id {
		return ErrDemoMissing
	}
	t.OrderID = id
	_, err = p.prepaid(t)
	return err
}

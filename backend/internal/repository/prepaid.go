package repository

import (
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// Используем исходные tripId и orderId. Перенос игры требует отдельного
// resume с проверкой поколения, привязки и ревизии активной игры.
func (p Profile) prepaid(t model.SavedTrip) (any, error) {
	s := t.Session
	choice := s.State.Chosen
	search := choice.Search
	var id string
	err := p.tx.QueryRowContext(p.ctx, `SELECT o.order_id
 FROM account_trips t
 JOIN orders o ON o.order_id=t.order_id AND o.catalog_version=t.catalog_version
 JOIN payments p ON p.order_id=o.order_id
 JOIN quotes q ON q.order_id=p.order_id AND q.quote_version=p.quote_version
 WHERE t.account_id=? AND t.past=0 AND t.catalog_version=? AND o.route_id=? AND o.offer_id=?
 AND (?='' OR t.order_id=?)
 AND t.state->>'$.stage'='revealed' AND t.state->>'$.routeId'=o.route_id
 AND t.state->>'$.chosen.search.originCityId'=? AND t.state->>'$.chosen.search.transport'=?
 AND t.state->>'$.chosen.search.dateFrom'=? AND t.state->>'$.chosen.search.dateTo'=?
 AND t.state->>'$.chosen.search.adults'=? AND t.state->>'$.chosen.search.children'=?
 AND t.order_status IN ('issuing','partial','complete')
 AND p.status='confirmed' AND p.provider_id<>'' AND p.verified_at IS NOT NULL
 AND p.amount_kopecks=q.total_kopecks AND q.total_kopecks>0 AND q.currency='RUB'
 AND NOT EXISTS (SELECT 1 FROM services s WHERE s.order_id=o.order_id
    AND s.status IN ('cancelling','cancelled','used') FOR SHARE)
 AND NOT EXISTS (SELECT 1 FROM ticket_segments ts WHERE ts.order_id=o.order_id AND ts.status='used' FOR SHARE)
 AND NOT EXISTS (SELECT 1 FROM quotes newer WHERE newer.order_id=q.order_id AND newer.quote_version>q.quote_version)
 ORDER BY p.created_at DESC, o.order_id LIMIT 1 FOR SHARE`,
		p.owner, s.CatalogVersion, s.State.RouteID, choice.Envelopes[0].CatalogOfferID, t.OrderID, t.OrderID,
		search.OriginCityID, search.Transport, search.DateFrom, search.DateTo, search.Adults, search.Children).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDemoMissing
	}
	if err != nil {
		return nil, err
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
		t, err := p.Trip(in.TripID)
		if err != nil {
			return "", err
		}
		if t.Session.State.Chosen == nil || t.Session.CatalogVersion != in.RouteVersion || t.OrderID != "" && t.OrderID != ref.OrderID {
			return "", ErrDemoMissing
		}
		t.OrderID = ref.OrderID
		if _, err = p.prepaid(t); err != nil {
			return "", err
		}
	}
	return ref.OrderID, nil
}

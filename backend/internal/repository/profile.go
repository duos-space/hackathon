package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

const profilePageSize = 20

// Profile существует только внутри транзакции авторизованного пользователя.
type Profile struct {
	ctx            context.Context
	tx             *sql.Tx
	owner, binding string
	games          Sessions
}

func (a Accounts) WithProfile(ctx context.Context, token [32]byte, run func(Profile) error) error {
	_, err := a.WithSession(ctx, token, func(tx *sql.Tx, s *model.AccountSession) error {
		if s.Role != "user" {
			return model.ErrForbidden
		}
		if err := run(Profile{ctx: ctx, tx: tx, owner: s.AccountID, binding: s.OfflineBinding, games: a.Games}); err != nil {
			return err
		}
		// Срок мог закончиться во время ожидания блокировки поездки.
		if !s.Active(time.Now()) {
			return model.ErrLoginRequired
		}
		return nil
	})
	return err
}

// Ключ уникален для владельца на всех операциях профиля. WithSession блокирует
// аккаунт до фиксации результата, включая параллельные запросы из разных сессий.
func (p Profile) Once(key string, request any, apply func() (any, error)) (json.RawMessage, error) {
	input, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	fingerprint := sha256.Sum256(input)
	hash := sha256.Sum256([]byte(key))
	var saved, response []byte
	err = p.tx.QueryRowContext(p.ctx, `SELECT fingerprint,response FROM profile_operations
 WHERE owner_id=? AND key_hash=?`, p.owner, hash[:]).Scan(&saved, &response)
	if err == nil {
		if !bytes.Equal(saved, fingerprint[:]) {
			return nil, model.ErrKeyConflict
		}
		return response, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// Проверка повтора до выхода из транзакции за данными поставщика.
	if apply == nil {
		return nil, nil
	}
	result, err := apply()
	if err != nil {
		return nil, err
	}
	response, err = json.Marshal(result)
	if err != nil {
		return nil, err
	}
	_, err = p.tx.ExecContext(p.ctx, `INSERT INTO profile_operations(owner_id,key_hash,fingerprint,response)
 VALUES (?,?,?,?)`, p.owner, hash[:], fingerprint[:], response)
	return response, err
}

func validProfileID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func (p Profile) cursor(list, id string) string {
	sum := sha256.Sum256([]byte(p.owner + "/" + list + "/" + id))
	return id + "." + hex.EncodeToString(sum[:])
}

func (p Profile) after(list, cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	id, _, _ := strings.Cut(cursor, ".")
	if !validProfileID(id) || cursor != p.cursor(list, id) {
		return "", model.ErrInvalidInput
	}
	return id, nil
}

func traveller(id, profileID string) (model.Traveller, error) {
	data, err := service.DemoProfile(profileID)
	if err != nil {
		return model.Traveller{}, model.ErrInvalidState
	}
	return model.Traveller{ID: id, ProfileID: data.ID, Name: data.Name, Category: data.Category}, nil
}

func (p Profile) Travellers(cursor string) (model.Page[model.Traveller], error) {
	page := model.Page[model.Traveller]{Items: []model.Traveller{}}
	after, err := p.after("travellers", cursor)
	if err != nil {
		return page, err
	}
	rows, err := p.tx.QueryContext(p.ctx, `SELECT id,demo_profile_id FROM travellers
 WHERE owner_id=? AND id>? ORDER BY id LIMIT ?`, p.owner, after, profilePageSize+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == profilePageSize {
			page.Next = p.cursor("travellers", page.Items[profilePageSize-1].ID)
			break
		}
		var id, profileID string
		if err := rows.Scan(&id, &profileID); err != nil {
			return page, err
		}
		item, err := traveller(id, profileID)
		if err != nil {
			return page, err
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}

func (p Profile) profileForUpdate(id string) (string, error) {
	if !validProfileID(id) {
		return "", model.ErrForbidden
	}
	var current string
	err := p.tx.QueryRowContext(p.ctx, "SELECT demo_profile_id FROM travellers WHERE owner_id=? AND id=? FOR UPDATE", p.owner, id).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return "", model.ErrForbidden
	}
	return current, err
}

func (p Profile) ChangeTraveller(action, id, profileID string) (any, error) {
	if action != "POST" {
		if _, err := p.profileForUpdate(id); err != nil {
			return nil, err
		}
	}
	if action == "DELETE" {
		_, err := p.tx.ExecContext(p.ctx, "DELETE FROM travellers WHERE owner_id=? AND id=?", p.owner, id)
		return nil, err
	}
	if _, err := service.DemoProfile(profileID); err != nil {
		return nil, err
	}
	var err error
	switch action {
	case "POST":
		id = newID()
		_, err = p.tx.ExecContext(p.ctx, "INSERT INTO travellers(owner_id,id,demo_profile_id) VALUES (?,?,?)", p.owner, id, profileID)
	case "PUT":
		_, err = p.tx.ExecContext(p.ctx, "UPDATE travellers SET demo_profile_id=? WHERE owner_id=? AND id=?", profileID, p.owner, id)
	default:
		return nil, model.ErrInvalidInput
	}
	if err != nil {
		return nil, err
	}
	return traveller(id, profileID)
}

// CreateDraft связывает заказ с поездкой только в транзакции согласования.
// Оригинальный ключ игры остается у заказа при дальнейших переносах.
func (p Profile) CreateDraft(tripID, orderID string, revision uint64) error {
	t, err := p.Trip(tripID)
	if err != nil {
		return err
	}
	if t.Session.Revision != revision {
		return model.ErrRevisionConflict
	}
	if t.OrderID != "" || t.Session.State.Stage != "revealed" || t.Session.State.Chosen == nil {
		return model.ErrActionUnavailable
	}
	var hash []byte
	if err := p.tx.QueryRowContext(p.ctx, "SELECT session_hash FROM account_trips WHERE id=? AND account_id=?", tripID, p.owner).Scan(&hash); err != nil {
		return err
	}
	if len(hash) != 32 {
		return model.ErrActionUnavailable
	}
	trip := *t.Session.State.Chosen.Envelopes[0].Trip
	trip.OrderID = orderID
	if err := CreateOrder(p.ctx, p.tx, [32]byte(hash), t.Session.CatalogVersion, trip); err != nil {
		return err
	}
	_, err = p.tx.ExecContext(p.ctx, "UPDATE account_trips SET order_id=?,order_status='draft' WHERE id=? AND account_id=?", orderID, tripID, p.owner)
	return err
}

// SnapshotPassengers работает в транзакции оформления. До первой записи
// сверяем всю группу, включая замену профиля без смены категории.
func (p Profile) SnapshotPassengers(tripID, orderID string, group []model.PassengerSelection) error {
	trip, err := p.Trip(tripID)
	if err != nil {
		return err
	}
	choice := trip.Session.State.Chosen
	if choice == nil || trip.Session.State.Stage != "revealed" || orderID == "" || trip.OrderID != orderID || trip.OrderStatus != "draft" {
		return model.ErrActionUnavailable
	}
	slots := choice.Envelopes[0].Trip.Slots
	if len(group) != len(slots) {
		return model.ErrInvalidInput
	}
	seenProfiles := map[string]bool{}
	seenPassengers := map[string]bool{}
	profiles := make([]model.DemoProfile, len(group))
	assigned := make([]string, len(group))
	taken := map[string]bool{}
	for i, member := range group {
		if seenProfiles[member.ProfileID] || member.PassengerID == "" || seenPassengers[member.PassengerID] {
			return model.ErrInvalidInput
		}
		seenProfiles[member.ProfileID] = true
		seenPassengers[member.PassengerID] = true
		current, err := p.profileForUpdate(member.TravellerID)
		if errors.Is(err, model.ErrForbidden) || err == nil && current != member.ProfileID {
			return model.ErrRevisionConflict
		}
		if err != nil {
			return err
		}
		data, err := service.DemoProfile(current)
		if err != nil || data.Document != "ru_internal_passport" || data.Phone != "ru" {
			return model.ErrInvalidInput
		}
		profiles[i] = data
		for _, slot := range slots {
			if !taken[slot.ID] && slot.Child == (data.Category == "child") {
				taken[slot.ID] = true
				assigned[i] = slot.ID
				break
			}
		}
		if assigned[i] == "" {
			return model.ErrInvalidInput
		}
	}
	var exists bool
	if err := p.tx.QueryRowContext(p.ctx, "SELECT EXISTS(SELECT 1 FROM passengers WHERE order_id=?)", orderID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return model.ErrActionUnavailable
	}
	for i, member := range group {
		data := profiles[i]
		_, err := p.tx.ExecContext(p.ctx, `INSERT INTO passengers
 (order_id,passenger_id,slot_id,traveller_id,demo_profile_id,display_name) VALUES(?,?,?,?,?,?)`,
			orderID, member.PassengerID, assigned[i], member.TravellerID, data.ID, data.Name)
		if err != nil {
			return err
		}
	}
	return nil
}

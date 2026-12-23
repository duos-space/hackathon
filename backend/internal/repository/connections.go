package repository

import (
	"context"
	"database/sql"
	"errors"

	"github.com/duos-space/hackathon/backend/internal/model"
)

type Connections struct{ DB *sql.DB }

func (c Connections) Connect(ctx context.Context, id string, token [32]byte) error {
	_, err := c.DB.ExecContext(ctx, `INSERT INTO trip_connections(connection_id,token_hash,expires_at,next_poll)
 VALUES(?,?,UTC_TIMESTAMP(6)+INTERVAL 10 SECOND,UTC_TIMESTAMP(6)+INTERVAL 10 SECOND)`, id, token[:])
	return err
}

func (c Connections) Pending(ctx context.Context, id string) ([32]byte, error) {
	var token []byte
	err := c.DB.QueryRowContext(ctx, `SELECT token_hash FROM trip_connections
 WHERE connection_id=? AND NOT closing AND trip_id IS NULL AND expires_at>UTC_TIMESTAMP(6)`, id).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		err = model.ErrActionUnavailable
	}
	if err != nil {
		return [32]byte{}, err
	}
	return [32]byte(token), nil
}

func (c Connections) Bind(ctx context.Context, id, trip string, after int) error {
	result, err := c.DB.ExecContext(ctx, `UPDATE trip_connections SET trip_id=?,delivered=?,
 expires_at=UTC_TIMESTAMP(6)+INTERVAL 1 HOUR,next_poll=UTC_TIMESTAMP(6)
 WHERE connection_id=? AND NOT closing AND trip_id IS NULL AND expires_at>UTC_TIMESTAMP(6)`, trip, after, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return model.ErrActionUnavailable
	}
	return err
}

// С момента закрытия expires_at ограничивает только повторы Disconnect.
// Срок подписки (10 секунд после CONNECT) может уже истечь до первой попытки.
// Повторный MESSAGE не продлевает закрытие.
func (c Connections) BeginClose(ctx context.Context, id string) (bool, error) {
	result, err := c.DB.ExecContext(ctx, `UPDATE trip_connections
 SET closing=TRUE,expires_at=UTC_TIMESTAMP(6)+INTERVAL 1 MINUTE,
 next_poll=UTC_TIMESTAMP(6)+INTERVAL 15 SECOND
 WHERE connection_id=? AND NOT closing`, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (c Connections) Delete(ctx context.Context, id string) error {
	_, err := c.DB.ExecContext(ctx, "DELETE FROM trip_connections WHERE connection_id=?", id)
	return err
}

type Connection struct {
	ID        string
	Token     [32]byte
	TripID    string
	Delivered int
	Expired   bool
	Closing   bool
}

// Один обработчик забирает одно соединение. Блокировка строки не удерживается
// во время Send. После сбоя процесса запись снова доступна через 15 секунд.
func (c Connections) Claim(ctx context.Context) (*Connection, error) {
	tx, err := c.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var row Connection
	var token []byte
	err = tx.QueryRowContext(ctx, `SELECT connection_id,token_hash,COALESCE(trip_id,''),delivered,expires_at<=UTC_TIMESTAMP(6),closing
 FROM trip_connections WHERE next_poll<=UTC_TIMESTAMP(6) ORDER BY next_poll LIMIT 1 FOR UPDATE SKIP LOCKED`).
		Scan(&row.ID, &token, &row.TripID, &row.Delivered, &row.Expired, &row.Closing)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row.Token = [32]byte(token)
	if _, err = tx.ExecContext(ctx, `UPDATE trip_connections SET next_poll=UTC_TIMESTAMP(6)+INTERVAL 15 SECOND WHERE connection_id=?`, row.ID); err != nil {
		return nil, err
	}
	return &row, tx.Commit()
}

func (c Connections) Confirm(ctx context.Context, row *Connection, delivered int) error {
	_, err := c.DB.ExecContext(ctx, `UPDATE trip_connections SET next_poll=IF(? > delivered,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6)+INTERVAL 1 SECOND),delivered=?
 WHERE connection_id=? AND delivered=? AND NOT closing`, delivered, delivered, row.ID, row.Delivered)
	return err
}

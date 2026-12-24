package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// Канал читает только поездки самого путешественника. Ни чтение, ни
// переподключение не продлевают срок бездействия учетной записи.
const activeOwner = ` FROM account_sessions s JOIN accounts a ON a.id=s.account_id
 WHERE s.token_hash=? AND a.role='user' AND a.deleted_at IS NULL
 AND s.expires_at>UTC_TIMESTAMP(6) AND s.idle_expires_at>UTC_TIMESTAMP(6)`

type Positions struct{ DB *sql.DB }

func (p Positions) Authenticate(ctx context.Context, token [32]byte) error {
	var one int
	err := p.DB.QueryRowContext(ctx, "SELECT 1"+activeOwner, token[:]).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return model.ErrSessionRequired
	}
	return err
}

func (p Positions) Load(ctx context.Context, token [32]byte, id string) (model.Session, time.Time, error) {
	var s model.Session
	var updated time.Time
	var raw []byte
	err := p.DB.QueryRowContext(ctx, `SELECT revision,catalog_version,state,updated_at FROM account_trips
 WHERE id=? AND schema_version=? AND account_id=(SELECT a.id`+activeOwner+")", id, schemaVersion, token[:]).Scan(&s.Revision, &s.CatalogVersion, &raw, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		err = model.ErrSessionRequired
	}
	if err == nil {
		s.State, err = model.DecodeStateAtRevision(raw, s.Revision)
	}
	return s, updated, err
}

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"

	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
)

// Отдельный режим запуска администратора стенда. Пароль поступает только
// через stdin, учетная запись с занятым логином никогда не повышается.
func createSupervisor(ctx context.Context, db *sql.DB, input io.Reader) error {
	var credentials struct {
		Login    string `json:"login"`
		Password string `json:"password"`
	}
	raw, err := io.ReadAll(io.LimitReader(input, 16385))
	if err != nil || len(raw) > 16384 || json.Unmarshal(raw, &credentials) != nil || !service.ValidCredentials(credentials.Login, credentials.Password) {
		return errors.New("передайте через stdin JSON с login и password")
	}
	hash, err := service.PasswordHash(credentials.Password)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = (repository.Accounts{DB: db}).CreateAccount(ctx, tx, credentials.Login, hash, "supervisor"); err != nil {
		return err
	}
	return tx.Commit()
}

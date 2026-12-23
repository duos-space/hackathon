-- +goose NO TRANSACTION
-- +goose Up
ALTER TABLE trip_connections ADD COLUMN closing BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
-- Откатывать только после остановки доставки и закрытия соединений.
ALTER TABLE trip_connections DROP COLUMN closing;

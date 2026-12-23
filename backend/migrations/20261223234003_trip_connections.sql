-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE trip_connections (
    connection_id VARBINARY(50) PRIMARY KEY,
    token_hash BINARY(32) NOT NULL,
    trip_id VARBINARY(128) NULL,
    delivered TINYINT UNSIGNED NOT NULL DEFAULT 0,
    expires_at DATETIME(6) NOT NULL,
    next_poll DATETIME(6) NOT NULL,
    CHECK (delivered <= 5),
    INDEX (next_poll)
) ENGINE=InnoDB;

-- +goose Down
-- Остановить доставку и закрыть соединения до отката.
DROP TABLE trip_connections;

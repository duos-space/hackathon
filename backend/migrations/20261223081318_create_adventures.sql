-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE adventures (
    session_hash BINARY(32) NOT NULL PRIMARY KEY,
    revision BIGINT UNSIGNED NOT NULL DEFAULT 0,
    schema_version SMALLINT UNSIGNED NOT NULL,
    catalog_version VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
    state JSON NOT NULL,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    CONSTRAINT chk_adventures_schema CHECK (schema_version > 0),
    CONSTRAINT chk_adventures_state CHECK (JSON_TYPE(state) = 'OBJECT')
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
-- Только для пустого тестового стенда. Все приключения будут удалены.
DROP TABLE adventures;

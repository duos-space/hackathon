-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE accounts (
    id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
    login VARBINARY(1024) NOT NULL UNIQUE,
    password_hash VARBINARY(255) NOT NULL,
    role ENUM('user','manager','supervisor') NOT NULL,
    permissions JSON NOT NULL,
    permissions_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    deleted_at DATETIME(6) NULL,
    CHECK (JSON_TYPE(permissions) = 'ARRAY'),
    CHECK (permissions_version BETWEEN 1 AND 9007199254740991)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE account_sessions (
    token_hash BINARY(32) PRIMARY KEY,
    account_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    offline_binding CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL UNIQUE,
    expires_at DATETIME(6) NOT NULL,
    idle_expires_at DATETIME(6) NOT NULL,
    FOREIGN KEY (account_id) REFERENCES accounts(id),
    CHECK (idle_expires_at <= expires_at)
) ENGINE=InnoDB;

-- При перезапуске игры сохраняем последний снимок и освобождаем ключ игры.
CREATE TABLE account_trips (
    id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
    account_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    session_hash BINARY(32) NULL UNIQUE,
    revision BIGINT UNSIGNED NOT NULL,
    schema_version SMALLINT UNSIGNED NOT NULL,
    catalog_version VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
    state JSON NOT NULL,
    updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    FOREIGN KEY (account_id) REFERENCES accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
-- Только на изолированной тестовой БД.
DROP TABLE account_trips;
DROP TABLE account_sessions;
DROP TABLE accounts;

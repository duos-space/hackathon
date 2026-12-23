-- +goose NO TRANSACTION
-- +goose Up
-- Запись создается только вместе с разрешением выписки после проверки оплаты.
CREATE TABLE boarding_checks (
    order_id VARCHAR(64) PRIMARY KEY,
    quote_version BIGINT UNSIGNED NOT NULL,
    generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
    checked_at DATETIME(6),
    next_check DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    ready BOOLEAN NOT NULL DEFAULT FALSE,
    INDEX (next_check),
    FOREIGN KEY (order_id,quote_version) REFERENCES checkout_versions(order_id,quote_version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE boarding_documents (
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    document_id CHAR(32) NOT NULL,
    kind ENUM('receipt','coupon','admission','voucher') NOT NULL,
    version INT UNSIGNED NOT NULL CHECK (version > 0),
    original MEDIUMBLOB NOT NULL,
    revoked_at DATETIME(6),
    PRIMARY KEY (order_id,service_id,kind,version),
    UNIQUE (document_id,version),
    FOREIGN KEY (order_id,service_id) REFERENCES services(order_id,service_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE boarding_cases (
    case_id CHAR(32) PRIMARY KEY,
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    deadline DATETIME(6) NOT NULL,
    opened_at DATETIME(6) NOT NULL,
    resolved_at DATETIME(6),
    active_order VARCHAR(64) GENERATED ALWAYS AS (IF(resolved_at IS NULL,order_id,NULL)) STORED UNIQUE,
    INDEX (order_id,opened_at),
    FOREIGN KEY (order_id) REFERENCES boarding_checks(order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
-- Только на одноразовой тестовой БД.
DROP TABLE boarding_cases;
DROP TABLE boarding_documents;
DROP TABLE boarding_checks;

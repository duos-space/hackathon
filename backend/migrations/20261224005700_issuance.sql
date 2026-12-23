-- +goose NO TRANSACTION
-- +goose Up
-- Задание остается после завершения. Номер документа хранится только в услуге.
CREATE TABLE issuance_jobs (
    id CHAR(32) PRIMARY KEY,
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL,
    phase ENUM('ready','running','manual','done','stopped') NOT NULL DEFAULT 'ready',
    attempt TINYINT UNSIGNED NOT NULL DEFAULT 0 CHECK (attempt <= 5),
    run_at DATETIME(6) NOT NULL,
    deadline DATETIME(6) NOT NULL,
    lease_until DATETIME(6),
    generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
    case_id CHAR(32) UNIQUE,
    opened_at DATETIME(6),
    confirmed_at DATETIME(6),
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    UNIQUE (order_id,service_id),
    INDEX ready (phase,run_at,id),
    INDEX recovery (phase,lease_until,id),
    FOREIGN KEY (order_id,quote_version) REFERENCES checkout_versions(order_id,quote_version),
    FOREIGN KEY (order_id,service_id) REFERENCES services(order_id,service_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE issuance_attempts (
    job_id CHAR(32) NOT NULL,
    attempt TINYINT UNSIGNED NOT NULL CHECK (attempt <= 5),
    occurred_at DATETIME(6) NOT NULL,
    result ENUM('confirmed','failed','unknown') NOT NULL,
    PRIMARY KEY (job_id,attempt),
    FOREIGN KEY (job_id) REFERENCES issuance_jobs(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE issuance_actions (
    actor_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    key_hash BINARY(32) NOT NULL,
    case_id CHAR(32) NOT NULL,
    action ENUM('clarify','issue','call','close') NOT NULL,
    result ENUM('pending','confirmed','failed','unknown','requested','closed') NOT NULL,
    response JSON NULL,
    CHECK ((result='pending') = (response IS NULL)),
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (actor_id,key_hash),
    INDEX by_case (case_id,action,created_at),
    FOREIGN KEY (case_id) REFERENCES issuance_jobs(case_id),
    FOREIGN KEY (actor_id) REFERENCES accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
-- Только на одноразовой базе без незавершенных операций.
DROP TABLE issuance_actions;
DROP TABLE issuance_attempts;
DROP TABLE issuance_jobs;

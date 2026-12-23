-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE IF NOT EXISTS payments (
    payment_id CHAR(32) PRIMARY KEY,
    order_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL,
    amount_kopecks BIGINT UNSIGNED NOT NULL CHECK (amount_kopecks > 0),
    provider_id VARCHAR(64) UNIQUE,
    checkout_url TEXT,
    status ENUM('checking','pending','confirmed','failed','refund_pending','partially_refunded','refunded') NOT NULL DEFAULT 'checking',
    active_order VARCHAR(64) GENERATED ALWAYS AS (IF(status='failed',NULL,order_id)) STORED UNIQUE,
    verified_at DATETIME(6),
    next_check DATETIME(6) DEFAULT CURRENT_TIMESTAMP(6),
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    INDEX (next_check),
    INDEX (order_id,created_at),
    FOREIGN KEY (order_id,quote_version) REFERENCES quotes(order_id,quote_version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS payment_refunds (
    refund_id CHAR(32) PRIMARY KEY,
    payment_id CHAR(32) NOT NULL,
    provider_id VARCHAR(64) UNIQUE,
    amount_kopecks BIGINT UNSIGNED NOT NULL CHECK (amount_kopecks > 0),
    status ENUM('checking','pending','failed','confirmed') NOT NULL DEFAULT 'checking',
    next_check DATETIME(6) DEFAULT CURRENT_TIMESTAMP(6),
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    INDEX (next_check),
    UNIQUE (payment_id,refund_id),
    FOREIGN KEY (payment_id) REFERENCES payments(payment_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- Долю услуги нельзя вернуть второй раз, даже пока ответ провайдера неизвестен.
CREATE TABLE IF NOT EXISTS refund_lines (
    payment_id CHAR(32) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    refund_id CHAR(32) NOT NULL,
    PRIMARY KEY (payment_id,service_id),
    FOREIGN KEY (payment_id,refund_id) REFERENCES payment_refunds(payment_id,refund_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS payment_events (
    event_id CHAR(32) PRIMARY KEY,
    payment_id CHAR(32) NOT NULL,
    operation_id CHAR(32) NOT NULL,
    kind ENUM('payment','refund','support','cancellation') NOT NULL,
    status VARCHAR(64) NOT NULL,
    action VARCHAR(64) NOT NULL,
    occurred_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    UNIQUE (operation_id,kind,status),
    FOREIGN KEY (payment_id) REFERENCES payments(payment_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
-- Только для одноразовой тестовой базы после завершения сверок.
DROP TABLE payment_events;
DROP TABLE refund_lines;
DROP TABLE payment_refunds;
DROP TABLE payments;

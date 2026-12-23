-- +goose NO TRANSACTION
-- +goose Up
-- Версия хранит проверенный состав, исходные пары ID и согласия в порядке запроса.
CREATE TABLE checkout_versions (
    order_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL,
    snapshot JSON NOT NULL,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (order_id, quote_version),
    FOREIGN KEY (order_id, quote_version) REFERENCES quotes(order_id, quote_version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- Ключ записывается до обращения к поставщику. Неизвестный результат переживает рестарт.
CREATE TABLE checkout_holds (
    booking_id CHAR(32) PRIMARY KEY,
    order_id VARCHAR(64) NOT NULL,
    state ENUM('pending','aborted','held','releasing','released') NOT NULL,
    deadline DATETIME(6) NOT NULL,
    active_order VARCHAR(64) GENERATED ALWAYS AS
        (IF(state IN ('pending','aborted','held'),order_id,NULL)) STORED UNIQUE,
    INDEX cleanup (state,deadline),
    INDEX by_order (order_id,state),
    FOREIGN KEY (order_id) REFERENCES orders(order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
-- На одноразовой БД после освобождения броней.
DROP TABLE checkout_holds;
DROP TABLE checkout_versions;

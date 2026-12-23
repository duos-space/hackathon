-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE checkout_events (
    event_id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    order_id VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL,
    occurred_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    INDEX order_history (order_id, event_id),
    FOREIGN KEY (order_id) REFERENCES orders(order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- Переносим только известные события. Время промежуточных переходов
-- до появления журнала не восстанавливаем.
INSERT INTO checkout_events (order_id, status, occurred_at)
    SELECT order_id, IF(quote_version=1,'draft','reserved'), created_at
    FROM checkout_versions ORDER BY order_id, quote_version;

INSERT INTO checkout_events (order_id, status, occurred_at)
    SELECT t.order_id, t.order_status, t.updated_at
    FROM account_trips t JOIN (
        SELECT order_id, MAX(quote_version) AS latest FROM checkout_versions GROUP BY order_id
    ) v USING(order_id)
    WHERE t.order_status <> IF(v.latest=1,'draft','reserved');

-- Старый обработчик менял только статус услуги, оставляя сегменты в draft.
UPDATE ticket_segments ts JOIN services s USING(order_id,service_id)
    SET ts.status=s.status
    WHERE ts.status='draft' AND s.status IN ('reserved','cancelled');

-- +goose Down
-- Только на одноразовой базе. Удаляет историю смены статусов.
DROP TABLE checkout_events;

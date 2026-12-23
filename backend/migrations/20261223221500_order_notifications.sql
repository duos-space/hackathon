-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE order_notifications (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    order_id VARCHAR(64) NOT NULL,
    recipient_id VARBINARY(128) NOT NULL,
    event_id VARBINARY(128) NOT NULL,
    event_type VARCHAR(32) NOT NULL,
    service_id VARCHAR(64),
    occurred_at DATETIME(6) NOT NULL,
    deadline DATETIME(6),
    demo_phone VARCHAR(12),
    active BOOLEAN NOT NULL DEFAULT TRUE,
    manager_at DATETIME(6),
    UNIQUE KEY event_once (order_id, recipient_id, event_id),
    UNIQUE KEY first_waiting (order_id, recipient_id, service_id),
    KEY history (order_id, recipient_id, occurred_at, id),
    KEY manager_tasks (active, manager_at, id),
    FOREIGN KEY (order_id) REFERENCES orders(order_id),
    FOREIGN KEY (order_id, service_id) REFERENCES services(order_id, service_id),
    CHECK ((event_type = 'waiting') = (service_id IS NOT NULL)),
    CHECK (deadline IS NULL OR deadline > occurred_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE notification_deliveries (
    notification_id BIGINT UNSIGNED NOT NULL,
    channel ENUM('sms', 'call') NOT NULL,
    status ENUM('created', 'accepted', 'delivered', 'failed', 'unknown') NOT NULL,
    due_at DATETIME(6),
    version BIGINT UNSIGNED NOT NULL DEFAULT 0,
    provider_id VARBINARY(64),
    PRIMARY KEY (notification_id, channel),
    KEY ready (due_at, notification_id, channel),
    FOREIGN KEY (notification_id) REFERENCES order_notifications(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
-- Только для одноразовой БД. Удаляет историю, очередь и задачи на звонок.
DROP TABLE notification_deliveries;
DROP TABLE order_notifications;

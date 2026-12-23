-- +goose NO TRANSACTION
-- +goose Up
-- До выбора профилей в этих таблицах хранились только места группы.
-- Переименование сохраняет их идентификаторы, связи с билетами, отелем и тарифами.
RENAME TABLE passengers TO order_slots, service_passengers TO service_slots;
ALTER TABLE order_slots RENAME COLUMN passenger_id TO slot_id;
ALTER TABLE service_slots RENAME COLUMN passenger_id TO slot_id;
ALTER TABLE tickets RENAME COLUMN passenger_id TO slot_id;

-- После согласия у каждого места может быть один выбранный пассажир.
-- Сохраняем идентификаторы на момент выбора независимо от последующих правок профиля.
CREATE TABLE passengers (
    order_id VARCHAR(64) NOT NULL,
    passenger_id VARCHAR(64) NOT NULL,
    slot_id VARCHAR(64) NOT NULL,
    traveller_id VARCHAR(64) NOT NULL,
    demo_profile_id VARCHAR(64) NOT NULL,
    PRIMARY KEY (order_id, passenger_id),
    UNIQUE (order_id, slot_id),
    UNIQUE (order_id, traveller_id),
    UNIQUE (order_id, demo_profile_id),
    FOREIGN KEY (order_id, slot_id) REFERENCES order_slots(order_id, slot_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
-- Только для одноразовой тестовой БД. Откат удаляет привязки выбранных профилей.
DROP TABLE passengers;
ALTER TABLE tickets RENAME COLUMN slot_id TO passenger_id;
ALTER TABLE service_slots RENAME COLUMN slot_id TO passenger_id;
ALTER TABLE order_slots RENAME COLUMN slot_id TO passenger_id;
RENAME TABLE service_slots TO service_passengers, order_slots TO passengers;

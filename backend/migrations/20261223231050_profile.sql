-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE travellers (
    id CHAR(32) PRIMARY KEY,
    owner_id CHAR(32) NOT NULL,
    demo_profile_id VARCHAR(64) NOT NULL,
    INDEX owner_page (owner_id, id),
    FOREIGN KEY (owner_id) REFERENCES accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=ascii COLLATE=ascii_bin;

ALTER TABLE account_trips
    ADD COLUMN order_id VARCHAR(64) COLLATE utf8mb4_bin NULL UNIQUE,
    ADD CONSTRAINT fk_trip_order FOREIGN KEY (order_id) REFERENCES orders(order_id),
    ADD COLUMN order_status ENUM('draft','reserved','paying','issuing','partial','complete','cancelling','cancelled') NULL,
    ADD COLUMN past BOOLEAN GENERATED ALWAYS AS
        (state->>'$.stage' = 'finished' OR COALESCE(order_status = 'cancelled', FALSE)) STORED,
    ADD CONSTRAINT chk_trip_order CHECK ((order_id IS NULL) = (order_status IS NULL)),
    DROP INDEX account_id,
    ADD INDEX trip_page (account_id, past, id);

-- Старые привязки сохраняют исходный demo_profile_id.
ALTER TABLE passengers ADD COLUMN display_name VARCHAR(128) NULL;

CREATE TABLE profile_operations (
    owner_id CHAR(32) NOT NULL,
    key_hash BINARY(32) NOT NULL,
    fingerprint BINARY(32) NOT NULL,
    response JSON NOT NULL,
    PRIMARY KEY (owner_id, key_hash),
    FOREIGN KEY (owner_id) REFERENCES accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=ascii COLLATE=ascii_bin;

-- +goose Down
-- Только на одноразовой базе.
DROP TABLE profile_operations;
ALTER TABLE passengers DROP COLUMN display_name;
-- Внешнему ключу владельца нужен индекс и после удаления trip_page.
ALTER TABLE account_trips ADD INDEX account_id (account_id),
    DROP FOREIGN KEY fk_trip_order, DROP INDEX trip_page, DROP CHECK chk_trip_order,
    DROP COLUMN past, DROP COLUMN order_status, DROP COLUMN order_id;
DROP TABLE travellers;

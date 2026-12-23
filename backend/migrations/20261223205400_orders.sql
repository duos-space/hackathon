-- +goose NO TRANSACTION
-- +goose Up
-- Срок жизни заказа не зависит от перезапуска или удаления игровой сессии.
CREATE TABLE orders (
    order_id VARCHAR(64) PRIMARY KEY,
    session_hash BINARY(32) NOT NULL,
    catalog_version VARCHAR(64) NOT NULL,
    route_id VARCHAR(128) NOT NULL,
    offer_id VARCHAR(128) NOT NULL,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    INDEX (session_hash)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- Номер расчета и ревизия игры независимы. Новая версия добавляется вставкой.
CREATE TABLE quotes (
    order_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL CHECK (quote_version > 0),
    supplier_version BIGINT UNSIGNED NOT NULL CHECK (supplier_version > 0),
    currency CHAR(3) NOT NULL CHECK (currency = 'RUB'),
    total_kopecks BIGINT UNSIGNED NOT NULL,
    valid_until DATETIME(6) NOT NULL,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (order_id, quote_version),
    FOREIGN KEY (order_id) REFERENCES orders(order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE passengers (
    order_id VARCHAR(64) NOT NULL,
    passenger_id VARCHAR(64) NOT NULL,
    category ENUM('adult', 'child') NOT NULL,
    PRIMARY KEY (order_id, passenger_id),
    FOREIGN KEY (order_id) REFERENCES orders(order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE services (
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    supplier VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'draft',
    cancellation_terms TEXT NOT NULL,
    reservation_expires_at DATETIME(6),
    PRIMARY KEY (order_id, service_id),
    FOREIGN KEY (order_id) REFERENCES orders(order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE service_passengers (
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    passenger_id VARCHAR(64) NOT NULL,
    PRIMARY KEY (order_id, service_id, passenger_id),
    FOREIGN KEY (order_id, service_id) REFERENCES services(order_id, service_id),
    FOREIGN KEY (order_id, passenger_id) REFERENCES passengers(order_id, passenger_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE tickets (
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    passenger_id VARCHAR(64) NOT NULL,
    carrier VARCHAR(128) NOT NULL,
    ticket_number VARCHAR(64),
    PRIMARY KEY (order_id, service_id),
    FOREIGN KEY (order_id, service_id, passenger_id)
        REFERENCES service_passengers(order_id, service_id, passenger_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE segments (
    order_id VARCHAR(64) NOT NULL,
    segment_id VARCHAR(64) NOT NULL,
    transport VARCHAR(8) NOT NULL CHECK (transport IN ('rail', 'flight')),
    origin VARCHAR(128) NOT NULL,
    destination VARCHAR(128) NOT NULL,
    departure_utc DATETIME(6) NOT NULL,
    arrival_utc DATETIME(6) NOT NULL,
    from_zone CHAR(6) NOT NULL,
    to_zone CHAR(6) NOT NULL,
    PRIMARY KEY (order_id, segment_id),
    UNIQUE (order_id, segment_id, transport),
    CHECK (departure_utc < arrival_utc),
    FOREIGN KEY (order_id) REFERENCES orders(order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE flight_segments (
    order_id VARCHAR(64) NOT NULL,
    segment_id VARCHAR(64) NOT NULL,
    transport VARCHAR(8) NOT NULL DEFAULT 'flight' CHECK (transport = 'flight'),
    flight_number VARCHAR(64) NOT NULL,
    PRIMARY KEY (order_id, segment_id),
    FOREIGN KEY (order_id, segment_id, transport) REFERENCES segments(order_id, segment_id, transport)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE rail_segments (
    order_id VARCHAR(64) NOT NULL,
    segment_id VARCHAR(64) NOT NULL,
    transport VARCHAR(8) NOT NULL DEFAULT 'rail' CHECK (transport = 'rail'),
    train_number VARCHAR(64) NOT NULL,
    PRIMARY KEY (order_id, segment_id),
    FOREIGN KEY (order_id, segment_id, transport) REFERENCES segments(order_id, segment_id, transport)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE ticket_segments (
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    segment_id VARCHAR(64) NOT NULL,
    position SMALLINT UNSIGNED NOT NULL CHECK (position > 0),
    seat VARCHAR(64) NOT NULL CHECK (seat <> ''),
    carriage VARCHAR(64),
    travel_class VARCHAR(64),
    status VARCHAR(32) NOT NULL DEFAULT 'draft',
    PRIMARY KEY (order_id, service_id, segment_id),
    UNIQUE (order_id, service_id, position),
    FOREIGN KEY (order_id, service_id) REFERENCES tickets(order_id, service_id),
    FOREIGN KEY (order_id, segment_id) REFERENCES segments(order_id, segment_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE hotel_stays (
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    property_name VARCHAR(255) NOT NULL,
    check_in DATE NOT NULL,
    check_out DATE NOT NULL,
    booking_number VARCHAR(64),
    free_cancellation_until DATETIME(6),
    PRIMARY KEY (order_id, service_id),
    FOREIGN KEY (order_id, service_id) REFERENCES services(order_id, service_id),
    CHECK (check_out > check_in)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE room_nights (
    order_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    room VARCHAR(64) NOT NULL,
    night_date DATE NOT NULL,
    rate_kopecks BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (order_id, service_id, room, night_date),
    FOREIGN KEY (order_id, service_id) REFERENCES hotel_stays(order_id, service_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- Статус услуги меняется отдельно. Цена и доли привязаны к версии расчета.
CREATE TABLE fare_lines (
    order_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    tariff VARCHAR(128) NOT NULL,
    base_kopecks BIGINT UNSIGNED NOT NULL,
    total_kopecks BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (order_id, quote_version, service_id),
    FOREIGN KEY (order_id, quote_version) REFERENCES quotes(order_id, quote_version),
    FOREIGN KEY (order_id, service_id) REFERENCES services(order_id, service_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- NULL в service_id означает начисление на весь заказ.
CREATE TABLE fees (
    order_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL,
    fee_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64),
    kind ENUM('fee', 'supplier_fee', 'service_fee', 'tax') NOT NULL,
    recipient VARCHAR(128) NOT NULL,
    included BOOLEAN NOT NULL CHECK (included IN (0, 1)),
    amount_kopecks BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (order_id, quote_version, fee_id),
    FOREIGN KEY (order_id, quote_version) REFERENCES quotes(order_id, quote_version),
    FOREIGN KEY (order_id, quote_version, service_id) REFERENCES fare_lines(order_id, quote_version, service_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE discounts (
    order_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL,
    discount_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64),
    recipient VARCHAR(128) NOT NULL,
    amount_kopecks BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (order_id, quote_version, discount_id),
    FOREIGN KEY (order_id, quote_version) REFERENCES quotes(order_id, quote_version),
    FOREIGN KEY (order_id, quote_version, service_id) REFERENCES fare_lines(order_id, quote_version, service_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE fee_allocations (
    order_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL,
    fee_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    amount_kopecks BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (order_id, quote_version, fee_id, service_id),
    FOREIGN KEY (order_id, quote_version, fee_id) REFERENCES fees(order_id, quote_version, fee_id),
    FOREIGN KEY (order_id, quote_version, service_id) REFERENCES fare_lines(order_id, quote_version, service_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE discount_allocations (
    order_id VARCHAR(64) NOT NULL,
    quote_version BIGINT UNSIGNED NOT NULL,
    discount_id VARCHAR(64) NOT NULL,
    service_id VARCHAR(64) NOT NULL,
    amount_kopecks BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (order_id, quote_version, discount_id, service_id),
    FOREIGN KEY (order_id, quote_version, discount_id) REFERENCES discounts(order_id, quote_version, discount_id),
    FOREIGN KEY (order_id, quote_version, service_id) REFERENCES fare_lines(order_id, quote_version, service_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
-- Только на одноразовой тестовой БД. Удаляет всю историю заказов.
DROP TABLE discount_allocations;
DROP TABLE fee_allocations;
DROP TABLE discounts;
DROP TABLE fees;
DROP TABLE fare_lines;
DROP TABLE room_nights;
DROP TABLE hotel_stays;
DROP TABLE ticket_segments;
DROP TABLE rail_segments;
DROP TABLE flight_segments;
DROP TABLE segments;
DROP TABLE tickets;
DROP TABLE service_passengers;
DROP TABLE services;
DROP TABLE passengers;
DROP TABLE quotes;
DROP TABLE orders;

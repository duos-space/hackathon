-- +goose Up
CREATE TABLE routes (
    id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
    city VARCHAR(64) NOT NULL,
    minutes SMALLINT UNSIGNED NOT NULL,
    adult_kopecks INT UNSIGNED NOT NULL,
    night_kopecks INT UNSIGNED NOT NULL,
    access_mode ENUM('early','boarding','immediate') NOT NULL,
    scenario ENUM('normal','price','seat','room') NOT NULL DEFAULT 'normal',
    revision BIGINT UNSIGNED NOT NULL DEFAULT 1
) ENGINE=InnoDB;

INSERT INTO routes (id, city, minutes, adult_kopecks, night_kopecks, access_mode) VALUES
    ('rail-north','Ярославль',155,240000,149500,'early'),
    ('rail-south','Тула',120,160000,99500,'boarding'),
    ('rail-east','Владимир',240,320000,199500,'immediate');

CREATE TABLE bookings (
    route_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    snapshot JSON NOT NULL,
    PRIMARY KEY (route_id, id),
    FOREIGN KEY (route_id) REFERENCES routes(id)
) ENGINE=InnoDB;

CREATE TABLE operations (
    route_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    operation_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    booking_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    request_body VARBINARY(4096) NOT NULL,
    created_at TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (route_id, operation_key),
    FOREIGN KEY (route_id, booking_id) REFERENCES bookings(route_id, id)
) ENGINE=InnoDB;

GRANT SELECT, UPDATE ON supplier.routes TO 'supplier_api'@'%';
GRANT SELECT, INSERT, UPDATE ON supplier.bookings TO 'supplier_api'@'%';
GRANT SELECT, INSERT ON supplier.operations TO 'supplier_api'@'%';

-- +goose Down
REVOKE SELECT, INSERT ON supplier.operations FROM 'supplier_api'@'%';
REVOKE SELECT, INSERT, UPDATE ON supplier.bookings FROM 'supplier_api'@'%';
REVOKE SELECT, UPDATE ON supplier.routes FROM 'supplier_api'@'%';
DROP TABLE operations;
DROP TABLE bookings;
DROP TABLE routes;

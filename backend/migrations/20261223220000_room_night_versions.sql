-- +goose NO TRANSACTION
-- +goose Up
-- До обновления в заказе была только первая версия ставок.
ALTER TABLE room_nights
    ADD COLUMN quote_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    DROP PRIMARY KEY,
    ADD PRIMARY KEY (order_id, service_id, room, night_date, quote_version),
    ADD CONSTRAINT fk_night_quote FOREIGN KEY (order_id, quote_version)
        REFERENCES quotes(order_id, quote_version);

-- +goose Down
-- Только на одноразовой БД. Восстанавливаем прежние ставки первой версии.
DELETE FROM room_nights WHERE quote_version <> 1;
ALTER TABLE room_nights
    DROP FOREIGN KEY fk_night_quote,
    DROP PRIMARY KEY,
    DROP COLUMN quote_version,
    ADD PRIMARY KEY (order_id, service_id, room, night_date);

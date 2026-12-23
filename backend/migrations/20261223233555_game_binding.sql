-- +goose NO TRANSACTION
-- +goose Up
-- Для прежних игр вход неизвестен. Владелец восстановит их из профиля.
ALTER TABLE account_trips
    ADD COLUMN game_binding CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL;

-- +goose Down
-- Только на одноразовой базе.
ALTER TABLE account_trips DROP COLUMN game_binding;

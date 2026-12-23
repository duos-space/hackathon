-- +goose NO TRANSACTION
-- +goose Up
-- Для прежних сессий нельзя достоверно восстановить выбор конкретной вкладки.
-- NULL не дает доступа к привязанным играм. Снимки у владельцев сохраняются.
ALTER TABLE account_sessions
    ADD COLUMN trip_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL,
    ADD CONSTRAINT fk_session_trip FOREIGN KEY (trip_id) REFERENCES account_trips(id) ON DELETE SET NULL;

-- +goose Down
-- Только для изолированной БД. Откат теряет привязку к конкретному входу.
ALTER TABLE account_sessions
    DROP FOREIGN KEY fk_session_trip,
    DROP COLUMN trip_id;

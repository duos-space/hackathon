-- +goose NO TRANSACTION
-- +goose Up
-- Для списка менеджеров действие list однозначно задает объект, manager_id остается NULL.
ALTER TABLE manager_audit
    MODIFY COLUMN action ENUM('create','permissions','remove','list') NOT NULL;

-- +goose Down
-- В строгом режиме MySQL отклоняет сужение ENUM, если в журнале уже есть list.
-- Не удалять историю ради отката. Предыдущий сервер совместим с расширенным ENUM.
ALTER TABLE manager_audit
    MODIFY COLUMN action ENUM('create','permissions','remove') NOT NULL;

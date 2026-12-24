-- +goose NO TRANSACTION
-- +goose Up
-- Прежние записи не доказывают, кто запустил текущую сверку.
ALTER TABLE manager_case_assignments
    ADD COLUMN refund_by_assignee BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
-- Только после завершения активных сверок.
ALTER TABLE manager_case_assignments DROP COLUMN refund_by_assignee;

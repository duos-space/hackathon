-- +goose NO TRANSACTION
-- +goose Up
-- Платежи прежней версии могли уйти в магазин до потери ответа.
-- Только новая версия явно создает еще не отправленный платеж.
ALTER TABLE payments ADD COLUMN creation_attempted BOOLEAN NOT NULL DEFAULT TRUE;

-- +goose Down
-- Только для одноразовой БД без незавершенных оплат.
ALTER TABLE payments DROP COLUMN creation_attempted;

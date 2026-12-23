-- +goose NO TRANSACTION
-- +goose Up
-- Платежи прежней версии могли уйти в магазин до потери ответа.
-- Только новая версия явно создает еще не отправленный платеж.
-- В ранних сборках #113 этот столбец уже был добавлен до checkout_events.
-- Одна сессия MySQL выполняет весь блок, включая подготовленный запрос.
-- +goose StatementBegin
SET @payment_ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.columns
    WHERE table_schema=DATABASE() AND table_name='payments' AND column_name='creation_attempted'
), 'DO 0', 'ALTER TABLE payments ADD COLUMN creation_attempted BOOLEAN NOT NULL DEFAULT TRUE');
PREPARE payment_change FROM @payment_ddl;
EXECUTE payment_change;
DEALLOCATE PREPARE payment_change;
-- +goose StatementEnd

-- +goose Down
-- Только для одноразовой БД без незавершенных оплат.
ALTER TABLE payments DROP COLUMN creation_attempted;

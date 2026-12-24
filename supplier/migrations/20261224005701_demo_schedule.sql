-- +goose Up
-- Смена дат поездки меняет условия всех трех маршрутов.
UPDATE routes SET revision = revision + 1 WHERE id IN ('rail-north', 'rail-south', 'rail-east');

-- +goose Down
-- При возврате прежнего расписания старые ключи также не должны стать актуальными.
UPDATE routes SET revision = revision + 1 WHERE id IN ('rail-north', 'rail-south', 'rail-east');

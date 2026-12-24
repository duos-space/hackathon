-- +goose Up
-- В старой #113 до выписки статус заказа копировался в услуги, а сегменты
-- оставались в draft. Исправляем только целиком подтвержденный расчет.
CREATE TEMPORARY TABLE legacy_paid_orders (
    order_id VARCHAR(64) PRIMARY KEY,
    quote_version BIGINT UNSIGNED NOT NULL,
    booking_id CHAR(32) NOT NULL,
    deadline DATETIME(6) NOT NULL,
    fixture BOOLEAN NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

INSERT INTO legacy_paid_orders
SELECT p.order_id, p.quote_version, COALESCE(h.booking_id, RIGHT(p.provider_id,32)),
       q.valid_until, h.booking_id IS NULL
FROM payments p
JOIN account_trips t USING(order_id)
JOIN quotes q USING(order_id,quote_version)
JOIN checkout_versions v USING(order_id,quote_version)
LEFT JOIN checkout_holds h ON h.order_id=p.order_id AND h.booking_id=v.snapshot->>'$.BookingID'
WHERE t.order_status='issuing' AND p.status='confirmed' AND p.verified_at IS NOT NULL
  AND p.provider_id<>'' AND p.amount_kopecks=q.total_kopecks
  AND NOT EXISTS (SELECT 1 FROM quotes n WHERE n.order_id=p.order_id AND n.quote_version>p.quote_version)
  AND NOT EXISTS (SELECT 1 FROM services s WHERE s.order_id=p.order_id AND s.status<>'issuing')
  AND NOT EXISTS (SELECT 1 FROM ticket_segments ts WHERE ts.order_id=p.order_id AND ts.status<>'draft')
  AND ((h.state='held' AND h.deadline=q.valid_until)
    OR (p.provider_id REGEXP '^fixture-[0-9a-f]{32}$' AND v.snapshot->>'$.BookingID'=''
        AND NOT EXISTS (SELECT 1 FROM checkout_holds old_hold WHERE old_hold.order_id=p.order_id)));

-- Если #57 уже установлена, не меняем услуги, переданные в выписку.
SET @exclude_jobs = IF(EXISTS(
    SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='issuance_jobs'
), 'DELETE l FROM legacy_paid_orders l JOIN issuance_jobs j USING(order_id)', 'DO 0');
PREPARE exclude_jobs FROM @exclude_jobs;
EXECUTE exclude_jobs;
DEALLOCATE PREPARE exclude_jobs;

-- Только синтетические fixture-* не имели брони. Используем уникальный
-- суффикс тестового платежа. Срок исходного расчета не продлевается.
INSERT INTO checkout_holds(booking_id,order_id,state,deadline)
    SELECT booking_id,order_id,'held',deadline FROM legacy_paid_orders WHERE fixture;
UPDATE checkout_versions v JOIN legacy_paid_orders l USING(order_id,quote_version)
    SET v.snapshot=JSON_SET(v.snapshot,'$.BookingID',l.booking_id) WHERE l.fixture;

UPDATE services s JOIN legacy_paid_orders l USING(order_id)
    SET s.status='reserved', s.reservation_expires_at=l.deadline;
UPDATE ticket_segments ts JOIN legacy_paid_orders l USING(order_id)
    SET ts.status='reserved';

DROP TEMPORARY TABLE legacy_paid_orders;

-- +goose Down
-- Не возвращаем недостоверные статусы и не снимаем бронь. Для точного
-- восстановления прежнего состояния нужна резервная копия до обновления.
DO 0;

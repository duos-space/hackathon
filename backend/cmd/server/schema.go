package main

import (
	"context"
	"database/sql"
	"errors"
	"log"

	"github.com/go-sql-driver/mysql"
)

var (
	errSchema   = errors.New("схема приложения несовместима с миграцией")
	errReadOnly = errors.New("MySQL работает только на чтение")
)

// Проверяем фактические ограничения, не полагаясь на версию в журнале Goose.
// В MySQL 8.4 CHECK_CLAUSE содержит нормализованное выражение с кавычками.
const schemaQuery = `
SELECT
    @@GLOBAL.read_only OR @@GLOBAL.innodb_read_only OR @@SESSION.transaction_read_only
    OR EXISTS (SELECT 1 FROM information_schema.schemata_extensions
        WHERE schema_name = DATABASE() AND options LIKE '%READ ONLY=1%'),
    EXISTS (SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE() AND table_name = 'adventures' AND engine = 'InnoDB')
    AND EXISTS (SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE() AND table_name = 'trip_connections' AND engine = 'InnoDB')
    AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='trip_connections' AND column_name='closing' AND is_nullable='NO' AND column_default='0')
    AND (SELECT COUNT(*) = 8 FROM information_schema.tables
        WHERE table_schema = DATABASE() AND engine = 'InnoDB' AND table_name IN (
            'accounts', 'account_sessions', 'account_trips', 'manager_operations', 'manager_audit', 'manager_case_assignments',
            'travellers', 'profile_operations'))
    AND (SELECT COUNT(*) = 4 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND ((table_name='account_trips' AND column_name IN ('order_id','order_status','past'))
          OR (table_name='passengers' AND column_name='display_name')))
    AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='account_sessions' AND column_name='trip_id' AND column_type='char(32)' AND is_nullable='YES')
    AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='manager_audit' AND column_name='action' AND column_type LIKE '%''list''%')
    AND (SELECT COUNT(*) = 3 FROM information_schema.tables WHERE table_schema = DATABASE()
        AND engine = 'InnoDB' AND table_name IN ('boarding_checks','boarding_documents','boarding_cases'))
    AND (SELECT COUNT(*) = 3 FROM information_schema.tables
        WHERE table_schema = DATABASE() AND engine = 'InnoDB'
        AND table_name IN ('issuance_jobs','issuance_attempts','issuance_actions'))
    AND (SELECT COUNT(*) = 27 FROM information_schema.tables
        WHERE table_schema = DATABASE() AND engine = 'InnoDB' AND table_name IN (
            'order_notifications', 'notification_deliveries',
            'payments', 'payment_refunds', 'refund_lines', 'payment_events',
            'checkout_events', 'checkout_versions', 'checkout_holds', 'orders', 'quotes', 'passengers', 'services', 'order_slots', 'service_slots', 'tickets',
            'segments', 'flight_segments', 'rail_segments', 'ticket_segments', 'hotel_stays',
            'room_nights', 'fare_lines', 'fees', 'discounts', 'fee_allocations', 'discount_allocations'))
    AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='room_nights' AND column_name='quote_version' AND is_nullable='NO')
    AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='payments' AND column_name='creation_attempted' AND is_nullable='NO'
        AND data_type='tinyint' AND column_default='1' AND generation_expression='')
    AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='manager_case_assignments' AND column_name='refund_by_assignee' AND is_nullable='NO'
        AND data_type='tinyint' AND column_default='0' AND generation_expression='')
    AND (SELECT COUNT(*) = 1 AND MIN(column_name) = 'session_hash' AND COUNT(sub_part) = 0
        FROM information_schema.statistics
        WHERE table_schema = DATABASE() AND table_name = 'adventures' AND index_name = 'PRIMARY')
    AND (SELECT COUNT(*) = 7 FROM information_schema.columns
        WHERE table_schema = DATABASE() AND table_name = 'adventures' AND is_nullable = 'NO'
            AND generation_expression = ''
        AND (
            (column_name = 'session_hash' AND column_type = 'binary(32)') OR
            (column_name = 'revision' AND column_type = 'bigint unsigned' AND column_default = '0') OR
            (column_name = 'schema_version' AND column_type = 'smallint unsigned') OR
            (column_name = 'catalog_version' AND column_type = 'varchar(64)' AND collation_name = 'utf8mb4_bin') OR
            (column_name = 'state' AND column_type = 'json') OR
            (column_name IN ('created_at','updated_at') AND column_type = 'datetime(6)'
                AND column_default = 'CURRENT_TIMESTAMP(6)'
                AND (column_name = 'created_at' OR extra LIKE '%on update CURRENT_TIMESTAMP(6)%'))
        ))
    -- При создании сессии приложение передает только эти четыре значения.
    AND NOT EXISTS (SELECT 1 FROM information_schema.columns
        WHERE table_schema = DATABASE() AND table_name = 'adventures'
            AND column_name NOT IN ('session_hash', 'schema_version', 'catalog_version', 'state')
            AND is_nullable = 'NO' AND column_default IS NULL
            AND generation_expression = '' AND extra NOT LIKE '%auto_increment%')
    AND (SELECT COUNT(*) = 2 FROM information_schema.table_constraints AS tc
        JOIN information_schema.check_constraints AS cc USING (constraint_schema, constraint_name)
        WHERE tc.table_schema = DATABASE() AND tc.table_name = 'adventures'
            AND tc.constraint_type = 'CHECK' AND tc.enforced = 'YES'
            AND ((tc.constraint_name = 'chk_adventures_schema' AND cc.check_clause = ?)
                OR (tc.constraint_name = 'chk_adventures_state'
                    -- У литерала OBJECT префикс кодировки зависит от клиента миграции.
                    AND CAST(REGEXP_REPLACE(cc.check_clause, ' = _[a-z0-9]+', ' = ') AS BINARY) IN (?, ?))))
`

func checkDatabase(ctx context.Context, db *sql.DB) error {
	// Проверяем права чтения, не загружая данные игроков.
	rows, err := db.QueryContext(ctx, `SELECT session_hash, revision, schema_version,
        catalog_version, state, created_at, updated_at FROM adventures LIMIT 0`)
	if err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	var readOnly, compatible bool
	err = db.QueryRowContext(ctx, schemaQuery,
		"(`schema_version` > 0)",
		"(json_type(`state`) = \\'OBJECT\\')",
		"(json_type(`state`) = 'OBJECT')",
	).Scan(&readOnly, &compatible)
	if err != nil {
		return err
	}
	if readOnly {
		return errReadOnly
	}
	if !compatible {
		return errSchema
	}
	return nil
}

// Текст драйвера может содержать адрес и имя пользователя. Пишем только категорию и номер.
func logDatabaseFailure(err error) {
	var serverErr *mysql.MySQLError
	switch {
	case errors.Is(err, errReadOnly):
		log.Print("Готовность: MySQL работает только на чтение")
	case errors.Is(err, errSchema):
		log.Print("Готовность: несовместимая схема приложения")
	case errors.Is(err, context.DeadlineExceeded):
		log.Print("Готовность: истекло время проверки MySQL")
	case errors.As(err, &serverErr):
		reason := "ошибка запроса"
		switch serverErr.Number {
		case 1045:
			reason = "ошибка аутентификации"
		case 1044, 1142, 1143:
			reason = "недостаточно прав"
		case 1049, 1054, 1146:
			reason = "отсутствует БД, таблица или столбец"
		}
		log.Printf("Готовность: MySQL %d, %s", serverErr.Number, reason)
	default:
		log.Print("Готовность: сбой подключения к MySQL")
	}
}

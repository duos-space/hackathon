#!/bin/sh
set -eu
cd "$(dirname "$0")"

docker compose exec -T db sh -eu <<'SH'
# Не должно быть внешнего root или других учетных записей приложения.
accounts=$(MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql --protocol=socket -u root -BN -e "
  SELECT CONCAT(User, '@', Host) FROM mysql.user
  WHERE account_locked = 'N' ORDER BY User, Host")
if [ "$accounts" != 'root@localhost
supplier_api@%
supplier_migrator@%' ]; then
  echo 'Проверьте учетные записи изолированной БД' >&2
  exit 1
fi

api_query() {
  MYSQL_PWD="$SUPPLIER_DB_PASSWORD" mysql --protocol=TCP -h 127.0.0.1 -u supplier_api supplier -BN "$@"
}

# Проверить весь набор прав, включая отсутствие прав на DDL и таблицу Goose.
grants=$(api_query -e 'SHOW GRANTS')
expected='GRANT USAGE ON *.* TO `supplier_api`@`%`
GRANT SELECT, INSERT, UPDATE ON `supplier`.`bookings` TO `supplier_api`@`%`
GRANT SELECT, INSERT ON `supplier`.`operations` TO `supplier_api`@`%`
GRANT SELECT, UPDATE ON `supplier`.`routes` TO `supplier_api`@`%`'
if [ "$(echo "$grants" | LC_ALL=C sort)" != "$(echo "$expected" | LC_ALL=C sort)" ]; then
  echo 'Проверьте права supplier_api' >&2
  exit 1
fi
api_query -e 'SELECT * FROM routes LIMIT 0; SELECT * FROM bookings LIMIT 0; SELECT * FROM operations LIMIT 0'
if api_query -e 'SELECT * FROM goose_db_version LIMIT 0' 2>/dev/null; then
  echo 'У supplier_api есть доступ к истории миграций' >&2
  exit 1
fi
echo 'Права supplier_api и изоляция базы проверены'
SH

#!/bin/sh
set -eu

# В SQL допускается только сгенерированный hex-пароль.
case "${SUPPLIER_DB_PASSWORD:-}" in
  ''|*[!0-9a-f]*) echo 'Некорректный SUPPLIER_DB_PASSWORD' >&2; exit 1 ;;
esac

# Права API на конкретные таблицы выдает миграция после их создания.
MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql --protocol=socket -u root <<SQL
CREATE USER 'supplier_api'@'%' IDENTIFIED BY '$SUPPLIER_DB_PASSWORD';
GRANT SELECT, INSERT, UPDATE ON supplier.* TO 'supplier_migrator'@'%' WITH GRANT OPTION;
SQL

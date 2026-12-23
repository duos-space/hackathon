#!/bin/sh
# Проверка на отдельной локальной БД Compose после миграций.
set -eu
cd "$(dirname "$0")/.."
. ./.env
unset MYSQL_ROOT_PASSWORD
case "$DB_HOST" in
  127.0.0.1|localhost) ;;
  *) echo 'Для проверки нужна локальная БД Compose.' >&2; exit 1 ;;
esac

admin() {
  docker compose exec -T db sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql --protocol=SOCKET -u root "$MYSQL_DATABASE"'
}

# Случайные имя и пароль состоят только из префикса и шестнадцатеричных цифр.
account="order_test_$(openssl rand -hex 8)"
password=$(openssl rand -hex 24)
admin <<SQL
CREATE USER '$account'@'%' IDENTIFIED BY '$password';
SQL
cleanup() {
  echo "DROP USER '$account'@'%';" | admin
}
trap cleanup EXIT
{
  for table in orders services checkout_holds; do
    echo "GRANT SELECT, INSERT, UPDATE ON $table TO '$account'@'%';"
  done
  echo "GRANT UPDATE (ticket_number) ON tickets TO '$account'@'%';"
  echo "GRANT UPDATE (booking_number) ON hotel_stays TO '$account'@'%';"
  echo "GRANT UPDATE (status) ON ticket_segments TO '$account'@'%';"
  echo "GRANT SELECT, INSERT, DELETE ON passengers TO '$account'@'%';"
  for table in order_slots service_slots checkout_versions checkout_events tickets ticket_segments segments \
    flight_segments rail_segments hotel_stays room_nights quotes fare_lines fees discounts \
    fee_allocations discount_allocations; do
    echo "GRANT SELECT, INSERT ON $table TO '$account'@'%';"
  done
} | admin
(
  cd backend
  export PORT DB_HOST DB_PORT DB_NAME DB_TLS
  DB_USER="$account" DB_PASSWORD="$password" TEST_MYSQL_SCHEMA=ready \
    go test -race -count=1 -v -run '^TestMySQLOrder$' ./internal/repository
)

#!/usr/bin/env bash
# Только одноразовые контейнеры. Не читает настройки существующего стенда.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
ROOT=$PWD
tmp=$(mktemp -d)
# Удаляем временные ключи и при ошибках до запуска Compose.
trap 'rm -rf "$tmp"' EXIT
project="nomadstest$(openssl rand -hex 6)"
export APP_IMAGE=nomads-26-app:local MIGRATION_IMAGE=nomads-26-migrate:local
export DB_NETWORK="${project}_db" SECRETS_DIR="$tmp" ORIGIN_HOST=localhost
export TRIP_GATEWAY_KEY=$(openssl rand -hex 32)
export GATEWAY_TOKEN=$(openssl rand -hex 32)
export RELEASE_CATALOG=$(cat backend/internal/catalog/data/current.txt)
password=$(openssl rand -hex 24)
unset COMPOSE_PROFILES
# Доверяем локальному удостоверяющему центру только внутри тестовой сети.
openssl req -x509 -nodes -newkey rsa:2048 -days 1 -subj /CN=TestCA \
  -keyout "$tmp/ca.key" -out "$tmp/mysql-ca.crt" 2>/dev/null
openssl req -nodes -newkey rsa:2048 -subj /CN=db -keyout "$tmp/db.key" -out "$tmp/db.csr" 2>/dev/null
echo 'subjectAltName=DNS:db' > "$tmp/ext"
openssl x509 -req -days 1 -in "$tmp/db.csr" -CA "$tmp/mysql-ca.crt" -CAkey "$tmp/ca.key" \
  -CAcreateserial -extfile "$tmp/ext" -out "$tmp/db.crt"
chmod 644 "$tmp/mysql-ca.crt" "$tmp/db.crt" "$tmp/db.key"
# Применяем настройки приложения из фрагмента Northflank.
jq -r '.runtimeEnvironment | to_entries[] | select(.key != "RELEASE_CATALOG") | "\(.key)=\(.value)"' \
  deploy/northflank.json.in > "$tmp/reserve.env"
printf 'DB_USER=reader26\nDB_PASSWORD=%s\nDB_HOST=db\nDB_PORT=3306\nDB_NAME=reserve\n' \
  "$(openssl rand -hex 24)" >> "$tmp/reserve.env"
compose() {
  docker compose --env-file /dev/null -p "$project" -f deploy/compose.yaml -f "$tmp/test.yaml" "$@"
}
cat > "$tmp/test.yaml" <<'YAML'
services:
  db:
    image: mysql:8.4
    command: ["--ssl-ca=/mysql-ca.crt", "--ssl-cert=/db.crt", "--ssl-key=/db.key"]
    volumes:
      - ${SECRETS_DIR}/mysql-ca.crt:/mysql-ca.crt:ro
      - ${SECRETS_DIR}/db.crt:/db.crt:ro
      - ${SECRETS_DIR}/db.key:/db.key:ro
    env_file: ${SECRETS_DIR}/db.env
    networks: [database]
    healthcheck:
      test: ["CMD-SHELL", 'MYSQL_PWD="$$MYSQL_PASSWORD" mysql -h 127.0.0.1 -u tester game -e "SELECT 1"']
      interval: 2s
      timeout: 4s
      retries: 60
  reserve:
    image: ${APP_IMAGE}
    env_file: ${SECRETS_DIR}/reserve.env
    environment:
      SSL_CERT_FILE: /mysql-ca.crt
      RELEASE_CATALOG: ${RELEASE_CATALOG}
    volumes:
      - ${SECRETS_DIR}/mysql-ca.crt:/mysql-ca.crt:ro
    networks: [database]
    ports: ["127.0.0.1::8080"]
  caddy:
    ports: !override
      - "127.0.0.1::443"
YAML
cat > "$tmp/db.env" <<ENV
MYSQL_ROOT_PASSWORD=$(openssl rand -hex 24)
MYSQL_USER=tester
MYSQL_PASSWORD=$password
MYSQL_DATABASE=game
ENV
select_database() {
  printf 'DB_USER=tester\nDB_PASSWORD=%s\nDB_NAME=%s\n' "$password" "$1" > "$tmp/app.env"
  printf 'GOOSE_DBSTRING=tester:%s@tcp(db:3306)/%s?parseTime=true&multiStatements=true\n' "$password" "$1" > "$tmp/migrate.env"
}
select_database game
docker network create "$DB_NETWORK" >/dev/null
cleanup() {
  local status=$?
  compose down -v || status=1
  docker network rm "$DB_NETWORK" >/dev/null || status=1
  rm -rf "$tmp"
  exit "$status"
}
trap cleanup EXIT
compose up -d --wait --wait-timeout 150 db
query() {
  compose exec -T db sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot -BN'
}
expect_refusal() {
  if compose run --no-deps --rm app >"$tmp/result" 2>&1; then
    echo 'Запуск с несовместимой схемой разрешен' >&2
    exit 1
  fi
  grep -q 'БД не готова к запуску' "$tmp/result"
}
expect_refusal
source deploy/start.sh
# Одинаковые ключи HTTP и WSS должны остановить выпуск до миграции.
if TRIP_GATEWAY_KEY="$GATEWAY_TOKEN" start_release >"$tmp/failure" 2>&1; then exit 1; fi
grep -q 'Проверьте параметры подключения' "$tmp/failure"
[[ -z $(query <<< 'SHOW TABLES FROM game') ]] || exit 1
# При расхождении адресов не должно быть даже таблицы истории Goose.
sed 's@/game?@/another?@' "$tmp/migrate.env" > "$tmp/wrong.env"
mv "$tmp/wrong.env" "$tmp/migrate.env"
if start_release >"$tmp/failure" 2>&1; then exit 1; fi
grep -q 'Проверьте параметры подключения' "$tmp/failure"
[[ -z $(query <<< 'SHOW TABLES FROM game') ]] || exit 1
select_database game
# Конфликт DDL должен остановить выпуск до создания приложения.
query <<< 'CREATE TABLE game.adventures (legacy_id INT)'
set +e
(set -e; start_release) >"$tmp/failure" 2>&1
status=$?
set -e
[[ $status != 0 && -z $(compose ps -aq app) ]] || exit 1
grep -q '1050' "$tmp/failure"
query <<< 'DROP TABLE game.adventures'
start_release
connect_proxy() {
  local port
  port=$(compose port caddy 443)
  base="https://localhost:${port##*:}"
  endpoint=$base/api/v1/adventure
  for attempt in {1..10}; do
    if compose cp caddy:/data/caddy/pki/authorities/local/root.crt "$tmp/ca.crt" 2>/dev/null &&
       [[ $(request -o /dev/null -w '%{http_code}' "$base/health") == 403 ]]; then
      return 0
    fi
    sleep 1
  done
  return 1
}
request() { curl -4 -sS --max-time 8 --cacert "$tmp/ca.crt" "$@"; }
connect_proxy
printf 'Authorization: %s\n' "$GATEWAY_TOKEN" > "$tmp/headers"
api() {
  request -f -H "@$tmp/headers" -H 'Origin: https://nomads.devs.li' -H 'X-Forwarded-Proto: http' \
    -H 'Content-Type: application/json' -b "$tmp/cookies" -D "$tmp/response" "$@"
}
api "$base/health" | jq -e '.status == "ok"'
api "$base/" | grep -q '/assets/'
grep -iq "^Content-Security-Policy: .*frame-ancestors 'none'" "$tmp/response"
grep -iq '^X-Frame-Options: DENY' "$tmp/response"
grep -iq '^Cache-Control: no-cache' "$tmp/response"
grep -iq '^X-Content-Type-Options: nosniff' "$tmp/response"
[[ $(docker inspect -f '{{.HostConfig.RestartPolicy.Name}}' "$(compose ps -q app)") == unless-stopped ]]
api -c "$tmp/cookies" "$endpoint" | jq -e '.stage == "form"'
grep -iq '^Set-Cookie: adventure_session=.*HttpOnly.*Secure' "$tmp/response"
grep -i '^X-Adventure-Generation:' "$tmp/response" > "$tmp/generation"
api -H "@$tmp/generation" -X PUT -d @docs/api/fixtures/search.json "$endpoint/search" > "$tmp/offers"
jq -e '.stage == "offers" and (.offers | length == 3)' "$tmp/offers"
jq '{revision, offerId: .offers[0].offerId}' "$tmp/offers" > "$tmp/reveal"
api -H "@$tmp/generation" -d "@$tmp/reveal" "$endpoint/reveal" | jq -S . > "$tmp/state"
jq -e '.stage == "revealed" and .revision == 2' "$tmp/state"

# На стендах гость начинает игру без поставщика и оформления.
api -H "@$tmp/generation" -d '{"revision":2}' "$endpoint/start" |
  jq -e '.stage == "travelling" and .revision == 3 and .position == 0'
api -H "@$tmp/generation" -d '{"revision":3}' "$endpoint/advance" > "$tmp/first"
jq -e '.position == 1 and .revision == 4' "$tmp/first"
jq -e --slurpfile trip "$tmp/first" '
  $trip[0].route.points[0].pointId as $id |
  .routes[].points[0] | select(.pointId == $id) |
  {revision: $trip[0].revision, pointId: $id, answerIds: .task.answer}
' "backend/internal/catalog/data/$RELEASE_CATALOG.json" > "$tmp/answer"
api -H "@$tmp/generation" -d "@$tmp/answer" "$endpoint/answer" | jq -S . > "$tmp/state"
jq -e '.revision == 5 and (.passport | length == 1) and
  .passport[0].pointId == .route.points[0].pointId' "$tmp/state"
api "$endpoint" | jq -S . | cmp - "$tmp/state"

# У независимого стенда свой пароль, проверяемое имя TLS и пустая БД.
reserve_password=$(sed -n 's/^DB_PASSWORD=//p' "$tmp/reserve.env")
query <<SQL
CREATE DATABASE reserve;
CREATE USER 'reader26'@'%' IDENTIFIED BY '$reserve_password' REQUIRE SSL;
GRANT SELECT ON reserve.* TO 'reader26'@'%';
GRANT ALL ON reserve.* TO 'tester'@'%';
SQL
select_database reserve
compose run --rm --no-deps migrate up
# Схема уже готова. Проверяем отсутствие каждого права записи по отдельности.
expect_write_refusal() {
  compose up -d --force-recreate reserve
  local id
  id=$(compose ps -aq reserve)
  for attempt in {1..12}; do
    if [[ $(docker inspect -f '{{.State.Status}}' "$id") == exited ]]; then
      [[ $(docker inspect -f '{{.State.ExitCode}}' "$id") == 1 ]] || exit 1
      # Дочитать журнал до конца, чтобы раннее завершение grep не прервало docker logs при pipefail.
      docker logs "$id" 2>&1 | grep -F 'недостаточно прав' >/dev/null
      [[ $(query <<< 'SELECT COUNT(*) FROM reserve.adventures') == 0 ]] || exit 1
      return 0
    fi
    sleep 1
  done
  echo "Сервер не остановился без права $1" >&2
  exit 1
}
query <<< "GRANT UPDATE ON reserve.* TO 'reader26'@'%'"
expect_write_refusal INSERT
query <<< "REVOKE UPDATE ON reserve.* FROM 'reader26'@'%'; GRANT INSERT ON reserve.* TO 'reader26'@'%'"
expect_write_refusal UPDATE
query <<< "GRANT UPDATE ON reserve.* TO 'reader26'@'%'"
compose up -d --force-recreate reserve
reserve_url=http://$(compose port reserve 8080)/api/v1/adventure
# Docker Desktop может принять TCP и закрыть соединение до открытия порта Go.
# Повторяем только чтение готовности. Проверяем JSON последнего успешного ответа.
for attempt in {1..6}; do
  if curl -fsS --max-time 4 -o "$tmp/health" "${reserve_url%/api/v1/adventure}/health"; then
    break
  fi
  [[ $attempt != 6 ]] || { echo 'Резерв не ответил на /health' >&2; exit 1; }
  sleep 1
done
jq -e '.status == "ok"' "$tmp/health"
[[ $(query <<< 'SELECT COUNT(*) FROM reserve.adventures') == 0 ]] || exit 1
curl -fsS -H 'X-Forwarded-Proto: https' \
  -D "$tmp/reserve-headers" "$reserve_url" | jq -e '.stage == "form" and .revision == 0'
grep -i '^X-Adventure-Generation:' "$tmp/reserve-headers" > "$tmp/second"
if cmp -s "$tmp/second" "$tmp/generation"; then exit 1; fi
[[ $(query <<< 'SELECT COUNT(*) FROM reserve.adventures WHERE revision=0') == 1 ]] || exit 1
# Восстанавливаем бинарный ключ и снимок в отдельной БД, сверяем ответ целиком.
compose stop app
compose exec -T db sh -c 'MYSQL_PWD="$MYSQL_PASSWORD" mysqldump -utester --single-transaction --no-tablespaces --set-gtid-purged=OFF --hex-blob game' > "$tmp/game.dump"
query <<< "CREATE DATABASE restored; GRANT ALL ON restored.* TO 'tester'@'%';"
compose exec -T db sh -c 'MYSQL_PWD="$MYSQL_PASSWORD" mysql -utester restored' < "$tmp/game.dump"
select_database restored
start_release
connect_proxy
api "$endpoint" | jq -S . | cmp - "$tmp/state"
grep -i '^X-Adventure-Generation:' "$tmp/response" | cmp - "$tmp/generation"
if grep -iq '^X-Adventure-Session-Created:' "$tmp/response"; then exit 1; fi
compose stop app
query <<< 'ALTER TABLE restored.adventures DROP PRIMARY KEY'
expect_refusal
echo 'HTTPS, миграция, восстановление сессии и отказ при несовместимой схеме проверены'

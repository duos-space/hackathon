# Общая последовательность выпуска на ВМ и в одноразовом проекте CI.
start_release() {
  local latest version
  # Не печатать конфигурацию. При ошибке адреса нельзя мигрировать чужую БД.
  compose --profile tools config --format json | jq -e '
    .services.app.environment as $app |
    .services.migrate.environment.GOOSE_DBSTRING as $dsn |
    ($app.DB_NAME | test("^[a-zA-Z0-9_]+$")) and
    ($app.DB_USER | ascii_downcase != "root") and
    ($app.TRIP_GATEWAY_KEY | test("^[0-9a-f]{64}$")) and
    ($app.TRIP_GATEWAY_KEY != .services.caddy.environment.GATEWAY_TOKEN) and
    ($app | has("MYSQL_ROOT_PASSWORD") or has("GOOSE_DBSTRING") | not) and
    ($dsn | split("@") | last | split("?") | first) == ("tcp(db:3306)/" + $app.DB_NAME)
  ' >/dev/null || { echo 'Проверьте параметры подключения приложения и мигратора и ключи шлюза' >&2; return 1; }
  compose run --rm --no-deps caddy caddy validate --config /etc/caddy/Caddyfile
  # Внешний трафик должен быть остановлен до снятия копии.
  compose stop caddy app
  compose run --rm --no-deps migrate up
  version=$(compose run --rm --no-deps migrate version 2>&1)
  latest=$(printf '%s\n' "$ROOT"/backend/migrations/*.sql | sort | tail -1)
  latest=${latest##*/}
  [[ $version =~ (^|[[:space:]])${latest%%_*}$ ]] || { echo 'Версия Goose не совпала' >&2; exit 1; }
  compose up -d --no-deps app
  compose run --rm --no-deps --entrypoint sh caddy -ec '
    for attempt in 1 2 3 4 5; do
      if wget -q -T 4 -O /tmp/health http://app:8080/health; then
        cat /tmp/health
        exit 0
      fi
      sleep 2
    done
    exit 1' | jq -e '.status == "ok"'
  compose up -d --no-deps caddy
}

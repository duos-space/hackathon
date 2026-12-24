#!/usr/bin/env bash
# Запускать на ВМ из каталога проверенной версии под одним оператором.
set -euo pipefail
cd "$(dirname "$0")"
: "${SECRETS_DIR:?}" "${DB_CONTAINER:?}" "${DB_VOLUME:?}" "${DB_NETWORK:?}"
: "${RELEASE_SHA:?}" "${RELEASE_CATALOG:?}" "${VERIFIED_BACKUP:?}" "${BACKUP_SHA256:?}"
[[ $SECRETS_DIR == /* && $VERIFIED_BACKUP == /* ]] || exit 1
exec 9>"$SECRETS_DIR/release.lock"
flock -n 9 || { echo 'Выпуск уже идет' >&2; exit 1; }
[[ $ORIGIN_HOST =~ ^[A-Za-z0-9.-]+$ && $ORIGIN_HOST != nomads.devs.li ]] || exit 1
[[ $GATEWAY_TOKEN =~ ^[0-9a-f]{64}$ && $RELEASE_SHA =~ ^[0-9a-f]{40}$ ]] || exit 1
[[ -s $VERIFIED_BACKUP && $(sha256sum < "$VERIFIED_BACKUP") == "$BACKUP_SHA256  -" ]] || exit 1
[[ $(cat ../backend/internal/catalog/data/current.txt) == "$RELEASE_CATALOG" ]] || exit 1
docker inspect "$DB_CONTAINER" | jq -e --arg net "$DB_NETWORK" --arg vol "$DB_VOLUME" '
  .[0] | .State.Running and
  (.NetworkSettings.Networks[$net].Aliases | index("db") != null) and
  (any(.Mounts[]; .Destination == "/var/lib/mysql" and .Type == "volume" and .Name == $vol)) and
  ((.HostConfig.PortBindings // {}) | length == 0)' >/dev/null
docker exec "$DB_CONTAINER" mysqld --version | grep -qE 'Ver 8[.]4[.]'
for image in "$APP_IMAGE" "$MIGRATION_IMAGE"; do
  [[ $image =~ ^[^[:space:]]+@sha256:[0-9a-f]{64}$ ]] || exit 1
  docker pull "$image"
  [[ $(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$image") == "$RELEASE_SHA" ]] || exit 1
done

compose() { docker compose --env-file /dev/null -p nomads-release -f compose.yaml "$@"; }
ROOT=..
source ./start.sh
start_release

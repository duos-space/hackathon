#!/usr/bin/env bash
# Только локальная сборка двух образов из одного дерева Git.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${RELEASE_SHA:?}" "${APP_REPOSITORY:?}" "${MIGRATION_REPOSITORY:?}"
[[ $RELEASE_SHA =~ ^[0-9a-f]{40}$ && $APP_REPOSITORY != "$MIGRATION_REPOSITORY" ]] || exit 1
git merge-base --is-ancestor "$RELEASE_SHA" origin/master
source_dir=$(mktemp -d)
trap 'rm -rf "$source_dir"' EXIT
git archive "$RELEASE_SHA" | tar -x -C "$source_dir"
cd "$source_dir"
revision="org.opencontainers.image.revision=$RELEASE_SHA"
docker build --platform linux/amd64 --build-arg VITE_MODE=game-demo --label "$revision" -t "$APP_REPOSITORY:$RELEASE_SHA" .
docker build --platform linux/amd64 --label "$revision" -t "$MIGRATION_REPOSITORY:$RELEASE_SHA" \
  -f deploy/migrate.Dockerfile backend/migrations
printf 'RELEASE_SHA=%s\nRELEASE_CATALOG=%s\n' "$RELEASE_SHA" "$(cat backend/internal/catalog/data/current.txt)"

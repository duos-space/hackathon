#!/usr/bin/env bash
# Только ручное задание publish после репетиции на том же раннере.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $GITHUB_EVENT_NAME == workflow_dispatch && $GITHUB_REF == refs/heads/master ]] || exit 1
[[ $GITHUB_REPOSITORY == duos-space/hackathon && $RELEASE_SHA == "$GITHUB_SHA" ]] || exit 1
[[ $RELEASE_SHA =~ ^[0-9a-f]{40}$ && $(git rev-parse HEAD) == "$RELEASE_SHA" ]] || exit 1
[[ $APP_REPOSITORY == ghcr.io/duos-space/nomads-app ]] || exit 1
[[ $MIGRATION_REPOSITORY == ghcr.io/duos-space/nomads-migrate ]] || exit 1

# До первой отправки сверить оба образа. Пара готова только после двух push.
for repo in "$APP_REPOSITORY" "$MIGRATION_REPOSITORY"; do
  revision=$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$repo:$RELEASE_SHA")
  [[ $revision == "$RELEASE_SHA" ]] || exit 1
done
publish() {
  local repo=$1
  docker push "$repo:$RELEASE_SHA" >&2 || return 1
  docker image inspect --format '{{json .RepoDigests}}' "$repo:$RELEASE_SHA" |
    jq -er --arg repo "$repo" '
      map(select(startswith($repo + "@sha256:") and test("@sha256:[0-9a-f]{64}$"))) |
      if length == 1 then .[0] else error("Не определен digest образа") end'
}
app=$(publish "$APP_REPOSITORY")
migrate=$(publish "$MIGRATION_REPOSITORY")
{
  echo '### Образы для проверки доступа без авторизации'
  echo '~~~'
  echo "RELEASE_SHA=$RELEASE_SHA"
  echo "RELEASE_CATALOG=$(cat backend/internal/catalog/data/current.txt)"
  echo "APP_IMAGE=$app"
  echo "MIGRATION_IMAGE=$migrate"
  echo '~~~'
} >> "$GITHUB_STEP_SUMMARY"

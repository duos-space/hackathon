#!/usr/bin/env bash
# Проверяем публикацию без сети и без реального Docker.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GITHUB_STEP_SUMMARY="$tmp/summary" GITHUB_REPOSITORY=duos-space/hackathon
export GITHUB_REF=refs/heads/master GITHUB_EVENT_NAME=workflow_dispatch
export RELEASE_SHA=$(git rev-parse HEAD)
export GITHUB_SHA="$RELEASE_SHA"
export APP_REPOSITORY=ghcr.io/duos-space/nomads-app MIGRATION_REPOSITORY=ghcr.io/duos-space/nomads-migrate
cat > "$tmp/docker" <<'MOCK'
#!/usr/bin/env bash
set -eu
case "$1 $2" in
  "image inspect")
    repo=${5%:*}
    if [[ $3 == -f ]]; then
      if [[ ${WRONG_SHA:-} && $repo == "$MIGRATION_REPOSITORY" ]]; then echo stale; else echo "$RELEASE_SHA"; fi
    elif [[ ${NO_DIGEST:-} ]]; then echo '[]'
    else printf '["%s@sha256:%064d"]\n' "$repo" 1
    fi ;;
  "push "*)
    echo "$2" >> "$GITHUB_STEP_SUMMARY.push"
    if [[ ${FAIL_SECOND:-} && $2 == "$MIGRATION_REPOSITORY:"* ]]; then exit 1; fi ;;
  *) exit 2 ;;
esac
MOCK
chmod +x "$tmp/docker"
export PATH="$tmp:$PATH"
reject() {
  if env "$1" bash deploy/publish.sh 2>"$tmp/error"; then echo "Пропущено ограничение $1"; exit 1; fi
  [[ ! -s $GITHUB_STEP_SUMMARY ]] || exit 1
}
reject GITHUB_EVENT_NAME=push
reject GITHUB_REF=refs/heads/other
reject APP_REPOSITORY=another
reject WRONG_SHA=1
[[ ! -f $GITHUB_STEP_SUMMARY.push ]] || exit 1
reject FAIL_SECOND=1
reject NO_DIGEST=1
bash deploy/publish.sh
grep -q "^APP_IMAGE=$APP_REPOSITORY@sha256:" "$GITHUB_STEP_SUMMARY"
grep -q "^MIGRATION_IMAGE=$MIGRATION_REPOSITORY@sha256:" "$GITHUB_STEP_SUMMARY"

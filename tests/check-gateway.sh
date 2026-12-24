#!/usr/bin/env bash
# Только ручная приемка. Создает отдельную гостевую игру на основном стенде.
set -euo pipefail
umask 077
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
base=https://nomads.devs.li
api=$base/api/v1/adventure

# Валидатор пропускает параметры приложения до проверки сессии на сервере.
for path in 'trips?period=current' 'trips?period=past' 'trips?period=current&cursor=test' 'staff/trips?period=current&orderId=test' 'adventure/itinerary?revision=2' 'adventure/peek?revision=1&offerId=test'; do
  [[ $(curl -sS --max-time 15 -o "$tmp/body" -w '%{http_code}' "$base/api/v1/$path") == 401 ]]
  jq -e '.code == "login_required" or .code == "session_required"' "$tmp/body" >/dev/null
done

snapshot() {
  curl -fsS --max-time 15 -b "$tmp/cookies" -D "$tmp/headers" "$api" | jq -S . > "$tmp/current"
  grep -i '^X-Adventure-Generation:' "$tmp/headers" > "$tmp/current-generation"
}

curl -fsS --max-time 15 -c "$tmp/cookies" -D "$tmp/headers" "$api" | jq -S . > "$tmp/initial"
jq -e '.stage == "form" and .revision == 0' "$tmp/initial" >/dev/null
grep -iq '^X-Adventure-Session-Created: true' "$tmp/headers"
grep -i '^X-Adventure-Generation:' "$tmp/headers" > "$tmp/generation"
[[ $(wc -l < "$tmp/generation") -eq 1 ]]

restart() {
  curl -sS --max-time 15 -b "$tmp/cookies" -H 'Content-Type: application/json' \
    -H "Origin: $base" "$@" -d '{"revision":0}' -o "$tmp/body" -w '%{http_code}' "$api/restart"
}

reject() {
  local label=$1 status
  shift
  status=$(restart "$@")
  printf '%s -> %s\n' "$label" "$status"
  [[ $status == 409 ]]
  jq -e '.code == "revision_conflict"' "$tmp/body" >/dev/null
  snapshot
  cmp -s "$tmp/initial" "$tmp/current"
  cmp -s "$tmp/generation" "$tmp/current-generation"
}

valid="@$tmp/generation"
other="X-Adventure-Generation: other"
reject 'Нет метки'
reject 'Две одинаковые метки' -H "$valid" -H "$valid"
reject 'Верная метка в конце' -H "$other" -H "$valid"
reject 'Верная метка в начале' -H "$valid" -H "$other"
[[ $(restart -H "$valid") == 200 ]]
jq -e '.stage == "form" and .revision == 1' "$tmp/body" >/dev/null
echo 'Одна метка -> 200'

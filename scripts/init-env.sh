#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
if [ -e .env ] || [ -L .env ]; then
  echo 'Файл .env уже существует. Проверьте его по .env.example.'
  exit 0
fi

umask 077
tmp=$(mktemp .env.XXXXXXXX)
trap 'rm -f "$tmp"' EXIT
while IFS= read -r line; do
  case "$line" in
    DB_PASSWORD=|MYSQL_ROOT_PASSWORD=)
      password=$(openssl rand -hex 24)
      line="$line$password"
      ;;
  esac
  printf '%s\n' "$line"
done < .env.example > "$tmp"
# Создать .env атомарно, без замены файла при одновременном запуске.
ln "$tmp" .env

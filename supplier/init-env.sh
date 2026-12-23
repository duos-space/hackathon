#!/bin/sh
set -eu
cd "$(dirname "$0")"
if [ -f .env ] && [ ! -L .env ] && ! grep -q '^SUPPLIER_ADMIN_TOKEN=' .env; then
  secret=$(openssl rand -hex 24)
  printf '\nSUPPLIER_ADMIN_TOKEN=%s\n' "$secret" >> .env
  echo 'Добавлен токен оператора. Остальные настройки сохранены.'
  exit 0
fi
if [ -e .env ] || [ -L .env ]; then
  echo 'Файл supplier/.env уже существует. Проверьте его по supplier/.env.example.'
  exit 0
fi

umask 077
tmp=$(mktemp .env.XXXXXXXX)
trap 'rm -f "$tmp"' EXIT
while IFS= read -r line; do
  case "$line" in
    SUPPLIER_DB_PASSWORD=|SUPPLIER_TOKEN=|SUPPLIER_ADMIN_TOKEN=|SUPPLIER_ROOT_PASSWORD=|SUPPLIER_MIGRATOR_PASSWORD=)
      secret=$(openssl rand -hex 24)
      line="$line$secret"
      ;;
  esac
  printf '%s\n' "$line"
done < .env.example > "$tmp"
ln "$tmp" .env

# Хакатон Туту 2026

Общий репозиторий команды [duos-space](https://github.com/duos-space). Здесь храним исходники, контракты, схемы и инструкции по запуску.

**Сейчас можно запустить локальную PostgreSQL 17.** Для приложения подготовлены каталоги и правила совместной работы. Сборка и публикация приложения пока не настроены.

## С чего начать

1. Откройте [план работы](docs/plan.md) и выберите задачу в [Issues](https://github.com/duos-space/hackathon/issues).
2. Договоритесь о формате данных в [контракте API](docs/api/README.md) и создайте отдельную ветку. Для Codex действуют [правила репозитория](AGENTS.md).
3. Запустите БД, проверьте изменения и откройте Pull Request. В описании укажите, как второму участнику повторить проверку.

## Локальная база данных

Понадобятся запущенный Docker Desktop или Docker Engine с Compose v2+ и OpenSSL. Выполняйте команды из корня локальной копии. У каждого участника свой том с данными.

```sh
# Создать локальную конфигурацию один раз. Существующий .env сохраняется.
if [ ! -e .env ]; then
  (umask 077 && sed "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=$(openssl rand -hex 24)/" .env.example > .env)
fi
docker compose config --quiet
docker compose up -d --wait db
docker compose exec -T db psql -U hackathon -d hackathon -c 'SELECT current_database(), version();'
```

DBeaver подключается к `127.0.0.1:5433`. Имя БД и пользователь по умолчанию — `hackathon`. Пароль хранится в локальном `.env`. Если порт занят, измените `POSTGRES_PORT` и повторите запуск. Внутри сети Compose адрес базы — `db:5432`.

```sh
docker compose ps
docker compose logs --tail=50 db
docker compose down
```

Последняя команда сохраняет данные в именованном томе. Переменные инициализации PostgreSQL применяются только при первом запуске на пустом томе. Изменение пароля в `.env` само по себе не меняет пароль в существующей базе.

## Навигация

| Материал | Что в нём |
| --- | --- |
| [Совместная разработка](CONTRIBUTING.md) | Ветки, ревью, распределение файлов |
| [Сервер](backend/README.md) и [интерфейс](frontend/README.md) | Go, pgx, Goose, React, TypeScript, Vite |
| [Требования](docs/requirements/README.md) | Сценарии, границы MVP, критерии приёмки |
| [Архитектура](docs/architecture/README.md) | Границы модулей и схемы PlantUML |
| [API](docs/api/README.md) | Шаблон согласования REST и OpenAPI |
| [Проверки](docs/testing/README.md) | Автоматические и ручные проверки |
| [Развёртывание](docs/deployment/README.md) | Northflank, резервная площадка, откат |
| [Сдача и демонстрация](docs/demo.md) | Ссылки, репетиция и финальная проверка |

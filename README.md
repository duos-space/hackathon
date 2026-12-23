# Туту Приключение · Номады

Зимний хакатон Туту 2026, трек 06 «В дороге». Путешественник выбирает направление-сюрприз, едет по маршруту из пяти точек и собирает открытки за задания. На финише он получает персональную карточку поездки.

**Состояние проекта.** Можно запустить локальную MySQL 8.4, применить миграции и [запустить Go-сервер](backend/README.md#локальный-запуск). До подключения каталога `GET /health` отвечает 503. При доступной БД с примененной миграцией уже работают [чтение формы и перезапуск сессии](docs/api/README.md#сессия-и-повторные-действия). Подбор, поездка, клиент и облачные стенды еще в работе.

[Архитектура](docs/architecture/README.md) · [Контракт API](docs/api/README.md) · [Требования MVP](AGENTS.md) · [План](docs/plan.md)

## Локальная база данных

Нужны Docker с Compose v2 или новее, OpenSSL и доступ к реестрам образов при первом запуске. Выполните из корня проекта.

```sh
sh scripts/init-env.sh
docker compose --profile tools config --quiet
docker compose up -d --wait --wait-timeout 180 db
docker compose run --rm migrate
docker compose run --rm migrate status
```

Скрипт создает локальный `.env` с разными паролями приложения и root. Существующий файл сохраняется. При переходе со старого окружения сверьте переменные с [.env.example](.env.example). Отдельный том `mysql_data` создается пустым. Содержимое прежней базы не переносится.

Для DBeaver используйте MySQL на `127.0.0.1:3307`, базу и пользователя `hackathon`. Пароль хранится в `DB_PASSWORD`. Если порт занят, измените `DB_PORT`. Контейнеры в сети Compose используют `db:3306`. Удалять том при изменении пароля нельзя. Учетные данные инициализируются на пустом томе, для существующей базы их меняют средствами MySQL.

```sh
docker compose ps
docker compose down
```

Остановка сохраняет данные. Подробности о схеме и проверке версий приведены в [инструкции по миграциям](backend/migrations/README.md).

## Навигация

| Задача | Материалы |
| --- | --- |
| Взять задачу и открыть PR в master | [Совместная работа](CONTRIBUTING.md), [Issues](https://github.com/duos-space/hackathon/issues) |
| Понять границы продукта | [Сценарии и критерии приемки](docs/requirements/README.md), [решение по хранению](docs/architecture/adr/0001-mvp.md) |
| Реализовать первый сценарий | [Go и MySQL](backend/README.md), [React и TypeScript](frontend/README.md), [OpenAPI](docs/api/openapi.yaml) |
| Проверить результат | [Проверки](docs/testing/README.md), [GitHub Actions](.github/workflows/ci.yml) |
| Подготовить показ | [Основной Yandex Cloud и резервный Northflank](docs/deployment/README.md), [лист выпуска](docs/deployment/release.md), [сдача и питч](docs/demo.md) |

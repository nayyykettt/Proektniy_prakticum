# Карта TeamPulse

| Путь | Содержимое |
|---|---|
| [CI/CD](docs/ci-cd.md), [GitHub Actions](.github/workflows/ci.yml), [скрипты](scripts/) | Проверки, публикация образа, обновление и откат тестового стенда |
| [Мониторинг](docs/monitoring.md), [телеметрия](internal/telemetry/), [профиль Compose](monitoring/) | Prometheus, Grafana, технические метрики и оповещения |
| [Резервирование](docs/recovery.md), [CLI](cmd/teampulse/backup.go), [снимок SQLite](internal/storage/backup.go) | Создание, проверка и восстановление |
| [ADR](docs/decisions.md), [синхронизация](docs/sync.md), [матрица отказов](docs/failure-tests.md) | Решения, гарантии, аварийные сценарии |
| [Нагрузка](docs/load.md), [тестовый стенд](internal/server/load_test.go) | Генерация данных, замеры и профилирование |
| [README.md](README.md) | Установка и работа с TeamPulse |
| [cmd/teampulse/](cmd/teampulse/) | Точка входа сервера и CLI |
| [internal/web/](internal/web/), [internal/api/](internal/api/), [internal/server/](internal/server/) | Веб-интерфейс, REST API и HTTP-сервер |
| [web/dashboard.go](internal/web/dashboard.go), [web/filters.go](internal/web/filters.go), [web/charts.go](internal/web/charts.go) | Дашборд, фильтры и данные для графиков |
| [httpx/access.go](internal/httpx/access.go), [httpx/report.go](internal/httpx/report.go) | Общие для страниц и API проверки доступа, разбор идентификаторов и выдача отчётов |
| [app/projects.go](internal/app/projects.go), [app/sync.go](internal/app/sync.go), [app/sync_git.go](internal/app/sync_git.go), [app/sync_provider.go](internal/app/sync_provider.go) | Управление проектами и синхронизация с Git и провайдером |
| [internal/app/](internal/app/), [internal/gitparse/](internal/gitparse/), [internal/provider/](internal/provider/) | Сценарии приложения, импорт Git и интеграция с Т1 Код |
| [internal/app/graph.go](internal/app/graph.go), [internal/storage/graph.go](internal/storage/graph.go), [graph.html](internal/web/templates/graph.html), [graph.js](internal/web/static/graph.js), [graph-render.js](internal/web/static/graph-render.js), [graph.css](internal/web/static/graph.css) | Граф разработчиков и файлов, расчёт пересечений и визуализация |
| [PWA и офлайн-режим](docs/offline.md), [оболочка](internal/web/pwa.go), [выгрузка](internal/api/offline.go), [клиент](internal/web/static/offline.js) | Установка, Service Worker, IndexedDB, синхронизация, локальная аналитика и тесты |
| [Управление Code Review](docs/code-review.md), [API](internal/api/review_flow.go), [циклы](internal/app/review_flow.go), [распределение](internal/app/review_policy.go), [разработчики](internal/app/review_members.go), [действия](internal/app/review_actions.go), [планировщик](internal/app/review_worker.go), [бот](internal/app/review_bot.go), [подключение Telegram](internal/app/review_telegram.go), [настройки проекта](internal/web/settings.go), [хранилище](internal/storage/review_flow.go), [интерфейс](internal/web/static/reviews.js) | Назначения, роли, GitHub Webhooks, CSV, дедлайны и Telegram |
| [reviews.go](internal/app/reviews.go), [review_score.go](internal/app/review_score.go), [review_auto.go](internal/app/review_auto.go), [review_assignment.go](internal/app/review_assignment.go), [pulls.go](internal/api/pulls.go) | Очередь PR, расчёт времени, нагрузка, подбор, ручное назначение и автоназначение ревьюеров |
| [sync_pulls.go](internal/app/sync_pulls.go), [github.go](internal/provider/github.go), [t1code.go](internal/provider/t1code.go), [storage/pulls.go](internal/storage/pulls.go), [013_pulls.sql](internal/storage/migrations/013_pulls.sql) | Синхронизация, снимки PR, настройки и журнал назначений |
| [pulls.js](internal/web/static/pulls.js), [pulls.css](internal/web/static/pulls.css), [инструкция](docs/pull-requests.md) | Вкладка Pull Requests и исследование PR на графе |
| [internal/storage/](internal/storage/), [internal/storage/migrations/](internal/storage/migrations/) | Доступ к SQLite и миграции |
| [internal/metrics/](internal/metrics/), [internal/analysis/](internal/analysis/), [internal/report/](internal/report/) | Расчёт, интерпретация и экспорт метрик |
| [internal/httpx/](internal/httpx/), [internal/secure/](internal/secure/) | Аутентификация, HTTP-защита, шифрование и сетевые ограничения |
| [Оценка разработки с ИИ](docs/ai-development.md), [расчёт](internal/analysis/agents.go) | Методика, API и сравнение выпусков по режиму работы и инструменту |
| [docs/](docs/), [docs/design/](docs/design/), [docs/presentation/](docs/presentation/) | Документация, дизайн-макет и презентация |

Локальные данные TeamPulse хранятся в `data/`, результаты сборки в `bin/`. Настройки окружения для Docker
хранятся в локальном `.env`. Эти файлы исключены из Git, шаблон настроек хранится в [`.env.example`](.env.example).

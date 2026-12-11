# Карта TeamPulse

| Путь | Содержимое |
|---|---|
| [README.md](README.md) | Установка и работа с TeamPulse |
| [cmd/teampulse/](cmd/teampulse/) | Точка входа сервера и CLI |
| [internal/web/](internal/web/), [internal/api/](internal/api/), [internal/server/](internal/server/) | Веб-интерфейс, REST API и HTTP-сервер |
| [internal/app/](internal/app/), [internal/gitparse/](internal/gitparse/), [internal/provider/](internal/provider/) | Сценарии приложения, импорт Git и интеграция с Т1 Код |
| [internal/storage/](internal/storage/), [internal/storage/migrations/](internal/storage/migrations/) | Доступ к SQLite и миграции |
| [internal/metrics/](internal/metrics/), [internal/analysis/](internal/analysis/), [internal/report/](internal/report/) | Расчёт, интерпретация и экспорт метрик |
| [internal/httpx/](internal/httpx/), [internal/secure/](internal/secure/) | Аутентификация, HTTP-защита, шифрование и сетевые ограничения |
| [docs/](docs/), [docs/design/](docs/design/), [docs/presentation/](docs/presentation/) | Документация, дизайн-макет и презентация |

Локальные данные TeamPulse хранятся в `data/`, результаты сборки в `bin/`. Настройки окружения для Docker
хранятся в локальном `.env`. Эти файлы исключены из Git, шаблон настроек хранится в [`.env.example`](.env.example).

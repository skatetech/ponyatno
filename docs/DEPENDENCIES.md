# Компоненты, версии и лицензии

Документ сопровождает конкурсное решение «Понятно» по п. 5.6 положения. Версии Go-модулей фиксируются в `backend/go.mod` и `backend/go.sum`, npm-пакетов — в `frontend/package-lock.json`. Сторонние библиотеки, модели, сервисы и инфраструктура не заявляются как собственные разработки команды.

## Полный перечень

- [DEPENDENCIES.csv](third-party/DEPENDENCIES.csv) — 662 записи из графа Go-модулей и npm lock-файла, включая транзитивные, optional и development-зависимости. Наличие пакета в графе не означает его включение в итоговый бинарник или браузерный bundle.
- [LICENSE_NOTICES.txt](third-party/LICENSE_NOTICES.txt) — доступные локально тексты LICENSE, COPYING и NOTICE с названиями компонентов и версиями.
- [dependency-inventory.py](../scripts/dependency-inventory.py) — воспроизводимое формирование перечня после `go mod download all` в `backend/` и `npm ci` в `frontend/`.

Лицензии npm взяты из lock-файла или дистрибутива; Go — определены по текстам лицензий соответствующих версий. Полный текст лицензии имеет приоритет над кратким идентификатором в CSV. Некоторые optional пакеты, не устанавливаемые на текущую ОС, могут иметь идентификатор из lock-файла без локального файла лицензии; при распространении другой платформенной сборки сохраните уведомления из её дистрибутива.

```bash
cd backend && go mod download all
cd ../frontend && npm ci
cd .. && python3 scripts/dependency-inventory.py
```

Скрипт не читает `.env`, ключи, БД или пользовательские данные. После обновления зависимостей нужно пересобрать перечень и проверить записи `REVIEW`, если они появятся.

## Основные компоненты и назначение

| Компонент | Версия | Назначение | Лицензия |
|---|---|---|---|
| Go | 1.27.4 в go.mod | Backend и worker | BSD-style, [лицензия Go](https://go.dev/LICENSE) |
| Chi | v5.5.0 | HTTP-маршрутизация | MIT |
| pgx | v5.13.0 | Доступ к PostgreSQL | MIT |
| Goose | v3.30.1 | Миграции БД | MIT |
| sqlc | Генерация по `backend/sqlc.yaml` | Генератор Go-кода SQL, не агентная оболочка | MIT; версия установленного CLI не закреплена в репозитории |
| asynq | v0.26.0 | Redis-очередь, retry и отложенные задачи | MIT |
| go-redis | v9.23.0 | Redis-клиент | BSD-2-Clause; лицензия клиента отличается от лицензии Redis Server |
| golang.org/x/oauth2 | v0.37.0 | OAuth и обновление access token Google | BSD-3-Clause |
| golang.org/x/crypto | v0.58.0 | Криптографические примитивы | BSD-3-Clause |
| golang-jwt/jwt | v5.3.1 | JWT приложения | MIT |
| godotenv | v1.5.1 | Локальная загрузка `.env` | MIT |
| Google UUID | v1.6.0 | Идентификаторы | BSD-3-Clause |
| Google JSON Schema | v0.4.3 | Валидация аргументов tools | MIT |
| MCP Go SDK | v1.8.0 | Опциональный MCP-клиент и демосервер | Apache-2.0 |
| Anthropic Go SDK | v2.10.0 | Неактивный альтернативный адаптер шаблона | Apache-2.0 |
| go-imap | v1.2.1 | Дополнительная IMAP-интеграция backend; основной демосценарий использует Gmail REST | MIT |
| pgvector-go | v0.4.1 | Опциональная RAG-инфраструктура шаблона | MIT |
| ledongthuc/pdf | v0.0.0-20261020125853-5e46805f718e | Разбор PDF в опциональном RAG | BSD-3-Clause |
| Prometheus Go client | v1.25.0 | Метрики | Apache-2.0 |
| Testcontainers Go | v0.45.0 | Изолированные PostgreSQL/Redis для integration-тестов | MIT |

Точные npm-версии и лицензии, включая React, React DOM, React Router, TanStack Query, Zustand, Lucide, Sonner, Vite, TypeScript, Vitest и Playwright, перечислены в CSV. В `package.json` также остались зависимости исходного frontend-шаблона, которые текущий минимальный интерфейс может не импортировать.

## Прямые npm зависимости

| Пакет | Зафиксированная версия | Лицензия | Назначение в графе |
|---|---|---|---|
| @hookform/resolvers | 7.0.6 | MIT | runtime / declared |
| @tanstack/react-query | 5.107.1 | MIT | runtime / declared |
| class-variance-authority | 0.7.1 | Apache-2.0 | runtime / declared |
| clsx | 2.1.1 | MIT | runtime / declared |
| lucide-react | 1.73.0 | ISC | runtime / declared |
| radix-ui | 1.8.1 | MIT | runtime / declared |
| react | 19.3.1 | MIT | runtime / declared |
| react-dom | 19.3.1 | MIT | runtime / declared |
| react-hook-form | 7.92.0 | MIT | runtime / declared |
| react-router | 8.5.1 | MIT | runtime / declared |
| sonner | 2.0.8 | MIT | runtime / declared |
| tailwind-merge | 3.7.0 | MIT | runtime / declared |
| tw-animate-css | 1.4.0 | MIT | runtime / declared |
| zod | 4.6.7 | MIT | runtime / declared |
| zustand | 5.1.0 | MIT | runtime / declared |
| @eslint/js | 10.0.1 | MIT | development |
| @playwright/test | 1.65.1 | Apache-2.0 | development |
| @tailwindcss/vite | 4.3.5 | MIT | development |
| @testing-library/jest-dom | 7.0.1 | MIT | development |
| @testing-library/react | 16.3.3 | MIT | development |
| @testing-library/user-event | 14.6.12 | MIT | development |
| @types/node | 26.6.6 | MIT | development |
| @types/react | 19.3.0 | MIT | development |
| @types/react-dom | 19.3.0 | MIT | development |
| @vitejs/plugin-react | 6.3.0 | MIT | development |
| eslint | 10.15.0 | MIT | development |
| eslint-plugin-react-hooks | 7.1.1 | MIT | development |
| eslint-plugin-react-refresh | 0.5.8 | MIT | development |
| globals | 17.14.0 | MIT | development |
| jsdom | 31.0.1 | MIT | development |
| msw | 3.0.6 | MIT | development |
| openapi-typescript | 7.13.0 | MIT | development |
| prettier | 3.10.1 | MIT | development |
| tailwindcss | 4.3.5 | MIT | development |
| typescript | 5.9.3 | Apache-2.0 | development |
| typescript-eslint | 8.73.0 | MIT | development |
| vite | 8.3.8 | MIT | development |
| vitest | 5.1.0 | MIT | development |

## Условия дальнейшего использования

- Для MIT, ISC, BSD и 0BSD сохраняйте применимые copyright и license notices из дистрибутивов. Для BSD-3-Clause дополнительно действует условие об использовании имён авторов при продвижении производных продуктов.
- Для Apache-2.0 сохраняйте лицензию и применимые NOTICE; отмечайте изменения в стороннем коде, если его меняете. Патентные и товарные условия определяются самой лицензией.
- В транзитивном графе присутствует MPL-2.0, в частности `go-sql-driver/mysql`: при распространении охватываемых MPL файлов применяются условия доступности соответствующего исходного кода. Это не означает автоматическое распространение MPL на весь проект.
- В npm-графе встречаются альтернативные лицензии, CC-BY-4.0, Python-2.0 и BlueOak-1.0.0. Для конкретного распространяемого пакета используйте условия из его записи и текста лицензии; не переобозначайте весь граф как MIT.
- Лицензия собственной части решения не отменяет обязательства по сторонним компонентам. В корне проекта не задана единая LICENSE для всей собственной разработки; условия передачи оригинальной конкурсной части оформляются отдельно согласно положению и договору.

## Инфраструктура и внешние сервисы

| Компонент | Версия или endpoint | Условия и ограничения |
|---|---|---|
| PostgreSQL / pgvector | Compose image `pgvector/pgvector:pg17` | [PostgreSQL License](https://www.postgresql.org/about/licence/); [pgvector](https://github.com/pgvector/pgvector) имеет собственный LICENSE в дистрибутиве. Tag фиксирует ветку, а не точный patch/digest |
| Redis Server | Compose image `redis:7-alpine` | Tag плавающий внутри ветки 7. Redis ≤7.2 — BSD-3-Clause; 7.4 — RSALv2 или SSPLv1. При передаче инфраструктуры зафиксируйте фактическую версию/digest и выбранные условия по [официальной странице лицензий](https://redis.io/legal/licenses/). Ограничения сервера не равны условиям Go-клиента |
| nginx | Frontend image `nginx:1.29-alpine`; production использует nginx хоста | [BSD-style license nginx](https://nginx.org/LICENSE); версия nginx хоста определяется его установленным пакетом |
| Alpine Linux | Backend base `alpine:3.22` | Дистрибутив из отдельных пакетов под разными лицензиями; при распространении образа сохраняются их лицензии и необходимые исходники |
| Node.js | Frontend build image `node:22-alpine` | Сборочный инструмент; условия Node.js и его third-party notices входят в дистрибутив |
| Docker / Compose | Инструменты сборки и запуска | Условия установленного продукта; Docker Desktop и Docker Engine — разные продукты. Они не передаются как оригинальная разработка команды |
| GigaChat | `GigaChat/GigaChat-4-37B-A3`, `https://contest.ctai.dev/v1` | Модель вызывается в рабочем агентном цикле. Доступ и квоты определяет конкурс; ключ команды хранится на сервере. Права на модель не передаются командой |
| Whisper через RouterAI | `openai/whisper-large-v3-turbo`, `https://routerai.ru/api/v1/audio/transcriptions` | Облачное распознавание аудио; нужен отдельный ключ и доступная квота. Модель не включается в дистрибутив решения |
| Google Calendar и Gmail | Google REST API, OAuth 2.0 | Пользователь выдаёт доступ; права ограничены scope и ACL календарей. Секреты и доступ к Google-аккаунту не передаются вместе с исходниками |
| Telegram Bot API | `https://api.telegram.org` | Сервис сообщений и Mini App. Для независимого запуска нужен собственный бот и его server-side token |
| Manrope | CSS-загрузка Google Fonts | Внешний шрифт, не собственная разработка; [SIL Open Font License 1.1](https://github.com/google/fonts/blob/main/ofl/manrope/OFL.txt). Интерфейс имеет fallback на системный шрифт |

## Ранее созданные части и оригинальная конкурсная работа

Репозиторий основан на Go + React boilerplate. В нём ранее имелись HTTP-платформа, авторизация/RBAC, PostgreSQL/sqlc, Redis-очереди, аудит, общий агентный runtime, альтернативные AI-адаптеры, RAG/MCP и тестовая инфраструктура. Эти части следует раскрывать как основу решения, а не заявлять всю историю репозитория созданной с нуля на конкурсе. Оригинальность, авторство и права на ранее созданные части подтверждает команда/правообладатель; отсутствие корневой LICENSE не даёт разрешения на использование чужого шаблона.

Конкурсная адаптация включает Telegram-сценарии личного ассистента, интеграции и настройку инструментов, выбор календарей пользователем, правила классификации событий, подтверждения переноса/удаления, исправления напоминаний, минимальный интерфейс и материалы проверки. Конкретный вклад и границы ранее созданного кода капитан сверяет с историей Git и составом команды перед отправкой. При передаче победившего решения сторонние и ранее созданные компоненты сохраняют собственный правовой режим; исключительные права на них не выдаются за права на оригинальную конкурсную часть.

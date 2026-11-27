# Hackathon boilerplate: Go + React + AI / RAG / MCP

Шаблон, который форкают в начале хакатона и за 24–48 часов превращают в продукт. Из коробки, **без единого ключа**:
регистрация и вход, роли и матрица прав, журнал аудита, CRUD-образец, фоновые задачи с прогрессом, чат со стримингом (mock-провайдер),
RAG по загруженным документам, вызовы MCP tools в чате, админ-страницы.

```
frontend/   React SPA (Vite, TypeScript, TanStack Query, Tailwind, shadcn/ui)
backend/    Go API + worker (Chi, pgx, sqlc, asynq), свои Dockerfile и Makefile
docs/       adr/ (решения), RECIPES.md (как добавлять), openapi.yaml (контракт)
deploy/     Caddyfile, образ Caddy, k6-сценарии и их результаты
mcp.json    MCP-серверы
```

## Запуск за 5 минут

Нужны Docker (с Compose v2 и buildx) и `make`. Ключи не нужны.

```bash
cp .env.example .env
make dev
```

| Что | Адрес |
|---|---|
| Приложение | http://localhost:5173 |
| API | http://localhost:8080 (`/healthz`, `/readyz`, `/metrics`) |

Тестовые аккаунты (создаются только при `APP_ENV=local`):

| Роль | Email | Пароль |
|---|---|---|
| admin | `admin@local.dev` | `admin12345` |
| user | `user@local.dev` | `user12345` |

Или зарегистрируйтесь сами. Проверить всё одной командой, пока стек запущен (`make dev` в другом терминале или `make up`):

```bash
make smoke
```

> **macOS и Colima:** Docker CLI из Homebrew нужны плагины `docker-compose` и `docker-buildx`
> (`brew install docker-compose docker-buildx`, затем ссылки в `~/.docker/cli-plugins/`).

## Раздельный запуск

`backend/` и `frontend/` самодостаточны: каждый собирается, тестируется и запускается без второго.

```bash
make infra       # только Postgres + Redis (Docker)
make backend     # API локально, hot reload (air); конфиг — backend/.env
make worker      # воркер очереди локально (если не включён WORKER_EMBEDDED=true)
make frontend    # Vite dev server на :5173
VITE_API_URL=https://api.example.com make frontend   # фронт против чужого backend
```

Части compose поднимаются профилями: `docker compose --profile infra up -d`, `--profile backend`, `--profile frontend`.
Без Redis (`REDIS_URL=` пусто) всё работает в локальном режиме: кеш, лимиты, локи и очередь в процессе.
Фронтенд без backend не падает: показывает баннер «API недоступен» и состояния ошибок.

## Команды

| Команда | Что делает |
|---|---|
| `make dev` / `make up` | весь стек в Docker (на переднем плане / в фоне) |
| `make test` | unit и handler-тесты backend, тесты frontend (без Docker) |
| `make test-integration` | integration-тесты на реальных Postgres и Redis (testcontainers, нужен Docker) |
| `make smoke` | сквозная проверка через API против запущенного стека |
| `make load` | k6: всплеск, флуд логина, параллельные чаты ([результаты](deploy/k6/RESULTS.md)) |
| `make lint` / `make fmt` | линтеры и форматирование |
| `make gen` | `sqlc generate` и типы фронта из `docs/openapi.yaml` |
| `make migrate` / `make seed` | миграции / миграции + dev-пользователи |
| `cd frontend && npm run e2e` | Playwright против запущенного стека |

## Переменные окружения

Корневой `.env` (для compose) и `backend/.env` (для локального запуска) документированы в `.env.example` и `backend/.env.example`. Главное:

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `APP_ENV` | `local` | `production` включает строгую валидацию и выключает dev-пользователей |
| `DATABASE_URL`, `REDIS_URL` | локальные | Postgres обязателен; Redis опционален в local |
| `JWT_SECRET` | dev-значение | **обязателен в production** (`openssl rand -hex 32`) |
| `CORS_ORIGINS` | `http://localhost:5173` | точный список origin фронта |
| `COOKIE_SECURE`, `COOKIE_SAMESITE`, `COOKIE_DOMAIN` | `false`, `lax` | refresh-cookie; для фронта на другом сайте — `none` + `true` |
| `TRUSTED_PROXIES` | пусто | CIDR прокси, которым верим в `X-Forwarded-For` / `CF-Connecting-IP` |
| `AI_PROVIDER` | `mock` | `mock`, `openai_compat`, `anthropic` ([рецепт](docs/RECIPES.md#сменить-ai-провайдера)) |
| `AI_*`, `ANTHROPIC_*` | — | ключи, модели, лимиты и таймауты AI |
| `RAG_ENABLED`, `RAG_CHUNK_SIZE`, `RAG_CHUNK_OVERLAP`, `RAG_TOP_K` | `true`, 800, 100, 4 | RAG |
| `MCP_CONFIG` | пусто (в `backend/.env.example` и compose задан) | путь к `mcp.json`; пусто = без MCP-серверов |
| `RATE_LIMIT_*`, `MAX_IN_FLIGHT`, `MAX_SSE_PER_USER` | см. `.env.example` | лимиты и load shedding |
| `WORKER_EMBEDDED` | `false` в compose | воркер внутри API (удобно локально) |

Приложение при старте проверяет конфигурацию и перечисляет все ошибки сразу. Если выбран реальный AI-провайдер без ключа, API стартует, а AI-запросы отвечают `503 ai_not_configured` с именем нужной переменной.

## С ключом

Пропишите ключ в тот `.env`, который читает ваш способ запуска, и перезапустите именно этот процесс:

| Запуск | Файл | Перезапуск |
|---|---|---|
| Docker (`make dev` / `make up`) | корневой `.env` | `docker compose up -d --force-recreate api worker` |
| Host (`make backend`) | `backend/.env` | остановить и заново запустить `make backend` |

```bash
AI_PROVIDER=openai_compat    # или anthropic
AI_API_KEY=sk-...            # для anthropic: ANTHROPIC_API_KEY
```

Конфигурация читается один раз при старте (`godotenv.Load()` из cwd процесса). `docker compose restart` не перечитывает env и не убивает host-процесс: старый host-API на :8080 может перехватывать запросы вместо контейнера — проверьте `lsof -nP -iTCP:8080 -sTCP:LISTEN`.

Убедитесь, что провайдер применился: `curl -s localhost:8080/readyz | jq .checks.ai` — должны быть ваши `provider`/`model`, а не `mock`.

Затем на странице «Документы» загрузите `.txt`, `.md` или `.pdf` (индексация идёт через очередь, статус обновляется сам), включите «Искать в документах» в чате и получите ответ с источниками.
MCP-демо-сервер подключён по умолчанию: спросите в чате «Который час?» или `/tool demo__add {"a":1,"b":2}` (команда `/tool` понимает только mock-провайдер).

## Деградация без Redis

Остановите Redis (`docker compose stop redis`): API продолжит работать, `/readyz` покажет `degraded`, в логе появится предупреждение.
Лимиты переключаются на память процесса, кеш пропускается, локи и очередь работают в процессе (в local).
В production постановка задач отвечает `503 queue_unavailable`. Стратегия для каждой функции: [ADR 0006](docs/adr/0006-redis-degradation.md).

## Деплой на VPS

Нужны Linux-сервер с Docker, домен с A-записью на сервер и открытые порты 80/443.

```bash
git clone <ваш-форк> && cd boilerplate-fullstack
cp .env.example .env
# в .env задайте: DOMAIN, ACME_EMAIL, POSTGRES_PASSWORD, JWT_SECRET (openssl rand -hex 32)
docker compose -f docker-compose.prod.yml up -d --build --scale api=2
docker compose -f docker-compose.prod.yml run --rm api seed -admin-email you@example.com -admin-password 'длинный-пароль'
```

Caddy сам получит сертификат. Фронт и API работают на одном домене. Подробности и причины: [ADR 0017](docs/adr/0017-production-edge-and-deploy.md).
Обновление: `git pull && docker compose -f docker-compose.prod.yml up -d --build --scale api=2` (миграции применит одноразовый сервис `migrate`).

**Фронт отдельно** (CDN, Netlify, S3): `VITE_API_URL=https://api.example.com npm run build` в `frontend/` и выложите `dist/` как статику с SPA-фолбэком на `index.html`.
На API задайте `CORS_ORIGINS=https://app.example.com`; для разных сайтов (не поддоменов одного) — `COOKIE_SAMESITE=none` и `COOKIE_SECURE=true`; для поддоменов одного сайта достаточно `COOKIE_DOMAIN=.example.com`.

### Cloudflare перед сервером

1. Добавьте домен в Cloudflare, включите проксирование (оранжевое облако) для записи сервера, режим SSL/TLS — Full (strict).
2. На сервере откройте 80/443 только для [диапазонов Cloudflare](https://www.cloudflare.com/ips/) (файрвол хостинга или `ufw`).
3. Диапазоны Cloudflare уже перечислены в `trusted_proxies` в `deploy/Caddyfile`; сверяйте их со списком по ссылке раз в несколько месяцев. Caddy берёт реальный IP из `CF-Connecting-IP`.
4. Для DDoS включите «Under Attack Mode» и правила Rate Limiting в Cloudflare: объёмные атаки отбиваются только на этом уровне, приложение отвечает за свой ([ADR 0012](docs/adr/0012-load-protection.md)).

## Масштабирование

API полностью stateless: `docker compose -f docker-compose.prod.yml up -d --scale api=4` без правок конфигурации (Caddy находит реплики через DNS).
Воркеры масштабируются отдельно: `--scale worker=3`. Периодические задачи выполняются один раз благодаря локам.
SSE работает за балансировщиком: буферизация отключена, heartbeat каждые 15 секунд.

## Нагрузка и защита

Уровни: Cloudflare → Caddy (лимит на IP, таймауты, размер тела) → приложение (скользящее окно в Redis: IP, пользователь, жёсткие лимиты на auth/AI/загрузку; load shedding; семафор AI; circuit breaker) → пул БД с лимитами.
Измеренное поведение под всплеском: [deploy/k6/RESULTS.md](deploy/k6/RESULTS.md). Кратко: при 2 500 запросов в секунду с одного адреса API отвечает 200 или 429 с `Retry-After` за миллисекунды и не падает; флуд логина отбивается до хеширования паролей.
Метрики Prometheus: `/metrics` на API и воркере (RPS, задержки, 429/503, глубина очередей, пул БД, SSE, токены AI).

## Тесты и качество

| Уровень | Что |
|---|---|
| Unit и handler (backend) | сервисы всех модулей, auth (хеш, ротация и reuse refresh), матрица прав, лимитер, локи, чанкер, оркестрация AI, SSE, middleware |
| Integration (testcontainers) | все репозитории, очередь (retry, dead-letter, идемпотентность), локи при конкуренции, остановленный Redis, сквозной API-сценарий |
| Frontend (Vitest + MSW) | single-flight refresh, guards, `<Can>`, формы, чат, CRUD |
| E2E (Playwright) | регистрация → CRUD → чат (с локальным и MCP tool) → выход, 403, админ-страницы, API недоступен |
| Smoke / Load | `make smoke`, `make load` |

Покрытие backend (unit + integration, без сгенерированного sqlc): 84,6% по строкам; каждый модуль не ниже 73%. Измерение: `go test ./internal/... -tags=integration -coverpkg=./internal/... -coverprofile=c.out` (нужен Docker).
CI (GitHub Actions) — отдельные jobs backend и frontend с фильтром по путям и общий e2e-job на поднятом compose.

## Как добавлять фичи

[docs/RECIPES.md](docs/RECIPES.md): модуль, страница, право, фоновая задача, локальный tool, MCP-сервер, смена AI-провайдера, переименование проекта.
Все архитектурные решения и их причины — в [docs/adr](docs/adr). Для работы с репозиторием через Claude Code см. [CLAUDE.md](CLAUDE.md).

## Диагностика

- **429 при ручной проверке.** Лимиты включены всегда: `/api/v1/auth/*` — 10 запросов в минуту с IP, `/api/v1` — 300. Подождите минуту или поднимите `RATE_LIMIT_*` в `.env`.
- **Порт занят.** Меняйте `API_PORT`, `FRONTEND_PORT`, `POSTGRES_PORT`, `REDIS_PORT` в `.env`.
- **`make test-integration` не видит Docker (Colima).** Цель сама подставляет сокет Colima; для другого рантайма задайте `DOCKER_HOST`.
- **Логи:** `make logs`; запросы пишутся в JSON с `request_id` (он же заголовок `X-Request-ID` в ответе).

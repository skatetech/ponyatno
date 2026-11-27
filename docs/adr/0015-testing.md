# 0015. Стратегия тестирования

**Статус:** принято

## Решение
- Unit — сервисы и platform-примитивы на in-memory реализациях; запускаются без Docker.
- Integration (тег `integration`, testcontainers) — repositories, очередь, локи, fallback при остановленном Redis.
- Handler-тесты — полный роутер через `httptest` с in-memory зависимостями.
- Frontend — Vitest + Testing Library + MSW; E2E — Playwright на mock-провайдере.
- Smoke (`scripts/smoke.sh`) и load (k6) — против поднятого compose.

## Последствия
`make test` быстрый и не требует Docker; `make test-integration` требует.

# 0006. Redis и стратегия деградации

**Статус:** принято

## Решение
Все применения Redis скрыты за интерфейсами в `internal/platform`. Фоновая проверка (ping раз в 2 с) держит флаг доступности, чтобы запросы не ждали таймаута.

| Функция | Redis доступен | Redis недоступен |
|---|---|---|
| Cache | Redis | промах, чтение из источника |
| RateLimiter | sliding window (Lua) | in-memory на реплику |
| Locker | SET NX + токен + Lua | local: in-process; production: ошибка, задача пропускается |
| PubSub | Redis pub/sub | доставка внутри процесса |
| Queue | asynq | local: in-process очередь; production: 503 `queue_unavailable` |

В лог пишется warning, `/readyz` отдаёт `degraded` (HTTP 200).

## Последствия
В degraded-режиме лимиты считаются на реплику, а события pub/sub не доходят до соседних реплик. Для одной реплики на демо это безопасно.

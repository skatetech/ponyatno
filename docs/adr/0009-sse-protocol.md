# 0009. SSE-протокол чата

**Статус:** принято

## Решение
`POST /api/v1/ai/chat/stream` отвечает `text/event-stream`. События: `delta`, `tool_call`, `tool_result`, `citations`, `usage`, `error`, `done`. Каждые 15 с — комментарий `: ping`. `done` всегда последний, в том числе после `error`. Ошибка после начала стрима приходит событием, HTTP-статус уже 200. Disconnect клиента отменяет контекст и запрос к провайдеру. Заголовки `X-Accel-Buffering: no`, `Cache-Control: no-cache`.

POST вместо GET: тело запроса большое, а `EventSource` не умеет ни POST, ни заголовок Authorization. Фронт читает поток через `fetch` + `ReadableStream`.

## Альтернативы
- WebSocket — сложнее за прокси, двунаправленность не нужна.

## Последствия
Лимит одновременных SSE на пользователя считается в процессе (на реплику).

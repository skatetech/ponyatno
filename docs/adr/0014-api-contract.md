# 0014. Контракт: OpenAPI и генерация типов

**Статус:** принято

## Решение
`docs/openapi.yaml` — источник правды. Типы фронта генерируются `openapi-typescript` в `frontend/src/shared/api/schema.d.ts` (`make gen`). Единый формат ошибок `{error:{code,message,details}}` и списков `{items, meta:{page,per_page,total}}`.

## Альтернативы
- Генерация спеки из кода (swag) — аннотации расходятся с кодом так же, как и ручная спека.

## Последствия
Новый endpoint = правка `openapi.yaml` + `make gen`.

# 0013. Раздельный запуск и деплой

**Статус:** принято

## Решение
`backend/` и `frontend/` самодостаточны: свои Dockerfile, Makefile/package.json, `.env.example`. Compose использует profiles `infra`, `backend`, `frontend`. Фронт берёт адрес API из `VITE_API_URL` и собирается в статику. CORS (`CORS_ORIGINS`) и cookie (`COOKIE_SECURE`, `COOKIE_SAMESITE`, `COOKIE_DOMAIN`) настраиваются через env.

## Последствия
Фронт на другом сайте, чем API, требует `COOKIE_SAMESITE=none`, HTTPS и точного origin в `CORS_ORIGINS`.

# Рецепты

Каждый рецепт проверен на этом репозитории. Эталон для копирования: бэкенд `backend/internal/modules/items`, фронтенд `frontend/src/features/items`.

- [Добавить модуль (таблица + CRUD + страница + права)](#добавить-модуль)
- [Добавить страницу на фронтенде](#добавить-страницу)
- [Добавить право (permission)](#добавить-право)
- [Добавить фоновую задачу](#добавить-фоновую-задачу)
- [Добавить локальный tool для модели](#добавить-локальный-tool)
- [Подключить MCP-сервер](#подключить-mcp-сервер)
- [Сменить AI-провайдера](#сменить-ai-провайдера)
- [Переименовать проект](#переименовать-проект)

## Добавить модуль

Пример: модуль `notes`. Занимает 15–20 минут.

1. **Миграция** `backend/db/migrations/00003_notes.sql`:

   ```sql
   -- +goose Up
   CREATE TABLE notes (
       id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
       owner_id   uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
       body       text NOT NULL,
       created_at timestamptz NOT NULL DEFAULT now(),
       updated_at timestamptz NOT NULL DEFAULT now()
   );
   CREATE INDEX notes_owner_idx ON notes (owner_id, created_at DESC);
   -- +goose Down
   DROP TABLE notes;
   ```

2. **Запросы** `backend/db/queries/notes.sql` (шаблон — `items.sql`), затем `make gen`. Файлы в `internal/platform/db/sqlcgen` руками не правятся.
3. **Модуль**: скопируйте `backend/internal/modules/items` в `notes` и замените имена. Файлы: `dto.go` (типы, валидация, список прав), `repository.go` (SQL через sqlc), `service.go` (правила, проверка владельца, аудит), `handler.go`, `routes.go`.
   - Проверка владельца уже есть: `p.CanAccess(PermWrite, item.OwnerID)` пускает владельца с `notes:write` или любого с `notes:write:any`. Чужой ресурс отвечает 404, чтобы не раскрывать его существование.
   - Каждая запись пишет `audit.Record(...)` с `action`, `ResourceType`, `ResourceID`.
4. **Подключение** (одно место на файл):
   - `backend/internal/app/app.go`: поле `Notes *notes.Service`; создайте `notes.NewService(notes.NewRepository(pool), a.Audit)`; добавьте `a.Permissions.Register(notes.Permissions...)` рядом с остальными.
   - `backend/internal/app/router.go`: поле `notes *notes.Handler` в `handlers`, создание в `buildHandlers`, вызов `h.notes.Routes(r)` в защищённой группе.
5. **Контракт**: добавьте пути и схемы в `docs/openapi.yaml`, выполните `make gen` (типы фронта обновятся).
6. **Тесты**: скопируйте `items_test.go` (сервис с фейковым репозиторием, handler-тесты: успех, 401, 403, чужой ресурс, валидация). Репозиторий проверяется в `backend/internal/integration/repos_test.go`.
7. Проверка: `make test`, затем `make up` и `make smoke`.

Права `notes:read`/`notes:write` с `DefaultRoles: perm.ForUser` выдаются роли `user` при первом появлении; `admin` получает любые права каталога автоматически.

На пустой базе Goose применяет `00001_init.sql`, затем `00002_telegram_widgets.sql`. Для базы со старой историей сделайте резервную копию, доведите схему старой цепочкой до версии 9, добавив в неё [миграцию виджетов](../backend/db/legacy/00009_telegram_widgets.sql), и сравните её с результатом применения обеих миграций на пустой базе. Затем проверьте перенос журнала Goose на версию 2 на копии базы. В старой цепочке номер 2 уже занят другой миграцией, поэтому сначала нужен перенос истории.

## Добавить страницу

1. Скопируйте `frontend/src/features/items` в `features/notes`. `api.ts` — ключи запросов и мутации с инвалидацией; страница — таблица, фильтры, диалог формы (React Hook Form + Zod).
2. Типы бери из `shared/api/types.ts` (алиасы на сгенерированные типы), руками форму ответа не дублируйте.
3. Маршрут в `src/app/router.tsx`:

   ```tsx
   const Notes = lazy(() => import('@/features/notes/notes-page'))
   // внутри <Route element={<RequireAuth />}> → <Route element={<AppLayout …/>}>
   <Route element={<RequirePermission permission="notes:read" />}>
     <Route path="/notes" element={<Notes />} />
   </Route>
   ```

4. Пункт меню в `src/layouts/app-layout.tsx` (`mainNav`, поле `permission` скрывает пункт без права).
5. Кнопки по правам: `<Can permission="notes:write">…</Can>` или `useCan(...)`; для строк с владельцем — `useCanAccess('notes:write', note.owner_id)`.
6. Тест: по образцу `items-page.test.tsx` (MSW + `renderApp('/notes')`).

## Добавить право

1. В модуле добавьте в `Permissions` определение `perm.Def{Name: "notes:export", Description: "...", DefaultRoles: perm.ForUser}`. Формат имени — `ресурс:действие[:any]`.
2. Если модуль новый — зарегистрируйте `a.Permissions.Register(...)` в `internal/app/app.go`.
3. На роут: `r.With(middleware.RequirePermission("notes:export")).Post(...)`. Если право про чужие ресурсы, проверяйте владельца в сервисе (`CanAccess`).
4. На фронте: `useCan('notes:export')`, `<Can>`, `RequirePermission` в роутере.
5. Каталог синхронизируется в БД при старте. Новое право получает `admin` и роли из `DefaultRoles`; то, что оператор настроил в матрице, не перезаписывается. Матрица редактируется на странице «Роли и права».

## Добавить фоновую задачу

Задача = обработчик + регистрация + постановка. Статус и прогресс попадают в таблицу `jobs`, на фронте их показывает `useJob(id)`.

```go
// 1. Регистрация (в конструкторе сервиса; пример — ai.Service.RegisterJobs)
jobsSvc.Register("reports.build", func(ctx context.Context, run *jobs.Run) (any, error) {
    var in struct{ ReportID string `json:"report_id"` }
    if err := run.Decode(&in); err != nil { // неверный payload → сразу failed, без повторов
        return nil, err
    }
    run.Progress(50, "building")           // 0..100, уходит в SSE
    return map[string]any{"rows": 42}, nil // результат пишется в jobs.result
}, queue.MaxRetry(3), queue.Timeout(5*time.Minute), queue.InQueue(queue.Low))

// 2. Постановка (в хендлере/сервисе)
job, err := jobsSvc.Enqueue(ctx, &p.UserID, "reports.build", map[string]string{"report_id": id})
// очередь недоступна в production → apperr 503 queue_unavailable
```

- Обработчик должен быть **идемпотентным**: доставка at-least-once. Для защиты от дублей передайте `queue.Key("reports:"+id)`.
- Ошибка, которую бессмысленно повторять, оборачивается `queue.ErrSkipRetry`.
- Одновременная обработка одного объекта на нескольких воркерах исключается `lock.With(ctx, locker, "reports:"+id, ttl, fn)` (пример — `rag.Service.ingest`).
- **Периодическая задача**: в `App.RunWorker` (`internal/app/app.go`) добавьте `sched.Add(queue.Periodic{Name: ..., Interval: ..., Task: ...})`; запуск защищён локом, на нескольких репликах выполнится один раз за тик. Обработчик такой задачи регистрируется напрямую в `queue.Registry`, без записи в `jobs` (см. `jobs.TaskCleanup`).
- Фронт: `const job = useJob(jobId)` — загрузка + SSE + запасной polling; `job.data.status`, `progress`, `result`.
- Тест: `jobs_test.go` показывает прогон через `queue.Memory`.

## Добавить локальный tool

Одна функция и одна регистрация в `registerLocalTools` (`backend/internal/app/ai.go`):

```go
a.Tools.MustRegister(tools.Tool{
    Name:        "word_count",
    Description: "Counts words in the given text.",
    Permission:  ai.PermUse, // кто видит и может вызвать tool; пусто = все авторизованные
    Schema:      json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
    Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
        var in struct{ Text string `json:"text"` }
        if err := json.Unmarshal(args, &in); err != nil { return "", err }
        return strconv.Itoa(len(strings.Fields(in.Text))), nil
    },
})
```

- Tool выполняется от имени пользователя: `reqctx.PrincipalFrom(ctx)` вернёт его права; для данных используйте сервисы модулей (см. `list_my_items`), чтобы действовали обычные проверки владельца.
- Возвращённая ошибка увидит модель и пользователь (вкладка tool-вызова в чате); таймаут по умолчанию 30 секунд (`Tool.Timeout`).
- Проверка без ключей: в чате с mock-провайдером напишите `/tool word_count {"text":"раз два три"}`.

## Подключить MCP-сервер

1. Добавьте запись в `mcp.json` (JSON не поддерживает комментарии, поэтому поясняющие поля — `_comment`):

   ```json
   {
     "name": "tickets",
     "transport": "http",
     "url": "https://mcp.example.com/mcp",
     "headers": { "Authorization": "Bearer ${TICKETS_MCP_TOKEN}" },
     "allowedTools": ["search_tickets"],
     "timeoutSeconds": 20,
     "permission": "mcp:execute"
   }
   ```

   Для процесса: `"transport": "stdio", "command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "/data"]`. Значения `${VAR}` берутся из окружения API. `npx`-серверам нужен Node.js в образе API.
2. **`allowedTools` — белый список.** Пустой список означает, что выполнять нельзя ничего. Остальные найденные tools видны на странице «MCP tools» как «не в allowedTools».
3. `permission` определяет, кто видит tools сервера и вызывает их (в чате и через `POST /mcp/tools/{name}/call`). Демо-сервер использует `ai:use`, боевые — лучше `mcp:execute`.
4. Перезапустите API/воркер: `docker compose restart api worker`. Недоступный сервер не мешает запуску, помечается в `/readyz` и переподключается с задержкой.
5. Модель увидит tools как `<сервер>__<tool>`; каждый вызов попадает в журнал аудита (`mcp.tool_call`).

## Сменить AI-провайдера

Только переменные окружения, перезапуск API и воркера. Правьте тот `.env`, который читает ваш способ запуска: корневой — для Docker (`env_file`), `backend/.env` — для host-запуска (`make backend`, cwd `backend/`). Конфиг читается один раз при старте; `docker compose restart` не перечитывает env — нужен `up -d --force-recreate`, а host-процесс нужно перезапустить отдельно (старый может занимать :8080 вместо контейнера).

| Провайдер | Переменные |
|---|---|
| mock (по умолчанию) | `AI_PROVIDER=mock` |
| OpenAI | `AI_PROVIDER=openai_compat`, `AI_API_KEY=sk-…`, `AI_MODEL=gpt-4o-mini` |
| OpenRouter | `AI_PROVIDER=openai_compat`, `AI_BASE_URL=https://openrouter.ai/api/v1`, `AI_API_KEY`, `AI_MODEL=<id модели из каталога OpenRouter>` |
| Ollama (локально) | `AI_PROVIDER=openai_compat`, `AI_BASE_URL=http://host.docker.internal:11434/v1`, `AI_MODEL=llama3.1`, `AI_EMBED_MODEL=nomic-embed-text` |
| RouterAI | `AI_PROVIDER=openai_compat`, `AI_BASE_URL=https://routerai.ru/api/v1`, `AI_API_KEY`, `AI_MODEL=~deepseek/deepseek-v4-flash-latest`; цена зависит от апстрима: `AI_ROUTE_ORDER=<tag1>,<tag2>` + `AI_ROUTE_ALLOW_FALLBACKS=false` (теги: `curl https://routerai.ru/api/v1/models/deepseek/deepseek-v4-flash-latest/endpoints`, провайдер должен поддерживать `tools`). Эмбеддинги проверены: `AI_EMBED_PROVIDER=openai_compat` + `AI_EMBED_MODEL=cohere/embed-5-fast` отвечает 200 (2026-11-20); для других моделей проверяйте живой загрузкой документа |
| Anthropic | `AI_PROVIDER=anthropic`, `ANTHROPIC_API_KEY=…`, `ANTHROPIC_MODEL=claude-opus-5-5` |

- У Anthropic нет API эмбеддингов. Для RAG задайте `AI_EMBED_PROVIDER=openai_compat` с `AI_API_KEY`/`AI_BASE_URL`/`AI_EMBED_MODEL` или оставьте `mock` (работает без сети, подходит для демо).
- **После смены модели эмбеддингов** старые документы не находятся (размерность вектора другая): загрузите их заново.
- Без ключа API запускается, а AI-запросы отвечают `503 ai_not_configured` с названием нужной переменной.
- Цены для учёта стоимости: `AI_PRICE_INPUT_PER_MTOK`, `AI_PRICE_OUTPUT_PER_MTOK` (по умолчанию 0).
- Новый нативный провайдер = файл с тремя методами интерфейса `ai.Provider` (`Generate`, `Stream`, `Embed`) и `case` в `ai/factory.go`. Образец — `provider_anthropic.go`.
- **Проверка:** `curl -s localhost:8080/readyz | jq .checks.ai` — `provider`/`model`/`embed_provider` должны совпадать с заданными, а не `mock`. Эмбеддинги проверяйте живой загрузкой документа: если выбранная модель не поддерживает эндпоинт эмбеддингов, индексация упадёт с 503 — задайте отдельные `AI_EMBED_*` или `AI_EMBED_PROVIDER=mock`.

## Память агента

Долговременная память — факты и предпочтения одного пользователя. Решение и обоснование — [ADR 0019](adr/0019-agent-memory-review.md).

- **Ничего не сохраняется автоматически.** Модель предлагает запись tool'ом `memory_save` / `memory_update`; предложение получает статус `pending` и не попадает в промпт, пока пользователь его не одобрит. Прямые записи пользователя (`Save`) активны сразу, но это сервисный путь: через API он не exposed, наружу доступны только ревью-эндпоинты.
- **Инжекция только активных:** до `inject_top_k` релевантных записей в контекст каждой execution; `pending`/`rejected` не инжектятся.
- **Валидация:** 3–500 символов, kind `fact|preference|context`, фильтр секретов (пароли/ключи/токены/карты в память не попадают).
- **Квоты и дедупликация:** `max_items` на активных и на очереди pending; identical-предложения сворачиваются; rewrite сворачивается только в pending той же цели, а при коллизии текста с pending другой записи — `409 agent_memory_duplicate`; одобрение сверх квоты — `409 agent_memory_full`. Delete убирает запись вместе с висящими rewrite.
- **Tools модели:** `memory_save`, `memory_search`, `memory_update`, `memory_forget` (регистрируются только при `memory.enabled=true`).
- **API ревью:** `GET /api/v1/agent/memory` (список), `POST /api/v1/agent/memory/{id}/approve`, `POST .../reject`, `DELETE .../memory/{id}`.
- **Конфигурация** — блок `memory` в `agent.json`: `enabled`, `max_items`, `inject_top_k`, `default_ttl_days` (0 = бессрочно). Истёкшие записи удаляет периодический `Cleanup`.
- Основные переходы пишут аудит (`agent.memory.create|propose|update|approve|reject|delete`); авто-reject sibling-предложений при одобрении rewrite и identical-refresh идут без отдельного события.
- **Проверка:** предложите факт в чате агента → запись появится в списке со статусом `pending` и не повлияет на ответы, пока не одобрена; одобрите → попадает в контекст следующих execution.

## Переименовать проект

1. **Название, логотип, цвета** — один файл `frontend/src/shared/config/brand.ts`. Заголовок страницы — там же, `<title>` в `index.html` лишь запасной.
2. **Go-модуль** (`boilerplate` → `myproduct`):

   ```bash
   cd backend
   go mod edit -module myproduct
   grep -rl '"boilerplate/' --include='*.go' . | xargs sed -i '' 's#"boilerplate/#"myproduct/#g'   # на Linux: sed -i
   go build ./... && make test
   ```

3. `name:` в `docker-compose.yml`, `docker-compose.prod.yml`, `package.json` (frontend).
4. Заголовок README, имя issuer в `backend/internal/modules/auth/tokens.go` (`const issuer`); смена issuer выкидывает всех пользователей из сессий.
5. Домен и почта: `DOMAIN`, `ACME_EMAIL` в `.env`.

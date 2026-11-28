import { Brain, Check, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { toast } from 'sonner'
import { errorMessage } from '@/shared/api/client'
import { Badge } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import { Input } from '@/shared/ui/input'
import { EmptyState, ErrorState, LoadingState } from '@/shared/ui/states'
import { useAgentConfig, useDeleteMemory, useMemory, useReviewMemory, useResetMemory } from './api'

const sourceLabels: Record<string, string> = { builtin: 'встроенный', local: 'приложение', mcp: 'MCP' }
const kindLabels: Record<string, string> = { fact: 'факт', preference: 'предпочтение', context: 'контекст' }

export function ConfigPanel() {
  const cfg = useAgentConfig()
  if (cfg.isPending) return <LoadingState />
  if (cfg.isError) return <ErrorState error={cfg.error} onRetry={() => cfg.refetch()} />
  const c = cfg.data
  const l = c.limits
  return (
    <div className="grid gap-4 text-sm" data-testid="agent-config">
      <div>
        <p className="font-medium">{c.name}</p>
        <p className="text-muted-foreground">{c.description}</p>
        <p className="mt-1 text-xs text-muted-foreground">
          {c.provider} · {c.model} · режим по умолчанию: {c.default_mode}
        </p>
      </div>
      {c.instructions.length > 0 && (
        <div>
          <p className="mb-1 text-xs font-medium uppercase text-muted-foreground">Инструкции</p>
          <ul className="ml-4 list-disc text-muted-foreground">
            {c.instructions.map((i) => (
              <li key={i}>{i}</li>
            ))}
          </ul>
        </div>
      )}
      <div>
        <p className="mb-1 text-xs font-medium uppercase text-muted-foreground">Лимиты</p>
        <dl className="grid grid-cols-[1fr_auto] gap-x-3 gap-y-0.5 text-xs">
          <dt>Шагов модели</dt>
          <dd>{l.max_iterations}</dd>
          <dt>Вызовов инструментов</dt>
          <dd>{l.max_tool_calls}</dd>
          <dt>Время выполнения</dt>
          <dd>{l.execution_timeout_seconds} с</dd>
          <dt>Токенов на задачу</dt>
          <dd>{l.max_total_tokens || '∞'}</dd>
          <dt>Окно контекста</dt>
          <dd>{l.max_context_tokens}</dd>
          <dt>Ожидание подтверждения</dt>
          <dd>{Math.round(l.approval_ttl_seconds / 60)} мин</dd>
        </dl>
      </div>
      <div>
        <p className="mb-1 text-xs font-medium uppercase text-muted-foreground">
          Инструменты ({c.tools.length})
        </p>
        <ul className="grid gap-1.5" aria-label="Инструменты агента">
          {c.tools.map((t) => (
            <li key={t.id} className="rounded-md border px-2 py-1.5">
              <div className="flex flex-wrap items-center gap-1.5">
                <code className="text-xs font-medium">{t.name}</code>
                <Badge variant="secondary">{sourceLabels[t.source] ?? t.source}</Badge>
                {t.policy === 'approve' && <Badge variant="warning">нужно подтверждение</Badge>}
              </div>
              <p className="mt-0.5 line-clamp-2 text-xs text-muted-foreground">{t.description}</p>
            </li>
          ))}
        </ul>
      </div>
      <p className="text-xs text-muted-foreground">
        Поведение настраивается в agent.json (AGENT_CONFIG): промпт, инструкции, лимиты и политика
        инструментов.
      </p>
    </div>
  )
}

export function MemoryPanel() {
  const [q, setQ] = useState('')
  const memory = useMemory(q.trim())
  const review = useReviewMemory()
  const reset = useResetMemory()
  const [confirm, setConfirm] = useState(false)
  const remove = useDeleteMemory()
  return (
    <div className="grid gap-3 text-sm" data-testid="agent-memory">
      <p className="text-xs text-muted-foreground">
        Долговременная память: агент сохраняет сюда только то, что стоит помнить между разговорами. Записи,
        предложенные агентом, попадают в подсказки только после вашего подтверждения. Вы можете удалить любую
        запись.
      </p>
      {confirm ? (
        <div className="grid gap-2" role="group" aria-label="Подтверждение сброса памяти">
          <p>Удалить все записи и предложения из долговременной памяти? Восстановить их будет нельзя.</p>
          <Button
            variant="destructive"
            disabled={reset.isPending}
            onClick={() =>
              reset.mutate(undefined, {
                onSuccess: () => {
                  setConfirm(false)
                  toast.success('Память очищена')
                },
                onError: (e) => toast.error(errorMessage(e)),
              })
            }
          >
            Удалить всю память
          </Button>
          <Button variant="outline" disabled={reset.isPending} onClick={() => setConfirm(false)}>
            Отмена
          </Button>
        </div>
      ) : (
        <Button variant="outline" disabled={!memory.data?.meta.total && !q} onClick={() => setConfirm(true)}>
          Сбросить память
        </Button>
      )}
      <Input
        aria-label="Поиск по памяти"
        placeholder="Поиск…"
        value={q}
        onChange={(e) => setQ(e.target.value)}
      />
      {memory.isPending ? (
        <LoadingState />
      ) : memory.isError ? (
        <ErrorState error={memory.error} onRetry={() => memory.refetch()} />
      ) : memory.data.items.length === 0 ? (
        <EmptyState title="Память пуста" description="Попросите агента что-нибудь запомнить." />
      ) : (
        <ul className="grid gap-2" aria-label="Записи памяти">
          {memory.data.items.map((m) => (
            <li key={m.id} className="flex items-start gap-2 rounded-md border px-2 py-1.5">
              <Brain className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
              <div className="min-w-0 flex-1">
                <p className="break-words">{m.content}</p>
                <p className="text-xs text-muted-foreground">
                  {kindLabels[m.kind] ?? m.kind} · {new Date(m.updated_at).toLocaleDateString('ru-RU')}
                  {m.expires_at && ` · до ${new Date(m.expires_at).toLocaleDateString('ru-RU')}`}
                </p>
                {m.status === 'pending' && (
                  <Badge variant="warning" className="mt-1">
                    ждёт подтверждения
                  </Badge>
                )}
                {m.status === 'rejected' && (
                  <Badge variant="outline" className="mt-1">
                    отклонено
                  </Badge>
                )}
              </div>
              {m.status === 'pending' && (
                <>
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-7"
                    aria-label={`Подтвердить запись: ${m.content}`}
                    disabled={review.isPending}
                    onClick={() =>
                      review.mutate(
                        { id: m.id, approve: true },
                        { onError: (e) => toast.error(errorMessage(e)) },
                      )
                    }
                  >
                    <Check className="size-3.5" />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-7"
                    aria-label={`Отклонить запись: ${m.content}`}
                    disabled={review.isPending}
                    onClick={() =>
                      review.mutate(
                        { id: m.id, approve: false },
                        { onError: (e) => toast.error(errorMessage(e)) },
                      )
                    }
                  >
                    <X className="size-3.5" />
                  </Button>
                </>
              )}
              <Button
                variant="ghost"
                size="icon"
                className="size-7"
                aria-label={`Удалить запись: ${m.content}`}
                disabled={remove.isPending}
                onClick={() => remove.mutate(m.id, { onError: (e) => toast.error(errorMessage(e)) })}
              >
                <Trash2 className="size-3.5" />
              </Button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

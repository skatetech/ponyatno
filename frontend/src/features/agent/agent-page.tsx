import { useQueryClient } from '@tanstack/react-query'
import {
  AlertTriangle,
  Bot,
  Brain,
  MessageSquarePlus,
  RotateCcw,
  Send,
  Settings2,
  Square,
  Trash2,
  User,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { useSearchParams } from 'react-router'
import { toast } from 'sonner'
import { errorMessage } from '@/shared/api/client'
import type { AgentApproval, AgentExecution, AgentMessage, Citation } from '@/shared/api/types'
import { cn } from '@/shared/lib/utils'
import { Button } from '@/shared/ui/button'
import { Select, Textarea } from '@/shared/ui/input'
import { Label } from '@/shared/ui/label'
import { EmptyState, ErrorState, LoadingState, PageHeader } from '@/shared/ui/states'
import { Switch } from '@/shared/ui/switch'
import {
  agentKeys,
  useAgentConfig,
  useCancelExecution,
  useConversation,
  useConversations,
  useDecide,
  useDeleteConversation,
  usePendingApprovals,
} from './api'
import {
  ApprovalCard,
  Citations,
  finishLabels,
  isActive,
  isRetryable,
  PlanView,
  StatusBadge,
  ToolCallCard,
} from './components'
import { ConfigPanel, MemoryPanel } from './panels'
import { useAgentRun, type LiveRun, type ToolResult } from './use-agent-run'

type Turn = {
  key: string
  executionId: string | null
  user: string
  steps: AgentMessage[]
  results: Record<string, ToolResult>
}

/** Groups stored messages into turns: a user message and what the agent did for it. */
function buildTurns(messages: AgentMessage[]): Turn[] {
  const turns: Turn[] = []
  for (const m of messages) {
    if (m.role === 'user') {
      turns.push({ key: m.id, executionId: m.execution_id, user: m.content, steps: [], results: {} })
      continue
    }
    const t = turns[turns.length - 1]
    if (!t) continue
    if (m.role === 'assistant') t.steps.push(m)
    else if (m.tool_call_id) t.results[m.tool_call_id] = { content: m.content, is_error: !!m.tool_error }
  }
  return turns
}

function finalCitations(steps: AgentMessage[]): Citation[] {
  const last = steps[steps.length - 1]
  return last && last.tool_calls.length === 0 ? last.citations : []
}

type TurnView = Turn & {
  execution: AgentExecution | undefined
  live: LiveRun | null
  approvals: AgentApproval[]
}

function TurnBlock({
  turn,
  streaming,
  deciding,
  onDecide,
  onRetry,
  onCancel,
}: {
  turn: TurnView
  streaming: boolean
  deciding: boolean
  onDecide: (a: AgentApproval, approve: boolean, comment: string) => void
  onRetry: (ex: AgentExecution) => void
  onCancel: (id: string) => void
}) {
  const ex = turn.execution
  const live = turn.live
  const status = live?.status ?? ex?.status
  const step = live ? live.step : ex?.current_step
  const plan = live?.plan ?? ex?.plan
  const error = live?.error ?? (ex?.error ? { code: ex.error_code, message: ex.error } : null)
  const usage = live?.usage ?? (ex && ex.model ? ex : null)
  const finish = live?.finishReason ?? ex?.finish_reason
  const citations = live && live.citations.length > 0 ? live.citations : finalCitations(turn.steps)
  const pendingCalls = new Set(turn.approvals.map((a) => a.tool_call_id))
  const executionId = turn.executionId ?? live?.executionId ?? null

  return (
    <li className="grid gap-3" data-testid="agent-turn">
      <div className="flex flex-row-reverse gap-3" data-role="user">
        <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-primary text-primary-foreground">
          <User className="size-4" />
        </span>
        <div className="max-w-[85%] whitespace-pre-wrap break-words rounded-2xl bg-primary px-4 py-2.5 text-sm text-primary-foreground">
          {turn.user}
        </div>
      </div>
      <div className="flex gap-3" data-role="assistant">
        <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted">
          <Bot className="size-4" />
        </span>
        <div className="grid min-w-0 max-w-[85%] gap-2">
          {status && (
            <div className="flex flex-wrap items-center gap-2">
              <StatusBadge status={status} step={step} />
              {live && live.retries > 0 && (
                <span className="text-xs text-muted-foreground">повторных попыток: {live.retries}</span>
              )}
            </div>
          )}
          {plan && <PlanView plan={plan} />}
          {live?.warnings.map((w, i) => (
            <p key={i} className="text-xs text-warning">
              {w.message} ({w.code})
            </p>
          ))}
          {turn.steps.map((m) => (
            <div key={m.id} className="grid gap-2">
              {m.content && (
                <div className="whitespace-pre-wrap break-words rounded-2xl bg-muted px-4 py-2.5 text-sm">
                  {m.content}
                </div>
              )}
              {m.tool_calls.map((c) => (
                <ToolCallCard
                  key={c.id}
                  name={c.name}
                  args={c.arguments}
                  result={turn.results[c.id]}
                  pending={pendingCalls.has(c.id)}
                />
              ))}
            </div>
          ))}
          {live && (live.text || (streaming && turn.steps.length === 0 && isActive(status))) && (
            <div className="whitespace-pre-wrap break-words rounded-2xl bg-muted px-4 py-2.5 text-sm">
              {live.text}
              {streaming && (
                <span
                  className="ml-0.5 inline-block h-4 w-1.5 animate-pulse bg-current align-middle"
                  aria-hidden
                />
              )}
            </div>
          )}
          {turn.approvals.map((a) => (
            <ApprovalCard key={a.id} approval={a} busy={deciding} onDecide={(ok, c) => onDecide(a, ok, c)} />
          ))}
          {error && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm"
            >
              <AlertTriangle className="mt-0.5 size-4 shrink-0 text-destructive" />
              <span>
                {error.message} <code className="text-xs text-muted-foreground">({error.code})</code>
              </span>
            </div>
          )}
          <Citations items={citations} />
          <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
            {finish && finishLabels[finish] && <span>Остановлено: {finishLabels[finish]}</span>}
            {usage && usage.model && (
              <span>
                {usage.model} · {usage.input_tokens + usage.output_tokens} токенов
                {usage.cost_usd > 0 && ` · $${usage.cost_usd.toFixed(4)}`}
              </span>
            )}
            {executionId && isActive(status) && (
              <Button size="sm" variant="outline" className="h-7" onClick={() => onCancel(executionId)}>
                <Square className="size-3" /> Отменить
              </Button>
            )}
            {ex && isRetryable(status) && !streaming && (
              <Button size="sm" variant="outline" className="h-7" onClick={() => onRetry(ex)}>
                <RotateCcw className="size-3" /> Повторить
              </Button>
            )}
          </div>
        </div>
      </div>
    </li>
  )
}

export default function AgentPage() {
  const [params, setParams] = useSearchParams()
  const selected = params.get('c')
  const qc = useQueryClient()
  const conversations = useConversations()
  const detail = useConversation(selected)
  const config = useAgentConfig()
  const pending = usePendingApprovals()
  const decide = useDecide()
  const cancel = useCancelExecution()
  const removeConversation = useDeleteConversation()

  const [input, setInput] = useState('')
  const [mode, setMode] = useState('')
  const [useRag, setUseRag] = useState<boolean | null>(null)
  const [pendingInput, setPendingInput] = useState('')
  const [panel, setPanel] = useState<'config' | 'memory' | null>(null)
  const bottom = useRef<HTMLDivElement>(null)

  const { run, streaming, start, attach, detach, reset } = useAgentRun(() => {
    void qc.invalidateQueries({ queryKey: agentKeys.all })
  })

  // A new conversation learns its id from the first event (the stream may
  // already be over by then). Switching conversations resets the run.
  useEffect(() => {
    if (!selected && run.conversationId) setParams({ c: run.conversationId }, { replace: true })
  }, [run.conversationId, selected, setParams])

  const executions = useMemo(() => {
    const m = new Map<string, AgentExecution>()
    for (const e of detail.data?.executions ?? []) m.set(e.id, e)
    return m
  }, [detail.data])

  // Reattach to an execution that is still running (reload, another tab).
  const activeInDetail = detail.data?.executions.find((e) => isActive(e.status))
  useEffect(() => {
    if (!activeInDetail || streaming) return
    if (run.executionId === activeInDetail.id && run.status && !isActive(run.status)) return
    void attach(activeInDetail.id, selected)
  }, [activeInDetail, streaming, run.executionId, run.status, attach, selected])

  const turns: TurnView[] = useMemo(() => {
    const base = buildTurns(detail.data?.messages ?? [])
    const approvals = [...(detail.data?.approvals ?? []), ...run.approvals]
    const live =
      run.executionId &&
      (streaming || executions.get(run.executionId)?.status !== run.status) &&
      (!run.conversationId || run.conversationId === selected)
        ? run
        : null
    if (live && !base.some((t) => t.executionId === live.executionId)) {
      base.push({
        key: `live-${live.executionId}`,
        executionId: live.executionId,
        user: pendingInput,
        steps: [],
        results: {},
      })
    }
    return base.map((t) => {
      const isLive = live && t.executionId === live.executionId
      const execution = t.executionId ? executions.get(t.executionId) : undefined
      const turnApprovals = approvals
        .filter((a, i, all) => a.execution_id === t.executionId && all.findIndex((x) => x.id === a.id) === i)
        .filter((a) => a.status === 'pending')
      return {
        ...t,
        steps: isLive && live.messages.length > 0 ? live.messages : t.steps,
        results: isLive ? { ...t.results, ...live.results } : t.results,
        execution,
        live: isLive ? live : null,
        approvals: isLive || execution?.status === 'WAITING_FOR_APPROVAL' ? turnApprovals : [],
      }
    })
  }, [detail.data, run, streaming, executions, pendingInput, selected])

  useEffect(() => {
    bottom.current?.scrollIntoView?.({ block: 'end' })
  }, [turns.length, run.text, run.messages.length])

  const busy = streaming || !!activeInDetail || turns.some((t) => t.approvals.length > 0)
  const ragAvailable = config.data?.rag_available ?? false
  const ragOn = useRag ?? config.data?.rag_default ?? false
  // Errors raised before an execution exists (limits, configuration, 409).
  const startError = run.error && !run.executionId ? run.error : null

  const select = (id: string | null) => {
    detach()
    reset()
    setParams(id ? { c: id } : {})
  }

  const send = (text: string, overrides: { mode?: string; useRag?: boolean } = {}) => {
    const message = text.trim()
    if (!message || streaming) return
    setPendingInput(message)
    void start({
      message,
      conversation_id: selected ?? undefined,
      mode: ((overrides.mode ?? mode) || undefined) as 'auto' | 'direct' | 'planning' | undefined,
      use_rag: overrides.useRag ?? (ragAvailable ? ragOn : undefined),
    })
  }

  const submit = (e?: FormEvent) => {
    e?.preventDefault()
    if (busy || !input.trim()) return
    send(input)
    setInput('')
  }
  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault()
      submit()
    }
  }

  const onDecide = (approval: AgentApproval, approve: boolean, comment: string) =>
    decide.mutate(
      { approval, approve, comment },
      {
        onSuccess: () => {
          // Follow the execution only if it belongs to the open conversation.
          if (executions.has(approval.execution_id) || run.executionId === approval.execution_id) {
            void attach(approval.execution_id, selected)
          }
        },
        onError: (e) => toast.error(errorMessage(e)),
      },
    )

  const onCancel = (id: string) => cancel.mutate(id, { onError: (e) => toast.error(errorMessage(e)) })

  const onRetry = (ex: AgentExecution) => send(ex.input, { mode: ex.mode, useRag: ex.options.use_rag })

  const shownExecutions = new Set(turns.map((t) => t.executionId))
  const otherApprovals = (pending.data?.items ?? []).filter((a) => !shownExecutions.has(a.execution_id))

  return (
    <div className="flex h-[calc(100vh-7.5rem)] flex-col">
      <PageHeader
        title={config.data?.name ? `Агент · ${config.data.name}` : 'Агент'}
        description={
          config.data
            ? `${config.data.provider} · ${config.data.model}`
            : 'Универсальный AI-агент с инструментами'
        }
        actions={
          <>
            <Button
              variant={panel === 'memory' ? 'secondary' : 'outline'}
              size="sm"
              onClick={() => setPanel(panel === 'memory' ? null : 'memory')}
            >
              <Brain /> Память
            </Button>
            <Button
              variant={panel === 'config' ? 'secondary' : 'outline'}
              size="sm"
              onClick={() => setPanel(panel === 'config' ? null : 'config')}
            >
              <Settings2 /> Настройки агента
            </Button>
          </>
        }
      />
      <div className="flex min-h-0 flex-1 gap-4">
        <aside className="hidden w-60 shrink-0 flex-col gap-3 md:flex" aria-label="Разговоры">
          <Button variant="outline" onClick={() => select(null)}>
            <MessageSquarePlus /> Новый разговор
          </Button>
          <ul className="grid flex-1 content-start gap-0.5 overflow-y-auto">
            {conversations.data?.items.map((c) => (
              <li key={c.id} className="group flex items-center gap-1">
                <button
                  type="button"
                  onClick={() => select(c.id)}
                  className={cn(
                    'min-w-0 flex-1 truncate rounded-md px-3 py-2 text-left text-sm hover:bg-accent',
                    c.id === selected ? 'bg-accent font-medium' : 'text-muted-foreground',
                  )}
                  aria-current={c.id === selected ? 'page' : undefined}
                >
                  {c.title || 'Без названия'}
                </button>
                <Button
                  variant="ghost"
                  size="icon"
                  className="size-7 opacity-0 group-hover:opacity-100 focus-visible:opacity-100"
                  aria-label={`Удалить разговор ${c.title}`}
                  onClick={() =>
                    removeConversation.mutate(c.id, {
                      onSuccess: () => c.id === selected && select(null),
                      onError: (e) => toast.error(errorMessage(e)),
                    })
                  }
                >
                  <Trash2 className="size-3.5" />
                </Button>
              </li>
            ))}
          </ul>
          {otherApprovals.length > 0 && (
            <div className="grid max-h-[45%] gap-2 overflow-y-auto" aria-label="Ожидают подтверждения">
              <p className="text-xs font-medium uppercase text-muted-foreground">Ожидают подтверждения</p>
              {otherApprovals.map((a) => (
                <ApprovalCard
                  key={a.id}
                  approval={a}
                  busy={decide.isPending}
                  onDecide={(ok, c) => onDecide(a, ok, c)}
                />
              ))}
            </div>
          )}
        </aside>

        <section className="flex min-w-0 flex-1 flex-col">
          <div className="flex-1 overflow-y-auto rounded-xl border p-4">
            {selected && detail.isPending ? (
              <LoadingState />
            ) : selected && detail.isError ? (
              <ErrorState error={detail.error} onRetry={() => detail.refetch()} />
            ) : turns.length === 0 ? (
              <EmptyState
                title="Поставьте задачу агенту"
                description={
                  config.data?.provider === 'mock'
                    ? 'Включён mock-провайдер. Попробуйте «Который час?» или «/tool memory_save {"content":"Люблю краткие ответы"}».'
                    : 'Агент сам выберет инструменты, при необходимости составит план и спросит подтверждение для опасных действий.'
                }
              />
            ) : (
              <ul className="grid gap-6" aria-label="Ход выполнения" aria-live="polite">
                {turns.map((t, i) => (
                  <TurnBlock
                    key={t.key}
                    turn={t}
                    streaming={streaming && i === turns.length - 1}
                    deciding={decide.isPending}
                    onDecide={onDecide}
                    onRetry={onRetry}
                    onCancel={onCancel}
                  />
                ))}
              </ul>
            )}
            <div ref={bottom} />
          </div>
          {startError && (
            <div
              role="alert"
              className="mt-2 flex items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm"
            >
              <AlertTriangle className="mt-0.5 size-4 shrink-0 text-destructive" />
              <span>
                {startError.message}{' '}
                <code className="text-xs text-muted-foreground">({startError.code})</code>
              </span>
            </div>
          )}
          <form onSubmit={submit} className="mt-3 grid gap-2">
            <div className="flex gap-2">
              <Textarea
                aria-label="Задача для агента"
                placeholder="Задача… (Enter — отправить, Shift+Enter — новая строка)"
                rows={2}
                className="min-h-0 resize-none"
                value={input}
                onChange={(e) => setInput(e.target.value)}
                onKeyDown={onKeyDown}
              />
              <Button type="submit" className="h-auto" disabled={busy || !input.trim()}>
                <Send /> Отправить
              </Button>
            </div>
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-sm">
              <span className="flex items-center gap-2">
                <Label htmlFor="agent-mode">Режим</Label>
                <Select
                  id="agent-mode"
                  className="h-8 w-auto"
                  value={mode}
                  onChange={(e) => setMode(e.target.value)}
                >
                  <option value="">по умолчанию{config.data ? ` (${config.data.default_mode})` : ''}</option>
                  <option value="auto">авто</option>
                  <option value="direct">сразу отвечать</option>
                  <option value="planning">с планом</option>
                </Select>
              </span>
              <span className="flex items-center gap-2">
                <Switch
                  id="agent-rag"
                  checked={ragOn && ragAvailable}
                  disabled={!ragAvailable}
                  onCheckedChange={setUseRag}
                />
                <Label htmlFor="agent-rag" className={cn(!ragAvailable && 'text-muted-foreground')}>
                  Искать в документах (RAG)
                </Label>
              </span>
              {busy && !streaming && activeInDetail && (
                <span className="text-xs text-muted-foreground">
                  Агент ещё работает над предыдущей задачей
                </span>
              )}
            </div>
          </form>
        </section>

        {panel && (
          <aside
            className="hidden w-80 shrink-0 overflow-y-auto rounded-xl border p-4 lg:block"
            aria-label={panel === 'config' ? 'Настройки агента' : 'Память агента'}
          >
            {panel === 'config' ? <ConfigPanel /> : <MemoryPanel />}
          </aside>
        )}
      </div>
    </div>
  )
}

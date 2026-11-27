import { CheckCircle2, FileText, ListOrdered, ShieldAlert, Wrench, XCircle } from 'lucide-react'
import { useState } from 'react'
import type { AgentApproval, AgentExecutionStatus, AgentPlan, Citation } from '@/shared/api/types'
import { Badge, type BadgeVariant } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import { Input } from '@/shared/ui/input'
import { Spinner } from '@/shared/ui/states'
import type { ToolResult } from './use-agent-run'

export const statusLabels: Record<AgentExecutionStatus, string> = {
  PENDING: 'В очереди',
  RUNNING: 'Выполняется',
  WAITING_FOR_TOOL: 'Работает инструмент',
  WAITING_FOR_APPROVAL: 'Ждёт подтверждения',
  COMPLETED: 'Готово',
  FAILED: 'Ошибка',
  CANCELLED: 'Отменено',
  TIMEOUT: 'Превышено время',
}

const statusVariant: Record<AgentExecutionStatus, BadgeVariant> = {
  PENDING: 'secondary',
  RUNNING: 'default',
  WAITING_FOR_TOOL: 'default',
  WAITING_FOR_APPROVAL: 'warning',
  COMPLETED: 'success',
  FAILED: 'destructive',
  CANCELLED: 'secondary',
  TIMEOUT: 'destructive',
}

export const finishLabels: Record<string, string> = {
  max_iterations: 'достигнут лимит шагов',
  max_tool_calls: 'достигнут лимит вызовов инструментов',
  max_tool_errors: 'слишком много ошибок инструментов',
  loop_detected: 'обнаружены повторяющиеся вызовы',
  length: 'ответ обрезан по длине',
}

export const isActive = (s: AgentExecutionStatus | null | undefined) =>
  s === 'PENDING' || s === 'RUNNING' || s === 'WAITING_FOR_TOOL'

export const isRetryable = (s: AgentExecutionStatus | null | undefined) =>
  s === 'FAILED' || s === 'CANCELLED' || s === 'TIMEOUT'

/** Human-readable current step; internal reasoning is never shown. */
export function stepLabel(step: string): string {
  if (!step) return ''
  if (step.startsWith('tool:')) return `Вызов инструмента ${step.slice(5)}`
  if (step.startsWith('approval:')) return `Нужно подтверждение: ${step.slice(9)}`
  return (
    {
      starting: 'Запуск',
      preparing: 'Сбор контекста',
      planning: 'Составление плана',
      model: 'Формирование ответа',
      resuming: 'Продолжение после подтверждения',
    }[step] ?? step
  )
}

export function StatusBadge({ status, step }: { status: AgentExecutionStatus; step?: string }) {
  return (
    <Badge variant={statusVariant[status]} data-testid="execution-status">
      {isActive(status) && <Spinner className="size-3" />}
      {statusLabels[status]}
      {step && isActive(status) && <span className="font-normal opacity-80">· {stepLabel(step)}</span>}
    </Badge>
  )
}

export function ToolCallCard({
  name,
  args,
  result,
  pending,
}: {
  name: string
  args: unknown
  result?: ToolResult
  pending?: boolean
}) {
  return (
    <details className="rounded-lg border bg-background text-xs" data-testid="agent-tool-call">
      <summary className="flex cursor-pointer items-center gap-2 px-3 py-2">
        <Wrench className="size-3.5 text-muted-foreground" />
        <span className="font-mono font-medium">{name}</span>
        {!result ? (
          pending ? (
            <ShieldAlert className="size-3.5 text-warning" aria-label="ждёт подтверждения" />
          ) : (
            <Spinner className="size-3" />
          )
        ) : result.is_error ? (
          <XCircle className="size-3.5 text-destructive" aria-label="ошибка" />
        ) : (
          <CheckCircle2 className="size-3.5 text-success" aria-label="успешно" />
        )}
        {result?.duration_ms !== undefined && (
          <span className="text-muted-foreground">{result.duration_ms} мс</span>
        )}
      </summary>
      <div className="grid gap-2 border-t px-3 py-2">
        <div>
          <p className="mb-1 text-muted-foreground">Аргументы</p>
          <pre className="overflow-x-auto rounded bg-muted p-2">{JSON.stringify(args, null, 2)}</pre>
        </div>
        {result && (
          <div>
            <p className="mb-1 text-muted-foreground">Результат</p>
            <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded bg-muted p-2">
              {result.content}
            </pre>
          </div>
        )}
      </div>
    </details>
  )
}

export function Citations({ items }: { items: Citation[] }) {
  if (items.length === 0) return null
  return (
    <div className="grid gap-1.5" aria-label="Источники">
      <p className="text-xs font-medium text-muted-foreground">Источники</p>
      {items.map((c, i) => (
        <details
          key={c.chunk_id}
          className="rounded-lg border bg-background text-xs"
          data-testid="agent-citation"
        >
          <summary className="flex cursor-pointer items-center gap-2 px-3 py-1.5">
            <FileText className="size-3.5 text-muted-foreground" />
            <span className="font-medium">
              [{i + 1}] {c.document_name}
            </span>
            <span className="text-muted-foreground">
              фрагмент {c.chunk_index + 1} · {(c.score * 100).toFixed(0)}%
            </span>
          </summary>
          <p className="border-t px-3 py-2 text-muted-foreground">{c.snippet}</p>
        </details>
      ))}
    </div>
  )
}

export function PlanView({ plan }: { plan: AgentPlan }) {
  return (
    <div className="rounded-lg border bg-background px-3 py-2 text-xs" data-testid="agent-plan">
      <p className="mb-1 flex items-center gap-1.5 font-medium">
        <ListOrdered className="size-3.5 text-muted-foreground" /> План: {plan.goal}
      </p>
      <ol className="ml-5 list-decimal text-muted-foreground">
        {plan.steps.map((s, i) => (
          <li key={i}>{s.title}</li>
        ))}
      </ol>
    </div>
  )
}

/** Shows the exact action and arguments; the decision carries their hash. */
export function ApprovalCard({
  approval,
  busy,
  onDecide,
}: {
  approval: AgentApproval
  busy: boolean
  onDecide: (approve: boolean, comment: string) => void
}) {
  const [comment, setComment] = useState('')
  return (
    <div
      role="group"
      aria-label={`Подтверждение действия ${approval.tool_name}`}
      className="grid gap-2 rounded-lg border border-warning/50 bg-warning/5 p-3 text-sm"
    >
      <p className="flex items-center gap-2 font-medium">
        <ShieldAlert className="size-4 text-warning" /> Агент хочет выполнить действие
        <code className="rounded bg-muted px-1.5 py-0.5 text-xs">{approval.tool_name}</code>
      </p>
      <pre className="max-h-48 overflow-auto rounded bg-muted p-2 text-xs">
        {JSON.stringify(approval.arguments, null, 2)}
      </pre>
      <p className="text-xs text-muted-foreground">
        {approval.reason} · действует до {new Date(approval.expires_at).toLocaleString('ru-RU')}
      </p>
      <Input
        aria-label="Комментарий для агента"
        placeholder="Комментарий для агента (необязательно)"
        value={comment}
        onChange={(e) => setComment(e.target.value)}
        maxLength={1000}
      />
      <div className="flex gap-2">
        <Button size="sm" disabled={busy} onClick={() => onDecide(true, comment)}>
          Подтвердить
        </Button>
        <Button size="sm" variant="outline" disabled={busy} onClick={() => onDecide(false, comment)}>
          Отклонить
        </Button>
      </div>
    </div>
  )
}

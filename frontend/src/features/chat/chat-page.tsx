import { useQuery } from '@tanstack/react-query'
import {
  AlertTriangle,
  Bot,
  CheckCircle2,
  FileText,
  Send,
  Square,
  Trash2,
  User,
  Wrench,
  XCircle,
} from 'lucide-react'
import { useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { useCan } from '@/features/auth/permissions'
import { api } from '@/shared/api/client'
import type { AIUsageSummary, Tool } from '@/shared/api/types'
import { cn } from '@/shared/lib/utils'
import { Badge } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import { Textarea } from '@/shared/ui/input'
import { Label } from '@/shared/ui/label'
import { EmptyState, PageHeader, Spinner } from '@/shared/ui/states'
import { Switch } from '@/shared/ui/switch'
import { useChat, type ToolCallView, type UIMessage } from './use-chat'

function ToolCall({ call }: { call: ToolCallView }) {
  const running = !call.result
  return (
    <details className="rounded-lg border bg-background text-xs" data-testid="tool-call">
      <summary className="flex cursor-pointer items-center gap-2 px-3 py-2">
        <Wrench className="size-3.5 text-muted-foreground" />
        <span className="font-mono font-medium">{call.name}</span>
        {running ? (
          <Spinner className="size-3" />
        ) : call.result!.is_error ? (
          <XCircle className="size-3.5 text-destructive" aria-label="ошибка" />
        ) : (
          <CheckCircle2 className="size-3.5 text-success" aria-label="успешно" />
        )}
        {call.result && <span className="text-muted-foreground">{call.result.duration_ms} мс</span>}
      </summary>
      <div className="grid gap-2 border-t px-3 py-2">
        <div>
          <p className="mb-1 text-muted-foreground">Аргументы</p>
          <pre className="overflow-x-auto rounded bg-muted p-2">
            {JSON.stringify(call.arguments, null, 2)}
          </pre>
        </div>
        {call.result && (
          <div>
            <p className="mb-1 text-muted-foreground">Результат</p>
            <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded bg-muted p-2">
              {call.result.content}
            </pre>
          </div>
        )}
      </div>
    </details>
  )
}

function Message({ message, streaming }: { message: UIMessage; streaming: boolean }) {
  const isUser = message.role === 'user'
  const empty = !message.content && !message.error && message.toolCalls.length === 0
  return (
    <li className={cn('flex gap-3', isUser && 'flex-row-reverse')} data-role={message.role}>
      <span
        className={cn(
          'flex size-8 shrink-0 items-center justify-center rounded-full',
          isUser ? 'bg-primary text-primary-foreground' : 'bg-muted',
        )}
      >
        {isUser ? <User className="size-4" /> : <Bot className="size-4" />}
      </span>
      <div className={cn('grid min-w-0 max-w-[85%] gap-2', isUser && 'justify-items-end')}>
        {message.toolCalls.map((c) => (
          <ToolCall key={c.id} call={c} />
        ))}
        {(message.content || (streaming && empty)) && (
          <div
            className={cn(
              'whitespace-pre-wrap break-words rounded-2xl px-4 py-2.5 text-sm',
              isUser ? 'bg-primary text-primary-foreground' : 'bg-muted',
            )}
          >
            {message.content}
            {streaming && (
              <span
                className="ml-0.5 inline-block h-4 w-1.5 animate-pulse bg-current align-middle"
                aria-hidden
              />
            )}
          </div>
        )}
        {message.error && (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm"
          >
            <AlertTriangle className="mt-0.5 size-4 shrink-0 text-destructive" />
            <span>
              {message.error.message}{' '}
              <code className="text-xs text-muted-foreground">({message.error.code})</code>
            </span>
          </div>
        )}
        {message.citations.length > 0 && (
          <div className="grid gap-1.5" aria-label="Источники">
            <p className="text-xs font-medium text-muted-foreground">Источники</p>
            {message.citations.map((c, i) => (
              <details
                key={c.chunk_id}
                className="rounded-lg border bg-background text-xs"
                data-testid="citation"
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
        )}
        {!isUser &&
          !streaming &&
          (message.usage ||
            message.finishReason === 'cancelled' ||
            message.finishReason === 'tool_limit') && (
            <p className="text-xs text-muted-foreground">
              {message.finishReason === 'cancelled' && 'Остановлено · '}
              {message.finishReason === 'tool_limit' && 'Достигнут лимит вызовов tools · '}
              {message.usage &&
                `${message.usage.model} · ${message.usage.input_tokens + message.usage.output_tokens} токенов`}
            </p>
          )}
      </div>
    </li>
  )
}

export default function ChatPage() {
  const { messages, streaming, send, stop, clear } = useChat()
  const [input, setInput] = useState('')
  const [useRag, setUseRag] = useState(false)
  const [useTools, setUseTools] = useState(true)
  const canRag = useCan('rag:read')
  const bottom = useRef<HTMLDivElement>(null)

  const info = useQuery({
    queryKey: ['ai', 'usage'],
    queryFn: () => api<AIUsageSummary>('/ai/usage'),
    meta: { silent: true },
  })
  const tools = useQuery({
    queryKey: ['ai', 'tools'],
    queryFn: () => api<{ items: Tool[] }>('/ai/tools'),
    meta: { silent: true },
  })
  const ragAvailable = canRag && info.data?.rag_enabled !== false

  useEffect(() => {
    bottom.current?.scrollIntoView?.({ block: 'end' })
  }, [messages])

  const submit = (e?: FormEvent) => {
    e?.preventDefault()
    if (!input.trim() || streaming) return
    void send(input, { useRag: useRag && ragAvailable, useTools })
    setInput('')
  }
  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault()
      submit()
    }
  }

  return (
    <div className="flex h-[calc(100vh-7.5rem)] flex-col">
      <PageHeader
        title="Чат"
        description={
          info.data
            ? `Провайдер: ${info.data.provider} · модель: ${info.data.model}`
            : 'Стриминговый ответ модели'
        }
        actions={
          <>
            {tools.data && (
              <Badge variant="secondary" title={tools.data.items.map((t) => t.name).join(', ')}>
                <Wrench className="size-3" /> tools: {tools.data.items.length}
              </Badge>
            )}
            <Button variant="outline" size="sm" onClick={clear} disabled={messages.length === 0}>
              <Trash2 /> Очистить
            </Button>
          </>
        }
      />
      <div className="flex-1 overflow-y-auto rounded-xl border p-4">
        {messages.length === 0 ? (
          <EmptyState
            title="Задайте вопрос"
            description={
              info.data?.provider === 'mock'
                ? 'Сейчас включён mock-провайдер: он отвечает без сети. Попробуйте «Который час?» — модель вызовет tool.'
                : 'Модель может вызывать tools и искать по вашим документам.'
            }
          />
        ) : (
          <ul className="grid gap-5" aria-label="Сообщения" aria-live="polite">
            {messages.map((m, i) => (
              <Message
                key={m.id}
                message={m}
                streaming={streaming && i === messages.length - 1 && m.role === 'assistant'}
              />
            ))}
          </ul>
        )}
        <div ref={bottom} />
      </div>
      <form onSubmit={submit} className="mt-3 grid gap-2">
        <div className="flex gap-2">
          <Textarea
            aria-label="Сообщение"
            placeholder="Сообщение… (Enter — отправить, Shift+Enter — новая строка)"
            rows={2}
            className="min-h-0 resize-none"
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={onKeyDown}
          />
          {streaming ? (
            <Button type="button" variant="destructive" className="h-auto" onClick={stop}>
              <Square /> Стоп
            </Button>
          ) : (
            <Button type="submit" className="h-auto" disabled={!input.trim()}>
              <Send /> Отправить
            </Button>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-sm">
          <span className="flex items-center gap-2">
            <Switch
              id="use-rag"
              checked={useRag && ragAvailable}
              disabled={!ragAvailable}
              onCheckedChange={setUseRag}
            />
            <Label htmlFor="use-rag" className={cn(!ragAvailable && 'text-muted-foreground')}>
              Искать в документах (RAG)
            </Label>
          </span>
          <span className="flex items-center gap-2">
            <Switch id="use-tools" checked={useTools} onCheckedChange={setUseTools} />
            <Label htmlFor="use-tools">Tools</Label>
          </span>
          {info.data && (
            <span className="text-xs text-muted-foreground">
              Осталось токенов сегодня: {info.data.tokens_remaining}
            </span>
          )}
        </div>
      </form>
    </div>
  )
}

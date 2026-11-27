import { useCallback, useRef, useState } from 'react'
import { ApiError, errorMessage } from '@/shared/api/client'
import { streamSSE } from '@/shared/api/sse'
import type { ChatMessage, Citation, Usage } from '@/shared/api/types'

export type ToolCallView = {
  id: string
  name: string
  arguments: unknown
  /** undefined while the tool is still running */
  result?: { content: string; is_error: boolean; duration_ms: number }
}

export type UIMessage = {
  id: number
  role: 'user' | 'assistant'
  content: string
  toolCalls: ToolCallView[]
  citations: Citation[]
  usage?: Usage
  error?: { code: string; message: string }
  /** why the answer ended: stop | tool_limit | cancelled | error */
  finishReason?: string
}

let nextId = 1
const blank = (role: UIMessage['role'], content = ''): UIMessage => ({
  id: nextId++,
  role,
  content,
  toolCalls: [],
  citations: [],
})

/**
 * Chat over POST + SSE. The server is stateless, so the whole history is sent
 * with every request. `stop` aborts the request, which also cancels the
 * provider call on the backend.
 */
export function useChat() {
  const [messages, setMessages] = useState<UIMessage[]>([])
  const [streaming, setStreaming] = useState(false)
  const abort = useRef<AbortController | null>(null)

  const send = useCallback(
    async (text: string, opts: { useRag: boolean; useTools: boolean }) => {
      const content = text.trim()
      if (!content || abort.current) return
      const user = blank('user', content)
      const assistant = blank('assistant')
      const history: ChatMessage[] = [...messages.filter((m) => !m.error && m.content), user].map((m) => ({
        role: m.role,
        content: m.content,
      }))
      setMessages((prev) => [...prev, user, assistant])
      setStreaming(true)
      const ctrl = new AbortController()
      abort.current = ctrl

      const update = (fn: (m: UIMessage) => UIMessage) =>
        setMessages((prev) => prev.map((m) => (m.id === assistant.id ? fn(m) : m)))

      try {
        await streamSSE(
          '/ai/chat/stream',
          {
            method: 'POST',
            body: { messages: history, use_rag: opts.useRag, use_tools: opts.useTools },
            signal: ctrl.signal,
          },
          ({ event, data }) => {
            const d = data as Record<string, never>
            switch (event) {
              case 'delta':
                update((m) => ({ ...m, content: m.content + (d.text as string) }))
                break
              case 'tool_call':
                update((m) => ({
                  ...m,
                  toolCalls: [...m.toolCalls, { id: d.id, name: d.name, arguments: d.arguments }],
                }))
                break
              case 'tool_result':
                update((m) => ({
                  ...m,
                  toolCalls: m.toolCalls.map((t) =>
                    t.id === d.id
                      ? {
                          ...t,
                          result: { content: d.content, is_error: d.is_error, duration_ms: d.duration_ms },
                        }
                      : t,
                  ),
                }))
                break
              case 'citations':
                update((m) => ({ ...m, citations: d.items as Citation[] }))
                break
              case 'usage':
                update((m) => ({ ...m, usage: data as Usage }))
                break
              case 'error':
                update((m) => ({ ...m, error: { code: d.code, message: d.message } }))
                break
              case 'done':
                update((m) => ({ ...m, finishReason: d.finish_reason }))
                break
            }
          },
        )
      } catch (e) {
        if (ctrl.signal.aborted) {
          update((m) => ({ ...m, finishReason: 'cancelled' }))
        } else {
          // The stream never started (503 ai_not_configured, 429, network…).
          update((m) => ({
            ...m,
            error: { code: e instanceof ApiError ? e.code : 'error', message: errorMessage(e) },
            finishReason: 'error',
          }))
        }
      } finally {
        abort.current = null
        setStreaming(false)
      }
    },
    [messages],
  )

  const stop = useCallback(() => abort.current?.abort(), [])
  const clear = useCallback(() => {
    abort.current?.abort()
    setMessages([])
  }, [])

  return { messages, streaming, send, stop, clear }
}

import { useCallback, useEffect, useReducer, useRef, useState } from 'react'
import { ApiError, errorMessage } from '@/shared/api/client'
import { streamSSE } from '@/shared/api/sse'
import type {
  AgentApproval,
  AgentChatRequest,
  AgentEvent,
  AgentExecutionStatus,
  AgentMessage,
  AgentPlan,
  Citation,
} from '@/shared/api/types'

export type ToolResult = { content: string; is_error: boolean; code?: string; duration_ms?: number }

/** What a live execution looks like to the UI: only observable steps. */
export type LiveRun = {
  executionId: string | null
  conversationId: string | null
  status: AgentExecutionStatus | null
  step: string
  iteration: number
  plan: AgentPlan | null
  /** Finished assistant turns of this execution. */
  messages: AgentMessage[]
  /** Text streamed since the last finished turn. */
  text: string
  results: Record<string, ToolResult>
  /** Tool calls announced before their assistant turn is rendered. */
  announced: Record<string, { name: string; arguments: unknown }>
  citations: Citation[]
  approvals: AgentApproval[]
  usage: { input_tokens: number; output_tokens: number; cost_usd: number; model: string } | null
  error: { code: string; message: string } | null
  warnings: { code: string; message: string }[]
  retries: number
  limit: string | null
  finishReason: string | null
  lastEventId: number
}

const empty: LiveRun = {
  executionId: null,
  conversationId: null,
  status: null,
  step: '',
  iteration: 0,
  plan: null,
  messages: [],
  text: '',
  results: {},
  announced: {},
  citations: [],
  approvals: [],
  usage: null,
  error: null,
  warnings: [],
  retries: 0,
  limit: null,
  finishReason: null,
  lastEventId: 0,
}

type Action =
  | { type: 'reset'; executionId?: string | null; conversationId?: string | null }
  | { type: 'event'; event: AgentEvent }
  | { type: 'failed'; error: { code: string; message: string } }

type D = Record<string, never>

export function reduce(state: LiveRun, action: Action): LiveRun {
  if (action.type === 'reset') {
    return {
      ...empty,
      executionId: action.executionId ?? null,
      conversationId: action.conversationId ?? null,
    }
  }
  if (action.type === 'failed') return { ...state, error: action.error }
  const ev = action.event
  // Stored events may be replayed after a reconnect: apply each only once.
  if (ev.id > 0 && ev.id <= state.lastEventId) return state
  const s: LiveRun = { ...state, lastEventId: ev.id > 0 ? ev.id : state.lastEventId }
  const d = ev.data as D
  switch (ev.type) {
    case 'status':
      return {
        ...s,
        executionId: (d.execution_id as string) ?? s.executionId ?? ev.execution_id,
        conversationId: (d.conversation_id as string) ?? s.conversationId,
        status: d.status as AgentExecutionStatus,
        step: (d.current_step as string) ?? '',
        iteration: (d.iteration as number) ?? s.iteration,
      }
    case 'plan':
      return { ...s, plan: ev.data as unknown as AgentPlan }
    case 'delta':
      return { ...s, text: s.text + (d.text as string) }
    case 'message': {
      const m = ev.data as unknown as AgentMessage
      if (s.messages.some((x) => x.id === m.id)) return s
      return { ...s, messages: [...s.messages, m], text: '' }
    }
    case 'tool_call':
      return {
        ...s,
        announced: { ...s.announced, [d.id as string]: { name: d.name as string, arguments: d.arguments } },
      }
    case 'tool_result':
      return {
        ...s,
        results: {
          ...s.results,
          [d.id as string]: {
            content: d.content as string,
            is_error: d.is_error as boolean,
            code: d.code as string,
            duration_ms: d.duration_ms as number,
          },
        },
      }
    case 'citations':
      return { ...s, citations: (d.items as unknown as Citation[]) ?? [] }
    case 'approval_required': {
      const a = ev.data as unknown as AgentApproval
      return { ...s, approvals: [...s.approvals.filter((x) => x.id !== a.id), a] }
    }
    case 'approval_resolved': {
      const a = ev.data as unknown as AgentApproval
      return { ...s, approvals: s.approvals.filter((x) => x.id !== a.id) }
    }
    case 'usage':
      return { ...s, usage: ev.data as unknown as LiveRun['usage'] }
    case 'retry':
      return { ...s, retries: s.retries + 1 }
    case 'limit':
      return { ...s, limit: d.reason as string }
    case 'warning':
      return { ...s, warnings: [...s.warnings, { code: d.code as string, message: d.message as string }] }
    case 'error':
      return { ...s, error: { code: d.code as string, message: d.message as string } }
    case 'paused':
      return { ...s, status: 'WAITING_FOR_APPROVAL', text: '' }
    case 'done':
      return {
        ...s,
        status: d.status as AgentExecutionStatus,
        finishReason: d.finish_reason as string,
        step: '',
        text: '',
      }
    default:
      return s
  }
}

/**
 * Runs agent tasks over SSE and follows executions. Closing the stream
 * (navigating away, `detach`) does not stop the execution on the server;
 * `cancel` is a separate API call.
 */
export function useAgentRun(onSettled?: (run: LiveRun) => void) {
  const [run, dispatch] = useReducer(reduce, empty)
  const [streaming, setStreaming] = useState(false)
  const abort = useRef<AbortController | null>(null)
  const runRef = useRef(run)
  const settled = useRef(onSettled)
  useEffect(() => {
    runRef.current = run
    settled.current = onSettled
  })

  const follow = useCallback(async (path: string, init: Parameters<typeof streamSSE>[1]) => {
    abort.current?.abort()
    const ctrl = new AbortController()
    abort.current = ctrl
    setStreaming(true)
    try {
      await streamSSE(path, { ...init, signal: ctrl.signal }, ({ event, data }) => {
        const ev = (
          data && typeof data === 'object' && 'type' in (data as object)
            ? data
            : { id: 0, type: event, data, execution_id: '', created_at: '' }
        ) as AgentEvent
        dispatch({ type: 'event', event: { ...ev, type: event } })
      })
    } catch (e) {
      if (!ctrl.signal.aborted) {
        dispatch({
          type: 'failed',
          error: { code: e instanceof ApiError ? e.code : 'error', message: errorMessage(e) },
        })
      }
    } finally {
      if (abort.current === ctrl) {
        abort.current = null
        setStreaming(false)
        // Let React apply the last events before the caller refetches.
        queueMicrotask(() => settled.current?.(runRef.current))
      }
    }
  }, [])

  /** Starts a new task. */
  const start = useCallback(
    (req: AgentChatRequest) => {
      dispatch({ type: 'reset', conversationId: req.conversation_id ?? null })
      return follow('/agent/chat/stream', { method: 'POST', body: req })
    },
    [follow],
  )

  /** Follows an existing execution (after an approval, a reload or a reconnect). */
  const attach = useCallback(
    (executionId: string, conversationId: string | null) => {
      const current = runRef.current
      let after = 0
      if (current.executionId === executionId) {
        after = current.lastEventId
      } else {
        dispatch({ type: 'reset', executionId, conversationId })
      }
      return follow(`/agent/executions/${executionId}/events`, { query: { after } })
    },
    [follow],
  )

  /** Stops listening; the execution continues on the server. */
  const detach = useCallback(() => {
    abort.current?.abort()
    abort.current = null
    setStreaming(false)
  }, [])

  const reset = useCallback(() => {
    detach()
    dispatch({ type: 'reset' })
  }, [detach])

  useEffect(() => () => abort.current?.abort(), [])

  return { run, streaming, start, attach, detach, reset }
}

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import type {
  AgentApproval,
  AgentConfig,
  AgentConversationDetail,
  AgentExecution,
  AgentMemory,
  AgentMessage,
} from '@/shared/api/types'
import { renderApp, signIn } from '@/test/render'
import { API, apiError, makeUser, server, sseResponse } from '@/test/server'
import { reduce } from './use-agent-run'

const CONV = 'c0000000-0000-4000-8000-000000000001'
const EXEC = 'e0000000-0000-4000-8000-000000000001'
const NOW = '2026-11-18T10:00:00Z'

const config: AgentConfig = {
  name: 'Ассистент',
  description: 'Тестовый агент',
  default_mode: 'auto',
  instructions: ['Будь вежлив'],
  limits: {
    max_iterations: 8,
    max_tool_calls: 16,
    max_identical_calls: 2,
    max_tool_errors: 4,
    execution_timeout_seconds: 300,
    max_tokens: 0,
    max_total_tokens: 120000,
    max_cost_usd: 0,
    max_context_tokens: 16000,
    tool_result_max_chars: 8000,
    max_recoveries: 2,
    approval_ttl_seconds: 3600,
    max_active_per_user: 2,
  },
  model: 'mock-1',
  provider: 'mock',
  rag_available: true,
  rag_default: false,
  memory_enabled: true,
  tools: [
    {
      id: 'local:echo',
      name: 'echo',
      description: 'Echo',
      source: 'local',
      permission: 'ai:use',
      policy: 'allow',
      timeout_ms: 30000,
      input_schema: {},
    },
    {
      id: 'builtin:memory_forget',
      name: 'memory_forget',
      description: 'Forget',
      source: 'builtin',
      permission: 'agent:use',
      policy: 'approve',
      timeout_ms: 15000,
      input_schema: {},
    },
  ],
}

function execution(over: Partial<AgentExecution> = {}): AgentExecution {
  return {
    id: EXEC,
    conversation_id: CONV,
    user_id: 'u1',
    status: 'COMPLETED',
    mode: 'direct',
    input: 'привет',
    options: { use_rag: false },
    current_step: '',
    plan: null,
    iteration: 1,
    tool_call_count: 0,
    finish_reason: 'stop',
    input_tokens: 10,
    output_tokens: 5,
    cost_usd: 0,
    model: 'mock-1',
    error_code: '',
    error: '',
    attempts: 1,
    cancel_requested: false,
    request_id: 'r1',
    duration_ms: 10,
    started_at: NOW,
    completed_at: NOW,
    created_at: NOW,
    updated_at: NOW,
    ...over,
  }
}

function message(
  role: AgentMessage['role'],
  content: string,
  over: Partial<AgentMessage> = {},
): AgentMessage {
  return {
    id: `${role}-${content}`,
    seq: 1,
    conversation_id: CONV,
    execution_id: EXEC,
    role,
    content,
    tool_calls: [],
    citations: [],
    created_at: NOW,
    ...over,
  }
}

const approval: AgentApproval = {
  id: 'a0000000-0000-4000-8000-000000000001',
  execution_id: EXEC,
  user_id: 'u1',
  tool_call_id: 'call-1',
  tool_name: 'delete_item',
  arguments: { id: '42' },
  args_hash: 'f'.repeat(64),
  reason: 'tool matches "*delete*" and needs the user\'s confirmation',
  status: 'pending',
  comment: '',
  created_at: NOW,
  decided_at: null,
  expires_at: '2026-11-18T11:00:00Z',
}

let seq = 0
function ev(type: string, data: unknown): [string, unknown] {
  seq++
  return [type, { id: type === 'delta' ? 0 : seq, execution_id: EXEC, type, data, created_at: NOW }]
}

function detail(over: Partial<AgentConversationDetail> = {}): AgentConversationDetail {
  return {
    conversation: {
      id: CONV,
      user_id: 'u1',
      title: 'привет',
      has_summary: false,
      created_at: NOW,
      updated_at: NOW,
    },
    messages: [],
    executions: [],
    approvals: [],
    ...over,
  }
}

function common(conv: () => AgentConversationDetail = () => detail()) {
  server.use(
    http.get(`${API}/agent/config`, () => HttpResponse.json(config)),
    http.get(`${API}/agent/conversations`, () =>
      HttpResponse.json({
        items: [conv().conversation],
        meta: { page: 1, per_page: 50, total: 1 },
      }),
    ),
    http.get(`${API}/agent/conversations/:id`, () => HttpResponse.json(conv())),
    http.get(`${API}/agent/approvals`, () =>
      HttpResponse.json({ items: [], meta: { page: 1, per_page: 20, total: 0 } }),
    ),
  )
}

async function ask(text: string) {
  await userEvent.type(await screen.findByLabelText('Задача для агента'), text)
  await userEvent.click(screen.getByRole('button', { name: 'Отправить' }))
}

describe('agent page', () => {
  beforeEach(() => {
    seq = 0
  })

  it('streams a task: plan, tool call, answer and status', async () => {
    signIn(makeUser(['agent:use', 'rag:read']))
    common()
    let body: Record<string, unknown> = {}
    server.use(
      http.post(`${API}/agent/chat/stream`, async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>
        return sseResponse([
          ev('status', {
            status: 'RUNNING',
            current_step: 'model',
            execution_id: EXEC,
            conversation_id: CONV,
          }),
          ev('plan', { goal: 'Ответить', steps: [{ title: 'Узнать время' }, { title: 'Ответить' }] }),
          ev(
            'message',
            message('assistant', '', {
              id: 'm1',
              tool_calls: [{ id: 'call-1', name: 'echo', arguments: { text: 'ping' } }],
            }),
          ),
          ev('tool_call', { id: 'call-1', name: 'echo', arguments: { text: 'ping' }, source: 'local' }),
          ev('tool_result', {
            id: 'call-1',
            name: 'echo',
            content: 'echo: ping',
            is_error: false,
            duration_ms: 4,
          }),
          ev('delta', { text: 'Готово: ' }),
          ev('message', message('assistant', 'Готово: echo: ping', { id: 'm2' })),
          ev('usage', { input_tokens: 20, output_tokens: 7, cost_usd: 0, model: 'mock-1' }),
          ev('status', { status: 'COMPLETED', current_step: '', execution_id: EXEC, conversation_id: CONV }),
          ev('done', { status: 'COMPLETED', finish_reason: 'stop' }),
        ])
      }),
    )
    renderApp('/agent')
    await userEvent.click(await screen.findByRole('switch', { name: 'Искать в документах (RAG)' }))
    await ask('Повтори ping')

    const list = await screen.findByRole('list', { name: 'Ход выполнения' })
    expect(await within(list).findByText('Готово: echo: ping')).toBeInTheDocument()
    expect(within(list).getByTestId('agent-plan')).toHaveTextContent('Узнать время')
    const tool = within(list).getByTestId('agent-tool-call')
    expect(tool).toHaveTextContent('echo')
    expect(tool).toHaveTextContent('4 мс')
    expect(tool).toHaveTextContent('echo: ping')
    expect(within(list).getByTestId('execution-status')).toHaveTextContent('Готово')
    expect(within(list).getByText(/mock-1 · 27 токенов/)).toBeInTheDocument()
    expect(body).toEqual({ message: 'Повтори ping', use_rag: true })
    expect(screen.getByLabelText('Задача для агента')).toHaveValue('')
  })

  it('asks for approval with the exact arguments and continues after it', async () => {
    signIn(makeUser(['agent:use']))
    let state = detail()
    common(() => state)
    let decision: Record<string, unknown> = {}
    server.use(
      http.post(`${API}/agent/chat/stream`, () => {
        state = detail({
          messages: [
            message('user', 'удали 42'),
            message('assistant', '', {
              id: 'm1',
              tool_calls: [{ id: 'call-1', name: 'delete_item', arguments: { id: '42' } }],
            }),
          ],
          executions: [execution({ status: 'WAITING_FOR_APPROVAL', current_step: 'approval:delete_item' })],
          approvals: [approval],
        })
        return sseResponse([
          ev('status', {
            status: 'RUNNING',
            current_step: 'model',
            execution_id: EXEC,
            conversation_id: CONV,
          }),
          ev('message', state.messages[1]),
          ev('tool_call', { id: 'call-1', name: 'delete_item', arguments: { id: '42' } }),
          ev('approval_required', approval),
          ev('status', {
            status: 'WAITING_FOR_APPROVAL',
            current_step: 'approval:delete_item',
            execution_id: EXEC,
          }),
          ev('paused', { status: 'WAITING_FOR_APPROVAL' }),
        ])
      }),
      http.post(`${API}/agent/approvals/:id/approve`, async ({ request }) => {
        decision = (await request.json()) as Record<string, unknown>
        state = detail({
          messages: [
            ...state.messages,
            message('tool', 'deleted', { id: 't1', tool_call_id: 'call-1', tool_name: 'delete_item' }),
            message('assistant', 'Удалено.', { id: 'm2' }),
          ],
          executions: [execution()],
        })
        return HttpResponse.json({ ...approval, status: 'approved' })
      }),
      http.get(`${API}/agent/executions/:id/events`, () =>
        sseResponse([
          ev('approval_resolved', { ...approval, status: 'approved' }),
          ev('tool_result', { id: 'call-1', name: 'delete_item', content: 'deleted', is_error: false }),
          ev('message', message('assistant', 'Удалено.', { id: 'm2' })),
          ev('done', { status: 'COMPLETED', finish_reason: 'stop' }),
        ]),
      ),
    )
    renderApp('/agent')
    await ask('удали 42')

    const card = await screen.findByRole('group', { name: 'Подтверждение действия delete_item' })
    expect(card).toHaveTextContent('"id": "42"')
    expect(screen.getByTestId('execution-status')).toHaveTextContent('Ждёт подтверждения')
    expect(screen.getByRole('button', { name: 'Отправить' })).toBeDisabled()

    await userEvent.type(within(card).getByLabelText('Комментарий для агента'), 'ок')
    await userEvent.click(within(card).getByRole('button', { name: 'Подтвердить' }))
    expect(await screen.findByText('Удалено.')).toBeInTheDocument()
    expect(decision).toEqual({ args_hash: approval.args_hash, comment: 'ок' })
    await waitFor(() =>
      expect(screen.queryByRole('group', { name: /Подтверждение действия/ })).not.toBeInTheDocument(),
    )
  })

  it('shows an error raised before the execution starts', async () => {
    signIn(makeUser(['agent:use']))
    common()
    server.use(
      http.post(`${API}/agent/chat/stream`, () =>
        apiError(503, 'ai_not_configured', 'AI provider "openai_compat" is not configured: set AI_API_KEY'),
      ),
    )
    renderApp('/agent')
    await ask('привет')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('set AI_API_KEY')
    expect(alert).toHaveTextContent('ai_not_configured')
  })

  it('reattaches to a running execution and cancels it', async () => {
    signIn(makeUser(['agent:use']))
    common(() =>
      detail({
        messages: [message('user', 'долгая задача')],
        executions: [execution({ status: 'RUNNING', current_step: 'tool:slow', completed_at: null })],
      }),
    )
    let cancelled = false
    let after: string | null = null
    server.use(
      http.get(`${API}/agent/executions/:id/events`, ({ request }) => {
        after = new URL(request.url).searchParams.get('after')
        return sseResponse(
          [ev('status', { status: 'WAITING_FOR_TOOL', current_step: 'tool:slow', execution_id: EXEC })],
          { hang: true },
        )
      }),
      http.post(`${API}/agent/executions/:id/cancel`, () => {
        cancelled = true
        return HttpResponse.json(execution({ status: 'CANCELLED' }))
      }),
    )
    renderApp(`/agent?c=${CONV}`)
    expect(await screen.findByText('Вызов инструмента slow', { exact: false })).toBeInTheDocument()
    expect(after).toBe('0')
    await userEvent.click(screen.getByRole('button', { name: 'Отменить' }))
    await waitFor(() => expect(cancelled).toBe(true))
  })

  it('retries a failed task with the same input', async () => {
    signIn(makeUser(['agent:use']))
    common(() =>
      detail({
        messages: [message('user', 'посчитай')],
        executions: [
          execution({
            status: 'FAILED',
            error_code: 'ai_provider_error',
            error: 'the AI provider failed',
            mode: 'planning',
            input: 'посчитай',
          }),
        ],
      }),
    )
    let body: Record<string, unknown> = {}
    server.use(
      http.post(`${API}/agent/chat/stream`, async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>
        return sseResponse([ev('done', { status: 'COMPLETED', finish_reason: 'stop' })])
      }),
    )
    renderApp(`/agent?c=${CONV}`)
    expect(await screen.findByText('the AI provider failed', { exact: false })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Повторить' }))
    await waitFor(() =>
      expect(body).toEqual({ message: 'посчитай', conversation_id: CONV, mode: 'planning', use_rag: false }),
    )
  })

  it('shows the configuration and lets the user manage memory', async () => {
    signIn(makeUser(['agent:use']))
    common()
    let items = [
      {
        id: 'mem-1',
        user_id: 'u1',
        kind: 'preference',
        content: 'Любит краткие ответы',
        source_execution_id: null,
        expires_at: null,
        created_at: NOW,
        updated_at: NOW,
      },
    ]
    server.use(
      http.get(`${API}/agent/memory`, () =>
        HttpResponse.json({ items, meta: { page: 1, per_page: 100, total: items.length } }),
      ),
      http.delete(`${API}/agent/memory/:id`, ({ params }) => {
        items = items.filter((m) => m.id !== params.id)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    renderApp('/agent')
    await userEvent.click(await screen.findByRole('button', { name: 'Настройки агента' }))
    const tools = await screen.findByRole('list', { name: 'Инструменты агента' })
    expect(within(tools).getByText('memory_forget').closest('li')).toHaveTextContent('нужно подтверждение')
    expect(within(tools).getByText('echo').closest('li')).not.toHaveTextContent('нужно подтверждение')

    await userEvent.click(screen.getByRole('button', { name: 'Память' }))
    expect(await screen.findByText('Любит краткие ответы')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Удалить запись: Любит краткие ответы' }))
    expect(await screen.findByText('Память пуста')).toBeInTheDocument()
  })

  it('approves and rejects agent-proposed memories', async () => {
    signIn(makeUser(['agent:use']))
    common()
    const proposed: AgentMemory = {
      id: 'mem-p',
      user_id: 'u1',
      kind: 'preference',
      content: 'Любит краткие ответы',
      source_execution_id: null,
      expires_at: null,
      origin: 'agent',
      status: 'pending',
      reviewed_at: null,
      created_at: NOW,
      updated_at: NOW,
    }
    const fact: AgentMemory = {
      ...proposed,
      id: 'mem-r',
      kind: 'fact',
      content: 'Работает над шаблоном',
    }
    let items: AgentMemory[] = [proposed, fact]
    const reviewed: string[] = []
    server.use(
      http.get(`${API}/agent/memory`, () =>
        HttpResponse.json({ items, meta: { page: 1, per_page: 100, total: items.length } }),
      ),
      http.post(`${API}/agent/memory/:id/:decision`, ({ params }) => {
        const approve = params.decision === 'approve'
        reviewed.push(`${params.id}:${params.decision}`)
        const target = items.find((m) => m.id === params.id)!
        const updated: AgentMemory = {
          ...target,
          status: approve ? 'active' : 'rejected',
          reviewed_at: NOW,
        }
        items = items.map((m) => (m.id === params.id ? updated : m))
        return HttpResponse.json(updated)
      }),
    )
    renderApp('/agent')
    await userEvent.click(await screen.findByRole('button', { name: 'Настройки агента' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Память' }))

    expect(await screen.findAllByText('ждёт подтверждения')).toHaveLength(2)
    await userEvent.click(
      screen.getByRole('button', { name: 'Подтвердить запись: Любит краткие ответы' }),
    )
    await waitFor(() => expect(screen.getAllByText('ждёт подтверждения')).toHaveLength(1))
    expect(screen.getByText('Любит краткие ответы')).toBeInTheDocument()

    await userEvent.click(
      screen.getByRole('button', { name: 'Отклонить запись: Работает над шаблоном' }),
    )
    expect(await screen.findByText('отклонено')).toBeInTheDocument()
    expect(screen.queryByText('ждёт подтверждения')).not.toBeInTheDocument()
    expect(reviewed).toEqual(['mem-p:approve', 'mem-r:reject'])
  })

  it('is hidden from users without agent:use', async () => {
    signIn(makeUser(['ai:use']))
    renderApp('/agent')
    expect(await screen.findByText('Доступ запрещён')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Агент' })).not.toBeInTheDocument()
  })
})

describe('live run reducer', () => {
  const base = reduce({} as never, { type: 'reset' })
  const e = (id: number, type: string, data: unknown) => ({
    type: 'event' as const,
    event: { id, execution_id: EXEC, type, data: data as Record<string, unknown>, created_at: NOW },
  })

  it('applies replayed events only once and resets the text on a finished turn', () => {
    let s = reduce(base, e(1, 'tool_result', { id: 'x', content: 'a', is_error: false }))
    s = reduce(s, e(0, 'delta', { text: 'hel' }))
    s = reduce(s, e(0, 'delta', { text: 'lo' }))
    expect(s.text).toBe('hello')
    s = reduce(s, e(2, 'message', message('assistant', 'hello', { id: 'm' })))
    s = reduce(s, e(2, 'message', message('assistant', 'hello', { id: 'm' })))
    expect(s.messages).toHaveLength(1)
    expect(s.text).toBe('')
    s = reduce(s, e(1, 'retry', {}))
    expect(s.retries).toBe(0)
    s = reduce(s, e(3, 'approval_required', approval))
    s = reduce(s, e(4, 'approval_resolved', approval))
    expect(s.approvals).toHaveLength(0)
    s = reduce(s, e(5, 'done', { status: 'CANCELLED', finish_reason: 'cancelled' }))
    expect(s.status).toBe('CANCELLED')
    expect(s.lastEventId).toBe(5)
  })
})

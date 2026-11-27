import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signIn } from '@/test/render'
import { API, apiError, makeUser, server, sseResponse } from '@/test/server'

const usage = {
  provider: 'mock',
  model: 'mock-1',
  embed_provider: 'mock',
  rag_enabled: true,
  requests_today: 0,
  input_tokens_today: 0,
  output_tokens_today: 0,
  cost_usd_today: 0,
  daily_token_limit: 1000,
  tokens_remaining: 1000,
}

function common() {
  server.use(
    http.get(`${API}/ai/usage`, () => HttpResponse.json(usage)),
    http.get(`${API}/ai/tools`, () => HttpResponse.json({ items: [] })),
  )
}

async function ask(text: string) {
  await userEvent.type(await screen.findByLabelText('Сообщение'), text)
  await userEvent.click(screen.getByRole('button', { name: 'Отправить' }))
}

describe('chat page', () => {
  it('streams the answer with tool calls, citations and usage', async () => {
    signIn(makeUser(['ai:use', 'rag:read']))
    common()
    let body: Record<string, unknown> = {}
    server.use(
      http.post(`${API}/ai/chat/stream`, async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>
        return sseResponse([
          [
            'citations',
            {
              items: [
                {
                  document_id: 'd1',
                  document_name: 'handbook.md',
                  chunk_id: 'c1',
                  chunk_index: 2,
                  snippet: 'Vacation is 28 days.',
                  score: 0.91,
                },
              ],
            },
          ],
          ['tool_call', { id: 't1', name: 'demo__time', arguments: { tz: 'UTC' } }],
          [
            'tool_result',
            { id: 't1', name: 'demo__time', content: '12:00 UTC', is_error: false, duration_ms: 7 },
          ],
          ['delta', { text: 'It is ' }],
          ['delta', { text: 'noon.' }],
          ['usage', { model: 'mock-1', input_tokens: 10, output_tokens: 5, cost_usd: 0 }],
          ['done', { finish_reason: 'stop' }],
        ])
      }),
    )
    renderApp('/chat')
    await userEvent.click(await screen.findByRole('switch', { name: 'Искать в документах (RAG)' }))
    await ask('What time is it?')

    const list = await screen.findByRole('list', { name: 'Сообщения' })
    expect(await within(list).findByText('It is noon.')).toBeInTheDocument()
    expect(within(list).getByText('What time is it?')).toBeInTheDocument()

    const tool = within(list).getByTestId('tool-call')
    expect(tool).toHaveTextContent('demo__time')
    expect(tool).toHaveTextContent('7 мс')
    expect(tool).toHaveTextContent('12:00 UTC')

    const citation = within(list).getByTestId('citation')
    expect(citation).toHaveTextContent('handbook.md')
    expect(citation).toHaveTextContent('91%')
    expect(citation).toHaveTextContent('Vacation is 28 days.')

    expect(await within(list).findByText(/mock-1 · 15 токенов/)).toBeInTheDocument()
    expect(body).toMatchObject({
      use_rag: true,
      use_tools: true,
      messages: [{ role: 'user', content: 'What time is it?' }],
    })
    expect(screen.getByLabelText('Сообщение')).toHaveValue('')
  })

  it('sends the whole history on the next turn', async () => {
    signIn(makeUser(['ai:use']))
    common()
    const bodies: { messages: unknown[] }[] = []
    server.use(
      http.post(`${API}/ai/chat/stream`, async ({ request }) => {
        bodies.push((await request.json()) as { messages: unknown[] })
        return sseResponse([
          ['delta', { text: `answer ${bodies.length}` }],
          ['done', { finish_reason: 'stop' }],
        ])
      }),
    )
    renderApp('/chat')
    await ask('first')
    await screen.findByText('answer 1')
    await ask('second')
    await screen.findByText('answer 2')
    expect(bodies[1].messages).toEqual([
      { role: 'user', content: 'first' },
      { role: 'assistant', content: 'answer 1' },
      { role: 'user', content: 'second' },
    ])
  })

  it('shows an error that arrives in the middle of the stream and keeps the partial text', async () => {
    signIn(makeUser(['ai:use']))
    common()
    server.use(
      http.post(`${API}/ai/chat/stream`, () =>
        sseResponse([
          ['delta', { text: 'Partial answer' }],
          ['error', { code: 'provider_error', message: 'upstream closed the connection' }],
          ['done', { finish_reason: 'error' }],
        ]),
      ),
    )
    renderApp('/chat')
    await ask('hello')
    expect(await screen.findByText('Partial answer')).toBeInTheDocument()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('upstream closed the connection')
    expect(alert).toHaveTextContent('provider_error')
    expect(screen.getByRole('button', { name: 'Отправить' })).toBeInTheDocument() // ready for the next message
  })

  it('explains a missing provider key instead of failing silently', async () => {
    signIn(makeUser(['ai:use']))
    common()
    server.use(
      http.post(`${API}/ai/chat/stream`, () =>
        apiError(503, 'ai_not_configured', 'AI provider "openai_compat" is not configured: set AI_API_KEY'),
      ),
    )
    renderApp('/chat')
    await ask('hello')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('set AI_API_KEY')
    expect(alert).toHaveTextContent('ai_not_configured')
  })

  it('stops a running stream', async () => {
    signIn(makeUser(['ai:use']))
    common()
    let aborted = false
    server.use(
      http.post(`${API}/ai/chat/stream`, ({ request }) => {
        request.signal.addEventListener('abort', () => (aborted = true))
        return sseResponse([['delta', { text: 'Thinking' }]], { hang: true })
      }),
    )
    renderApp('/chat')
    await ask('long question')
    expect(await screen.findByText('Thinking')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Стоп' }))
    expect(await screen.findByText(/Остановлено/)).toBeInTheDocument()
    expect(screen.getByText('Thinking')).toBeInTheDocument()
    await waitFor(() => expect(aborted).toBe(true))
    expect(screen.getByRole('button', { name: 'Отправить' })).toBeInTheDocument()
  })

  it('disables the RAG switch without rag:read', async () => {
    signIn(makeUser(['ai:use']))
    common()
    renderApp('/chat')
    expect(await screen.findByRole('switch', { name: 'Искать в документах (RAG)' })).toBeDisabled()
  })
})

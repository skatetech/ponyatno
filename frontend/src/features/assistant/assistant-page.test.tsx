import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signIn } from '@/test/render'
import { API, makeUser, server } from '@/test/server'
import type { AssistantStatus } from '@/shared/api/types'

const status: AssistantStatus = {
  telegram_linked: false,
  google_connected: false,
  google_email: '',
  work_calendar_id: '',
  family_calendar_id: '',
  stt_enabled: true,
}
function setup(permissions = ['assistant:read', 'assistant:write'], data = status) {
  signIn(makeUser(permissions))
  server.use(http.get(`${API}/assistant/status`, () => HttpResponse.json(data)))
}
describe('minimal assistant', () => {
  it('only shows Telegram and Google settings', async () => {
    setup()
    renderApp('/assistant')
    expect(await screen.findByRole('heading', { name: 'Telegram' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Подключить Google' })).toBeVisible()
    for (const text of [
      'Настроить IMAP',
      'Память агента',
      'Открыть списки',
      'Распознавание голоса (STT)',
      'Items',
      'MCP tools',
    ])
      expect(screen.queryByText(text)).not.toBeInTheDocument()
  })
  it('links Telegram and removes the linking form', async () => {
    setup()
    server.use(
      http.post(`${API}/assistant/link`, async ({ request }) => {
        expect(await request.json()).toEqual({ code: 'abc' })
        return HttpResponse.json({ ...status, telegram_linked: true })
      }),
    )
    renderApp('/assistant?code=abc')
    await userEvent.click(await screen.findByRole('button', { name: 'Подключить Telegram' }))
    await waitFor(() => expect(screen.queryByLabelText('Код привязки')).not.toBeInTheDocument())
    expect(screen.queryByRole('heading', { name: 'Telegram' })).not.toBeInTheDocument()
  })
  it('shows API errors and permits retry', async () => {
    setup()
    server.use(
      http.get(`${API}/assistant/status`, () =>
        HttpResponse.json(
          { error: { code: 'unavailable', message: 'Временно недоступно' } },
          { status: 503 },
        ),
      ),
    )
    renderApp('/assistant')
    expect(await screen.findByText('Временно недоступно')).toBeVisible()
    server.use(http.get(`${API}/assistant/status`, () => HttpResponse.json(status)))
    await userEvent.click(screen.getByRole('button', { name: 'Повторить' }))
    expect(await screen.findByRole('heading', { name: 'Google' })).toBeVisible()
  })
  it('shows linking and Google errors inline', async () => {
    setup()
    server.use(
      http.post(`${API}/assistant/link`, () =>
        HttpResponse.json({ error: { code: 'bad_request', message: 'Код истёк' } }, { status: 400 }),
      ),
      http.get(`${API}/assistant/google/auth-url`, () =>
        HttpResponse.json({ error: { code: 'unavailable', message: 'Google не настроен' } }, { status: 503 }),
      ),
    )
    renderApp('/assistant')
    await userEvent.type(await screen.findByLabelText('Код привязки'), 'abc')
    await userEvent.click(screen.getByRole('button', { name: 'Подключить Telegram' }))
    expect(await screen.findByText('Код истёк')).toBeVisible()
    await userEvent.click(screen.getByRole('button', { name: 'Подключить Google' }))
    expect(await screen.findByText('Google не настроен')).toBeVisible()
  })
  it('hides editing controls for read-only accounts', async () => {
    setup(['assistant:read'])
    renderApp('/assistant')
    await screen.findByRole('heading', { name: 'Google' })
    expect(screen.queryByRole('button', { name: /Подключить/ })).not.toBeInTheDocument()
  })
  it('does not fetch integrations without permission', async () => {
    signIn(makeUser([]))
    renderApp('/assistant')
    expect(await screen.findByText('Доступ ограничен')).toBeVisible()
  })
  it('shows connected email but does not expose calendar IDs', async () => {
    setup(undefined, {
      ...status,
      telegram_linked: true,
      google_connected: true,
      google_email: 'long-user@gmail.com',
      work_calendar_id: 'private-calendar-id',
      family_calendar_id: 'another-private-id',
    })
    renderApp('/assistant')
    expect(await screen.findByText('long-user@gmail.com')).toBeVisible()
    expect(screen.queryByRole('heading', { name: 'Telegram' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Выйти' })).not.toBeInTheDocument()
    expect(screen.queryByText('Ваш ассистент')).not.toBeInTheDocument()
    expect(screen.queryByText(/Всё начинается/)).not.toBeInTheDocument()
    expect(screen.queryByText(/private-calendar-id/)).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Подключить Google заново' })).toBeVisible()
  })
  it('preserves OAuth state through guest login', async () => {
    signIn(null)
    server.use(
      http.post(`${API}/auth/login`, () =>
        HttpResponse.json({
          access_token: 'token',
          token_type: 'Bearer',
          expires_in: 900,
          user: makeUser(['assistant:read', 'assistant:write']),
        }),
      ),
      http.get(`${API}/assistant/status`, () => HttpResponse.json(status)),
    )
    renderApp('/assistant?google_state=tg-test')
    await userEvent.type(await screen.findByLabelText('Email'), 'user@example.com')
    await userEvent.type(screen.getByLabelText('Пароль'), 'password123')
    await userEvent.click(screen.getByRole('button', { name: 'Войти' }))
    expect(await screen.findByRole('button', { name: 'Продолжить подключение' })).toBeVisible()
  })
})

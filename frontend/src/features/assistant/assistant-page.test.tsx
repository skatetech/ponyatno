import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signIn } from '@/test/render'
import { API, makeUser, server } from '@/test/server'
import type { AssistantStatus } from '@/shared/api/types'

const me = makeUser(['assistant:read', 'assistant:write'])

function status(over: Partial<AssistantStatus> = {}): AssistantStatus {
  return {
    telegram_linked: false,
    google_connected: false,
    google_email: '',
    work_calendar_id: '',
    family_calendar_id: '',
    stt_enabled: true,
    ...over,
  }
}

describe('assistant page', () => {
  it('shows integration status and linking controls', async () => {
    signIn(me)
    server.use(http.get(`${API}/assistant/status`, () => HttpResponse.json(status())))
    renderApp('/assistant')
    expect(await screen.findByText('Telegram')).toBeInTheDocument()
    expect(screen.getByText('Google (Календарь + Почта)')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Привязать/ })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Подключить Google/ })).toBeInTheDocument()
  })

  it('links Telegram with a code', async () => {
    signIn(me)
    let current = status()
    server.use(
      http.get(`${API}/assistant/status`, () => HttpResponse.json(current)),
      http.post(`${API}/assistant/link`, async ({ request }) => {
        const body = (await request.json()) as { code: string }
        if (body.code !== 'abc')
          return HttpResponse.json({ error: { code: 'bad_request', message: 'bad code' } }, { status: 400 })
        current = status({ telegram_linked: true })
        return HttpResponse.json(current)
      }),
    )
    renderApp('/assistant')
    await userEvent.type(await screen.findByLabelText('Код привязки из /start'), 'abc')
    await userEvent.click(screen.getByRole('button', { name: /Привязать/ }))
    expect(await screen.findByText('Telegram привязан')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('button', { name: /Привязать/ })).not.toBeInTheDocument())
  })

  it('shows connected Google account', async () => {
    signIn(me)
    server.use(
      http.get(`${API}/assistant/status`, () =>
        HttpResponse.json(
          status({
            google_connected: true,
            google_email: 'user@gmail.com',
            work_calendar_id: 'work',
            family_calendar_id: 'family',
          }),
        ),
      ),
    )
    renderApp('/assistant')
    expect(await screen.findByText('user@gmail.com')).toBeInTheDocument()
    expect(screen.getByText(/Рабочий календарь: work/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Подключить Google/ })).not.toBeInTheDocument()
  })
})

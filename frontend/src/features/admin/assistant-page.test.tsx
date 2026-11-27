import { screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { renderApp, signIn } from '@/test/render'
import { API, makeUser, server } from '@/test/server'

const admin = makeUser(['assistant:read:any'])

describe('assistant admin page', () => {
  it('shows stats and users', async () => {
    signIn(admin)
    server.use(
      http.get(`${API}/assistant/admin/stats`, () =>
        HttpResponse.json({
          users_total: 3,
          telegram_linked: 2,
          lists_total: 7,
          alarms_scheduled: 1,
          traces_total: 42,
          cost_usd_total: 0.1234,
        }),
      ),
      http.get(`${API}/assistant/admin/users`, () =>
        HttpResponse.json([
          {
            id: '00000000-0000-4000-8000-000000000001',
            email: 'tg-42@telegram.local',
            name: 'Alice',
            telegram_user_id: 42,
            chat_id: 42,
            list_count: 3,
            alarm_count: 1,
            created_at: '2026-01-01T00:00:00Z',
          },
        ]),
      ),
    )
    renderApp('/admin/assistant')
    expect(await screen.findByText('Alice')).toBeInTheDocument()
    expect(screen.getByText('tg-42@telegram.local')).toBeInTheDocument()
    expect(screen.getByText('LLM-вызовы')).toBeInTheDocument()
    expect(screen.getByText('0.1234')).toBeInTheDocument()
  })

  it('hides the page without assistant:read:any', async () => {
    signIn(makeUser(['assistant:read']))
    server.use(
      http.get(`${API}/assistant/admin/users`, () => HttpResponse.json([])),
      http.get(`${API}/assistant/admin/stats`, () => HttpResponse.json({})),
    )
    renderApp('/admin/assistant')
    await new Promise((r) => setTimeout(r, 50))
    expect(screen.queryByText('Ассистент — администрирование')).not.toBeInTheDocument()
  })
})

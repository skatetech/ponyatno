import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderWith } from '@/test/render'
import { API, server } from '@/test/server'
import { CalendarSelector } from './calendar-settings'

const calendars = {
  items: [
    {
      id: 'health',
      name: 'Здоровье',
      description: 'Врачи и обследования',
      primary: true,
      access_role: 'owner',
    },
    { id: 'sport', name: 'Спорт', description: 'Тренировки', primary: false, access_role: 'writer' },
    {
      id: 'projects',
      name: 'Проекты',
      description: 'Созвоны с клиентами',
      primary: false,
      access_role: 'owner',
    },
  ],
  selected: [],
}
it('adds any number of calendars with plus and saves their IDs', async () => {
  let saved: unknown
  server.use(
    http.get(`${API}/assistant/google/calendars`, () => HttpResponse.json(calendars)),
    http.put(`${API}/assistant/google/calendars`, async ({ request }) => {
      saved = await request.json()
      return HttpResponse.json({ ...calendars, selected: calendars.items })
    }),
  )
  renderWith(<CalendarSelector canWrite />)
  for (const [i, id] of ['health', 'sport', 'projects'].entries()) {
    await userEvent.click(await screen.findByRole('button', { name: '+ Добавить календарь' }))
    await userEvent.selectOptions(
      screen.getByRole('combobox', { name: `Календарь ${i + 1}` }),
      id,
    )
  }
  expect(screen.getAllByRole('combobox')).toHaveLength(3)
  await userEvent.click(screen.getByRole('button', { name: 'Сохранить календари' }))
  await waitFor(() => expect(saved).toEqual({ calendar_ids: ['health', 'sport', 'projects'] }))
})
it('supports one calendar, prevents duplicates and removes the last calendar', async () => {
  let saved: unknown
  server.use(
    http.get(`${API}/assistant/google/calendars`, () =>
      HttpResponse.json({ ...calendars, selected: [calendars.items[0]] }),
    ),
    http.put(`${API}/assistant/google/calendars`, async ({ request }) => {
      saved = await request.json()
      return HttpResponse.json(calendars)
    }),
  )
  renderWith(<CalendarSelector canWrite />)
  await userEvent.click(await screen.findByRole('button', { name: '+ Добавить календарь' }))
  const second = screen.getByRole('combobox', { name: 'Календарь 2' })
  expect(second.querySelector('option[value="health"]')).toBeDisabled()
  await userEvent.click(screen.getByRole('button', { name: 'Убрать календарь 2' }))
  await userEvent.click(screen.getByRole('button', { name: 'Убрать календарь 1' }))
  await userEvent.click(screen.getByRole('button', { name: 'Сохранить календари' }))
  await waitFor(() => expect(saved).toEqual({ calendar_ids: [] }))
})
it('explains reconnect when old Google consent cannot list calendars', async () => {
  server.use(
    http.get(`${API}/assistant/google/calendars`, () =>
      HttpResponse.json(
        { error: { code: 'google_calendar_reconnect', message: 'Подключите Google заново' } },
        { status: 503 },
      ),
    ),
  )
  renderWith(<CalendarSelector canWrite />)
  expect(await screen.findByRole('alert')).toHaveTextContent('Подключите Google заново')
})
it('does not allow modifying calendars with read-only application permissions', async () => {
  server.use(
    http.get(`${API}/assistant/google/calendars`, () =>
      HttpResponse.json({ ...calendars, selected: [calendars.items[0]] }),
    ),
  )
  renderWith(<CalendarSelector canWrite={false} />)
  expect(await screen.findByRole('combobox', { name: 'Календарь 1' })).toBeDisabled()
  expect(screen.queryByRole('button', { name: 'Сохранить календари' })).not.toBeInTheDocument()
})

import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderWith } from '@/test/render'
import { API, server } from '@/test/server'
import { CalendarSelector } from './calendar-settings'

const calendars = {
  items: [
    { id: 'one', name: 'Мой календарь', description: '', primary: true, access_role: 'owner' },
    { id: 'two', name: 'Общий календарь', description: '', primary: false, access_role: 'writer' },
  ],
  work_calendar_id: '',
  family_calendar_id: '',
}
it('requires distinct work and family calendars and saves both assignments', async () => {
  let saved: unknown
  server.use(
    http.get(`${API}/assistant/google/calendars`, () => HttpResponse.json(calendars)),
    http.put(`${API}/assistant/google/calendars`, async ({ request }) => {
      saved = await request.json()
      return HttpResponse.json({ ...calendars, ...(saved as object) })
    }),
  )
  renderWith(<CalendarSelector canWrite />)
  const work = await screen.findByLabelText('Рабочий календарь')
  expect(screen.queryByRole('button', { name: /Добавить календарь/ })).not.toBeInTheDocument()
  await userEvent.selectOptions(work, 'one')
  expect(screen.getByRole('button', { name: 'Сохранить календари' })).toBeDisabled()
  await userEvent.selectOptions(screen.getByLabelText('Семейный календарь'), 'one')
  expect(screen.getByRole('button', { name: 'Сохранить календари' })).toBeDisabled()
  expect(screen.getByRole('alert')).toHaveTextContent('должны различаться')
  await userEvent.selectOptions(screen.getByLabelText('Семейный календарь'), 'two')
  await userEvent.click(screen.getByRole('button', { name: 'Сохранить календари' }))
  await waitFor(() => expect(saved).toEqual({ work_calendar_id: 'one', family_calendar_id: 'two' }))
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
  server.use(http.get(`${API}/assistant/google/calendars`, () => HttpResponse.json(calendars)))
  renderWith(<CalendarSelector canWrite={false} />)
  expect(await screen.findByLabelText('Рабочий календарь')).toBeDisabled()
  expect(screen.getByLabelText('Семейный календарь')).toBeDisabled()
  expect(screen.queryByRole('button', { name: 'Сохранить календари' })).not.toBeInTheDocument()
})
it('explains that two writable calendars are needed', async () => {
  server.use(
    http.get(`${API}/assistant/google/calendars`, () =>
      HttpResponse.json({ ...calendars, items: calendars.items.slice(0, 1) }),
    ),
  )
  renderWith(<CalendarSelector canWrite />)
  expect(await screen.findByRole('alert')).toHaveTextContent('Нужно два календаря')
  expect(screen.getByRole('button', { name: 'Сохранить календари' })).toBeDisabled()
})

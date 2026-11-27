import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signIn } from '@/test/render'
import { API, apiError, makeUser, server } from '@/test/server'
import type { Item } from '@/shared/api/types'

const me = makeUser(['items:read', 'items:write'])
const OTHER = '22222222-2222-4222-8222-222222222222'

function item(n: number, over: Partial<Item> = {}): Item {
  return {
    id: `00000000-0000-4000-8000-00000000000${n}`,
    owner_id: me.id,
    title: `Item ${n}`,
    description: '',
    status: 'todo',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...over,
  }
}

/** A tiny in-memory backend for /items. */
function backend(initial: Item[]) {
  const db = [...initial]
  const queries: URLSearchParams[] = []
  server.use(
    http.get(`${API}/items`, ({ request }) => {
      const q = new URL(request.url).searchParams
      queries.push(q)
      const status = q.get('status')
      const items = db.filter((i) => !status || i.status === status)
      return HttpResponse.json({ items, meta: { page: 1, per_page: 10, total: items.length } })
    }),
    http.post(`${API}/items`, async ({ request }) => {
      const body = (await request.json()) as Partial<Item>
      const created = item(db.length + 1, body)
      db.unshift(created)
      return HttpResponse.json(created, { status: 201 })
    }),
    http.patch(`${API}/items/:id`, async ({ request, params }) => {
      const idx = db.findIndex((i) => i.id === params.id)
      db[idx] = { ...db[idx], ...((await request.json()) as Partial<Item>) }
      return HttpResponse.json(db[idx])
    }),
    http.delete(`${API}/items/:id`, ({ params }) => {
      db.splice(
        db.findIndex((i) => i.id === params.id),
        1,
      )
      return new HttpResponse(null, { status: 204 })
    }),
  )
  return { db, queries }
}

describe('items page (reference CRUD)', () => {
  it('lists items and creates a new one through the dialog', async () => {
    signIn(me)
    backend([item(1)])
    renderApp('/items')
    expect(await screen.findByText('Item 1')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Создать' }))
    const dialog = await screen.findByRole('dialog')
    // Client-side validation first.
    await userEvent.click(within(dialog).getByRole('button', { name: 'Создать' }))
    expect(await within(dialog).findByText('Введите название')).toBeInTheDocument()

    await userEvent.type(within(dialog).getByLabelText('Название'), 'Buy milk')
    await userEvent.selectOptions(within(dialog).getByLabelText('Статус'), 'in_progress')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Создать' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(await screen.findByText('Buy milk')).toBeInTheDocument() // list was refetched
    expect(within(screen.getByRole('table')).getByText('В работе')).toBeInTheDocument()
    expect(await screen.findByText('Запись создана')).toBeInTheDocument()
  })

  it('edits and deletes an item', async () => {
    signIn(me)
    const { db } = backend([item(1)])
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    renderApp('/items')

    await userEvent.click(await screen.findByRole('button', { name: 'Редактировать Item 1' }))
    const dialog = await screen.findByRole('dialog')
    const title = within(dialog).getByLabelText('Название')
    expect(title).toHaveValue('Item 1')
    await userEvent.clear(title)
    await userEvent.type(title, 'Renamed')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Сохранить' }))
    expect(await screen.findByText('Renamed')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Удалить Renamed' }))
    expect(await screen.findByText('Записей нет')).toBeInTheDocument()
    expect(db).toHaveLength(0)
  })

  it('sends filters to the API', async () => {
    signIn(me)
    const { queries } = backend([item(1), item(2, { status: 'done' })])
    renderApp('/items')
    await screen.findByText('Item 1')
    await userEvent.selectOptions(screen.getByLabelText('Статус'), 'done')
    await waitFor(() => expect(screen.queryByText('Item 1')).not.toBeInTheDocument())
    expect(screen.getByText('Item 2')).toBeInTheDocument()
    expect(queries.at(-1)?.get('status')).toBe('done')
    expect(queries.at(-1)?.get('scope')).toBe('mine')
  })

  it('hides write controls without items:write', async () => {
    signIn(makeUser(['items:read']))
    backend([item(1)])
    renderApp('/items')
    expect(await screen.findByText('Item 1')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Создать' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Редактировать/ })).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Чьи записи')).not.toBeInTheDocument()
  })

  it("shows row actions only for the user's own items unless they hold :any", async () => {
    signIn(makeUser(['items:read', 'items:write', 'items:read:any']))
    backend([item(1), item(2, { owner_id: OTHER, title: 'Foreign' })])
    renderApp('/items')
    expect(await screen.findByText('Foreign')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Редактировать Item 1' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Редактировать Foreign' })).not.toBeInTheDocument()
    expect(screen.getByLabelText('Чьи записи')).toBeInTheDocument()
  })

  it('shows an error state with retry, then recovers', async () => {
    signIn(me)
    let fail = true
    server.use(
      http.get(`${API}/items`, () =>
        fail
          ? apiError(503, 'overloaded', 'server is overloaded', undefined, { 'Retry-After': '1' })
          : HttpResponse.json({ items: [item(1)], meta: { page: 1, per_page: 10, total: 1 } }),
      ),
    )
    renderApp('/items')
    const alert = await screen.findByRole('alert', {}, { timeout: 4000 })
    expect(alert).toHaveTextContent('Сервис перегружен')
    fail = false
    await userEvent.click(within(alert).getByRole('button', { name: 'Повторить' }))
    expect(await screen.findByText('Item 1')).toBeInTheDocument()
  })

  it('shows the server validation message as a toast when a write is rejected', async () => {
    signIn(me)
    backend([])
    server.use(http.post(`${API}/items`, () => apiError(403, 'forbidden', 'missing permission: items:write')))
    renderApp('/items')
    await userEvent.click(await screen.findByRole('button', { name: 'Создать' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(within(dialog).getByLabelText('Название'), 'x')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Создать' }))
    expect(await screen.findByText(/Недостаточно прав: missing permission: items:write/)).toBeInTheDocument()
    expect(screen.getByRole('dialog')).toBeInTheDocument() // the form stays open
  })
})

import { screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { renderApp, renderWith, signIn } from '@/test/render'
import { API, makeUser, server } from '@/test/server'
import { Can } from './permissions'

const emptyPage = { items: [], meta: { page: 1, per_page: 10, total: 0 } }

describe('route guards', () => {
  it('sends guests from a protected route to the login page', async () => {
    signIn(null)
    renderApp('/items')
    expect(await screen.findByRole('button', { name: 'Войти' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Items' })).not.toBeInTheDocument()
  })

  it('keeps signed-in users away from guest-only pages', async () => {
    signIn(makeUser([]))
    server.use(http.get(`${API}/me/audit`, () => HttpResponse.json(emptyPage)))
    renderApp('/login')
    expect(await screen.findByRole('heading', { name: /Привет, Test User/ })).toBeInTheDocument()
  })

  it('shows 403 instead of a page the user has no permission for', async () => {
    signIn(makeUser(['items:read']))
    renderApp('/admin/users')
    expect(await screen.findByRole('heading', { name: 'Доступ запрещён' })).toBeInTheDocument()
    expect(screen.getByText('users:read')).toBeInTheDocument()
  })

  it('renders the page when the permission is present', async () => {
    signIn(makeUser(['items:read']))
    server.use(http.get(`${API}/items`, () => HttpResponse.json(emptyPage)))
    renderApp('/items')
    expect(await screen.findByRole('heading', { name: 'Items' })).toBeInTheDocument()
    expect(await screen.findByText('Записей нет')).toBeInTheDocument()
  })

  it('hides menu entries the user cannot open', async () => {
    signIn(makeUser(['items:read']))
    server.use(http.get(`${API}/me/audit`, () => HttpResponse.json(emptyPage)))
    renderApp('/dashboard')
    const nav = await screen.findByRole('navigation', { name: 'Основная навигация' })
    expect(nav).toHaveTextContent('Items')
    expect(nav).not.toHaveTextContent('Чат')
    expect(nav).not.toHaveTextContent('Администрирование')
  })

  it('shows a 404 page for unknown routes', async () => {
    signIn(makeUser([]))
    renderApp('/nope')
    expect(await screen.findByRole('heading', { name: 'Страница не найдена' })).toBeInTheDocument()
  })

  it('shows a banner instead of a blank screen when the API is down', async () => {
    signIn(null)
    server.use(http.get('http://localhost:8080/readyz', () => HttpResponse.error()))
    renderApp('/')
    expect(await screen.findByText(/API недоступен/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Регистрация' })).toBeInTheDocument()
  })
})

describe('<Can>', () => {
  it('renders children only with the permission', () => {
    signIn(makeUser(['items:write']))
    renderWith(
      <>
        <Can permission="items:write">
          <button>create</button>
        </Can>
        <Can permission="users:manage" fallback={<span>no access</span>}>
          <button>delete user</button>
        </Can>
      </>,
    )
    expect(screen.getByRole('button', { name: 'create' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'delete user' })).not.toBeInTheDocument()
    expect(screen.getByText('no access')).toBeInTheDocument()
  })

  it('renders nothing for guests', () => {
    signIn(null)
    renderWith(
      <Can permission="items:write">
        <button>create</button>
      </Can>,
    )
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })
})

import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signIn } from '@/test/render'
import { API, apiError, makeUser, server, tokenResponse } from '@/test/server'
import { useAuthStore } from './store'

const emptyPage = { items: [], meta: { page: 1, per_page: 10, total: 0 } }

describe('login form', () => {
  it('validates on the client before calling the API', async () => {
    signIn(null)
    renderApp('/login')
    await userEvent.click(await screen.findByRole('button', { name: 'Войти' }))
    expect(await screen.findByText('Введите email')).toBeInTheDocument()
    expect(screen.getByText('Введите пароль')).toBeInTheDocument()
    await userEvent.type(screen.getByLabelText('Email'), 'not-an-email')
    await userEvent.click(screen.getByRole('button', { name: 'Войти' }))
    expect(await screen.findByText('Некорректный email')).toBeInTheDocument()
  })

  it('shows a clear message for wrong credentials and keeps the user on the page', async () => {
    signIn(null)
    server.use(
      http.post(`${API}/auth/login`, () => apiError(401, 'invalid_credentials', 'invalid email or password')),
    )
    renderApp('/login')
    await userEvent.type(await screen.findByLabelText('Email'), 'user@local.dev')
    await userEvent.type(screen.getByLabelText('Пароль'), 'wrong-password')
    await userEvent.click(screen.getByRole('button', { name: 'Войти' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Неверный email или пароль')
    expect(useAuthStore.getState().status).toBe('guest')
  })

  it('shows the retry delay when login is rate limited', async () => {
    signIn(null)
    server.use(
      http.post(`${API}/auth/login`, () =>
        apiError(429, 'too_many_attempts', 'too many failed attempts', undefined, { 'Retry-After': '8' }),
      ),
    )
    renderApp('/login')
    await userEvent.type(await screen.findByLabelText('Email'), 'user@local.dev')
    await userEvent.type(screen.getByLabelText('Пароль'), 'whatever')
    await userEvent.click(screen.getByRole('button', { name: 'Войти' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Повторите через 8 с')
  })

  it('signs in, keeps the token in memory only and opens the dashboard', async () => {
    signIn(null)
    let sent: unknown
    server.use(
      http.post(`${API}/auth/login`, async ({ request }) => {
        sent = await request.json()
        return HttpResponse.json(tokenResponse(makeUser(['items:read']), 'secret-token'))
      }),
      http.get(`${API}/me/audit`, () => HttpResponse.json(emptyPage)),
    )
    renderApp('/login')
    await userEvent.type(await screen.findByLabelText('Email'), 'user@local.dev')
    await userEvent.type(screen.getByLabelText('Пароль'), 'user12345')
    await userEvent.click(screen.getByRole('button', { name: 'Войти' }))
    expect(await screen.findByRole('heading', { name: /Привет, Test User/ })).toBeInTheDocument()
    expect(sent).toEqual({ email: 'user@local.dev', password: 'user12345' })
    expect(useAuthStore.getState().accessToken).toBe('secret-token')
    expect(JSON.stringify({ ...localStorage })).not.toContain('secret-token')
    expect(JSON.stringify({ ...sessionStorage })).not.toContain('secret-token')
  })

  it('returns to the page the guest originally asked for', async () => {
    signIn(null)
    server.use(
      http.post(`${API}/auth/login`, () => HttpResponse.json(tokenResponse(makeUser(['items:read'])))),
      http.get(`${API}/items`, () => HttpResponse.json(emptyPage)),
    )
    renderApp('/items')
    await userEvent.type(await screen.findByLabelText('Email'), 'user@local.dev')
    await userEvent.type(screen.getByLabelText('Пароль'), 'user12345')
    await userEvent.click(screen.getByRole('button', { name: 'Войти' }))
    expect(await screen.findByRole('heading', { name: 'Items' })).toBeInTheDocument()
  })
})

describe('register form', () => {
  it('validates the password length', async () => {
    signIn(null)
    renderApp('/register')
    await userEvent.type(await screen.findByLabelText('Email'), 'new@example.com')
    await userEvent.type(screen.getByLabelText('Пароль'), 'short')
    await userEvent.click(screen.getByRole('button', { name: 'Создать аккаунт' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Минимум 8 символов')
  })

  it('maps server validation errors to fields', async () => {
    signIn(null)
    server.use(
      http.post(`${API}/auth/register`, () =>
        apiError(422, 'validation_failed', 'validation failed', { email: 'must be a valid email address' }),
      ),
    )
    renderApp('/register')
    await userEvent.type(await screen.findByLabelText('Email'), 'weird@example.com')
    await userEvent.type(screen.getByLabelText('Пароль'), 'long-enough-1')
    await userEvent.click(screen.getByRole('button', { name: 'Создать аккаунт' }))
    expect(await screen.findByText('must be a valid email address')).toBeInTheDocument()
  })

  it('reports a taken email', async () => {
    signIn(null)
    server.use(
      http.post(`${API}/auth/register`, () =>
        apiError(409, 'email_taken', 'a user with this email already exists'),
      ),
    )
    renderApp('/register')
    await userEvent.type(await screen.findByLabelText('Email'), 'user@local.dev')
    await userEvent.type(screen.getByLabelText('Пароль'), 'long-enough-1')
    await userEvent.click(screen.getByRole('button', { name: 'Создать аккаунт' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('уже существует')
  })

  it('registers and signs the user in', async () => {
    signIn(null)
    server.use(
      http.post(`${API}/auth/register`, () =>
        HttpResponse.json(tokenResponse(makeUser([])), { status: 201 }),
      ),
      http.get(`${API}/me/audit`, () => HttpResponse.json(emptyPage)),
    )
    renderApp('/register')
    await userEvent.type(await screen.findByLabelText('Имя'), 'Test User')
    await userEvent.type(screen.getByLabelText('Email'), 'new@example.com')
    await userEvent.type(screen.getByLabelText('Пароль'), 'long-enough-1')
    await userEvent.click(screen.getByRole('button', { name: 'Создать аккаунт' }))
    await waitFor(() => expect(useAuthStore.getState().status).toBe('authenticated'))
    expect(await screen.findByRole('heading', { name: /Привет, Test User/ })).toBeInTheDocument()
  })
})

describe('logout', () => {
  it('clears the session and returns to the login page', async () => {
    signIn(makeUser([]))
    let called = false
    server.use(
      http.get(`${API}/me/audit`, () => HttpResponse.json(emptyPage)),
      http.post(`${API}/auth/logout`, () => {
        called = true
        return new HttpResponse(null, { status: 204 })
      }),
    )
    renderApp('/dashboard')
    await userEvent.click(await screen.findByRole('button', { name: 'Выйти' }))
    expect(await screen.findByRole('button', { name: 'Войти' })).toBeInTheDocument()
    expect(called).toBe(true)
    expect(useAuthStore.getState()).toMatchObject({ status: 'guest', accessToken: null })
  })
})

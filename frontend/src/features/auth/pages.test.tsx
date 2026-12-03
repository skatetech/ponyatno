import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { API, apiError, server } from '@/test/server'
import { renderApp, signIn } from '@/test/render'

it.each([
  ['invalid_credentials', 'Неверный email или пароль'],
  ['email_taken', 'Пользователь с таким email уже существует'],
  ['validation_failed', 'Проверьте данные: корректный email, имя до 100 символов и пароль от 8 до 128 байт.'],
])('explains %s in Russian', async (code, message) => {
  signIn(null)
  server.use(http.post(`${API}/auth/login`, () => apiError(400, code, 'English backend error')))
  renderApp('/login')
  await userEvent.type(screen.getByLabelText('Email'), 'user@example.com')
  await userEvent.type(screen.getByLabelText('Пароль'), 'password123')
  await userEvent.click(screen.getByRole('button', { name: 'Войти' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(message)
})

import { useState, type FormEvent } from 'react'
import { Link, useLocation } from 'react-router'
import { ApiError, errorMessage } from '@/shared/api/client'
import { useLogin, useRegister } from './api'

export function AuthPage({ register = false }: { register?: boolean }) {
  const location = useLocation()
  const login = useLogin()
  const signup = useRegister()
  const [error, setError] = useState('')
  const mutation = register ? signup : login
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    const credentials = { email: String(data.get('email')), password: String(data.get('password')) }
    setError('')
    try {
      if (register) await signup.mutateAsync({ ...credentials, name: String(data.get('name')) })
      else await login.mutateAsync(credentials)
    } catch (err) {
      const messages: Record<string, string> = {
        invalid_credentials: 'Неверный email или пароль',
        email_taken: 'Пользователь с таким email уже существует',
        validation_failed:
          'Проверьте данные: корректный email, имя до 100 символов и пароль от 8 до 128 байт.',
      }
      setError(err instanceof ApiError ? (messages[err.code] ?? errorMessage(err)) : errorMessage(err))
    }
  }
  return (
    <section className="card auth-card">
      <span className="eyebrow">Личный кабинет</span>
      <h1>{register ? 'Создать аккаунт' : 'Добро пожаловать'}</h1>
      <p>Подключите Telegram и Google для работы с почтой и календарём.</p>
      <form onSubmit={submit} className="stack">
        {register && (
          <label>
            Имя
            <input name="name" autoComplete="name" maxLength={100} />
          </label>
        )}
        <label>
          Email
          <input name="email" type="email" autoComplete="email" required />
        </label>
        <label>
          Пароль
          <input
            name="password"
            type="password"
            autoComplete={register ? 'new-password' : 'current-password'}
            minLength={register ? 8 : undefined}
            maxLength={128}
            required
          />
        </label>
        {error && (
          <p role="alert" className="error">
            {error}
          </p>
        )}
        <button disabled={mutation.isPending}>
          {mutation.isPending ? 'Подождите…' : register ? 'Создать аккаунт' : 'Войти'}
        </button>
      </form>
      <p className="auth-footer">
        {register ? 'Уже есть аккаунт? ' : 'Нет аккаунта? '}
        <Link state={location.state} to={register ? '/login' : '/register'}>
          {register ? 'Войти' : 'Зарегистрироваться'}
        </Link>
      </p>
    </section>
  )
}

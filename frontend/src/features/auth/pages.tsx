import { zodResolver } from '@hookform/resolvers/zod'
import { useForm, type UseFormSetError } from 'react-hook-form'
import { Link } from 'react-router'
import { z } from 'zod'
import { ApiError, errorMessage } from '@/shared/api/client'
import { brand } from '@/shared/config/brand'
import { Button } from '@/shared/ui/button'
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/shared/ui/card'
import { Input } from '@/shared/ui/input'
import { Field } from '@/shared/ui/label'
import { Spinner } from '@/shared/ui/states'
import { useLogin, useRegister } from './api'
import { TelegramLoginButton } from './telegram-login'

const loginSchema = z.object({
  email: z.string().min(1, 'Введите email').email('Некорректный email'),
  password: z.string().min(1, 'Введите пароль'),
})
type LoginForm = z.infer<typeof loginSchema>

const registerSchema = z.object({
  name: z.string().max(100, 'Не длиннее 100 символов'),
  email: z.string().min(1, 'Введите email').email('Некорректный email'),
  password: z.string().min(8, 'Минимум 8 символов').max(128, 'Не длиннее 128 символов'),
})
type RegisterForm = z.infer<typeof registerSchema>

/** Maps a server error to field errors (422) or a form-level message. */
function applyServerError<T extends Record<string, unknown>>(err: unknown, setError: UseFormSetError<T>) {
  if (err instanceof ApiError && Object.keys(err.fields).length > 0) {
    for (const [field, message] of Object.entries(err.fields)) {
      setError(field as Parameters<typeof setError>[0], { message })
    }
    return
  }
  const text =
    err instanceof ApiError && err.code === 'invalid_credentials'
      ? 'Неверный email или пароль'
      : err instanceof ApiError && err.code === 'email_taken'
        ? 'Пользователь с таким email уже существует'
        : errorMessage(err)
  setError('root', { message: text })
}

function AuthShell({
  title,
  description,
  children,
  footer,
}: {
  title: string
  description: string
  children: React.ReactNode
  footer: React.ReactNode
}) {
  const Logo = brand.logo
  return (
    <div className="flex min-h-screen flex-col items-center justify-center gap-6 bg-muted/40 p-4">
      <Link to="/" className="flex items-center gap-2 text-lg font-semibold">
        <Logo className="size-6 text-primary" /> {brand.name}
      </Link>
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle className="text-xl">{title}</CardTitle>
          <CardDescription>{description}</CardDescription>
        </CardHeader>
        <CardContent>{children}</CardContent>
        <CardFooter className="justify-center text-sm text-muted-foreground">{footer}</CardFooter>
      </Card>
    </div>
  )
}

export function LoginPage() {
  const login = useLogin()
  const { register, handleSubmit, setError, formState } = useForm<LoginForm>({
    resolver: zodResolver(loginSchema),
    defaultValues: { email: '', password: '' },
  })
  const onSubmit = handleSubmit((values) =>
    login.mutateAsync(values).catch((e) => applyServerError(e, setError)),
  )
  return (
    <AuthShell
      title="Вход"
      description="Войдите, чтобы продолжить"
      footer={
        <span>
          Нет аккаунта?{' '}
          <Link to="/register" className="text-primary hover:underline">
            Зарегистрироваться
          </Link>
        </span>
      }
    >
      <form onSubmit={onSubmit} noValidate className="grid gap-4">
        <Field label="Email" htmlFor="email" error={formState.errors.email?.message}>
          <Input
            id="email"
            type="email"
            autoComplete="email"
            aria-invalid={!!formState.errors.email}
            {...register('email')}
          />
        </Field>
        <Field label="Пароль" htmlFor="password" error={formState.errors.password?.message}>
          <Input
            id="password"
            type="password"
            autoComplete="current-password"
            aria-invalid={!!formState.errors.password}
            {...register('password')}
          />
        </Field>
        {formState.errors.root && (
          <p role="alert" className="rounded-md bg-destructive/10 px-3 py-2 text-sm text-destructive">
            {formState.errors.root.message}
          </p>
        )}
        <Button type="submit" disabled={formState.isSubmitting}>
          {formState.isSubmitting && <Spinner />} Войти
        </Button>
      </form>
      <div className="mt-4 grid gap-2">
        <p className="text-center text-xs text-muted-foreground">или войдите через Telegram</p>
        <TelegramLoginButton />
      </div>
    </AuthShell>
  )
}

export function RegisterPage() {
  const signUp = useRegister()
  const { register, handleSubmit, setError, formState } = useForm<RegisterForm>({
    resolver: zodResolver(registerSchema),
    defaultValues: { name: '', email: '', password: '' },
  })
  const onSubmit = handleSubmit((values) =>
    signUp.mutateAsync(values).catch((e) => applyServerError(e, setError)),
  )
  return (
    <AuthShell
      title="Регистрация"
      description="Создайте аккаунт за минуту"
      footer={
        <span>
          Уже есть аккаунт?{' '}
          <Link to="/login" className="text-primary hover:underline">
            Войти
          </Link>
        </span>
      }
    >
      <form onSubmit={onSubmit} noValidate className="grid gap-4">
        <Field label="Имя" htmlFor="name" error={formState.errors.name?.message}>
          <Input id="name" autoComplete="name" {...register('name')} />
        </Field>
        <Field label="Email" htmlFor="email" error={formState.errors.email?.message}>
          <Input
            id="email"
            type="email"
            autoComplete="email"
            aria-invalid={!!formState.errors.email}
            {...register('email')}
          />
        </Field>
        <Field
          label="Пароль"
          htmlFor="password"
          error={formState.errors.password?.message}
          hint="Минимум 8 символов"
        >
          <Input
            id="password"
            type="password"
            autoComplete="new-password"
            aria-invalid={!!formState.errors.password}
            {...register('password')}
          />
        </Field>
        {formState.errors.root && (
          <p role="alert" className="rounded-md bg-destructive/10 px-3 py-2 text-sm text-destructive">
            {formState.errors.root.message}
          </p>
        )}
        <Button type="submit" disabled={formState.isSubmitting}>
          {formState.isSubmitting && <Spinner />} Создать аккаунт
        </Button>
      </form>
    </AuthShell>
  )
}

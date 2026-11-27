import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation } from '@tanstack/react-query'
import { useForm } from 'react-hook-form'
import { useNavigate } from 'react-router'
import { toast } from 'sonner'
import { z } from 'zod'
import { useLogout } from '@/features/auth/api'
import { useAuthStore } from '@/features/auth/store'
import { api, ApiError } from '@/shared/api/client'
import type { User } from '@/shared/api/types'
import { Badge } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/shared/ui/card'
import { Input } from '@/shared/ui/input'
import { Field } from '@/shared/ui/label'
import { PageHeader } from '@/shared/ui/states'

const nameSchema = z.object({ name: z.string().trim().max(100, 'Не длиннее 100 символов') })
const passwordSchema = z.object({
  current_password: z.string().min(1, 'Введите текущий пароль'),
  new_password: z.string().min(8, 'Минимум 8 символов').max(128, 'Не длиннее 128 символов'),
})

function NameForm() {
  const user = useAuthStore((s) => s.user)!
  const form = useForm({ resolver: zodResolver(nameSchema), defaultValues: { name: user.name } })
  const save = useMutation({
    mutationFn: (body: { name: string }) => api<User>('/me', { method: 'PATCH', body }),
    onSuccess: (u) => {
      useAuthStore.getState().setUser({ ...user, name: u.name })
      toast.success('Профиль сохранён')
    },
  })
  return (
    <form onSubmit={form.handleSubmit((v) => save.mutate(v))} className="grid max-w-sm gap-4">
      <Field label="Email" htmlFor="profile-email">
        <Input id="profile-email" value={user.email} disabled readOnly />
      </Field>
      <Field label="Имя" htmlFor="profile-name" error={form.formState.errors.name?.message}>
        <Input id="profile-name" {...form.register('name')} />
      </Field>
      <Button type="submit" className="w-fit" disabled={save.isPending}>
        Сохранить
      </Button>
    </form>
  )
}

function PasswordForm() {
  const navigate = useNavigate()
  const form = useForm({
    resolver: zodResolver(passwordSchema),
    defaultValues: { current_password: '', new_password: '' },
  })
  const change = useMutation({
    mutationFn: (body: z.infer<typeof passwordSchema>) => api('/me/password', { method: 'POST', body }),
    meta: { silent: true },
    onSuccess: () => {
      // The server revoked every session, including this one.
      toast.success('Пароль изменён. Войдите заново.')
      useAuthStore.getState().clear()
      navigate('/login')
    },
    onError: (err) => {
      if (err instanceof ApiError && Object.keys(err.fields).length > 0) {
        for (const [field, message] of Object.entries(err.fields)) {
          form.setError(field as 'current_password' | 'new_password', {
            message: field === 'current_password' ? 'Неверный текущий пароль' : message,
          })
        }
      } else {
        form.setError('root', { message: err.message })
      }
    },
  })
  const { errors } = form.formState
  return (
    <form onSubmit={form.handleSubmit((v) => change.mutate(v))} className="grid max-w-sm gap-4">
      <Field label="Текущий пароль" htmlFor="current_password" error={errors.current_password?.message}>
        <Input
          id="current_password"
          type="password"
          autoComplete="current-password"
          {...form.register('current_password')}
        />
      </Field>
      <Field
        label="Новый пароль"
        htmlFor="new_password"
        error={errors.new_password?.message}
        hint="Минимум 8 символов"
      >
        <Input
          id="new_password"
          type="password"
          autoComplete="new-password"
          {...form.register('new_password')}
        />
      </Field>
      {errors.root && (
        <p role="alert" className="text-sm text-destructive">
          {errors.root.message}
        </p>
      )}
      <Button type="submit" className="w-fit" disabled={change.isPending}>
        Изменить пароль
      </Button>
    </form>
  )
}

export default function ProfilePage() {
  const user = useAuthStore((s) => s.user)!
  const logout = useLogout()
  const navigate = useNavigate()
  return (
    <>
      <PageHeader title="Профиль" description="Данные аккаунта, права и сессии" />
      <div className="grid gap-4">
        <Card>
          <CardHeader>
            <CardTitle>Основное</CardTitle>
          </CardHeader>
          <CardContent>
            <NameForm />
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>Роли и права</CardTitle>
            <CardDescription>Что вам разрешено делать в системе</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-3">
            <div className="flex flex-wrap gap-1.5">
              {user.roles.map((r) => (
                <Badge key={r}>{r}</Badge>
              ))}
            </div>
            <div className="flex flex-wrap gap-1.5" aria-label="Мои права">
              {user.permissions.map((p) => (
                <Badge key={p} variant="secondary" className="font-mono">
                  {p}
                </Badge>
              ))}
            </div>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>Пароль</CardTitle>
            <CardDescription>После смены пароля все сессии завершаются</CardDescription>
          </CardHeader>
          <CardContent>
            <PasswordForm />
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>Сессии</CardTitle>
            <CardDescription>Завершить все сессии на всех устройствах</CardDescription>
          </CardHeader>
          <CardContent>
            <Button
              variant="outline"
              disabled={logout.isPending}
              onClick={() => logout.mutate(true, { onSettled: () => navigate('/login') })}
            >
              Выйти везде
            </Button>
          </CardContent>
        </Card>
      </div>
    </>
  )
}

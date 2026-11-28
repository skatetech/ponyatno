import { ShieldAlert } from 'lucide-react'
import { Link, Navigate, Outlet, useLocation } from 'react-router'
import { isMiniAppPath } from '@/shared/api/client'
import { Button } from '@/shared/ui/button'
import { FullPageLoader } from '@/shared/ui/states'
import { useCan } from './permissions'
import { useAuthStore } from './store'

/** Protected routes: guests go to /login and come back after signing in. */
export function RequireAuth() {
  const status = useAuthStore((s) => s.status)
  const location = useLocation()
  if (status === 'loading') return <FullPageLoader />
  if (status === 'guest' && isMiniAppPath())
    return (
      <p role="alert" className="p-6">
        Не удалось подтвердить вход через Telegram. Закройте приложение и снова нажмите «Настройки» в личном
        чате с ботом.
      </p>
    )
  if (status === 'guest')
    return <Navigate to="/login" replace state={{ from: location.pathname + location.search }} />
  return <Outlet />
}

/** Guest-only routes (login, register): signed-in users go to the app. */
export function GuestOnly() {
  const status = useAuthStore((s) => s.status)
  const location = useLocation()
  if (status === 'loading') return <FullPageLoader />
  if (status === 'authenticated') {
    const from = (location.state as { from?: string } | null)?.from
    return <Navigate to={from ?? '/dashboard'} replace />
  }
  return <Outlet />
}

export function Forbidden({ permission }: { permission?: string }) {
  return (
    <div role="alert" className="flex flex-col items-center justify-center gap-3 py-24 text-center">
      <ShieldAlert className="size-10 text-destructive" aria-hidden />
      <h1 className="text-xl font-semibold">Доступ запрещён</h1>
      <p className="max-w-sm text-sm text-muted-foreground">
        У вашей роли нет нужного права
        {permission ? (
          <>
            {' '}
            (<code>{permission}</code>)
          </>
        ) : null}
        . Обратитесь к администратору.
      </p>
      <Button asChild variant="outline">
        <Link to="/dashboard">На главную</Link>
      </Button>
    </div>
  )
}

/** Permission guard for routes: shows a 403 screen instead of the page. */
export function RequirePermission({ permission }: { permission: string }) {
  return useCan(permission) ? <Outlet /> : <Forbidden permission={permission} />
}

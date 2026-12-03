import { Navigate, Route, Routes, useLocation } from 'react-router'
import { useAuthStore } from '@/features/auth/store'
import { AuthPage } from '@/features/auth/pages'
import AssistantPage from '@/features/assistant/assistant-page'
import { isMiniAppPath } from '@/shared/api/client'

export function AppRoutes() {
  const status = useAuthStore((s) => s.status)
  const user = useAuthStore((s) => s.user)
  const location = useLocation()
  const from = (location.state as { from?: string } | null)?.from
  const destination = from?.startsWith('/assistant') ? from : '/assistant'
  return (
    <div className="app">
      <header className="topbar">
        <div className="topbar-inner">
          <span className="brand">
            <span className="brand-mark">п</span>Понятно
          </span>
        </div>
      </header>
      <main className="shell">
        {status === 'loading' ? (
          <p role="status">Проверяем вход…</p>
        ) : status === 'guest' && isMiniAppPath() ? (
          <section className="card" role="alert">
            <h1>Откройте настройки из Telegram</h1>
            <p>
              Не удалось подтвердить вход. Закройте приложение и снова откройте «Настройки» в личном чате с
              ботом.
            </p>
          </section>
        ) : (
          <Routes>
            <Route
              path="/login"
              element={status === 'authenticated' ? <Navigate to={destination} replace /> : <AuthPage />}
            />
            <Route
              path="/register"
              element={
                status === 'authenticated' ? <Navigate to={destination} replace /> : <AuthPage register />
              }
            />
            <Route
              path="/assistant"
              element={
                status === 'guest' ? (
                  <Navigate to="/login" replace state={{ from: location.pathname + location.search }} />
                ) : user?.permissions.includes('assistant:read') ? (
                  <AssistantPage />
                ) : (
                  <section className="card" role="alert">
                    <h1>Доступ ограничен</h1>
                    <p>Для настроек ассистента требуется разрешение администратора.</p>
                  </section>
                )
              }
            />
            <Route
              path="*"
              element={<Navigate to={{ pathname: '/assistant', search: location.search }} replace />}
            />
          </Routes>
        )}
      </main>
      <footer className="footer">Почта и календарь — в вашем Telegram</footer>
    </div>
  )
}

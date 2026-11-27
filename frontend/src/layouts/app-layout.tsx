import {
  Bot,
  FileText,
  LayoutDashboard,
  ListChecks,
  LogOut,
  Menu,
  Moon,
  Plug,
  ScrollText,
  ShieldCheck,
  Sparkles,
  SquareCheckBig,
  Sun,
  User,
  Users,
  X,
  type LucideIcon,
} from 'lucide-react'
import { Suspense, useState, type ReactNode } from 'react'
import { Link, NavLink, Outlet, useNavigate } from 'react-router'
import { ErrorBoundary } from '@/app/error-boundary'
import { useLogout } from '@/features/auth/api'
import { useAuthStore } from '@/features/auth/store'
import { brand } from '@/shared/config/brand'
import { useTheme } from '@/shared/hooks/use-theme'
import { cn } from '@/shared/lib/utils'
import { Button } from '@/shared/ui/button'
import { ApiBanner } from './api-banner'

type NavItem = { to: string; label: string; icon: LucideIcon; permission?: string }

// The menu shows only what the user's permissions allow; routes are guarded separately.
const mainNav: NavItem[] = [
  { to: '/dashboard', label: 'Обзор', icon: LayoutDashboard },
  { to: '/items', label: 'Items', icon: SquareCheckBig, permission: 'items:read' },
  { to: '/assistant', label: 'Ассистент', icon: Bot, permission: 'assistant:read' },
  { to: '/agent', label: 'Агент', icon: Sparkles, permission: 'agent:use' },
  { to: '/chat', label: 'Чат', icon: Bot, permission: 'ai:use' },
  { to: '/documents', label: 'Документы', icon: FileText, permission: 'rag:read' },
  { to: '/jobs', label: 'Задачи', icon: ListChecks },
]
const adminNav: NavItem[] = [
  { to: '/admin/users', label: 'Пользователи', icon: Users, permission: 'users:read' },
  { to: '/admin/roles', label: 'Роли и права', icon: ShieldCheck, permission: 'roles:manage' },
  { to: '/admin/audit', label: 'Журнал аудита', icon: ScrollText, permission: 'audit:read' },
  { to: '/admin/mcp', label: 'MCP tools', icon: Plug, permission: 'mcp:read' },
  { to: '/admin/assistant', label: 'Ассистент', icon: Bot, permission: 'assistant:read:any' },
]

function NavList({ items, onNavigate }: { items: NavItem[]; onNavigate: () => void }) {
  return (
    <ul className="grid gap-0.5">
      {items.map(({ to, label, icon: Icon }) => (
        <li key={to}>
          <NavLink
            to={to}
            onClick={onNavigate}
            className={({ isActive }) =>
              cn(
                'flex items-center gap-2.5 rounded-md px-3 py-2 text-sm transition-colors hover:bg-accent',
                isActive ? 'bg-accent font-medium text-accent-foreground' : 'text-muted-foreground',
              )
            }
          >
            <Icon className="size-4" /> {label}
          </NavLink>
        </li>
      ))}
    </ul>
  )
}

export default function AppLayout({ fallback }: { fallback: ReactNode }) {
  const user = useAuthStore((s) => s.user)
  const logout = useLogout()
  const navigate = useNavigate()
  const { theme, toggle } = useTheme()
  const [open, setOpen] = useState(false)
  const Logo = brand.logo

  const can = (item: NavItem) => !item.permission || (user?.permissions.includes(item.permission) ?? false)
  const main = mainNav.filter(can)
  const admin = adminNav.filter(can)
  const close = () => setOpen(false)

  return (
    <div className="min-h-screen">
      <ApiBanner />
      <div className="flex">
        {open && <div className="fixed inset-0 z-30 bg-black/40 md:hidden" onClick={close} aria-hidden />}
        <aside
          className={cn(
            'fixed inset-y-0 left-0 z-40 flex w-60 flex-col border-r bg-sidebar transition-transform md:sticky md:top-0 md:h-screen md:translate-x-0',
            open ? 'translate-x-0' : '-translate-x-full',
          )}
        >
          <div className="flex h-14 items-center justify-between border-b px-4">
            <Link to="/dashboard" className="flex items-center gap-2 font-semibold" onClick={close}>
              <Logo className="size-5 text-primary" /> {brand.name}
            </Link>
            <Button
              variant="ghost"
              size="icon"
              className="md:hidden"
              onClick={close}
              aria-label="Закрыть меню"
            >
              <X />
            </Button>
          </div>
          <nav className="flex-1 overflow-y-auto p-3" aria-label="Основная навигация">
            <NavList items={main} onNavigate={close} />
            {admin.length > 0 && (
              <>
                <p className="mb-1 mt-5 px-3 text-xs font-medium uppercase tracking-wide text-muted-foreground">
                  Администрирование
                </p>
                <NavList items={admin} onNavigate={close} />
              </>
            )}
          </nav>
          <div className="border-t p-3">
            <NavLink
              to="/profile"
              onClick={close}
              className="flex items-center gap-2.5 rounded-md px-3 py-2 text-sm hover:bg-accent"
            >
              <User className="size-4 shrink-0" />
              <span className="min-w-0">
                <span className="block truncate font-medium">{user?.name || 'Профиль'}</span>
                <span className="block truncate text-xs text-muted-foreground">{user?.email}</span>
              </span>
            </NavLink>
          </div>
        </aside>

        <div className="flex min-w-0 flex-1 flex-col">
          <header className="sticky top-0 z-20 flex h-14 items-center justify-between gap-2 border-b bg-background/90 px-4 backdrop-blur">
            <Button
              variant="ghost"
              size="icon"
              className="md:hidden"
              onClick={() => setOpen(true)}
              aria-label="Открыть меню"
            >
              <Menu />
            </Button>
            <div className="flex-1" />
            <Button variant="ghost" size="icon" onClick={toggle} aria-label="Переключить тему">
              {theme === 'dark' ? <Sun /> : <Moon />}
            </Button>
            <Button
              variant="ghost"
              size="sm"
              disabled={logout.isPending}
              onClick={() => logout.mutate(false, { onSettled: () => navigate('/login') })}
            >
              <LogOut /> Выйти
            </Button>
          </header>
          <main className="mx-auto w-full max-w-6xl flex-1 p-4 md:p-8">
            {/* A crash in one page keeps the shell usable. */}
            <ErrorBoundary>
              <Suspense fallback={fallback}>
                <Outlet />
              </Suspense>
            </ErrorBoundary>
          </main>
        </div>
      </div>
    </div>
  )
}

import { lazy, Suspense } from 'react'
import { Link, Route, Routes } from 'react-router'
import { GuestOnly, RequireAuth, RequirePermission } from '@/features/auth/guards'
import { Button } from '@/shared/ui/button'
import { FullPageLoader, LoadingState } from '@/shared/ui/states'

// Route-level code splitting: every page is its own chunk.
const Landing = lazy(() => import('@/features/landing/landing-page'))
const Login = lazy(() => import('@/features/auth/pages').then((m) => ({ default: m.LoginPage })))
const Register = lazy(() => import('@/features/auth/pages').then((m) => ({ default: m.RegisterPage })))
const AppLayout = lazy(() => import('@/layouts/app-layout'))
const Dashboard = lazy(() => import('@/features/dashboard/dashboard-page'))
const Profile = lazy(() => import('@/features/profile/profile-page'))
const Items = lazy(() => import('@/features/items/items-page'))
const Assistant = lazy(() => import('@/features/assistant/assistant-page'))
const Chat = lazy(() => import('@/features/chat/chat-page'))
const Agent = lazy(() => import('@/features/agent/agent-page'))
const Documents = lazy(() => import('@/features/documents/documents-page'))
const Jobs = lazy(() => import('@/features/jobs/jobs-page'))
const AdminUsers = lazy(() => import('@/features/admin/users-page'))
const AdminRoles = lazy(() => import('@/features/admin/roles-page'))
const AdminAudit = lazy(() => import('@/features/admin/audit-page'))
const AdminMcp = lazy(() => import('@/features/admin/mcp-page'))
const AssistantAdmin = lazy(() => import('@/features/admin/assistant-page'))

function NotFound() {
  return (
    <div className="flex min-h-[60vh] flex-col items-center justify-center gap-3 text-center">
      <p className="text-6xl font-bold text-muted-foreground">404</p>
      <h1 className="text-xl font-semibold">Страница не найдена</h1>
      <Button asChild variant="outline">
        <Link to="/">На главную</Link>
      </Button>
    </div>
  )
}

export function AppRoutes() {
  return (
    <Suspense fallback={<FullPageLoader />}>
      <Routes>
        {/* public */}
        <Route path="/" element={<Landing />} />

        {/* guest-only */}
        <Route element={<GuestOnly />}>
          <Route path="/login" element={<Login />} />
          <Route path="/register" element={<Register />} />
        </Route>

        {/* protected */}
        <Route element={<RequireAuth />}>
          <Route element={<AppLayout fallback={<LoadingState />} />}>
            <Route path="/dashboard" element={<Dashboard />} />
            <Route path="/profile" element={<Profile />} />
            <Route path="/jobs" element={<Jobs />} />
            <Route element={<RequirePermission permission="items:read" />}>
              <Route path="/items" element={<Items />} />
            </Route>
            <Route element={<RequirePermission permission="assistant:read" />}>
              <Route path="/assistant" element={<Assistant />} />
            </Route>
            <Route element={<RequirePermission permission="ai:use" />}>
              <Route path="/chat" element={<Chat />} />
            </Route>
            <Route element={<RequirePermission permission="agent:use" />}>
              <Route path="/agent" element={<Agent />} />
            </Route>
            <Route element={<RequirePermission permission="rag:read" />}>
              <Route path="/documents" element={<Documents />} />
            </Route>
            {/* admin: each page has its own permission */}
            <Route element={<RequirePermission permission="users:read" />}>
              <Route path="/admin/users" element={<AdminUsers />} />
            </Route>
            <Route element={<RequirePermission permission="roles:manage" />}>
              <Route path="/admin/roles" element={<AdminRoles />} />
            </Route>
            <Route element={<RequirePermission permission="audit:read" />}>
              <Route path="/admin/audit" element={<AdminAudit />} />
            </Route>
            <Route element={<RequirePermission permission="mcp:read" />}>
              <Route path="/admin/mcp" element={<AdminMcp />} />
            </Route>
            <Route element={<RequirePermission permission="assistant:read:any" />}>
              <Route path="/admin/assistant" element={<AssistantAdmin />} />
            </Route>
            <Route path="*" element={<NotFound />} />
          </Route>
        </Route>
      </Routes>
    </Suspense>
  )
}

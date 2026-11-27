import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { Can } from '@/features/auth/permissions'
import { useAuthStore } from '@/features/auth/store'
import { api } from '@/shared/api/client'
import type { AIUsageSummary, AuditEntry, Page } from '@/shared/api/types'
import { useReadiness } from '@/shared/hooks/use-readiness'
import { formatDateTime } from '@/shared/lib/utils'
import { Badge, type BadgeVariant } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/shared/ui/card'
import { EmptyState, ErrorState, LoadingState, PageHeader } from '@/shared/ui/states'

const statusVariant: Record<string, BadgeVariant> = {
  ok: 'success',
  degraded: 'warning',
  down: 'destructive',
}

function SystemStatus() {
  const ready = useReadiness()
  return (
    <Card>
      <CardHeader>
        <CardTitle>Состояние системы</CardTitle>
        <CardDescription>Ответ /readyz</CardDescription>
      </CardHeader>
      <CardContent>
        {ready.isPending ? (
          <LoadingState />
        ) : ready.isError ? (
          <ErrorState error={ready.error} onRetry={() => ready.refetch()} title="API недоступен" />
        ) : (
          <ul className="grid gap-2 text-sm">
            {Object.entries(ready.data.checks).map(([name, check]) => (
              <li key={name} className="flex items-start justify-between gap-3">
                <span>
                  <span className="font-medium">{name}</span>
                  {check.message && (
                    <span className="block text-xs text-muted-foreground">{check.message}</span>
                  )}
                </span>
                <Badge variant={statusVariant[check.status]}>{check.status}</Badge>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}

function AIUsage() {
  const usage = useQuery({
    queryKey: ['ai', 'usage'],
    queryFn: () => api<AIUsageSummary>('/ai/usage'),
    meta: { silent: true },
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>AI сегодня</CardTitle>
        <CardDescription>
          {usage.data
            ? `Провайдер: ${usage.data.provider} · модель: ${usage.data.model}`
            : 'Расход токенов за день'}
        </CardDescription>
      </CardHeader>
      <CardContent>
        {usage.isPending ? (
          <LoadingState />
        ) : usage.isError ? (
          <ErrorState error={usage.error} onRetry={() => usage.refetch()} />
        ) : (
          <dl className="grid grid-cols-2 gap-3 text-sm">
            <div>
              <dt className="text-muted-foreground">Запросов</dt>
              <dd className="text-xl font-semibold">{usage.data.requests_today}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Токенов</dt>
              <dd className="text-xl font-semibold">
                {usage.data.input_tokens_today + usage.data.output_tokens_today}
              </dd>
            </div>
            <div className="col-span-2 text-xs text-muted-foreground">
              Осталось на сегодня: {usage.data.tokens_remaining} из {usage.data.daily_token_limit}
            </div>
          </dl>
        )}
      </CardContent>
    </Card>
  )
}

function MyActivity() {
  const audit = useQuery({
    queryKey: ['me', 'audit', 'recent'],
    queryFn: () => api<Page<AuditEntry>>('/me/audit', { query: { per_page: 8 } }),
    // Activity changes with every action the user takes: never serve it from the cache.
    staleTime: 0,
    refetchOnMount: 'always',
    // The audit log is written asynchronously through the queue, so a fresh action can lag by a second.
    refetchInterval: 5_000,
    meta: { silent: true },
  })
  return (
    <Card className="lg:col-span-2">
      <CardHeader>
        <CardTitle>Мои последние действия</CardTitle>
        <CardDescription>Из журнала аудита</CardDescription>
      </CardHeader>
      <CardContent>
        {audit.isPending ? (
          <LoadingState />
        ) : audit.isError ? (
          <ErrorState error={audit.error} onRetry={() => audit.refetch()} />
        ) : audit.data.items.length === 0 ? (
          <EmptyState title="Пока пусто" description="Действия появятся здесь после первых операций." />
        ) : (
          <ul className="divide-y text-sm" aria-label="Мои действия">
            {audit.data.items.map((e) => (
              <li key={e.id} className="flex items-center justify-between gap-3 py-2">
                <span className="font-mono text-xs">{e.action}</span>
                <span className="flex items-center gap-2 text-xs text-muted-foreground">
                  <Badge variant={e.result === 'success' ? 'success' : 'destructive'}>{e.result}</Badge>
                  {formatDateTime(e.created_at)}
                </span>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}

export default function DashboardPage() {
  const user = useAuthStore((s) => s.user)
  return (
    <>
      <PageHeader
        title={`Привет, ${user?.name || user?.email}`}
        description={`Роли: ${user?.roles.join(', ') || '—'}`}
        actions={
          <>
            <Can permission="items:write">
              <Button asChild variant="outline">
                <Link to="/items">Items</Link>
              </Button>
            </Can>
            <Can permission="ai:use">
              <Button asChild>
                <Link to="/chat">Открыть чат</Link>
              </Button>
            </Can>
          </>
        }
      />
      <div className="grid gap-4 lg:grid-cols-2">
        <SystemStatus />
        <Can permission="ai:use">
          <AIUsage />
        </Can>
        <MyActivity />
      </div>
    </>
  )
}

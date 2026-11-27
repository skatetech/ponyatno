import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Play } from 'lucide-react'
import { useState } from 'react'
import { useCan } from '@/features/auth/permissions'
import { api } from '@/shared/api/client'
import type { Job, JobStatus, Page } from '@/shared/api/types'
import { useJob } from '@/shared/hooks/use-job'
import { formatDateTime } from '@/shared/lib/utils'
import { Badge, type BadgeVariant } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/shared/ui/card'
import { Select } from '@/shared/ui/input'
import { EmptyState, ErrorState, LoadingState, PageHeader, Pagination } from '@/shared/ui/states'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/shared/ui/table'

const variant: Record<JobStatus, BadgeVariant> = {
  queued: 'secondary',
  running: 'default',
  retrying: 'warning',
  succeeded: 'success',
  failed: 'destructive',
}

export function JobStatusBadge({ status }: { status: JobStatus }) {
  return <Badge variant={variant[status]}>{status}</Badge>
}

export function ProgressBar({ value }: { value: number }) {
  return (
    <div
      className="h-2 w-full overflow-hidden rounded-full bg-muted"
      role="progressbar"
      aria-valuenow={value}
      aria-valuemin={0}
      aria-valuemax={100}
    >
      <div className="h-full bg-primary transition-all" style={{ width: `${value}%` }} />
    </div>
  )
}

/** Live view of one job, driven by useJob (SSE). */
function LiveJob({ id }: { id: string }) {
  const job = useJob(id)
  if (!job.data) return <LoadingState label="Задача поставлена в очередь…" />
  const j = job.data
  return (
    <div className="grid gap-2 text-sm" aria-live="polite">
      <div className="flex items-center justify-between">
        <span className="font-mono text-xs">{j.id}</span>
        <JobStatusBadge status={j.status} />
      </div>
      <ProgressBar value={j.progress} />
      <p className="text-muted-foreground">
        {j.status === 'failed' || j.status === 'retrying' ? j.error : j.message || 'Ожидание воркера…'} ·
        попытка {j.attempts}
      </p>
      {j.status === 'succeeded' && (
        <pre className="overflow-x-auto rounded-md bg-muted p-2 text-xs">{JSON.stringify(j.result)}</pre>
      )}
    </div>
  )
}

export default function JobsPage() {
  const qc = useQueryClient()
  const canAll = useCan('jobs:read:any')
  const [page, setPage] = useState(1)
  const [scope, setScope] = useState<'mine' | 'all'>('mine')
  const [liveId, setLiveId] = useState<string | null>(null)

  const jobs = useQuery({
    queryKey: ['jobs', 'list', { page, scope }],
    queryFn: () => api<Page<Job>>('/jobs', { query: { page, scope, per_page: 10 } }),
    refetchInterval: 5_000,
    meta: { silent: true },
  })
  const start = useMutation({
    mutationFn: (failTimes: number) =>
      api<Job>('/jobs/demo', { method: 'POST', body: { steps: 8, step_ms: 400, fail_times: failTimes } }),
    onSuccess: (job) => {
      setLiveId(job.id)
      void qc.invalidateQueries({ queryKey: ['jobs', 'list'] })
    },
  })

  return (
    <>
      <PageHeader
        title="Фоновые задачи"
        description="Задачи выполняет воркер из очереди; прогресс приходит по SSE."
      />
      <Card className="mb-6">
        <CardHeader>
          <CardTitle>Демо-задача</CardTitle>
          <CardDescription>
            Считает 8 шагов. Второй вариант сначала падает и повторяется с backoff.
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4">
          <div className="flex flex-wrap gap-2">
            <Button disabled={start.isPending} onClick={() => start.mutate(0)}>
              <Play /> Запустить
            </Button>
            <Button variant="outline" disabled={start.isPending} onClick={() => start.mutate(1)}>
              Запустить с ошибкой и retry
            </Button>
          </div>
          {liveId && <LiveJob id={liveId} />}
        </CardContent>
      </Card>

      {canAll && (
        <Select
          className="mb-4 w-48"
          aria-label="Чьи задачи"
          value={scope}
          onChange={(e) => {
            setScope(e.target.value as 'mine' | 'all')
            setPage(1)
          }}
        >
          <option value="mine">Мои задачи</option>
          <option value="all">Все пользователи</option>
        </Select>
      )}
      {jobs.isPending ? (
        <LoadingState />
      ) : jobs.isError ? (
        <ErrorState error={jobs.error} onRetry={() => jobs.refetch()} />
      ) : jobs.data.items.length === 0 ? (
        <EmptyState title="Задач пока нет" description="Запустите демо-задачу или загрузите документ." />
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Тип</TableHead>
                <TableHead>Статус</TableHead>
                <TableHead className="w-40">Прогресс</TableHead>
                <TableHead>Попытки</TableHead>
                <TableHead>Создана</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {jobs.data.items.map((j) => (
                <TableRow key={j.id}>
                  <TableCell>
                    <span className="font-mono text-xs">{j.type}</span>
                    {j.error && (
                      <span className="block max-w-xs truncate text-xs text-destructive">{j.error}</span>
                    )}
                  </TableCell>
                  <TableCell>
                    <JobStatusBadge status={j.status} />
                  </TableCell>
                  <TableCell>
                    <ProgressBar value={j.progress} />
                  </TableCell>
                  <TableCell>{j.attempts}</TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    {formatDateTime(j.created_at)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <Pagination meta={jobs.data.meta} onPage={setPage} />
        </>
      )}
    </>
  )
}

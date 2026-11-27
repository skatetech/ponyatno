import { useAdminStats, useAdminUsers } from './assistant-api'
import { formatDateTime } from '@/shared/lib/utils'
import { EmptyState, ErrorState, LoadingState, PageHeader } from '@/shared/ui/states'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/shared/ui/table'

export default function AssistantAdminPage() {
  const stats = useAdminStats()
  const users = useAdminUsers()

  const cards = stats.data
    ? [
        { label: 'Пользователи', value: stats.data.users_total },
        { label: 'Telegram привязано', value: stats.data.telegram_linked },
        { label: 'Позиции списков', value: stats.data.lists_total },
        { label: 'Активные будильники', value: stats.data.alarms_scheduled },
        { label: 'LLM-вызовы', value: stats.data.traces_total },
        { label: 'Стоимость, $', value: stats.data.cost_usd_total.toFixed(4) },
      ]
    : []

  return (
    <>
      <PageHeader title="Ассистент — администрирование" description="Пользователи бота, их данные и метрики." />
      {stats.data && (
        <div className="mb-6 grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-6">
          {cards.map((c) => (
            <div key={c.label} className="rounded-lg border p-3">
              <p className="text-xs text-muted-foreground">{c.label}</p>
              <p className="text-lg font-semibold">{c.value}</p>
            </div>
          ))}
        </div>
      )}
      {users.isPending ? (
        <LoadingState />
      ) : users.isError ? (
        <ErrorState error={users.error} onRetry={() => users.refetch()} />
      ) : users.data.length === 0 ? (
        <EmptyState title="Пользователей нет" description="Пока никто не привязал Telegram." />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Пользователь</TableHead>
              <TableHead>Telegram ID</TableHead>
              <TableHead>Списки</TableHead>
              <TableHead>Будильники</TableHead>
              <TableHead>Создан</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {users.data.map((u) => (
              <TableRow key={u.id}>
                <TableCell>
                  <span className="font-medium">{u.name || u.email}</span>
                  <span className="block text-xs text-muted-foreground">{u.email}</span>
                </TableCell>
                <TableCell className="text-muted-foreground">{u.telegram_user_id ?? '—'}</TableCell>
                <TableCell>{u.list_count}</TableCell>
                <TableCell>{u.alarm_count}</TableCell>
                <TableCell className="whitespace-nowrap text-muted-foreground">{formatDateTime(u.created_at)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </>
  )
}

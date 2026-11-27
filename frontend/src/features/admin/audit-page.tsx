import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { api } from '@/shared/api/client'
import type { AuditEntry, Page } from '@/shared/api/types'
import { formatDateTime } from '@/shared/lib/utils'
import { Badge } from '@/shared/ui/badge'
import { Input, Select } from '@/shared/ui/input'
import { EmptyState, ErrorState, LoadingState, PageHeader, Pagination } from '@/shared/ui/states'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/shared/ui/table'

type Filters = { page: number; action: string; result: '' | 'success' | 'failure'; resource_type: string }

export default function AuditPage() {
  const [filters, setFilters] = useState<Filters>({ page: 1, action: '', result: '', resource_type: '' })
  const [openId, setOpenId] = useState<number | null>(null)
  const patch = (p: Partial<Filters>) => setFilters((f) => ({ ...f, page: 1, ...p }))
  const audit = useQuery({
    queryKey: ['audit', filters],
    queryFn: () => api<Page<AuditEntry>>('/audit', { query: { ...filters, per_page: 20 } }),
    placeholderData: keepPreviousData,
    meta: { silent: true },
  })
  return (
    <>
      <PageHeader
        title="Журнал аудита"
        description="Кто, что и когда сделал. Секреты в metadata вырезаются на сервере."
      />
      <div className="mb-4 flex flex-wrap gap-2">
        <Input
          className="max-w-56"
          placeholder="Действие, напр. auth."
          aria-label="Фильтр по действию"
          value={filters.action}
          onChange={(e) => patch({ action: e.target.value })}
        />
        <Input
          className="max-w-44"
          placeholder="Тип ресурса"
          aria-label="Фильтр по типу ресурса"
          value={filters.resource_type}
          onChange={(e) => patch({ resource_type: e.target.value })}
        />
        <Select
          className="w-40"
          aria-label="Результат"
          value={filters.result}
          onChange={(e) => patch({ result: e.target.value as Filters['result'] })}
        >
          <option value="">Любой результат</option>
          <option value="success">success</option>
          <option value="failure">failure</option>
        </Select>
      </div>
      {audit.isPending ? (
        <LoadingState />
      ) : audit.isError ? (
        <ErrorState error={audit.error} onRetry={() => audit.refetch()} />
      ) : audit.data.items.length === 0 ? (
        <EmptyState title="Записей нет" description="Измените фильтры." />
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Время</TableHead>
                <TableHead>Кто</TableHead>
                <TableHead>Действие</TableHead>
                <TableHead>Ресурс</TableHead>
                <TableHead>Результат</TableHead>
                <TableHead>IP</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {audit.data.items.map((e) => (
                <TableRow
                  key={e.id}
                  className="cursor-pointer"
                  onClick={() => setOpenId(openId === e.id ? null : e.id)}
                >
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    {formatDateTime(e.created_at)}
                  </TableCell>
                  <TableCell>{e.actor_email || '—'}</TableCell>
                  <TableCell>
                    <span className="font-mono text-xs">{e.action}</span>
                    {openId === e.id && (
                      <pre className="mt-2 max-w-md overflow-x-auto rounded-md bg-muted p-2 text-xs">
                        {JSON.stringify(
                          { metadata: e.metadata, request_id: e.request_id, user_agent: e.user_agent },
                          null,
                          2,
                        )}
                      </pre>
                    )}
                  </TableCell>
                  <TableCell className="text-xs text-muted-foreground">
                    {e.resource_type}
                    {e.resource_id && (
                      <span className="block max-w-32 truncate font-mono">{e.resource_id}</span>
                    )}
                  </TableCell>
                  <TableCell>
                    <Badge variant={e.result === 'success' ? 'success' : 'destructive'}>{e.result}</Badge>
                  </TableCell>
                  <TableCell className="font-mono text-xs text-muted-foreground">{e.ip}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <Pagination meta={audit.data.meta} onPage={(page) => setFilters((f) => ({ ...f, page }))} />
        </>
      )}
    </>
  )
}

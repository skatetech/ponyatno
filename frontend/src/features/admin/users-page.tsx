import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Trash2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { useCan } from '@/features/auth/permissions'
import { useAuthStore } from '@/features/auth/store'
import { api } from '@/shared/api/client'
import type { Page, Role, User } from '@/shared/api/types'
import { formatDateTime } from '@/shared/lib/utils'
import { Badge } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/shared/ui/dialog'
import { Input } from '@/shared/ui/input'
import { EmptyState, ErrorState, LoadingState, PageHeader, Pagination } from '@/shared/ui/states'
import { Checkbox, Switch } from '@/shared/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/shared/ui/table'

function RolesDialog({ user, onClose }: { user: User | null; onClose: () => void }) {
  const qc = useQueryClient()
  const roles = useQuery({
    queryKey: ['roles'],
    queryFn: () => api<{ items: Role[] }>('/roles'),
    enabled: !!user,
  })
  const [selected, setSelected] = useState<Set<string>>(new Set())
  useEffect(() => {
    if (user && roles.data) {
      setSelected(new Set(roles.data.items.filter((r) => user.roles.includes(r.name)).map((r) => r.id)))
    }
  }, [user, roles.data])
  const save = useMutation({
    mutationFn: () => api(`/users/${user!.id}/roles`, { method: 'PUT', body: { role_ids: [...selected] } }),
    onSuccess: () => {
      toast.success('Роли обновлены')
      void qc.invalidateQueries({ queryKey: ['users'] })
      onClose()
    },
  })
  return (
    <Dialog open={!!user} onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Роли пользователя</DialogTitle>
          <DialogDescription>{user?.email}</DialogDescription>
        </DialogHeader>
        {roles.isPending ? (
          <LoadingState />
        ) : roles.isError ? (
          <ErrorState error={roles.error} />
        ) : (
          <ul className="grid gap-3">
            {roles.data.items.map((r) => (
              <li key={r.id} className="flex items-start gap-3">
                <Checkbox
                  id={`role-${r.id}`}
                  checked={selected.has(r.id)}
                  onCheckedChange={(v) =>
                    setSelected((s) => {
                      const next = new Set(s)
                      if (v) next.add(r.id)
                      else next.delete(r.id)
                      return next
                    })
                  }
                />
                <label htmlFor={`role-${r.id}`} className="grid text-sm">
                  <span className="font-medium">{r.name}</span>
                  <span className="text-xs text-muted-foreground">
                    {r.description || `${r.permissions.length} прав`}
                  </span>
                </label>
              </li>
            ))}
          </ul>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Отмена
          </Button>
          <Button disabled={save.isPending || !roles.data} onClick={() => save.mutate()}>
            Сохранить
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export default function UsersPage() {
  const qc = useQueryClient()
  const me = useAuthStore((s) => s.user)
  const canManage = useCan('users:manage')
  const canRoles = useCan('roles:manage')
  const [page, setPage] = useState(1)
  const [q, setQ] = useState('')
  const [rolesFor, setRolesFor] = useState<User | null>(null)

  const users = useQuery({
    queryKey: ['users', { page, q }],
    queryFn: () => api<Page<User>>('/users', { query: { page, q, per_page: 10 } }),
    placeholderData: keepPreviousData,
    meta: { silent: true },
  })
  const refresh = () => qc.invalidateQueries({ queryKey: ['users'] })
  const setActive = useMutation({
    mutationFn: ({ id, is_active }: { id: string; is_active: boolean }) =>
      api<User>(`/users/${id}`, { method: 'PATCH', body: { is_active } }),
    onSuccess: refresh,
  })
  const remove = useMutation({
    mutationFn: (id: string) => api(`/users/${id}`, { method: 'DELETE' }),
    onSuccess: () => {
      toast.success('Пользователь удалён')
      void refresh()
    },
  })

  return (
    <>
      <PageHeader title="Пользователи" description="Активность аккаунтов и назначение ролей." />
      <Input
        className="mb-4 max-w-xs"
        placeholder="Поиск по email или имени"
        aria-label="Поиск пользователей"
        value={q}
        onChange={(e) => {
          setQ(e.target.value)
          setPage(1)
        }}
      />
      {users.isPending ? (
        <LoadingState />
      ) : users.isError ? (
        <ErrorState error={users.error} onRetry={() => users.refetch()} />
      ) : users.data.items.length === 0 ? (
        <EmptyState title="Никого не найдено" />
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Пользователь</TableHead>
                <TableHead>Роли</TableHead>
                <TableHead>Активен</TableHead>
                <TableHead>Создан</TableHead>
                <TableHead className="w-12" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {users.data.items.map((u) => {
                const self = u.id === me?.id
                return (
                  <TableRow key={u.id}>
                    <TableCell>
                      <span className="font-medium">{u.email}</span>
                      <span className="block text-xs text-muted-foreground">{u.name || '—'}</span>
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap items-center gap-1">
                        {u.roles.map((r) => (
                          <Badge key={r}>{r}</Badge>
                        ))}
                        {canRoles && (
                          <Button
                            variant="link"
                            size="sm"
                            className="h-auto p-0 pl-1"
                            onClick={() => setRolesFor(u)}
                          >
                            изменить
                          </Button>
                        )}
                      </div>
                    </TableCell>
                    <TableCell>
                      <Switch
                        aria-label={`Активен ${u.email}`}
                        checked={u.is_active}
                        disabled={!canManage || self || setActive.isPending}
                        onCheckedChange={(v) => setActive.mutate({ id: u.id, is_active: v })}
                      />
                    </TableCell>
                    <TableCell className="whitespace-nowrap text-muted-foreground">
                      {formatDateTime(u.created_at)}
                    </TableCell>
                    <TableCell>
                      {canManage && !self && (
                        <Button
                          variant="ghost"
                          size="icon"
                          aria-label={`Удалить ${u.email}`}
                          onClick={() => confirm(`Удалить ${u.email}?`) && remove.mutate(u.id)}
                        >
                          <Trash2 className="text-destructive" />
                        </Button>
                      )}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
          <Pagination meta={users.data.meta} onPage={setPage} />
        </>
      )}
      <RolesDialog user={rolesFor} onClose={() => setRolesFor(null)} />
    </>
  )
}

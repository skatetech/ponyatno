import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Lock, Plus, Trash2 } from 'lucide-react'
import { Fragment, useState } from 'react'
import { useForm } from 'react-hook-form'
import { toast } from 'sonner'
import { z } from 'zod'
import { api } from '@/shared/api/client'
import type { Permission, Role } from '@/shared/api/types'
import { Button } from '@/shared/ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/shared/ui/dialog'
import { Input } from '@/shared/ui/input'
import { Field } from '@/shared/ui/label'
import { ErrorState, LoadingState, PageHeader } from '@/shared/ui/states'
import { Checkbox } from '@/shared/ui/switch'

const roleSchema = z.object({
  name: z
    .string()
    .regex(/^[a-z][a-z0-9_-]{1,31}$/, 'Латиница в нижнем регистре, цифры, - и _ (2–32 символа)'),
  description: z.string().max(200),
})

function CreateRoleDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const qc = useQueryClient()
  const form = useForm({ resolver: zodResolver(roleSchema), defaultValues: { name: '', description: '' } })
  const create = useMutation({
    mutationFn: (body: z.infer<typeof roleSchema>) => api<Role>('/roles', { method: 'POST', body }),
    onSuccess: () => {
      toast.success('Роль создана')
      void qc.invalidateQueries({ queryKey: ['roles'] })
      form.reset()
      onClose()
    },
  })
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Новая роль</DialogTitle>
        </DialogHeader>
        <form onSubmit={form.handleSubmit((v) => create.mutate(v))} className="grid gap-4">
          <Field label="Название" htmlFor="role-name" error={form.formState.errors.name?.message}>
            <Input id="role-name" placeholder="editor" {...form.register('name')} />
          </Field>
          <Field
            label="Описание"
            htmlFor="role-description"
            error={form.formState.errors.description?.message}
          >
            <Input id="role-description" {...form.register('description')} />
          </Field>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Отмена
            </Button>
            <Button type="submit" disabled={create.isPending}>
              Создать
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** Groups permissions by resource: `items:write:any` belongs to `items`. */
function groupByResource(perms: Permission[]) {
  const groups = new Map<string, Permission[]>()
  for (const p of perms) {
    const resource = p.name.split(':')[0]
    groups.set(resource, [...(groups.get(resource) ?? []), p])
  }
  return [...groups.entries()]
}

export default function RolesPage() {
  const qc = useQueryClient()
  const [creating, setCreating] = useState(false)
  const roles = useQuery({
    queryKey: ['roles'],
    queryFn: () => api<{ items: Role[] }>('/roles'),
    meta: { silent: true },
  })
  const perms = useQuery({
    queryKey: ['permissions'],
    queryFn: () => api<{ items: Permission[] }>('/permissions'),
    meta: { silent: true },
  })

  const toggle = useMutation({
    mutationFn: ({ role, permission, on }: { role: Role; permission: string; on: boolean }) => {
      const next = on ? [...role.permissions, permission] : role.permissions.filter((p) => p !== permission)
      return api<Role>(`/roles/${role.id}/permissions`, { method: 'PUT', body: { permissions: next } })
    },
    // Optimistic update keeps the matrix responsive; errors roll back.
    onMutate: async ({ role, permission, on }) => {
      await qc.cancelQueries({ queryKey: ['roles'] })
      const prev = qc.getQueryData<{ items: Role[] }>(['roles'])
      qc.setQueryData<{ items: Role[] }>(
        ['roles'],
        (data) =>
          data && {
            items: data.items.map((r) =>
              r.id === role.id
                ? {
                    ...r,
                    permissions: on
                      ? [...r.permissions, permission]
                      : r.permissions.filter((p) => p !== permission),
                  }
                : r,
            ),
          },
      )
      return { prev }
    },
    onError: (_e, _v, ctx) => ctx?.prev && qc.setQueryData(['roles'], ctx.prev),
    onSettled: () => qc.invalidateQueries({ queryKey: ['roles'] }),
  })
  const remove = useMutation({
    mutationFn: (id: string) => api(`/roles/${id}`, { method: 'DELETE' }),
    onSuccess: () => {
      toast.success('Роль удалена')
      void qc.invalidateQueries({ queryKey: ['roles'] })
    },
  })

  return (
    <>
      <PageHeader
        title="Роли и права"
        description="Матрица role ↔ permission. Изменения применяются сразу; у admin всегда все права."
        actions={
          <Button onClick={() => setCreating(true)}>
            <Plus /> Роль
          </Button>
        }
      />
      {roles.isPending || perms.isPending ? (
        <LoadingState />
      ) : roles.isError || perms.isError ? (
        <ErrorState
          error={roles.error ?? perms.error}
          onRetry={() => {
            void roles.refetch()
            void perms.refetch()
          }}
        />
      ) : (
        <div className="overflow-x-auto rounded-xl border">
          <table className="w-full text-sm" aria-label="Матрица ролей и прав">
            <thead className="bg-muted/50">
              <tr className="border-b">
                <th className="px-3 py-2 text-left font-medium text-muted-foreground">Право</th>
                {roles.data.items.map((r) => (
                  <th key={r.id} className="px-3 py-2 text-center font-medium">
                    <span className="inline-flex items-center gap-1">
                      {r.name}
                      {r.is_system ? (
                        <Lock className="size-3 text-muted-foreground" aria-label="системная роль" />
                      ) : (
                        <button
                          type="button"
                          aria-label={`Удалить роль ${r.name}`}
                          className="text-destructive"
                          onClick={() => confirm(`Удалить роль ${r.name}?`) && remove.mutate(r.id)}
                        >
                          <Trash2 className="size-3.5" />
                        </button>
                      )}
                    </span>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {groupByResource(perms.data.items).map(([resource, list]) => (
                <Fragment key={resource}>
                  <tr className="border-b bg-muted/20">
                    <td
                      colSpan={roles.data.items.length + 1}
                      className="px-3 py-1.5 text-xs font-semibold uppercase tracking-wide text-muted-foreground"
                    >
                      {resource}
                    </td>
                  </tr>
                  {list.map((p) => (
                    <tr key={p.name} className="border-b last:border-0">
                      <td className="px-3 py-2">
                        <span className="font-mono text-xs">{p.name}</span>
                        <span className="block text-xs text-muted-foreground">{p.description}</span>
                      </td>
                      {roles.data.items.map((r) => (
                        <td key={r.id} className="px-3 py-2 text-center">
                          <Checkbox
                            aria-label={`${r.name}: ${p.name}`}
                            checked={r.permissions.includes(p.name)}
                            disabled={r.name === 'admin'}
                            onCheckedChange={(v) =>
                              toggle.mutate({ role: r, permission: p.name, on: v === true })
                            }
                          />
                        </td>
                      ))}
                    </tr>
                  ))}
                </Fragment>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <CreateRoleDialog open={creating} onClose={() => setCreating(false)} />
    </>
  )
}

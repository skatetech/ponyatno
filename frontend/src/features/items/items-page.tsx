import { zodResolver } from '@hookform/resolvers/zod'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useForm } from 'react-hook-form'
import { toast } from 'sonner'
import { z } from 'zod'
import { Can, useCan, useCanAccess } from '@/features/auth/permissions'
import type { Item, ItemStatus } from '@/shared/api/types'
import { formatDateTime } from '@/shared/lib/utils'
import { Badge, type BadgeVariant } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/shared/ui/dialog'
import { Input, Select, Textarea } from '@/shared/ui/input'
import { Field } from '@/shared/ui/label'
import { EmptyState, ErrorState, LoadingState, PageHeader, Pagination } from '@/shared/ui/states'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/shared/ui/table'
import { useCreateItem, useDeleteItem, useItems, useUpdateItem, type ItemFilters } from './api'

const statusLabel: Record<ItemStatus, string> = {
  todo: 'К выполнению',
  in_progress: 'В работе',
  done: 'Готово',
}
const statusVariant: Record<ItemStatus, BadgeVariant> = {
  todo: 'secondary',
  in_progress: 'warning',
  done: 'success',
}

const schema = z.object({
  title: z.string().trim().min(1, 'Введите название').max(200, 'Не длиннее 200 символов'),
  description: z.string().max(5000, 'Не длиннее 5000 символов'),
  status: z.enum(['todo', 'in_progress', 'done']),
})
type FormValues = z.infer<typeof schema>

function ItemDialog({ item, open, onClose }: { item: Item | null; open: boolean; onClose: () => void }) {
  const create = useCreateItem()
  const update = useUpdateItem()
  const form = useForm<FormValues>({
    resolver: zodResolver(schema),
    defaultValues: { title: '', description: '', status: 'todo' },
  })
  useEffect(() => {
    if (open) {
      form.reset(
        item
          ? { title: item.title, description: item.description, status: item.status }
          : { title: '', description: '', status: 'todo' },
      )
    }
  }, [open, item, form])

  const onSubmit = form.handleSubmit(async (values) => {
    if (item) await update.mutateAsync({ id: item.id, ...values })
    else await create.mutateAsync(values)
    toast.success(item ? 'Запись обновлена' : 'Запись создана')
    onClose()
  })
  const { errors, isSubmitting } = form.formState
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{item ? 'Редактировать запись' : 'Новая запись'}</DialogTitle>
          <DialogDescription>Эталонная форма: валидация на клиенте (Zod) и на сервере.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => void onSubmit(e).catch(() => {})} noValidate className="grid gap-4">
          <Field label="Название" htmlFor="item-title" error={errors.title?.message}>
            <Input id="item-title" autoFocus aria-invalid={!!errors.title} {...form.register('title')} />
          </Field>
          <Field label="Описание" htmlFor="item-description" error={errors.description?.message}>
            <Textarea id="item-description" rows={3} {...form.register('description')} />
          </Field>
          <Field label="Статус" htmlFor="item-status" error={errors.status?.message}>
            <Select id="item-status" {...form.register('status')}>
              {Object.entries(statusLabel).map(([value, label]) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
            </Select>
          </Field>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Отмена
            </Button>
            <Button type="submit" disabled={isSubmitting}>
              {item ? 'Сохранить' : 'Создать'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function RowActions({ item, onEdit }: { item: Item; onEdit: () => void }) {
  // Buttons appear only for items the user may change (own, or any with items:write:any).
  const canWrite = useCanAccess('items:write', item.owner_id)
  const remove = useDeleteItem()
  if (!canWrite) return null
  return (
    <div className="flex justify-end gap-1">
      <Button variant="ghost" size="icon" aria-label={`Редактировать ${item.title}`} onClick={onEdit}>
        <Pencil />
      </Button>
      <Button
        variant="ghost"
        size="icon"
        aria-label={`Удалить ${item.title}`}
        disabled={remove.isPending}
        onClick={() => {
          if (confirm(`Удалить «${item.title}»?`))
            remove.mutate(item.id, { onSuccess: () => toast.success('Запись удалена') })
        }}
      >
        <Trash2 className="text-destructive" />
      </Button>
    </div>
  )
}

export default function ItemsPage() {
  const [filters, setFilters] = useState<ItemFilters>({ page: 1, status: '', q: '', scope: 'mine' })
  const [editing, setEditing] = useState<Item | null>(null)
  const [dialogOpen, setDialogOpen] = useState(false)
  const canReadAny = useCan('items:read:any')
  const items = useItems(filters)
  const patch = (p: Partial<ItemFilters>) => setFilters((f) => ({ ...f, page: 1, ...p }))

  const openCreate = () => {
    setEditing(null)
    setDialogOpen(true)
  }

  return (
    <>
      <PageHeader
        title="Items"
        description="Эталонный CRUD-модуль: пагинация, фильтры, права и проверка владельца."
        actions={
          <Can permission="items:write">
            <Button onClick={openCreate}>
              <Plus /> Создать
            </Button>
          </Can>
        }
      />
      <div className="mb-4 flex flex-wrap gap-2">
        <Input
          className="max-w-xs"
          placeholder="Поиск по названию"
          aria-label="Поиск по названию"
          value={filters.q}
          onChange={(e) => patch({ q: e.target.value })}
        />
        <Select
          className="w-44"
          aria-label="Статус"
          value={filters.status}
          onChange={(e) => patch({ status: e.target.value as ItemStatus | '' })}
        >
          <option value="">Все статусы</option>
          {Object.entries(statusLabel).map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </Select>
        {canReadAny && (
          <Select
            className="w-44"
            aria-label="Чьи записи"
            value={filters.scope}
            onChange={(e) => patch({ scope: e.target.value as 'mine' | 'all' })}
          >
            <option value="mine">Мои записи</option>
            <option value="all">Все пользователи</option>
          </Select>
        )}
      </div>

      {items.isPending ? (
        <LoadingState />
      ) : items.isError ? (
        <ErrorState error={items.error} onRetry={() => items.refetch()} />
      ) : items.data.items.length === 0 ? (
        <EmptyState
          title="Записей нет"
          description={
            filters.q || filters.status ? 'Попробуйте изменить фильтры.' : 'Создайте первую запись.'
          }
          action={
            <Can permission="items:write">
              <Button variant="outline" onClick={openCreate}>
                <Plus /> Создать запись
              </Button>
            </Can>
          }
        />
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Название</TableHead>
                <TableHead>Статус</TableHead>
                <TableHead>Обновлено</TableHead>
                <TableHead className="w-24" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.data.items.map((item) => (
                <TableRow key={item.id}>
                  <TableCell>
                    <span className="font-medium">{item.title}</span>
                    {item.description && (
                      <span className="block max-w-md truncate text-xs text-muted-foreground">
                        {item.description}
                      </span>
                    )}
                  </TableCell>
                  <TableCell>
                    <Badge variant={statusVariant[item.status]}>{statusLabel[item.status]}</Badge>
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    {formatDateTime(item.updated_at)}
                  </TableCell>
                  <TableCell>
                    <RowActions
                      item={item}
                      onEdit={() => {
                        setEditing(item)
                        setDialogOpen(true)
                      }}
                    />
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <Pagination meta={items.data.meta} onPage={(page) => setFilters((f) => ({ ...f, page }))} />
        </>
      )}
      <ItemDialog item={editing} open={dialogOpen} onClose={() => setDialogOpen(false)} />
    </>
  )
}

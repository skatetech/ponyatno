import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useCan } from '@/features/auth/permissions'
import { api } from '@/shared/api/client'
import type { ListItem, ListItemCreate, ListItemUpdate } from '@/shared/api/types'
import { Button } from '@/shared/ui/button'
import { Input } from '@/shared/ui/input'
import { ErrorState, LoadingState } from '@/shared/ui/states'

type Change =
  | { action: 'create'; body: ListItemCreate }
  | { action: 'update'; id: string; body: ListItemUpdate }
  | { action: 'delete'; id: string }

export function AssistantLists() {
  const [list, setList] = useState<ListItemCreate['list']>('shopping')
  const [title, setTitle] = useState('')
  const [editing, setEditing] = useState<ListItem>()
  const canWrite = useCan('assistant:write')
  const queryClient = useQueryClient()
  const queryKey = ['assistant', 'lists', list] as const
  const items = useQuery({
    queryKey,
    queryFn: ({ signal }) => api<ListItem[]>(`/assistant/lists/${list}?include_done=true`, { signal }),
  })
  const change = useMutation<ListItem | void, Error, Change>({
    mutationFn: (change: Change) => {
      switch (change.action) {
        case 'create':
          return api<ListItem>('/assistant/lists', { method: 'POST', body: change.body })
        case 'update':
          return api<ListItem>(`/assistant/lists/${change.id}`, { method: 'PATCH', body: change.body })
        case 'delete':
          return api<void>(`/assistant/lists/${change.id}`, { method: 'DELETE' })
      }
    },
    onSuccess: (_, change) => {
      if (change.action === 'create' || (change.action === 'update' && change.body.title)) {
        setTitle('')
        setEditing(undefined)
      }
      void queryClient.invalidateQueries({ queryKey: ['assistant', 'lists'] })
    },
  })

  return (
    <section className="grid gap-3 rounded-lg border p-4" aria-label="Списки ассистента">
      <div className="flex gap-2">
        {(['shopping', 'todo'] as const).map((key) => (
          <Button
            key={key}
            variant={key === list ? 'default' : 'outline'}
            aria-pressed={key === list}
            disabled={change.isPending}
            onClick={() => {
              setList(key)
              setEditing(undefined)
              setTitle('')
            }}
          >
            {key === 'shopping' ? 'Покупки' : 'Дела'}
          </Button>
        ))}
      </div>

      {canWrite && (
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(event) => {
            event.preventDefault()
            if (!title.trim() || change.isPending) return
            if (editing) change.mutate({ action: 'update', id: editing.id, body: { title } })
            else change.mutate({ action: 'create', body: { list, title } })
          }}
        >
          <Input
            className="flex-1"
            aria-label={editing ? 'Новое название' : 'Название позиции'}
            maxLength={200}
            value={title}
            onChange={(event) => setTitle(event.target.value)}
          />
          <Button type="submit" disabled={!title.trim() || change.isPending}>
            {editing ? 'Сохранить' : 'Добавить'}
          </Button>
          {editing && (
            <Button
              type="button"
              variant="outline"
              disabled={change.isPending}
              onClick={() => {
                setEditing(undefined)
                setTitle('')
              }}
            >
              Отмена
            </Button>
          )}
        </form>
      )}

      {items.isPending ? (
        <LoadingState />
      ) : items.isError ? (
        <ErrorState error={items.error} onRetry={() => items.refetch()} />
      ) : items.data.length === 0 ? (
        <p className="text-sm text-muted-foreground">Список пуст</p>
      ) : (
        <ul className="grid gap-2">
          {items.data.map((item) => (
            <li key={item.id} className="flex flex-wrap items-center gap-2">
              <span className={item.done ? 'flex-1 line-through' : 'flex-1'}>{item.title}</span>
              {canWrite && (
                <>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={change.isPending}
                    onClick={() =>
                      change.mutate({ action: 'update', id: item.id, body: { done: !item.done } })
                    }
                  >
                    {item.done ? 'Вернуть' : 'Готово'}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      setEditing(item)
                      setTitle(item.title)
                    }}
                  >
                    Переименовать
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={change.isPending || editing?.id === item.id}
                    onClick={() => change.mutate({ action: 'delete', id: item.id })}
                  >
                    Удалить
                  </Button>
                </>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

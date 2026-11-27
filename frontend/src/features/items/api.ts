// Reference data layer for a CRUD feature: one query-key factory, one hook per
// operation, and cache invalidation on every write. Copy this file for a new feature.
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '@/shared/api/client'
import type { Item, ItemCreate, ItemStatus, ItemUpdate, Page } from '@/shared/api/types'

export type ItemFilters = { page: number; status: ItemStatus | ''; q: string; scope: 'mine' | 'all' }

export const itemKeys = {
  all: ['items'] as const,
  list: (f: ItemFilters) => ['items', 'list', f] as const,
}

export function useItems(filters: ItemFilters) {
  return useQuery({
    queryKey: itemKeys.list(filters),
    queryFn: ({ signal }) => api<Page<Item>>('/items', { query: { ...filters, per_page: 10 }, signal }),
    placeholderData: keepPreviousData,
    meta: { silent: true }, // the page renders its own error state
  })
}

export function useCreateItem() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: ItemCreate) => api<Item>('/items', { method: 'POST', body }),
    onSuccess: () => qc.invalidateQueries({ queryKey: itemKeys.all }),
  })
}

export function useUpdateItem() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: ItemUpdate & { id: string }) =>
      api<Item>(`/items/${id}`, { method: 'PATCH', body }),
    onSuccess: () => qc.invalidateQueries({ queryKey: itemKeys.all }),
  })
}

export function useDeleteItem() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => api(`/items/${id}`, { method: 'DELETE' }),
    onSuccess: () => qc.invalidateQueries({ queryKey: itemKeys.all }),
  })
}

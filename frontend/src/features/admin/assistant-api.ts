// Admin assistant data layer: users with Telegram links and bot-wide metrics.
import { useQuery } from '@tanstack/react-query'
import { api } from '@/shared/api/client'
import type { AdminStats, AdminUser } from '@/shared/api/types'

export function useAdminUsers() {
  return useQuery({
    queryKey: ['assistant', 'admin', 'users'],
    queryFn: ({ signal }) => api<AdminUser[]>('/assistant/admin/users', { signal }),
    meta: { silent: true },
  })
}

export function useAdminStats() {
  return useQuery({
    queryKey: ['assistant', 'admin', 'stats'],
    queryFn: ({ signal }) => api<AdminStats>('/assistant/admin/stats', { signal }),
    meta: { silent: true },
  })
}

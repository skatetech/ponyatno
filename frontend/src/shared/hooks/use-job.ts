import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { api } from '@/shared/api/client'
import { streamSSE } from '@/shared/api/sse'
import type { Job } from '@/shared/api/types'

export const isTerminal = (j: Job | undefined) => j?.status === 'succeeded' || j?.status === 'failed'

/**
 * Tracks a background job: loads it once, then follows the SSE progress
 * stream until the job finishes. Falls back to polling if the stream breaks.
 */
export function useJob(id: string | null | undefined) {
  const qc = useQueryClient()
  const query = useQuery({
    queryKey: ['jobs', 'detail', id],
    queryFn: () => api<Job>(`/jobs/${id}`),
    enabled: !!id,
    refetchInterval: (q) => (isTerminal(q.state.data) ? false : 5_000),
    meta: { silent: true },
  })
  const done = isTerminal(query.data)

  useEffect(() => {
    if (!id || done) return
    const ctrl = new AbortController()
    streamSSE(`/jobs/${id}/events`, { signal: ctrl.signal }, (e) => {
      if (e.event === 'job') qc.setQueryData(['jobs', 'detail', id], e.data as Job)
    })
      .catch(() => {}) // polling above covers a broken stream
      .finally(() => {
        if (!ctrl.signal.aborted) void qc.invalidateQueries({ queryKey: ['jobs', 'list'] })
      })
    return () => ctrl.abort()
  }, [id, done, qc])

  return query
}

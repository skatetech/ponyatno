import { useQuery } from '@tanstack/react-query'
import { API_URL, ApiError } from '@/shared/api/client'
import type { Readiness } from '@/shared/api/types'

/** Polls /readyz. A network error means the API is unreachable. */
export function useReadiness() {
  return useQuery({
    queryKey: ['readyz'],
    queryFn: async ({ signal }): Promise<Readiness> => {
      let res: Response
      try {
        res = await fetch(`${API_URL}/readyz`, { signal })
      } catch {
        throw new ApiError(0, 'network_error', 'Сервер недоступен')
      }
      return (await res.json()) as Readiness // 503 also carries the report
    },
    refetchInterval: (q) => (q.state.status === 'error' ? 5_000 : 30_000),
    retry: false,
    meta: { silent: true },
  })
}

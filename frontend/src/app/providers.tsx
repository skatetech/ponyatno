import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'
import { toast, Toaster } from 'sonner'
import { useBootstrapSession } from '@/features/auth/api'
import { ApiError, errorMessage } from '@/shared/api/client'
import { useTheme } from '@/shared/hooks/use-theme'

/** One toast per failed request. Queries/mutations opt out with `meta: { silent: true }`. */
function notify(err: unknown, silent: unknown) {
  if (silent) return
  if (err instanceof ApiError && err.code === 'session_expired') return // the guard redirects to /login
  toast.error(errorMessage(err), { id: err instanceof ApiError ? `${err.status}:${err.code}` : undefined })
}

export function createQueryClient() {
  return new QueryClient({
    queryCache: new QueryCache({ onError: (err, query) => notify(err, query.meta?.silent) }),
    mutationCache: new MutationCache({
      onError: (err, _v, _c, mutation) => notify(err, mutation.meta?.silent),
    }),
    defaultOptions: {
      queries: {
        staleTime: 15_000,
        refetchOnWindowFocus: false,
        // Do not hammer the API when it tells us to back off or the request is simply wrong.
        retry: (count, err) =>
          !(err instanceof ApiError && err.status >= 400 && err.status < 500) && count < 1,
        retryDelay: (attempt, err) =>
          err instanceof ApiError && err.retryAfter
            ? err.retryAfter * 1000
            : Math.min(1000 * 2 ** attempt, 5000),
      },
      mutations: { retry: false },
    },
  })
}

function Session({ children }: { children: ReactNode }) {
  useBootstrapSession()
  const { theme } = useTheme()
  return (
    <>
      {children}
      <Toaster theme={theme} position="top-right" richColors closeButton />
    </>
  )
}

export function Providers({ children }: { children: ReactNode }) {
  const [client] = useState(createQueryClient)
  return (
    <QueryClientProvider client={client}>
      <Session>{children}</Session>
    </QueryClientProvider>
  )
}

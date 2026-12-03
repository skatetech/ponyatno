import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'
import { Toaster } from 'sonner'
import { useBootstrapSession } from '@/features/auth/api'

export function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: 15_000 },
      mutations: { retry: false },
    },
  })
}
function Session({ children }: { children: ReactNode }) {
  useBootstrapSession()
  return (
    <>
      {children}
      <Toaster theme="dark" richColors closeButton />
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

import { QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { Toaster } from 'sonner'
import { createQueryClient } from '@/app/providers'
import { AppRoutes } from '@/app/router'
import { useAuthStore } from '@/features/auth/store'
import type { Me } from '@/shared/api/types'

/** Puts the store into a signed-in (user) or guest (null) state. */
export function signIn(user: Me | null, token = 'access-1') {
  useAuthStore.setState(
    user
      ? { status: 'authenticated', accessToken: token, user }
      : { status: 'guest', accessToken: null, user: null },
  )
}

function Wrapper({ children, route }: { children: ReactNode; route: string }) {
  return (
    <QueryClientProvider client={createQueryClient()}>
      <MemoryRouter initialEntries={[route]}>{children}</MemoryRouter>
      <Toaster />
    </QueryClientProvider>
  )
}

/** Renders the real route tree at `route`. */
export function renderApp(route: string) {
  return render(
    <Wrapper route={route}>
      <AppRoutes />
    </Wrapper>,
  )
}

export function renderWith(ui: ReactNode, route = '/') {
  return render(<Wrapper route={route}>{ui}</Wrapper>)
}

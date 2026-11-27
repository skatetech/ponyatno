import { create } from 'zustand'
import type { Me, TokenResponse } from '@/shared/api/types'

type AuthState = {
  /** `loading` until the first refresh attempt finishes. */
  status: 'loading' | 'authenticated' | 'guest'
  /** Kept in memory only: never written to localStorage. */
  accessToken: string | null
  user: Me | null
  setSession: (t: TokenResponse) => void
  setUser: (u: Me) => void
  clear: () => void
}

export const useAuthStore = create<AuthState>((set) => ({
  status: 'loading',
  accessToken: null,
  user: null,
  setSession: (t) => set({ status: 'authenticated', accessToken: t.access_token, user: t.user }),
  setUser: (user) => set({ user }),
  clear: () => set({ status: 'guest', accessToken: null, user: null }),
}))

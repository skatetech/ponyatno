import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { api, ApiError, refreshAccessToken } from '@/shared/api/client'
import type { LoginRequest, RegisterRequest, TokenResponse } from '@/shared/api/types'
import { useAuthStore } from './store'

/** Restores the session from the refresh cookie once, when the app starts. */
export function useBootstrapSession() {
  useEffect(() => {
    if (useAuthStore.getState().status !== 'loading') return
    refreshAccessToken()
      .then((token) => {
        if (!token) useAuthStore.getState().clear()
      })
      .catch(() => useAuthStore.getState().clear()) // API is down: continue as guest
  }, [])
}

export function useLogin() {
  return useMutation({
    mutationFn: (body: LoginRequest) =>
      api<TokenResponse>('/auth/login', { method: 'POST', body, auth: false }),
    onSuccess: (data) => useAuthStore.getState().setSession(data),
    meta: { silent: true }, // the form shows the error itself
  })
}

export function useRegister() {
  return useMutation({
    mutationFn: (body: RegisterRequest) =>
      api<TokenResponse>('/auth/register', { method: 'POST', body, auth: false }),
    onSuccess: (data) => useAuthStore.getState().setSession(data),
    meta: { silent: true },
  })
}

export function useLogout() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (everywhere: boolean = false) => {
      try {
        await api(everywhere ? '/auth/logout-all' : '/auth/logout', { method: 'POST', auth: everywhere })
      } catch (e) {
        // Logging out locally must always work, even if the API is unreachable.
        if (!(e instanceof ApiError)) throw e
      }
    },
    onSettled: () => {
      useAuthStore.getState().clear()
      qc.clear()
    },
    meta: { silent: true },
  })
}

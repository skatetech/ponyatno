import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { api, ApiError, refreshAccessToken, telegramWebApp } from '@/shared/api/client'
import type { LoginRequest, RegisterRequest, TokenResponse } from '@/shared/api/types'
import { useAuthStore } from './store'

let bootstrap: Promise<unknown> | undefined

/** Opens a Telegram session in the Mini App, or restores the browser session. */
export function useBootstrapSession() {
  useEffect(() => {
    if (useAuthStore.getState().status !== 'loading' || bootstrap) return
    const webApp = telegramWebApp()
    webApp?.ready()
    bootstrap = (
      webApp?.initData
        ? api<TokenResponse>('/auth/telegram/mini-app', {
            method: 'POST',
            body: { init_data: webApp.initData },
            auth: false,
          })
            .then((session) => useAuthStore.getState().setSession(session))
            .catch(async (err: unknown) => {
              if (!(err instanceof ApiError) || err.code !== 'telegram_init_expired') throw err
              if (!(await refreshAccessToken())) useAuthStore.getState().clear()
            })
        : refreshAccessToken().then((token) => {
            if (!token) useAuthStore.getState().clear()
          })
    )
      .catch(() => useAuthStore.getState().clear())
      .finally(() => {
        bootstrap = undefined
      })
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
        const logout = telegramWebApp()?.initData ? '/auth/telegram/mini-app/logout' : '/auth/logout'
        await api(everywhere ? '/auth/logout-all' : logout, { method: 'POST', auth: everywhere })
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

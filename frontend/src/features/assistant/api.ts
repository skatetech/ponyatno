// Data layer for the assistant settings page: status, Telegram linking, Google OAuth.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { api, telegramWebApp } from '@/shared/api/client'
import type { AssistantStatus, GoogleAuthURL, LinkRequest } from '@/shared/api/types'

export const assistantKeys = {
  status: ['assistant', 'status'] as const,
  calendars: ['assistant', 'google-calendars'] as const,
}

export function useAssistantStatus() {
  return useQuery({
    queryKey: assistantKeys.status,
    queryFn: ({ signal }) => api<AssistantStatus>('/assistant/status', { signal }),
    meta: { silent: true },
    refetchInterval: (query) => (query.state.data?.google_connected === false ? 5000 : false),
  })
}

// OAuth completes in another browser; the Mini App may stay mounted underneath it.
export function useRefreshAssistantOnReturn() {
  const qc = useQueryClient()
  useEffect(() => {
    const refresh = () => {
      if (document.visibilityState === 'hidden') return
      void qc.invalidateQueries({ queryKey: ['assistant'] })
    }
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [qc])
}

export function useLinkTelegram() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: LinkRequest) => api<AssistantStatus>('/assistant/link', { method: 'POST', body }),
    onSuccess: (s) => qc.setQueryData(assistantKeys.status, s),
  })
}

export function useGoogleConnect() {
  return useMutation({
    mutationFn: async (telegramState?: string) => {
      const app = telegramWebApp()
      const { url } = telegramState
        ? await api<GoogleAuthURL>('/assistant/google/telegram-auth-url', { query: { state: telegramState } })
        : await api<GoogleAuthURL>('/assistant/google/auth-url', {
            query: app?.initData ? { client: 'mini-app' } : undefined,
          })
      if (app?.initData) app.openLink(url)
      else window.location.assign(url)
    },
  })
}

export function useGoogleCalendars() {
  return useQuery({
    queryKey: assistantKeys.calendars,
    queryFn: ({ signal }) =>
      api<import('@/shared/api/types').CalendarSettings>('/assistant/google/calendars', { signal }),
  })
}
export function useSaveGoogleCalendars() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: import('@/shared/api/types').SetCalendarsRequest) =>
      api<import('@/shared/api/types').CalendarSettings>('/assistant/google/calendars', {
        method: 'PUT',
        body,
      }),
    onSuccess: (settings) => {
      qc.setQueryData(assistantKeys.calendars, settings)
      void qc.invalidateQueries({ queryKey: assistantKeys.status })
    },
  })
}

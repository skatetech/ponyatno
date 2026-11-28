// Data layer for the assistant settings page: status, Telegram linking, Google OAuth.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, telegramWebApp } from '@/shared/api/client'
import type { AssistantStatus, GoogleAuthURL, LinkRequest } from '@/shared/api/types'

export const assistantKeys = {
  status: ['assistant', 'status'] as const,
}

export function useAssistantStatus() {
  return useQuery({
    queryKey: assistantKeys.status,
    queryFn: ({ signal }) => api<AssistantStatus>('/assistant/status', { signal }),
    meta: { silent: true },
  })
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

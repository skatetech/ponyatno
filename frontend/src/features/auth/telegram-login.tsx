import { useEffect, useRef } from 'react'
import { useNavigate } from 'react-router'
import { toast } from 'sonner'
import { api } from '@/shared/api/client'
import type { TokenResponse } from '@/shared/api/types'
import { useAuthStore } from './store'

declare global {
  interface Window {
    __tgAuth?: (user: unknown) => void
  }
}

// TelegramLoginButton renders the official Telegram Login Widget when enabled.
export function TelegramLoginButton() {
  const ref = useRef<HTMLDivElement>(null)
  const navigate = useNavigate()

  useEffect(() => {
    let cancelled = false
    api<{ enabled: boolean; bot_username: string }>('/auth/telegram/config', { auth: false })
      .then((cfg) => {
        if (cancelled || !cfg.enabled || !ref.current) return
        window.__tgAuth = (user) => {
          api<TokenResponse>('/auth/telegram', { method: 'POST', body: user, auth: false })
            .then((data) => {
              useAuthStore.getState().setSession(data)
              navigate('/dashboard')
            })
            .catch((e) => toast.error(e instanceof Error ? e.message : 'Ошибка входа через Telegram'))
        }
        const s = document.createElement('script')
        s.src = 'https://telegram.org/js/telegram-widget.js?22'
        s.async = true
        s.setAttribute('data-telegram-login', cfg.bot_username)
        s.setAttribute('data-size', 'large')
        s.setAttribute('data-onauth', '__tgAuth(user)')
        s.setAttribute('data-request-access', 'write')
        ref.current?.appendChild(s)
      })
      .catch(() => {})
    return () => {
      cancelled = true
    }
  }, [navigate])

  return <div ref={ref} className="flex justify-center" />
}

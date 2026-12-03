import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { CalendarDays, Check, Mail, MessageCircle, ArrowUpRight } from 'lucide-react'
import { toast } from 'sonner'
import { useAuthStore } from '@/features/auth/store'
import { errorMessage } from '@/shared/api/client'
import { CalendarSelector } from './calendar-settings'
import { useAssistantStatus, useGoogleConnect, useLinkTelegram, useRefreshAssistantOnReturn } from './api'

function Connection({
  icon,
  title,
  connected,
  children,
}: {
  icon: ReactNode
  title: string
  connected: boolean
  children: ReactNode
}) {
  return (
    <section className="card connection">
      <div className="card-heading">
        <span className="service-icon">{icon}</span>
        <h2>{title}</h2>
        <span className={`badge ${connected ? 'connected' : ''}`}>
          {connected && <Check size={12} />}
          {connected ? 'Подключён' : 'Не подключён'}
        </span>
      </div>
      {children}
    </section>
  )
}
export default function AssistantPage() {
  useRefreshAssistantOnReturn()
  const status = useAssistantStatus()
  const link = useLinkTelegram()
  const connect = useGoogleConnect()
  const canWrite = useAuthStore((s) => s.user?.permissions.includes('assistant:write') ?? false)
  const [params, setParams] = useSearchParams()
  const [code, setCode] = useState(params.get('code') ?? '')
  const googleState = params.get('google_state')
  useEffect(() => {
    if (!params.has('connected') && !params.has('error')) return
    if (params.has('connected')) {
      toast.success('Google подключён')
      void status.refetch()
    }
    if (params.has('error')) toast.error('Не удалось подключить Google. Попробуйте ещё раз.')
    setParams(
      (previous) => {
        const next = new URLSearchParams(previous)
        next.delete('connected')
        next.delete('error')
        return next
      },
      { replace: true },
    )
  }, [params, setParams, status])
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    try {
      await link.mutateAsync({ code: code.trim() })
      setCode('')
      setParams(
        (previous) => {
          const next = new URLSearchParams(previous)
          next.delete('code')
          return next
        },
        { replace: true },
      )
    } catch {
      /* The form displays the mutation error. */
    }
  }
  if (status.isPending) return <p role="status">Загружаем подключения…</p>
  if (status.isError)
    return (
      <section className="card" role="alert">
        <h1>Не удалось загрузить подключения</h1>
        <p>{errorMessage(status.error)}</p>
        <button onClick={() => void status.refetch()}>Повторить</button>
      </section>
    )
  const s = status.data
  return (
    <>
      <div className="connections">
        {!s.telegram_linked && (
          <Connection icon={<MessageCircle />} title="Telegram" connected={false}>
            <p>Отправьте боту /link и введите полученный код.</p>
            {canWrite && !s.telegram_linked && (
              <form onSubmit={submit} className="stack">
                <label>
                  Код привязки
                  <input
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                    autoComplete="off"
                    placeholder="Код из Telegram"
                    required
                    maxLength={256}
                  />
                </label>
                <button disabled={link.isPending || !code.trim()}>
                  {link.isPending ? 'Подключаем…' : 'Подключить Telegram'}
                  <ArrowUpRight size={16} />
                </button>
                {link.isError && (
                  <p role="alert" className="error">
                    {errorMessage(link.error)}
                  </p>
                )}
              </form>
            )}
          </Connection>
        )}
        <Connection icon={<Mail />} title="Google" connected={s.google_connected}>
          {s.google_connected && <p className="account-email">{s.google_email}</p>}
          <div className="capabilities">
            <span>
              <Mail size={16} />
              Чтение Gmail
            </span>
            <span>
              <CalendarDays size={16} />
              События Calendar
            </span>
          </div>
          <p>Ассистент сможет читать почту, просматривать, создавать, переносить и удалять встречи.</p>
          {s.google_connected && <CalendarSelector canWrite={canWrite} />}
          {canWrite && (
            <button
              className={s.google_connected && !googleState ? 'button-secondary' : ''}
              disabled={connect.isPending}
              onClick={() => connect.mutate(googleState ?? undefined)}
            >
              {connect.isPending
                ? 'Открываем Google…'
                : googleState
                  ? 'Продолжить подключение'
                  : s.google_connected
                    ? 'Подключить Google заново'
                    : 'Подключить Google'}
              <ArrowUpRight size={16} />
            </button>
          )}
          {connect.isError && (
            <p role="alert" className="error">
              {errorMessage(connect.error)}
            </p>
          )}
        </Connection>
      </div>
      {!canWrite && (
        <p className="notice">
          У вас есть доступ к просмотру. Для подключения аккаунтов обратитесь к администратору.
        </p>
      )}
    </>
  )
}

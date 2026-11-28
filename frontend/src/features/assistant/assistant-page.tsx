import { Check, Link2, Mail, MessageSquare, Mic, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'
import { toast } from 'sonner'
import { useCan } from '@/features/auth/permissions'
import { Button } from '@/shared/ui/button'
import { Input } from '@/shared/ui/input'
import { Field } from '@/shared/ui/label'
import { ErrorState, LoadingState, PageHeader } from '@/shared/ui/states'
import { useAssistantStatus, useGoogleConnect, useLinkTelegram } from './api'
import { AssistantLists } from './list-panel'

import { MemoryPanel } from '@/features/agent/panels'
import { ImapPanel } from './imap-panel'

function StatusRow({
  ok,
  icon: Icon,
  label,
  detail,
}: {
  ok: boolean
  icon: typeof Check
  label: string
  detail?: string
}) {
  return (
    <div className="flex items-center gap-3 rounded-lg border p-3">
      <Icon className="size-5 text-muted-foreground" />
      <div className="flex-1">
        <p className="font-medium">{label}</p>
        {detail && <p className="text-xs text-muted-foreground">{detail}</p>}
      </div>
      {ok ? <Check className="size-5 text-success" /> : <X className="size-5 text-muted-foreground" />}
    </div>
  )
}

export default function AssistantPage() {
  const status = useAssistantStatus()
  const link = useLinkTelegram()
  const connect = useGoogleConnect()
  const [params, setParams] = useSearchParams()
  const [code, setCode] = useState(params.get('code') ?? '')
  const [showLists, setShowLists] = useState(false)
  const [showMemory, setShowMemory] = useState(false)
  const [showImap, setShowImap] = useState(false)
  const canUseAgent = useCan('agent:use')
  const canWrite = useCan('assistant:write')
  const googleState = params.get('google_state')
  useEffect(() => {
    if (params.get('connected')) {
      toast.success('Google подключён')
      params.delete('connected')
      setParams(params, { replace: true })
      status.refetch()
    }
    if (params.get('error')) {
      toast.error('Не удалось подключить Google')
      params.delete('error')
      setParams(params, { replace: true })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  if (status.isPending) return <LoadingState />
  if (status.isError || !status.data)
    return <ErrorState error={status.error} onRetry={() => status.refetch()} />
  const s = status.data

  return (
    <>
      <PageHeader
        title="Ассистент"
        description="Персональный AI-ассистент в Telegram: календари, почта, списки и будильники. Привяжите аккаунты ниже."
      />
      <div className="grid max-w-2xl gap-3">
        <StatusRow
          ok={s.telegram_linked}
          icon={MessageSquare}
          label="Telegram"
          detail={s.telegram_linked ? 'Аккаунт привязан' : 'Отправьте боту /link и вставьте код'}
        />
        <StatusRow
          ok={s.google_connected}
          icon={Mail}
          label="Google (Календарь + Почта)"
          detail={s.google_connected ? s.google_email : 'Не подключён'}
        />
        <StatusRow
          ok={s.stt_enabled}
          icon={Mic}
          label="Распознавание голоса (STT)"
          detail={s.stt_enabled ? 'Включено' : 'Выключено (STT_PROVIDER)'}
        />

        {canWrite && !s.telegram_linked && (
          <div className="rounded-lg border p-4">
            <Field label="Код привязки из /link" htmlFor="link-code">
              <div className="flex gap-2">
                <Input
                  id="link-code"
                  value={code}
                  onChange={(e) => setCode(e.target.value)}
                  placeholder="Вставьте код"
                />
                <Button
                  disabled={link.isPending || !code.trim()}
                  onClick={() =>
                    link.mutate(
                      { code },
                      {
                        onSuccess: () => {
                          toast.success('Telegram привязан')
                          setCode('')
                          params.delete('code')
                          setParams(params, { replace: true })
                        },
                        onError: (e) => toast.error(e instanceof Error ? e.message : 'Ошибка'),
                      },
                    )
                  }
                >
                  <Link2 /> Привязать
                </Button>
              </div>
            </Field>
          </div>
        )}

        {canWrite && (!s.google_connected || googleState) && (
          <div className="rounded-lg border p-4">
            <p className="mb-2 text-sm text-muted-foreground">
              Подключите Google, чтобы ассистент читал календари (рабочий и семейный) и непрочитанные письма.
            </p>
            <Button
              disabled={connect.isPending}
              onClick={() =>
                connect.mutate(googleState ?? undefined, {
                  onError: (e) => toast.error(e instanceof Error ? e.message : 'Ошибка'),
                })
              }
            >
              {googleState ? 'Продолжить подключение из Telegram' : 'Подключить Google'}
            </Button>
          </div>
        )}

        <Button variant="outline" aria-expanded={showImap} onClick={() => setShowImap(!showImap)}>
          Настроить IMAP
        </Button>
        {showImap && <ImapPanel canWrite={canWrite} />}
        {canUseAgent && (
          <Button variant="outline" aria-expanded={showMemory} onClick={() => setShowMemory(!showMemory)}>
            Память агента
          </Button>
        )}
        {canUseAgent && showMemory && <MemoryPanel />}
        {showLists ? (
          <AssistantLists />
        ) : (
          <Button variant="outline" onClick={() => setShowLists(true)}>
            Открыть списки
          </Button>
        )}

        {s.google_connected && (s.work_calendar_id || s.family_calendar_id) && (
          <div className="rounded-lg border p-4 text-sm text-muted-foreground">
            <p>Рабочий календарь: {s.work_calendar_id || '—'}</p>
            <p>Семейный календарь: {s.family_calendar_id || '—'}</p>
          </div>
        )}
      </div>
    </>
  )
}

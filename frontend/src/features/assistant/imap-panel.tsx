import { useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api, errorMessage } from '@/shared/api/client'
import type { ImapLogin, ImapStatus } from '@/shared/api/types'
import { Input } from '@/shared/ui/input'
import { Button } from '@/shared/ui/button'
import { ErrorState, LoadingState } from '@/shared/ui/states'

export function ImapPanel({ canWrite }: { canWrite: boolean }) {
  const mailbox = useQuery({
    queryKey: ['assistant', 'imap'],
    queryFn: ({ signal }) => api<ImapStatus>('/assistant/imap', { signal }),
  })
  const [provider, setProvider] = useState<ImapLogin['provider']>('yandex')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form)
    const body: ImapLogin = {
      provider,
      email: String(data.get('email')).trim(),
      password: String(data.get('password')),
    }
    await update(async () => {
      await api('/assistant/imap', { method: 'PUT', body })
      form.reset()
    })
  }
  async function update(operation: () => Promise<unknown>) {
    setPending(true)
    setError('')
    try {
      await operation()
      await mailbox.refetch()
    } catch (e) {
      setError(errorMessage(e))
    } finally {
      setPending(false)
    }
  }
  if (mailbox.isPending) return <LoadingState />
  if (mailbox.isError) return <ErrorState error={mailbox.error} onRetry={() => mailbox.refetch()} />
  return (
    <section className="grid gap-3 rounded-lg border p-4">
      <h2 className="font-medium">Почта по IMAP</h2>
      {mailbox.data.email ? (
        <>
          <p>Ассистент читает непрочитанные письма в {mailbox.data.email}.</p>
          {canWrite && (
            <Button
              variant="outline"
              disabled={pending}
              onClick={() => update(() => api('/assistant/imap', { method: 'DELETE' }))}
            >
              Отключить ящик
            </Button>
          )}
        </>
      ) : canWrite ? (
        <form onSubmit={save} className="grid gap-3">
          <p className="text-sm text-muted-foreground">
            Выберите ящик для команды /mail и вопросов агенту. Включите IMAP в настройках почты и создайте
            пароль приложения.
          </p>
          <label>
            Почтовый сервис{' '}
            <select value={provider} onChange={(e) => setProvider(e.target.value as ImapLogin['provider'])}>
              <option value="yandex">Яндекс</option>
              <option value="google">Gmail</option>
            </select>
          </label>
          <label>
            Адрес почты
            <Input type="email" name="email" required />
          </label>
          <label>
            Пароль приложения
            <Input type="password" name="password" autoComplete="off" required />
          </label>
          <Button type="submit" disabled={pending}>{pending ? 'Подключение…' : 'Подключить ящик'}</Button>
        </form>
      ) : (
        <p>Ящик не подключён</p>
      )}
      {error && <p role="alert">{error}</p>}
    </section>
  )
}

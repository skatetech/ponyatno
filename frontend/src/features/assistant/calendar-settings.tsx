import { toast } from 'sonner'
import { useState, type FormEvent } from 'react'
import type { CalendarSettings } from '@/shared/api/types'
import { errorMessage } from '@/shared/api/client'
import { useGoogleCalendars, useSaveGoogleCalendars } from './api'

export function CalendarSelector({ canWrite }: { canWrite: boolean }) {
  const calendars = useGoogleCalendars()
  if (calendars.isPending) return <p role="status">Загружаем ваши календари…</p>
  if (calendars.isError)
    return (
      <div className="calendar-settings">
        <p role="alert" className="error">
          {errorMessage(calendars.error)}
        </p>
        <p>
          Если Google был подключён раньше, нажмите «Подключить Google заново» и разрешите просмотр списка
          календарей.
        </p>
        <button className="button-secondary" onClick={() => void calendars.refetch()}>
          Обновить список календарей
        </button>
      </div>
    )
  return (
    <CalendarForm
      key={`${calendars.data.work_calendar_id}:${calendars.data.family_calendar_id}`}
      settings={calendars.data}
      canWrite={canWrite}
      onRefresh={() => void calendars.refetch()}
    />
  )
}
function CalendarForm({
  settings,
  canWrite,
  onRefresh,
}: {
  settings: CalendarSettings
  canWrite: boolean
  onRefresh: () => void
}) {
  const [work, setWork] = useState(settings.work_calendar_id)
  const [family, setFamily] = useState(settings.family_calendar_id)
  const [saved, setSaved] = useState(false)
  const save = useSaveGoogleCalendars()
  const same = work !== '' && work === family
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!work || !family || same) return
    try {
      await save.mutateAsync({ work_calendar_id: work, family_calendar_id: family })
      setSaved(true)
      toast.success('Календари сохранены')
    } catch {
      /* The form displays API errors. */
    }
  }
  return (
    <form className="stack calendar-settings" onSubmit={submit}>
      <h3>Ваши календари</h3>
      <p>
        Выберите два разных календаря: рабочий — для деловых встреч, семейный — для личных событий и семьи.
      </p>
      {settings.items.length < 2 && (
        <p role="alert">
          Нужно два календаря с правом изменения событий. Создайте второй в Google Calendar или получите
          доступ к семейному, затем обновите список.
        </p>
      )}
      <label>
        Рабочий календарь
        <select
          value={work}
          disabled={!canWrite || save.isPending}
          required
          onChange={(e) => {
            setWork(e.target.value)
            setSaved(false)
          }}
        >
          <option value="">Выберите календарь</option>
          {settings.items.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      </label>
      <label>
        Семейный календарь
        <select
          value={family}
          disabled={!canWrite || save.isPending}
          required
          onChange={(e) => {
            setFamily(e.target.value)
            setSaved(false)
          }}
        >
          <option value="">Выберите календарь</option>
          {settings.items.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      </label>
      {same && (
        <p role="alert" className="error">
          Рабочий и семейный календари должны различаться.
        </p>
      )}
      {canWrite && (
        <button disabled={save.isPending || !work || !family || same || settings.items.length < 2}>
          {save.isPending ? 'Сохраняем…' : 'Сохранить календари'}
        </button>
      )}
      <button type="button" className="button-secondary" onClick={onRefresh}>
        Обновить список календарей
      </button>
      {save.isError && (
        <p role="alert" className="error">
          {errorMessage(save.error)}
        </p>
      )}
      {saved && <p role="status">Календари сохранены.</p>}
    </form>
  )
}

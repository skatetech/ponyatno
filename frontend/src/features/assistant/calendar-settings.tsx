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
      key={JSON.stringify(calendars.data.selected)}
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
  const [ids, setIDs] = useState(settings.selected.map((c) => c.id))
  const [saved, setSaved] = useState(false)
  const save = useSaveGoogleCalendars()
  const invalid = ids.some((id) => !id) || new Set(ids).size !== ids.length
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (invalid) return
    try {
      await save.mutateAsync({ calendar_ids: ids })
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
        Добавьте нужные календари. Ассистент выберет подходящий по названию и смыслу события, а если не уверен
        — спросит.
      </p>
      {settings.items.length === 0 && (
        <p role="alert">
          Нет календарей с правом изменения событий. Создайте календарь в Google Calendar или получите доступ,
          затем обновите список.
        </p>
      )}
      {ids.length === 0 && <p>Пока нет подключённых календарей. Нажмите «+ Добавить календарь».</p>}
      {ids.map((id, index) => (
        <div className="calendar-row" key={index}>
          <label>
            Календарь {index + 1}
            <select
              value={id}
              disabled={!canWrite || save.isPending}
              required
              onChange={(e) => {
                setIDs(ids.map((value, i) => (i === index ? e.target.value : value)))
                setSaved(false)
              }}
            >
              <option value="">Выберите календарь</option>
              {settings.items.map((c) => (
                <option key={c.id} value={c.id} disabled={c.id !== id && ids.includes(c.id)}>
                  {c.name}
                </option>
              ))}
            </select>
          </label>
          {canWrite && (
            <button
              type="button"
              className="button-secondary calendar-remove"
              aria-label={`Убрать календарь ${index + 1}`}
              disabled={save.isPending}
              onClick={() => {
                setIDs(ids.filter((_, i) => i !== index))
                setSaved(false)
              }}
            >
              ×
            </button>
          )}
        </div>
      ))}
      {canWrite && (
        <>
          <button
            type="button"
            className="button-secondary"
            disabled={save.isPending || ids.length >= settings.items.length || ids.includes('')}
            onClick={() => {
              setIDs([...ids, ''])
              setSaved(false)
            }}
          >
            + Добавить календарь
          </button>
          <button disabled={save.isPending || invalid}>
            {save.isPending ? 'Сохраняем…' : 'Сохранить календари'}
          </button>
        </>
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

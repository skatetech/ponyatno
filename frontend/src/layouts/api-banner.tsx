import { WifiOff } from 'lucide-react'
import { API_URL } from '@/shared/api/client'
import { useReadiness } from '@/shared/hooks/use-readiness'

/** Shown on every page when the backend cannot be reached, instead of a blank screen. */
export function ApiBanner() {
  const { isError } = useReadiness()
  if (!isError) return null
  return (
    <div
      role="alert"
      className="flex items-center justify-center gap-2 bg-destructive px-4 py-2 text-center text-sm text-white"
    >
      <WifiOff className="size-4 shrink-0" />
      <span>
        API недоступен по адресу <code className="font-mono">{API_URL}</code>. Запустите backend (
        <code>make backend</code>) или проверьте <code>VITE_API_URL</code>.
      </span>
    </div>
  )
}

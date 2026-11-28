import { useAuthStore } from '@/features/auth/store'
import type { ApiErrorBody, TokenResponse } from './types'

export const API_URL = (import.meta.env.VITE_API_URL ?? 'http://localhost:8080').replace(/\/$/, '')
export const API_BASE = `${API_URL}/api/v1`

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly details?: unknown
  /** Seconds from the Retry-After header (429 / 503). */
  readonly retryAfter?: number

  constructor(status: number, code: string, message: string, details?: unknown, retryAfter?: number) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.details = details
    this.retryAfter = retryAfter
  }

  /** Field errors from a 422 validation response. */
  get fields(): Record<string, string> {
    return this.code === 'validation_failed' && this.details && typeof this.details === 'object'
      ? (this.details as Record<string, string>)
      : {}
  }
}

/** Human-readable text for toasts and error states. */
export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 0) return 'Сервер недоступен. Проверьте, что API запущен.'
    if (err.status === 429)
      return `Слишком много запросов.${err.retryAfter ? ` Повторите через ${err.retryAfter} с.` : ''}`
    if (err.code === 'overloaded' || err.code === 'queue_unavailable')
      return `Сервис перегружен.${err.retryAfter ? ` Повторите через ${err.retryAfter} с.` : ' Повторите позже.'}`
    if (err.status === 403) return `Недостаточно прав: ${err.message}`
    return err.message
  }
  return err instanceof Error ? err.message : 'Неизвестная ошибка'
}

async function toApiError(res: Response): Promise<ApiError> {
  let body: Partial<ApiErrorBody> = {}
  try {
    body = await res.json()
  } catch {
    // non-JSON error (proxy page etc.)
  }
  const retry = Number(res.headers.get('Retry-After'))
  return new ApiError(
    res.status,
    body.error?.code ?? 'http_error',
    body.error?.message ?? `HTTP ${res.status}`,
    body.error?.details,
    Number.isFinite(retry) && retry > 0 ? retry : undefined,
  )
}

async function rawFetch(url: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(url, init)
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') throw e
    throw new ApiError(0, 'network_error', 'Сервер недоступен')
  }
}

// ---- refresh: one request at a time, everyone else awaits the same promise ----

type TelegramWebApp = { initData: string; ready: () => void; openLink: (url: string) => void }

export function isMiniAppPath() {
  return /^\/mini-app(?:\/|$)/.test(window.location.pathname)
}

export function telegramWebApp() {
  return (window as Window & { Telegram?: { WebApp?: TelegramWebApp } }).Telegram?.WebApp
}

let refreshing: Promise<string | null> | null = null

async function doRefresh(): Promise<string | null> {
  for (let attempt = 0; attempt < 2; attempt++) {
    const initData = telegramWebApp()?.initData
    if (isMiniAppPath() && !initData) return null
    const endpoint = initData ? '/auth/telegram/mini-app/refresh' : '/auth/refresh'
    const res = await rawFetch(`${API_BASE}${endpoint}`, {
      method: 'POST',
      credentials: 'include',
      ...(initData
        ? { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ init_data: initData }) }
        : {}),
    })
    if (res.ok) {
      const data = (await res.json()) as TokenResponse
      useAuthStore.getState().setSession(data)
      return data.access_token
    }
    // Another tab is refreshing right now: the cookie is already rotated, retry once.
    if (res.status === 409 && attempt === 0) {
      await new Promise((r) => setTimeout(r, 400))
      continue
    }
    if (res.status === 401) return null
    throw await toApiError(res)
  }
  return null
}

/** Refreshes the access token. Parallel callers share a single request. */
export function refreshAccessToken(): Promise<string | null> {
  refreshing ??= doRefresh().finally(() => {
    refreshing = null
  })
  return refreshing
}

export type RequestOptions = {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'
  body?: unknown
  query?: Record<string, string | number | boolean | undefined | null>
  signal?: AbortSignal
  /** false for public endpoints: no Authorization header, no refresh on 401. */
  auth?: boolean
}

export function buildUrl(path: string, query?: RequestOptions['query']) {
  // An empty VITE_API_URL means "same origin" (frontend and API behind one proxy).
  const url = new URL(API_BASE + path, window.location.origin)
  for (const [k, v] of Object.entries(query ?? {})) {
    if (v !== undefined && v !== null && v !== '') url.searchParams.set(k, String(v))
  }
  return url.toString()
}

function buildInit(opts: RequestOptions, token: string | null): RequestInit {
  const headers: Record<string, string> = {}
  let body: BodyInit | undefined
  if (opts.body instanceof FormData) {
    body = opts.body
  } else if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(opts.body)
  }
  if (token) headers.Authorization = `Bearer ${token}`
  return { method: opts.method ?? 'GET', headers, body, signal: opts.signal, credentials: 'include' }
}

/**
 * Sends a request with the access token. On 401 it refreshes once and repeats
 * the request; if the refresh fails the session is cleared (guards redirect to /login).
 */
export async function authorizedFetch(path: string, opts: RequestOptions = {}): Promise<Response> {
  const useAuth = opts.auth !== false
  const url = buildUrl(path, opts.query)
  const token = useAuth ? useAuthStore.getState().accessToken : null
  let res = await rawFetch(url, buildInit(opts, token))
  if (res.status === 401 && useAuth) {
    const fresh = await refreshAccessToken()
    if (!fresh) {
      useAuthStore.getState().clear()
      throw new ApiError(401, 'session_expired', 'Сессия истекла, войдите снова')
    }
    res = await rawFetch(url, buildInit(opts, fresh))
  }
  if (!res.ok) throw await toApiError(res)
  return res
}

/** JSON request helper used by every feature. */
export async function api<T = void>(path: string, opts: RequestOptions = {}): Promise<T> {
  const res = await authorizedFetch(path, opts)
  if (res.status === 204) return undefined as T
  return (await res.json()) as T
}

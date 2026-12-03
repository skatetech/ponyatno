import { http, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import type { Me, TokenResponse } from '@/shared/api/types'

export const API = 'http://localhost:8080/api/v1'

// /readyz is polled by the layout banner on every page.
export const server = setupServer(
  http.get(`${API}/assistant/google/calendars`, () =>
    HttpResponse.json({ items: [], work_calendar_id: '', family_calendar_id: '' }),
  ),
  http.get('http://localhost:8080/readyz', () => HttpResponse.json({ status: 'ok', checks: {} })),
)

export function makeUser(permissions: string[] = [], over: Partial<Me> = {}): Me {
  return {
    id: '11111111-1111-4111-8111-111111111111',
    email: 'user@local.dev',
    name: 'Test User',
    is_active: true,
    created_at: '2026-01-01T00:00:00Z',
    roles: ['user'],
    permissions,
    ...over,
  }
}

export function tokenResponse(user: Me, token = 'access-1'): TokenResponse {
  return { access_token: token, token_type: 'Bearer', expires_in: 900, user }
}

export function apiError(
  status: number,
  code: string,
  message = code,
  details?: unknown,
  headers?: Record<string, string>,
) {
  return HttpResponse.json({ error: { code, message, details } }, { status, headers })
}

/** Builds a text/event-stream response from [event, data] pairs. */
export function sseResponse(events: [string, unknown][], opts: { hang?: boolean } = {}) {
  const enc = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(enc.encode(': ping\n\n'))
      for (const [event, data] of events) {
        controller.enqueue(enc.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`))
      }
      if (!opts.hang) controller.close()
    },
  })
  return new HttpResponse(stream, { headers: { 'Content-Type': 'text/event-stream' } })
}

import { http, HttpResponse } from 'msw'
import { useAuthStore } from '@/features/auth/store'
import { API, apiError, makeUser, server, tokenResponse } from '@/test/server'
import { signIn } from '@/test/render'
import { api, ApiError, errorMessage } from './client'

const user = makeUser(['items:read'])

/** /items accepts only `fresh`; anything else is an expired token. */
function itemsHandler(seen: string[]) {
  return http.get(`${API}/items`, ({ request }) => {
    const auth = request.headers.get('Authorization') ?? ''
    seen.push(auth)
    return auth === 'Bearer fresh'
      ? HttpResponse.json({ items: [], meta: { page: 1, per_page: 20, total: 0 } })
      : apiError(401, 'invalid_token')
  })
}

describe('api client', () => {
  it('refreshes once for parallel 401s and repeats every request', async () => {
    signIn(user, 'expired')
    const seen: string[] = []
    let refreshCalls = 0
    server.use(
      itemsHandler(seen),
      http.post(`${API}/auth/refresh`, async () => {
        refreshCalls++
        await new Promise((r) => setTimeout(r, 30)) // keep the refresh in flight while others fail
        return HttpResponse.json(tokenResponse(user, 'fresh'))
      }),
    )
    const results = await Promise.all([api('/items'), api('/items'), api('/items'), api('/items')])
    expect(results).toHaveLength(4)
    expect(refreshCalls).toBe(1)
    expect(seen.filter((a) => a === 'Bearer expired')).toHaveLength(4)
    expect(seen.filter((a) => a === 'Bearer fresh')).toHaveLength(4)
    expect(useAuthStore.getState().accessToken).toBe('fresh')
  })

  it('clears the session when the refresh token is rejected', async () => {
    signIn(user, 'expired')
    server.use(
      itemsHandler([]),
      http.post(`${API}/auth/refresh`, () => apiError(401, 'invalid_refresh')),
    )
    await expect(api('/items')).rejects.toMatchObject({ status: 401, code: 'session_expired' })
    expect(useAuthStore.getState()).toMatchObject({ status: 'guest', accessToken: null, user: null })
  })

  it('does not loop when the repeated request is rejected again', async () => {
    signIn(user, 'expired')
    let refreshCalls = 0
    server.use(
      http.get(`${API}/items`, () => apiError(401, 'invalid_token')),
      http.post(`${API}/auth/refresh`, () => {
        refreshCalls++
        return HttpResponse.json(tokenResponse(user, 'still-bad'))
      }),
    )
    await expect(api('/items')).rejects.toMatchObject({ status: 401 })
    expect(refreshCalls).toBe(1)
  })

  it('retries the refresh once when another tab is rotating the token', async () => {
    signIn(user, 'expired')
    let refreshCalls = 0
    server.use(
      itemsHandler([]),
      http.post(`${API}/auth/refresh`, () =>
        ++refreshCalls === 1
          ? apiError(409, 'refresh_conflict')
          : HttpResponse.json(tokenResponse(user, 'fresh')),
      ),
    )
    await expect(api('/items')).resolves.toBeDefined()
    expect(refreshCalls).toBe(2)
  })

  it('never refreshes for public endpoints', async () => {
    let refreshCalls = 0
    server.use(
      http.post(`${API}/auth/login`, () => apiError(401, 'invalid_credentials', 'invalid email or password')),
      http.post(`${API}/auth/refresh`, () => {
        refreshCalls++
        return apiError(401, 'invalid_refresh')
      }),
    )
    await expect(api('/auth/login', { method: 'POST', body: {}, auth: false })).rejects.toMatchObject({
      code: 'invalid_credentials',
    })
    expect(refreshCalls).toBe(0)
  })

  it('exposes Retry-After on 429 and 503', async () => {
    signIn(user)
    server.use(
      http.get(`${API}/items`, () =>
        apiError(429, 'rate_limited', 'too many requests', undefined, { 'Retry-After': '17' }),
      ),
      http.get(`${API}/jobs`, () =>
        apiError(503, 'overloaded', 'server is overloaded', undefined, { 'Retry-After': '1' }),
      ),
    )
    const limited = await api('/items').catch((e: ApiError) => e)
    expect(limited).toBeInstanceOf(ApiError)
    expect((limited as ApiError).retryAfter).toBe(17)
    expect(errorMessage(limited)).toBe('Слишком много запросов. Повторите через 17 с.')
    const shed = await api('/jobs').catch((e: ApiError) => e)
    expect(errorMessage(shed)).toBe('Сервис перегружен. Повторите через 1 с.')
  })

  it('reports an unreachable API as a network error', async () => {
    signIn(user)
    server.use(http.get(`${API}/items`, () => HttpResponse.error()))
    const err = await api('/items').catch((e: ApiError) => e)
    expect(err).toMatchObject({ status: 0, code: 'network_error' })
    expect(errorMessage(err)).toMatch(/Сервер недоступен/)
  })

  it('parses validation details and serialises query and body', async () => {
    signIn(user)
    let url = ''
    let body: unknown
    server.use(
      http.post(`${API}/items`, async ({ request }) => {
        url = request.url
        body = await request.json()
        return apiError(422, 'validation_failed', 'validation failed', { title: 'must be 1-200 characters' })
      }),
    )
    const err = (await api('/items', {
      method: 'POST',
      body: { title: '' },
      query: { a: 1, skip: '', none: undefined },
    }).catch((e: ApiError) => e)) as ApiError
    expect(err.fields).toEqual({ title: 'must be 1-200 characters' })
    expect(body).toEqual({ title: '' })
    expect(new URL(url).search).toBe('?a=1')
  })

  it('returns undefined for 204', async () => {
    signIn(user)
    server.use(http.delete(`${API}/items/1`, () => new HttpResponse(null, { status: 204 })))
    await expect(api('/items/1', { method: 'DELETE' })).resolves.toBeUndefined()
  })
})

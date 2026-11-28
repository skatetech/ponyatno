import { renderHook, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { afterEach, expect, it, vi } from 'vitest'
import { API, apiError, makeUser, server, tokenResponse } from '@/test/server'
import { useBootstrapSession } from './api'
import { useAuthStore } from './store'

afterEach(() => {
  vi.unstubAllGlobals()
})

it('recovers an expired Telegram launch using the separate Mini App cookie endpoint', async () => {
  const ready = vi.fn()
  const user = makeUser(['assistant:read'])
  vi.stubGlobal('Telegram', { WebApp: { initData: 'signed-launch-data', ready } })
  useAuthStore.setState({ status: 'loading', accessToken: null, user: null })
  const refresh = vi.fn()
  server.use(
    http.post(`${API}/auth/telegram/mini-app`, () => apiError(401, 'telegram_init_expired')),
    http.post(`${API}/auth/telegram/mini-app/refresh`, async ({ request }) => {
      refresh(await request.json())
      return HttpResponse.json(tokenResponse(user, 'mini-app-token'))
    }),
  )
  renderHook(useBootstrapSession)
  await waitFor(() => expect(useAuthStore.getState().accessToken).toBe('mini-app-token'))
  expect(ready).toHaveBeenCalledOnce()
  expect(refresh).toHaveBeenCalledWith({ init_data: 'signed-launch-data' })
})

it('requires signed launch data even when a browser refresh cookie exists', async () => {
  window.history.pushState({}, '', '/mini-app/assistant')
  const refresh = vi.fn()
  try {
    useAuthStore.setState({ status: 'loading', accessToken: null, user: null })
    server.use(
      http.post(`${API}/auth/refresh`, () => {
        refresh()
        return HttpResponse.json(tokenResponse(makeUser([]), 'browser-token'))
      }),
    )
    renderHook(useBootstrapSession)
    await waitFor(() => expect(useAuthStore.getState().status).toBe('guest'))
    expect(refresh).not.toHaveBeenCalled()
  } finally {
    window.history.replaceState({}, '', '/')
  }
})

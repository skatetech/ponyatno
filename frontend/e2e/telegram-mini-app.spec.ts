import { expect, test } from '@playwright/test'

test('opens the assistant from Telegram and creates a shopping item', async ({ page, baseURL }) => {
  const origin = new URL(baseURL!).origin
  const headers = {
    'access-control-allow-origin': origin,
    'access-control-allow-credentials': 'true',
    'access-control-allow-headers': 'authorization, content-type',
    'access-control-allow-methods': 'GET, POST, PUT, DELETE, OPTIONS',
  }
  const user = {
    id: '11111111-1111-4111-8111-111111111111',
    name: 'Telegram User',
    email: 'user@example.test',
    is_active: true,
    permissions: ['assistant:read', 'assistant:write', 'agent:use'],
    roles: ['user'],
    created_at: '2026-01-01T00:00:00Z',
  }
  let mailbox = { provider: '', email: '' }
  let memories = [
    { id: '1', content: 'Люблю короткие ответы', kind: 'preference', status: 'active', origin: 'user' },
  ]
  const entries: Array<{ id: string; title: string; done: boolean }> = []
  await page.route('https://telegram.org/js/telegram-web-app.js', (route) =>
    route.fulfill({
      contentType: 'application/javascript',
      body: 'window.Telegram = { WebApp: { initData: "test-signed-launch", ready() {}, openLink(url) { document.title = url } } };',
    }),
  )
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request()
    if (request.method() === 'OPTIONS') {
      await route.fulfill({ status: 204, headers })
      return
    }
    switch (new URL(request.url()).pathname) {
      case '/api/v1/auth/telegram/mini-app':
        expect(request.postDataJSON()).toEqual({ init_data: 'test-signed-launch' })
        await route.fulfill({
          headers,
          json: { access_token: 'mini-app-access-token', user, token_type: 'Bearer', expires_in: 900 },
        })
        break
      case '/api/v1/assistant/status':
        await route.fulfill({
          headers,
          json: { telegram_linked: true, google_connected: false, stt_enabled: true },
        })
        break
      case '/api/v1/assistant/google/auth-url':
        expect(new URL(request.url()).searchParams.get('client')).toBe('mini-app')
        expect(request.headers()['authorization']).toBe('Bearer mini-app-access-token')
        await route.fulfill({ headers, json: { url: 'https://accounts.google.com/test-consent' } })
        break
      case '/api/v1/assistant/imap':
        if (request.method() === 'PUT') {
          const { provider, email, password } = request.postDataJSON()
          expect(password).toBe('application-password')
          mailbox = { provider, email }
          await route.fulfill({ headers, status: 204 })
        } else await route.fulfill({ headers, json: mailbox })
        break
      case '/api/v1/agent/memory':
        expect(request.headers()['authorization']).toBe('Bearer mini-app-access-token')
        if (request.method() === 'DELETE') {
          memories = []
          await route.fulfill({ headers, status: 204 })
        } else await route.fulfill({ headers, json: { items: memories, meta: { total: memories.length } } })
        break
      case '/api/v1/assistant/lists/shopping':
        await route.fulfill({ headers, json: entries })
        break
      case '/api/v1/assistant/lists':
        expect(request.headers()['authorization']).toBe('Bearer mini-app-access-token')
        expect(request.postDataJSON()).toEqual({ list: 'shopping', title: 'Молоко' })
        entries.push({ id: '1', title: 'Молоко', done: false })
        await route.fulfill({ headers, status: 201, json: entries[0] })
        break
      default:
        await route.fulfill({ headers, status: 404, json: { error: { message: 'Unexpected API request' } } })
    }
  })
  await page.route('**/readyz', (route) => route.fulfill({ headers, json: { status: 'ok', checks: {} } }))
  await page.goto('/mini-app/assistant')
  await expect(page.getByRole('heading', { name: 'Ассистент' })).toBeVisible()
  await page.getByRole('button', { name: 'Открыть списки' }).click()
  await page.getByRole('textbox', { name: 'Название позиции' }).fill('Молоко')
  await page.getByRole('button', { name: 'Добавить' }).click()
  await expect(page.getByRole('listitem').filter({ hasText: 'Молоко' })).toBeVisible()
  await page.getByRole('button', { name: 'Подключить Google' }).click()
  await expect(page).toHaveTitle('https://accounts.google.com/test-consent')
  await page.getByRole('button', { name: 'Настроить IMAP' }).click()
  await page.getByLabel('Адрес почты').fill('example@yandex.ru')
  await page.getByLabel('Пароль приложения').fill('application-password')
  await page.getByRole('button', { name: 'Подключить ящик' }).click()
  await expect(page.getByText(/читает непрочитанные письма в example/)).toBeVisible()
  await page.getByRole('button', { name: 'Память агента' }).click()
  await expect(page.getByText('Люблю короткие ответы')).toBeVisible()
  await page.getByRole('button', { name: 'Сбросить память' }).click()
  await page.getByRole('button', { name: 'Отмена' }).click()
  await expect(page.getByText('Люблю короткие ответы')).toBeVisible()
  await page.getByRole('button', { name: 'Сбросить память' }).click()
  await page.getByRole('button', { name: 'Удалить всю память' }).click()
  await expect(page.getByText('Память пуста')).toBeVisible()
})

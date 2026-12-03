/// <reference lib="dom" />
import { test, expect } from '@playwright/test'

const user = {
  id: '11111111-1111-4111-8111-111111111111',
  email: 'user@example.com',
  name: 'Пользователь',
  permissions: ['assistant:read', 'assistant:write'],
  roles: ['user'],
  is_active: true,
  created_at: '2026-01-01T00:00:00Z',
}
const token = { access_token: 'test-token', token_type: 'Bearer', expires_in: 900, user }
const connected = {
  telegram_linked: true,
  google_connected: true,
  google_email: `${'verylongemail'.repeat(12)}@gmail.com`,
  work_calendar_id: 'x'.repeat(300),
  family_calendar_id: 'y'.repeat(300),
  stt_enabled: true,
}

test('fits mobile and desktop widths with long account data', async ({ page }) => {
  await page.route('**/api/v1/**', (route) =>
    route.fulfill({
      json: route.request().url().includes('/auth/refresh')
        ? token
        : route.request().url().includes('/google/calendars')
          ? {
              items: [
                { id: 'one', name: 'Рабочий', primary: true, access_role: 'owner' },
                { id: 'two', name: 'Семейный', primary: false, access_role: 'writer' },
              ],
              selected: [],
            }
          : connected,
    }),
  )
  await page.goto('/assistant')
  await expect(page.getByRole('heading', { name: 'Google', exact: true })).toBeVisible()
  for (const width of [280, 320, 375, 414, 768, 1280]) {
    await page.setViewportSize({ width, height: 900 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    const button = page.getByRole('button', { name: 'Подключить Google заново' })
    await button.scrollIntoViewIfNeeded()
    await expect(button).toBeInViewport()
  }
  await page.setViewportSize({ width: 375, height: 900 })
  await page.screenshot({ path: '/tmp/ponyatno-mobile.png', fullPage: true })
})

test('opens Google OAuth using the Telegram Mini App browser bridge', async ({ page }) => {
  await page.route('https://telegram.org/js/**', (route) =>
    route.fulfill({ body: '', contentType: 'application/javascript' }),
  )
  await page.addInitScript(() => {
    Object.assign(window, {
      Telegram: {
        WebApp: {
          initData: 'signed-launch',
          ready() {},
          openLink(url: string) {
            document.body.dataset.openedLink = url
          },
        },
      },
    })
  })
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/auth/telegram/mini-app')) return route.fulfill({ json: token })
    if (path.endsWith('/assistant/status'))
      return route.fulfill({ json: { ...connected, google_connected: false, google_email: '' } })
    if (path.endsWith('/google/auth-url')) {
      expect(new URL(route.request().url()).searchParams.get('client')).toBe('mini-app')
      return route.fulfill({ json: { url: 'https://accounts.google.com/test-oauth' } })
    }
    return route.abort()
  })
  await page.goto('/mini-app/assistant')
  await page.getByRole('button', { name: 'Подключить Google', exact: true }).click()
  await expect(page.locator('body')).toHaveAttribute(
    'data-opened-link',
    'https://accounts.google.com/test-oauth',
  )
  expect(new URL(page.url()).pathname).toBe('/mini-app/assistant')
})

test('adds three calendars and persists selection after reload', async ({ page }) => {
  const settings = {
    items: [
      { id: 'health', name: 'Здоровье', description: 'Врачи', primary: true, access_role: 'owner' },
      { id: 'sport', name: 'Спорт', description: 'Тренировки', primary: false, access_role: 'writer' },
      { id: 'projects', name: 'Проекты', description: 'Клиенты', primary: false, access_role: 'owner' },
    ],
    selected: [] as {
      id: string
      name: string
      description: string
      primary: boolean
      access_role: string
    }[],
  }
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/auth/refresh')) return route.fulfill({ json: token })
    if (path.endsWith('/assistant/status')) return route.fulfill({ json: connected })
    if (path.endsWith('/google/calendars')) {
      if (route.request().method() === 'PUT') {
        const ids = route.request().postDataJSON().calendar_ids as string[]
        settings.selected = settings.items.filter((c) => ids.includes(c.id))
      }
      return route.fulfill({ json: settings })
    }
    return route.abort()
  })
  await page.setViewportSize({ width: 375, height: 900 })
  await page.goto('/assistant')
  for (const [i, id] of ['health', 'sport', 'projects'].entries()) {
    await page.getByRole('button', { name: '+ Добавить календарь' }).click()
    await page.getByRole('combobox', { name: `Календарь ${i + 1}`, exact: true }).selectOption(id)
  }
  await page.getByRole('button', { name: 'Сохранить календари' }).click()
  await expect(page.getByText('Календари сохранены').first()).toBeVisible()
  await page.reload()
  for (const [i, id] of ['health', 'sport', 'projects'].entries())
    await expect(page.getByRole('combobox', { name: `Календарь ${i + 1}`, exact: true })).toHaveValue(id)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.screenshot({ path: '/tmp/ponyatno-multiple-calendars.png', fullPage: true })
  for (const i of [3, 2, 1])
    await page.getByRole('button', { name: `Убрать календарь ${i}`, exact: true }).click()
  await page.getByRole('button', { name: 'Сохранить календари' }).click()
  await page.reload()
  await expect(page.getByRole('combobox')).toHaveCount(0)
})

test('refreshes Google connection when returning to the open Mini App', async ({ page }) => {
  await page.route('https://telegram.org/js/**', (route) =>
    route.fulfill({ body: '', contentType: 'application/javascript' }),
  )
  await page.addInitScript(() => {
    Object.assign(window, { Telegram: { WebApp: { initData: 'signed-launch', ready() {}, openLink() {} } } })
  })
  let googleConnected = false
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/auth/telegram/mini-app')) return route.fulfill({ json: token })
    if (path.endsWith('/assistant/status'))
      return route.fulfill({ json: { ...connected, google_connected: googleConnected } })
    if (path.endsWith('/google/calendars'))
      return route.fulfill({
        json: {
          items: [
            { id: 'one', name: 'Работа', primary: true, access_role: 'owner' },
            { id: 'two', name: 'Семья', primary: false, access_role: 'owner' },
          ],
          selected: [],
        },
      })
    return route.abort()
  })
  await page.goto('/mini-app/assistant')
  await expect(page.getByRole('button', { name: 'Подключить Google', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Telegram', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Выйти' })).toHaveCount(0)
  await expect(page.getByText('Ваш ассистент')).toHaveCount(0)
  googleConnected = true
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await expect(page.getByRole('button', { name: '+ Добавить календарь' })).toBeVisible()
  await page.getByRole('button', { name: '+ Добавить календарь' }).click()
  await expect(page.getByRole('combobox', { name: 'Календарь 1', exact: true })).toBeVisible()
})

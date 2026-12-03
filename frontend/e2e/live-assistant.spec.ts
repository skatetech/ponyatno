import { test, expect } from '@playwright/test'

test('registers and loads integration settings from the live API', async ({ page }) => {
  await page.goto('/register')
  await page.getByLabel('Имя', { exact: true }).fill('Проверка интерфейса')
  await page.getByLabel('Email', { exact: true }).fill(`e2e-${Date.now()}@example.com`)
  await page.getByLabel('Пароль', { exact: true }).fill('Test-only-password-123!')
  await page.getByRole('button', { name: 'Создать аккаунт' }).click()
  await expect(page.getByRole('heading', { name: 'Telegram', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Подключить Google', exact: true })).toBeVisible()
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Google', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Выйти' })).toHaveCount(0)
})

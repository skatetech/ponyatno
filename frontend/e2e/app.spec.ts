import { expect, test, type Page } from '@playwright/test'

const PASSWORD = 'e2e-password-1'

async function register(page: Page) {
  const email = `e2e-${Date.now()}-${Math.floor(Math.random() * 1e6)}@example.com`
  await page.goto('/register')
  await page.getByLabel('Имя').fill('E2E User')
  await page.getByLabel('Email').fill(email)
  await page.getByLabel('Пароль').fill(PASSWORD)
  await page.getByRole('button', { name: 'Создать аккаунт' }).click()
  await expect(page.getByRole('heading', { name: /Привет, E2E User/ })).toBeVisible()
  return email
}

async function logout(page: Page) {
  await page.getByRole('button', { name: 'Выйти' }).click()
  await expect(page).toHaveURL(/\/login$/)
}

test('journey: register → profile → items CRUD → chat → logout → login', async ({ page }) => {
  const email = await register(page)

  // Profile shows the account and the permissions of a regular user.
  await page.getByRole('link', { name: new RegExp(email) }).click()
  await expect(page.getByRole('heading', { name: 'Профиль' })).toBeVisible()
  await expect(page.getByLabel('Email')).toHaveValue(email)
  await expect(page.getByText('items:write', { exact: true })).toBeVisible()

  // Items: create, edit, delete.
  await page.getByRole('link', { name: 'Items', exact: true }).click()
  await expect(page.getByText('Записей нет')).toBeVisible()
  await page.getByRole('button', { name: 'Создать' }).first().click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Название').fill('E2E item')
  await dialog.getByLabel('Статус').selectOption('in_progress')
  await dialog.getByRole('button', { name: 'Создать' }).click()
  await expect(page.getByRole('table').getByText('E2E item', { exact: true })).toBeVisible()
  await expect(page.getByRole('table').getByText('В работе')).toBeVisible()

  await page.getByRole('button', { name: 'Редактировать E2E item' }).click()
  await dialog.getByLabel('Название').fill('E2E item renamed')
  await dialog.getByRole('button', { name: 'Сохранить' }).click()
  await expect(page.getByRole('table').getByText('E2E item renamed', { exact: true })).toBeVisible()

  page.once('dialog', (d) => d.accept())
  await page.getByRole('button', { name: 'Удалить E2E item renamed' }).click()
  await expect(page.getByText('Записей нет')).toBeVisible()

  // The user's own actions are in the audit trail on the dashboard.
  await page.getByRole('link', { name: 'Обзор', exact: true }).click()
  await expect(page.getByRole('list', { name: 'Мои действия' })).toContainText('items.create')

  // Chat on the mock provider: streaming answer, then a tool call.
  await page.getByRole('link', { name: 'Чат', exact: true }).click()
  await page.getByLabel('Сообщение').fill('hello e2e')
  await page.getByRole('button', { name: 'Отправить' }).click()
  await expect(page.getByText('Mock answer to: hello e2e')).toBeVisible()
  await page.getByLabel('Сообщение').fill('What time is it?')
  await page.getByRole('button', { name: 'Отправить' }).click()
  const tool = page.getByTestId('tool-call').last()
  await expect(tool).toContainText('current_time')
  await expect(page.getByText(/Tool result: \d{4}-\d{2}-\d{2}/)).toBeVisible()

  // An MCP tool is called like a local one.
  await page.getByLabel('Сообщение').fill('/tool demo__add {"a":40,"b":2}')
  await page.getByRole('button', { name: 'Отправить' }).click()
  await expect(page.getByTestId('tool-call').last()).toContainText('demo__add')
  await expect(page.getByText('Tool result: 42')).toBeVisible()

  // Logout, guards, and logging back in.
  await logout(page)
  await page.goto('/items')
  await expect(page).toHaveURL(/\/login$/)
  await page.getByLabel('Email').fill(email)
  await page.getByLabel('Пароль').fill(PASSWORD)
  await page.getByRole('button', { name: 'Войти' }).click()
  await expect(page.getByRole('heading', { name: 'Items' })).toBeVisible() // returned to the page it asked for
})

test('agent memory proposals need approval before they are used', async ({ page }) => {
  await register(page)
  await page.goto('/agent')
  await page.getByLabel('Задача для агента').fill('/tool memory_save {"content":"E2E likes concise answers"}')
  await page.getByRole('button', { name: 'Отправить' }).click()
  await expect(page.getByText(/Tool result: Memory saved for review/).last()).toBeVisible()

  await page.getByRole('button', { name: 'Память', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Память агента' })
  await expect(panel.getByText('E2E likes concise answers')).toBeVisible()
  await expect(panel.getByText('ждёт подтверждения')).toBeVisible()

  await panel.getByRole('button', { name: 'Подтвердить запись: E2E likes concise answers' }).click()
  await expect(panel.getByText('ждёт подтверждения')).toHaveCount(0)
  await expect(panel.getByText('E2E likes concise answers')).toBeVisible()
})

test('the session survives a page reload (refresh cookie) and storage stays clean', async ({ page }) => {
  await register(page)
  await page.reload()
  await expect(page.getByRole('heading', { name: /Привет, E2E User/ })).toBeVisible()
  const stored = await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))
  expect(stored).not.toMatch(/eyJ|access|refresh|token/i) // nothing secret in web storage
})

test('a regular user gets 403 on admin pages and sees no admin menu', async ({ page }) => {
  await register(page)
  await expect(page.getByText('Администрирование')).toHaveCount(0)
  await page.goto('/admin/users')
  await expect(page.getByRole('heading', { name: 'Доступ запрещён' })).toBeVisible()
  await expect(page.getByText('users:read')).toBeVisible()
})

test('wrong password shows an error and keeps the user on the login page', async ({ page }) => {
  await page.goto('/login')
  await page.getByLabel('Email').fill('user@local.dev')
  await page.getByLabel('Пароль').fill('definitely-wrong')
  await page.getByRole('button', { name: 'Войти' }).click()
  await expect(page.getByRole('alert')).toContainText(/Неверный email или пароль|Повторите через/)
  await expect(page).toHaveURL(/\/login$/)
})

test('admin: role matrix and audit log', async ({ page }) => {
  await page.goto('/login')
  await page.getByLabel('Email').fill('admin@local.dev')
  await page.getByLabel('Пароль').fill('admin12345')
  await page.getByRole('button', { name: 'Войти' }).click()
  await expect(page.getByText('Администрирование')).toBeVisible()

  await page.getByRole('link', { name: 'Роли и права' }).click()
  const matrix = page.getByRole('table', { name: 'Матрица ролей и прав' })
  await expect(matrix).toContainText('items:write:any')
  await expect(matrix.getByLabel('admin: items:write:any', { exact: true })).toBeChecked()
  await expect(matrix.getByLabel('user: items:write:any', { exact: true })).not.toBeChecked()
  await expect(matrix.getByLabel('admin: items:read', { exact: true })).toBeDisabled() // admin always holds everything

  await page.getByRole('link', { name: 'Журнал аудита' }).click()
  await page.getByLabel('Фильтр по действию').fill('auth.login')
  await expect(page.getByRole('cell', { name: 'auth.login' }).first()).toBeVisible()

  await page.getByRole('link', { name: 'MCP tools' }).click()
  await expect(page.getByText('demo__add')).toBeVisible()
  await expect(page.getByText('не в allowedTools')).toBeVisible() // demo__env is discovered but blocked
})

test('an unreachable API shows an explanation instead of a blank page', async ({ page }) => {
  await page.route('**/readyz', (route) => route.abort())
  await page.route('**/api/v1/auth/refresh', (route) => route.abort())
  await page.goto('/')
  await expect(page.getByText(/API недоступен/)).toBeVisible()
  await expect(page.getByRole('link', { name: 'Регистрация' })).toBeVisible()
})

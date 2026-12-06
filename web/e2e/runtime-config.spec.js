import { expect, test } from '@playwright/test'

import { login, mockApplication } from './fixture.js'

const settings = () => ({
  system: { addr: 8888, 'db-type': 'pgsql', 'oss-type': 'local', 'use-redis': false, 'use-mongo': false },
  jwt: {}, zap: {}, email: {}, pgsql: {}, local: {},
  captcha: { 'open-captcha': 0, 'key-long': 6 },
  'contact-verification': { email: { subject: '旧验证码主题' } }
})

test('登录后能切换运行配置分区，保存更改并读回', async ({ page }) => {
  let config = settings()
  let submitted
  await mockApplication(page, {
    '/system/getSystemConfig': (_route, ok) => ok({ config }),
    '/system/setSystemConfig': (route, ok) => {
      submitted = route.request().postDataJSON().config
      config = submitted
      return ok()
    }
  })
  await login(page)
  await expect(page.getByRole('heading', { name: '运行配置', exact: true })).toBeVisible()
  await expect(page.getByRole('spinbutton', { name: '端口值' })).toHaveValue('8888')
  await page.getByRole('button', { name: '验证服务', exact: true }).click()
  const subject = page.getByPlaceholder('账号安全验证码')
  await expect(subject).toHaveValue('旧验证码主题')
  await subject.fill('新的验证码主题')
  await expect(page.getByText('有未保存更改', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '保存更改' }).click()
  await expect(page.getByText('配置已同步', { exact: true })).toBeVisible()
  expect(submitted['contact-verification'].email.subject).toBe('新的验证码主题')
  await expect(subject).toHaveValue('新的验证码主题')
})

test('窄屏的配置加载失败不显示已同步，能重试', async ({ page }) => {
  await page.setViewportSize({ width: 412, height: 850 })
  let requests = 0
  await mockApplication(page, {
    '/system/getSystemConfig': (route, ok) => ++requests === 1
      ? route.fulfill({ json: { code: 7, msg: '合成读取失败' } })
      : ok({ config: settings() })
  })
  await login(page)
  await expect(page.getByRole('button', { name: '重新加载' })).toBeVisible()
  await expect(page.getByText('配置已同步', { exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '保存更改' })).toBeDisabled()
  await page.getByRole('button', { name: '重新加载' }).click()
  await expect(page.getByRole('spinbutton', { name: '端口值' })).toBeVisible()
  await expect(page.getByText('配置已同步', { exact: true })).toBeVisible()
})

import { expect, test } from '@playwright/test'
import { login, mockApplication } from './fixture.js'

const assetMenu = { name: 'AssetInventory', path: 'asset-inventory', component: 'plugin/asset/view/assets.vue', meta: { title: '资产档案', icon: 'box' } }
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLttAAAAABJRU5ErkJggg==', 'base64')

async function openEditor(page, code) {
  await page.getByLabel('资产档案', { exact: true }).getByRole('button', { name: '新增资产', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByPlaceholder('例如：IT-2026-0001').fill(code)
  await dialog.getByPlaceholder('例如：研发笔记本电脑').fill('合成资产')
  await dialog.getByRole('combobox', { name: '资产分类' }).click()
  await page.getByRole('option', { name: '测试分类' }).click()
  return dialog
}

for (const closeBeforeUpload of [false, true]) {
  test(closeBeforeUpload ? '取消后收到旧照片，不能把它挂在新资产上' : '照片上传完成后才允许提交，且保存包含照片', async ({ page }) => {
    let saved
    let uploadRequestSeen = false
    const gate = Promise.withResolvers()
    await mockApplication(page, {
      '/asset/categoryOptions': (_route, ok) => ok([{ ID: 11, name: '测试分类' }]),
      '/asset/list': (_route, ok) => ok({ list: [], total: 0 }),
      '/asset/uploadPhoto': async (_route, ok) => {
        uploadRequestSeen = true
        await gate.promise
        return ok({ key: 'fixture/photo.png', name: 'photo.png' })
      },
      '/asset/create': (route, ok) => {
        saved = route.request().postDataJSON()
        return ok()
      }
    }, [assetMenu])
    try {
      await login(page)
      let drawer = await openEditor(page, 'TEST-1')
      await drawer.locator('input[type=file]').setInputFiles({ name: 'photo.png', mimeType: 'image/png', buffer: png })
      await expect.poll(() => uploadRequestSeen).toBe(true)
      const save = drawer.getByRole('button', { name: '保存资产' })
      await expect(save).toBeDisabled()
      await expect(drawer.getByText('照片上传中，请等上传完成后保存资产。')).toBeVisible()
      if (closeBeforeUpload) {
        await drawer.getByRole('button', { name: '取消', exact: true }).click()
        await expect(drawer).toBeHidden()
        drawer = await openEditor(page, 'TEST-2')
      }
      const response = page.waitForResponse((response) => response.url().includes('/api/asset/uploadPhoto'))
      gate.resolve()
      await response
      await expect(save).toBeEnabled()
      await drawer.getByRole('button', { name: '保存资产' }).click()
      await expect.poll(() => saved?.assetCode).toBe(closeBeforeUpload ? 'TEST-2' : 'TEST-1')
      expect(saved.photos.map((photo) => photo.key)).toEqual(closeBeforeUpload ? [] : ['fixture/photo.png'])
    } finally {
      gate.resolve()
    }
  })
}

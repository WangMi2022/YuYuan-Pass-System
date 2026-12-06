import { expect, test } from '@playwright/test'
import { login, mockApplication } from './fixture.js'

const menu = { name: 'InvoiceLedger', path: 'invoices', component: 'plugin/invoice/view/ledger.vue', meta: { title: '发票台账', icon: 'document' } }

test('登录后保存并确认台账选中的发票', async ({ page }) => {
  let item = {
    ID: 21, invoiceNumber: '9876543210', fileName: 'synthetic.png', mimeType: 'image/png',
    direction: 'expense', categoryId: 5, sellerName: '示例供货方', status: 'pending_review',
    invoiceType: '电子普通发票', verificationType: 'elec_invoice_normal',
    issueDate: '2026-05-07T12:00:00+08:00', totalCents: 21099, items: []
  }
  const submitted = []
  await mockApplication(page, {
    '/invoice/list': (_route, ok) => ok({ list: [item], total: 1 }),
    '/invoice/detail': (_route, ok) => ok(item),
    '/invoice/capabilities': (_route, ok) => ok({ verificationEnabled: false }),
    '/invoice/verificationHistory': (_route, ok) => ok([]),
    '/invoice/categoryOptions': (_route, ok) => ok([{ ID: 5, name: '示例分类' }]),
    '/invoice/update': (route, ok) => {
      submitted.push(['save', route.request().postDataJSON().ID])
      return ok(item)
    },
    '/invoice/confirm': (route, ok) => {
      submitted.push(['confirm', route.request().postDataJSON().id])
      item = { ...item, status: 'confirmed' }
      return ok(item)
    }
  }, [menu])
  await login(page)
  await page.getByRole('button', { name: '查看或核对发票' }).click()
  const drawer = page.getByRole('dialog')
  const confirm = drawer.getByRole('button', { name: '保存并确认', exact: true })
  await expect(confirm).toBeEnabled()
  await confirm.click()
  await expect.poll(() => submitted).toEqual([['save', 21], ['confirm', 21]])
  await expect(drawer).toBeHidden()
})

import { expect, test } from '@playwright/test'
import ExcelJS from 'exceljs'
import { login, mockApplication } from './fixture.js'

const menu = { name: 'documentViewer', path: 'documents', component: 'plugin/document/view/viewer.vue', meta: { title: '文档管理', icon: 'document' } }

test('保存并重开在线表格保留窗口外的单元格和原合并区', async ({ page }) => {
  test.setTimeout(45000)
  const workbook = new ExcelJS.Workbook()
  const sheet = workbook.addWorksheet('长表')
  sheet.getCell('A1').value = '修改前'
  sheet.getCell('A201').value = '窗口下方'
  sheet.getCell('AY1').value = '窗口右方'
  sheet.getCell('B199').value = '跨边界合并'
  sheet.mergeCells('B199:B205')
  workbook.addWorksheet('其他工作表').getCell('C4').value = '保持不变'
  const original = Buffer.from(await workbook.xlsx.writeBuffer())
  let record = { ID: 41, title: '长表测试', originalName: 'smoke.xlsx', fileExt: 'xlsx', fileSize: original.length, content: '' }
  let saveCount = 0
  await mockApplication(page, {
    '/document/list': (_route, ok) => ok({ list: [record], total: 1 }),
    '/document/detail': (_route, ok) => ok(record),
    '/document/file': (route) => route.fulfill({ body: original, contentType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet' }),
    '/document/updateContent': (route, ok) => {
      record = { ...record, ...route.request().postDataJSON() }
      saveCount++
      return ok(record)
    }
  }, [menu])
  await login(page)
  await page.getByRole('button', { name: /长表测试/ }).click()
  const readonlyGrid = page.locator('.source-spreadsheet-preview').getByRole('grid')
  await expect(readonlyGrid.getByText('修改前')).toBeVisible({ timeout: 15000 })
  await readonlyGrid.focus()
  await page.keyboard.press('Tab')
  await expect(readonlyGrid).not.toBeFocused()
  await page.getByRole('button', { name: '开始编辑', exact: true }).filter({ visible: true }).click()
  await page.getByRole('button', { name: '编辑表格', exact: true }).click()
  const dialog = page.getByRole('dialog')
  const formula = dialog.getByRole('textbox', { name: '单元格内容编辑栏' })
  await expect(formula).toHaveValue('修改前')
  await formula.fill('修改后')
  await dialog.getByRole('button', { name: '保存在线版本', exact: true }).click()
  await expect(dialog).toBeHidden()
  expect(saveCount).toBe(1)
  const [saved, untouched] = JSON.parse(record.content).sheets
  expect(saved.rows[0].cells[50].text).toBe('窗口右方')
  expect(saved.rows[200].cells[0].text).toBe('窗口下方')
  expect(saved.merges).toContain('B199:B205')
  expect(untouched.rows[3].cells[2].text).toBe('保持不变')

  await page.reload()
  await page.getByRole('button', { name: '开始编辑', exact: true }).filter({ visible: true }).click()
  await page.getByRole('button', { name: '编辑表格', exact: true }).click()
  await expect(formula).toHaveValue('修改后')
})

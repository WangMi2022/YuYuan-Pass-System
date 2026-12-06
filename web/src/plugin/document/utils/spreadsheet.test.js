import assert from 'node:assert/strict'
import test from 'node:test'
import ExcelJS from 'exceljs'
import { isExcelContentTooLarge, parseStoredExcelContent, serializeExcelContent, workbookToSpreadsheetData } from './spreadsheetContent.js'
import {
  buildMergeLayout,
  columnIndexFromLabel,
  columnLabel,
  createBlankSheet,
  createSheetId,
  parseMergeRange,
  resolveCellStyle,
  sheetPayload,
  toEditableSheet
} from './spreadsheet.js'

test('creates unique sheet ids and editable sheets when crypto.randomUUID is unavailable on HTTP origins', () => {
  const insecureHttpCrypto = {
    getRandomValues: globalThis.crypto.getRandomValues.bind(globalThis.crypto)
  }

  const firstId = createSheetId(insecureHttpCrypto)
  const secondId = createSheetId(insecureHttpCrypto)
  assert.match(firstId, /^sheet-[0-9a-f]{32}$/)
  assert.notEqual(firstId, secondId)

  const blank = createBlankSheet('政务热线', { crypto: insecureHttpCrypto })
  assert.equal(blank.name, '政务热线')
  assert.equal(blank.values.length, blank.rowCount)
  assert.equal(blank.values[0].length, blank.columnCount)

  const editable = toEditableSheet({
    name: '部署环境',
    rows: {
      len: 100,
      0: { cells: { 0: { text: '服务名' }, 1: { text: '端口' } } },
      1: { cells: { 0: { text: 'gateway' }, 1: { text: '8080' } } }
    },
    cols: { len: 26 }
  }, 0, { crypto: insecureHttpCrypto })

  assert.equal(editable.name, '部署环境')
  assert.equal(editable.values[0][0], '服务名')
  assert.equal(editable.values[1][1], '8080')

  const roundTrip = sheetPayload(editable)
  assert.equal(roundTrip.rows[0].cells[0].text, '服务名')
  assert.equal(roundTrip.rows[1].cells[1].text, '8080')
})

test('parses Excel merged cell ranges, auto-sizes wide Chinese columns, and syncs merged master edits', () => {
  assert.equal(columnIndexFromLabel('A'), 0)
  assert.equal(columnIndexFromLabel('Z'), 25)
  assert.equal(columnIndexFromLabel('AA'), 26)

  const parsed = parseMergeRange('A2:A21', 30, 12)
  assert.deepEqual(parsed, {
    raw: 'A2:A21',
    startRow: 1,
    endRow: 20,
    startCol: 0,
    endCol: 0,
    rowspan: 20,
    colspan: 1
  })

  const sheet = toEditableSheet({
    name: '部署环境',
    rows: {
      len: 100,
      0: { cells: { 0: { text: '网络环境' }, 1: { text: '服务器名称' }, 2: { text: '服务器配置' } } },
      1: { cells: { 0: { text: '政务外网/互联网均支持' }, 1: { text: 'k8s-master' }, 2: { text: '硬盘：50G（系统盘）+200G(数据盘)' } } }
    },
    cols: { len: 26 },
    merges: ['A2:A21', 'B2:B6']
  })

  const layout = buildMergeLayout(sheet.merges, sheet.rowCount, sheet.columnCount)
  assert.equal(layout.masters.get('1:0')?.rowspan, 20)
  assert.equal(layout.masters.get('1:1')?.rowspan, 5)
  assert.ok(layout.covered.has('2:0'))
  assert.ok(layout.covered.has('5:1'))

  // Wide unmerged text in column C auto-expands beyond the old fixed 140px truncation width
  assert.ok(sheet.colWidths[2] >= 220, `expected wide column C width >= 220, got ${sheet.colWidths[2]}`)

  // Merged blocks default to centered middle alignment when explicit Excel style is absent
  const mergedStyle = resolveCellStyle(sheet, 1, 0, layout.masters.get('1:0'))
  assert.equal(mergedStyle.textAlign, 'center')
  assert.equal(mergedStyle.verticalAlign, 'middle')

  // The online version stores edits on the master; covered cells display it on reopen.
  sheet.values[1][1] = 'k8s-control-plane'
  const payload = sheetPayload(sheet)
  assert.deepEqual(payload.merges, ['A2:A21', 'B2:B6'])
  assert.equal(payload.rows[1].cells[1].text, 'k8s-control-plane')
  assert.equal(payload.rows[4], undefined)
  assert.equal(toEditableSheet(payload).values[4][1], 'k8s-control-plane')
})

test('editing A1 preserves the rest of the sparse workbook, including crossing and off-grid merges', () => {
  const source = {
    name: '库存',
    rows: {
      len: 260,
      0: { height: 330, custom: { flag: true }, cells: { 0: { text: '原始库存', style: 0 }, 1: { text: 42, formula: 'A2+A3' }, 50: { text: 'AY1' } } },
      198: { cells: { 1: { text: '纵向合并' } } },
      199: { cells: { 1: { style: 0 }, 49: { text: '横向合并' } } },
      200: { cells: { 0: { text: 'A201' } } },
      220: { cells: { 50: { text: '远端合并' } } }
    },
    cols: { len: 72, 0: { width: 600, custom: 'keep' }, 50: { width: 150 } },
    merges: ['B199:B205', 'AX200:BB200', 'AY221:AZ222'],
    styles: [{ color: '#eeeeee' }],
    validations: [{ ref: 'AY1', type: 'list' }],
    freeze: 'B2',
    custom: { filter: 'AY1' }
  }
  const untouched = { name: '保留', rows: { len: 75, 300: { cells: { 76: { text: '另一张表' } } } }, custom: { keep: true } }
  const workbook = [source, untouched]
  const expected = structuredClone(workbook)
  expected[0].rows[0].cells[0].text = '新库存'
  const projected = workbook.map(toEditableSheet)
  assert.equal(projected[0].rowCount, 200)
  assert.equal(projected[0].columnCount, 50)
  projected[0].values[0][0] = '新库存'

  assert.deepEqual(projected.map(sheetPayload), expected)
  assert.equal(workbook[0].rows[0].cells[0].text, '原始库存')
})

test('migrates legacy stored workbooks without shifting blank rows or clipping out-of-window data', () => {
  const firstRow = Array(51).fill('')
  firstRow[0] = 'legacy A1'
  firstRow[50] = 'legacy AY1'
  const rows = Array.from({ length: 201 }, () => [])
  rows[0] = firstRow
  rows[100] = ['  ']
  rows[200] = ['legacy A201']
  const stored = JSON.stringify({
    type: 'asset-center-excel-v1',
    keepWorkbookMetadata: { version: 8 },
    sheets: [{ name: '老版本', rows, keepSheetMetadata: 7 }, { name: '附表', rows: [[false, 0]] }]
  })
  const workbook = parseStoredExcelContent(stored)
  const projected = workbook.sheets.map(toEditableSheet)
  projected[0].values[0][0] = 'updated A1'
  const output = serializeExcelContent({ ...workbook, sheets: projected.map(sheetPayload) })
  const reopened = parseStoredExcelContent(output)
  assert.equal(reopened.type, 'asset-center-spreadsheet-v2')
  assert.deepEqual(reopened.keepWorkbookMetadata, { version: 8 })
  const [first, second] = reopened.sheets
  assert.equal(first.keepSheetMetadata, 7)
  assert.equal(first.rows[0].cells[0].text, 'updated A1')
  assert.equal(first.rows[0].cells[50].text, 'legacy AY1')
  assert.equal(first.rows[1], undefined)
  assert.equal(first.rows[100].cells[0].text, '  ')
  assert.equal(first.rows[200].cells[0].text, 'legacy A201')
  assert.deepEqual(second, workbook.sheets[1])
  assert.deepEqual(second.rows[0].cells, { 0: { text: 'false' }, 1: { text: '0' } })
})

test('imports real sparse XLSX files before applying viewport limits, incl styled empty cells and merges', async () => {
  const workbook = new ExcelJS.Workbook()
  const sheet = workbook.addWorksheet('数据')
  sheet.getCell('A1').value = 'old A1'
  sheet.getCell('AY1').value = 'original AY1'
  sheet.getCell('A201').value = 'original A201'
  sheet.getCell('XFD10001').value = 'far cell'
  sheet.getCell('H5').font = { bold: true }
  sheet.getRow(400).height = 36
  sheet.mergeCells('B199:B205')
  workbook.addWorksheet('附表').getCell('C203').value = 'untouched data'
  const loaded = new ExcelJS.Workbook()
  await loaded.xlsx.load(await workbook.xlsx.writeBuffer())
  const [imported, importedSecond] = workbookToSpreadsheetData(loaded)
  assert.equal(loaded.worksheets[0].findRow(9999), undefined)
  assert.equal(loaded.worksheets[0].findRow(1).findCell(3), undefined)
  assert.equal(imported.styles[imported.rows[4].cells[7].style].font.bold, true)
  assert.equal(imported.rows[399].height, 48)
  const [firstProjection, secondProjection] = [imported, importedSecond].map(toEditableSheet)
  assert.equal(firstProjection.rowCount, 200)
  assert.equal(firstProjection.columnCount, 50)
  firstProjection.values[0][0] = 'updated A1'
  const reopened = parseStoredExcelContent(serializeExcelContent({ sheets: [firstProjection, secondProjection].map(sheetPayload) }))
  const [first, second] = reopened.sheets
  assert.equal(first.rows[0].cells[0].text, 'updated A1')
  assert.equal(first.rows[0].cells[50].text, 'original AY1')
  assert.equal(first.rows[200].cells[0].text, 'original A201')
  assert.equal(first.rows[10000].cells[16383].text, 'far cell')
  assert.deepEqual(first.merges, ['B199:B205'])
  assert.deepEqual(second, importedSecond)
})

test('checks the 2 MiB save limit in UTF-8 bytes without shortening the payload', () => {
  assert.equal(isExcelContentTooLarge('A'.repeat(2 * 1024 * 1024)), false)
  const content = serializeExcelContent({ sheets: [{ rows: { 0: { cells: { 0: { text: '库'.repeat(700_000) } } } } }] })
  assert.ok(content.length < 2 * 1024 * 1024)
  assert.equal(isExcelContentTooLarge(content), true)
  assert.equal(parseStoredExcelContent(content).sheets[0].rows[0].cells[0].text.length, 700_000)
})

test('works safely with Array.prototype.map and when crypto is completely absent', () => {
  const mapped = [{ name: 'Sheet1', rows: {} }].map(toEditableSheet)
  assert.equal(mapped.length, 1)
  assert.ok(mapped[0].id)

  const sheetWithoutCrypto = toEditableSheet({ name: 'Sheet2', rows: {} }, 0, { crypto: null })
  assert.match(sheetWithoutCrypto.id, /^sheet-\d+-/)
  assert.equal(columnLabel(0), 'A')
  assert.equal(columnLabel(25), 'Z')
  assert.equal(columnLabel(26), 'AA')
})

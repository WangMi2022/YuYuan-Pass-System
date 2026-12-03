import assert from 'node:assert/strict'
import test from 'node:test'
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

  // Editing the master cell of B2:B6 updates serialized payload across the merged block and preserves merges
  sheet.values[1][1] = 'k8s-control-plane'
  const payload = sheetPayload(sheet)
  assert.deepEqual(payload.merges, ['A2:A21', 'B2:B6'])
  assert.equal(payload.rows[1].cells[1].text, 'k8s-control-plane')
  assert.equal(payload.rows[4].cells[1].text, 'k8s-control-plane')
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

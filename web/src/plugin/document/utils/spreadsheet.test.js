import assert from 'node:assert/strict'
import test from 'node:test'
import { columnLabel, createBlankSheet, createSheetId, sheetPayload, toEditableSheet } from './spreadsheet.js'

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

export const MINIMUM_ROWS = 30
export const MINIMUM_COLUMNS = 12
export const MAXIMUM_ROWS = 200
export const MAXIMUM_COLUMNS = 50

const clone = (value) => JSON.parse(JSON.stringify(value ?? null))

let sheetIdSeq = 0

const resolveCrypto = (options) => {
  if (options && typeof options === 'object' && !Array.isArray(options) && 'crypto' in options) {
    return options.crypto
  }
  return globalThis.crypto
}

export const createSheetId = (cryptoObj = globalThis.crypto) => {
  if (typeof cryptoObj?.randomUUID === 'function') {
    return cryptoObj.randomUUID()
  }
  if (typeof cryptoObj?.getRandomValues === 'function') {
    const bytes = new Uint8Array(16)
    cryptoObj.getRandomValues(bytes)
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
    return `sheet-${hex}`
  }
  sheetIdSeq += 1
  return `sheet-${Date.now()}-${sheetIdSeq}-${Math.random().toString(36).slice(2, 8)}`
}

export const createBlankSheet = (name = 'Sheet1', options = {}) => {
  const cryptoObj = resolveCrypto(options)
  return {
    id: createSheetId(cryptoObj),
    name,
    rowCount: MINIMUM_ROWS,
    columnCount: MINIMUM_COLUMNS,
    values: Array.from({ length: MINIMUM_ROWS }, () => Array.from({ length: MINIMUM_COLUMNS }, () => '')),
    source: { name, rows: { len: 100 }, cols: { len: 26 }, merges: [], styles: [], validations: [], freeze: 'A1' }
  }
}

export const countUsedColumns = (rows = {}) => Object.entries(rows).reduce((maximum, [rowKey, row]) => {
  if (rowKey === 'len' || !row?.cells) return maximum
  const rowMaximum = Object.keys(row.cells).reduce((value, columnKey) => Math.max(value, Number(columnKey) + 1 || 0), 0)
  return Math.max(maximum, rowMaximum)
}, 0)

export const toEditableSheet = (source, index = 0, options = {}) => {
  const cryptoObj = resolveCrypto(options)
  const rows = source?.rows && typeof source.rows === 'object' ? source.rows : {}
  const usedRows = Object.keys(rows).reduce((maximum, rowKey) => rowKey === 'len' ? maximum : Math.max(maximum, Number(rowKey) + 1 || 0), 0)
  const rowCount = Math.min(MAXIMUM_ROWS, Math.max(MINIMUM_ROWS, usedRows))
  const columnCount = Math.min(MAXIMUM_COLUMNS, Math.max(MINIMUM_COLUMNS, countUsedColumns(rows)))
  const values = Array.from({ length: rowCount }, (_, rowIndex) => (
    Array.from({ length: columnCount }, (_, columnIndex) => {
      const value = rows?.[rowIndex]?.cells?.[columnIndex]?.text
      return value == null ? '' : String(value)
    })
  ))
  return {
    id: createSheetId(cryptoObj),
    name: String(source?.name || `Sheet${index + 1}`),
    rowCount,
    columnCount,
    values,
    source: clone(source || createBlankSheet(undefined, { crypto: cryptoObj }).source)
  }
}

export const sheetPayload = (sheet) => {
  const source = clone(sheet.source || {})
  const originalRows = source.rows && typeof source.rows === 'object' ? source.rows : {}
  const rows = { len: Math.max(100, sheet.rowCount) }
  for (let rowIndex = 0; rowIndex < sheet.rowCount; rowIndex += 1) {
    const originalRow = originalRows[rowIndex] && typeof originalRows[rowIndex] === 'object' ? clone(originalRows[rowIndex]) : {}
    const originalCells = originalRow.cells && typeof originalRow.cells === 'object' ? originalRow.cells : {}
    const cells = {}
    for (let columnIndex = 0; columnIndex < sheet.columnCount; columnIndex += 1) {
      const text = String(sheet.values[rowIndex]?.[columnIndex] ?? '')
      const originalCell = originalCells[columnIndex] && typeof originalCells[columnIndex] === 'object' ? clone(originalCells[columnIndex]) : {}
      if (text !== '' || Object.keys(originalCell).length > 0) cells[columnIndex] = { ...originalCell, text }
    }
    if (Object.keys(cells).length > 0 || Object.keys(originalRow).some((key) => key !== 'cells')) {
      rows[rowIndex] = { ...originalRow, cells }
    }
  }
  return {
    ...source,
    name: sheet.name,
    rows,
    cols: { ...(source.cols || {}), len: Math.max(26, sheet.columnCount) },
    merges: Array.isArray(source.merges) ? source.merges : [],
    styles: Array.isArray(source.styles) ? source.styles : [],
    validations: Array.isArray(source.validations) ? source.validations : [],
    freeze: source.freeze || 'A1'
  }
}

export const columnLabel = (index) => {
  let value = index + 1
  let label = ''
  while (value > 0) {
    value -= 1
    label = String.fromCharCode(65 + (value % 26)) + label
    value = Math.floor(value / 26)
  }
  return label
}

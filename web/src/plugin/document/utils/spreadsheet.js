export const MINIMUM_ROWS = 30
export const MINIMUM_COLUMNS = 12
export const MAXIMUM_ROWS = 200
export const MAXIMUM_COLUMNS = 50
export const DEFAULT_COLUMN_WIDTH = 116
export const MIN_COLUMN_WIDTH = 72
export const MAX_AUTO_COLUMN_WIDTH = 380
export const DEFAULT_ROW_HEIGHT = 30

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

export const columnIndexFromLabel = (label = '') => {
  const letters = String(label || '').trim().toUpperCase()
  if (!/^[A-Z]+$/.test(letters)) return -1
  let result = 0
  for (let i = 0; i < letters.length; i += 1) {
    result = result * 26 + (letters.charCodeAt(i) - 64)
  }
  return result - 1
}

export const parseCellAddress = (address = '') => {
  const match = /^([A-Za-z]+)(\d+)$/.exec(String(address || '').trim())
  if (!match) return null
  const col = columnIndexFromLabel(match[1])
  const row = Number(match[2]) - 1
  if (col < 0 || row < 0 || !Number.isFinite(row)) return null
  return { row, col }
}

export const formatCellAddress = (row = 0, col = 0) => `${columnLabel(Math.max(0, col))}${Math.max(0, row) + 1}`

export const parseMergeRange = (rangeStr = '', maxRows = MAXIMUM_ROWS, maxCols = MAXIMUM_COLUMNS) => {
  const parts = String(rangeStr || '').trim().split(':')
  if (parts.length !== 2) return null
  const start = parseCellAddress(parts[0])
  const end = parseCellAddress(parts[1])
  if (!start || !end) return null
  const startRow = Math.min(start.row, end.row)
  const endRow = Math.min(maxRows - 1, Math.max(start.row, end.row))
  const startCol = Math.min(start.col, end.col)
  const endCol = Math.min(maxCols - 1, Math.max(start.col, end.col))
  if (startRow >= maxRows || startCol >= maxCols) return null
  const rowspan = endRow - startRow + 1
  const colspan = endCol - startCol + 1
  if (rowspan <= 1 && colspan <= 1) return null
  return {
    raw: `${formatCellAddress(startRow, startCol)}:${formatCellAddress(endRow, endCol)}`,
    startRow,
    endRow,
    startCol,
    endCol,
    rowspan,
    colspan
  }
}

export const buildMergeLayout = (merges = [], rowCount = MINIMUM_ROWS, columnCount = MINIMUM_COLUMNS) => {
  const masters = new Map()
  const covered = new Map()
  const validMerges = []

  for (const rawRange of Array.isArray(merges) ? merges : []) {
    const parsed = parseMergeRange(rawRange, rowCount, columnCount)
    if (!parsed) continue
    let overlaps = false
    for (let r = parsed.startRow; r <= parsed.endRow && !overlaps; r += 1) {
      for (let c = parsed.startCol; c <= parsed.endCol; c += 1) {
        const key = `${r}:${c}`
        if (masters.has(key) || covered.has(key)) {
          overlaps = true
          break
        }
      }
    }
    if (overlaps) continue
    masters.set(`${parsed.startRow}:${parsed.startCol}`, parsed)
    validMerges.push(parsed)
    for (let r = parsed.startRow; r <= parsed.endRow; r += 1) {
      for (let c = parsed.startCol; c <= parsed.endCol; c += 1) {
        if (r === parsed.startRow && c === parsed.startCol) continue
        covered.set(`${r}:${c}`, parsed)
      }
    }
  }

  return { masters, covered, list: validMerges }
}

const visualTextWidthPx = (text = '') => {
  const str = String(text || '')
  if (!str) return 0
  let maxUnits = 0
  for (const line of str.split(/\r?\n/)) {
    let units = 0
    for (const ch of line) {
      units += ch.charCodeAt(0) > 255 ? 1.85 : 0.95
    }
    if (units > maxUnits) maxUnits = units
  }
  return Math.ceil(maxUnits * 7.6 + 24)
}

const computeColumnWidths = ({ cols = {}, values = [], rowCount = 0, columnCount = 0, mergeLayout }) => {
  const widths = []
  const usedColsCount = values.reduce((maxCol, row) => {
    for (let c = row.length - 1; c >= 0; c -= 1) {
      if (row[c] !== '') return Math.max(maxCol, c + 1)
    }
    return maxCol
  }, 0)

  for (let colIndex = 0; colIndex < columnCount; colIndex += 1) {
    const explicitWidth = Number(cols?.[colIndex]?.width || 0)
    if (explicitWidth >= MIN_COLUMN_WIDTH) {
      widths.push(Math.min(520, Math.round(explicitWidth)))
      continue
    }
    if (colIndex >= usedColsCount) {
      widths.push(DEFAULT_COLUMN_WIDTH)
      continue
    }
    let widest = 96
    const scanRows = Math.min(rowCount, 80)
    for (let rowIndex = 0; rowIndex < scanRows; rowIndex += 1) {
      const key = `${rowIndex}:${colIndex}`
      if (mergeLayout?.covered.has(key)) continue
      const master = mergeLayout?.masters.get(key)
      if (master && master.colspan > 1) continue
      const text = values[rowIndex]?.[colIndex] || ''
      if (text) {
        widest = Math.max(widest, visualTextWidthPx(text))
      }
    }
    widths.push(Math.min(MAX_AUTO_COLUMN_WIDTH, Math.max(MIN_COLUMN_WIDTH, widest)))
  }
  return widths
}

const computeRowHeights = (rows = {}, rowCount = 0) => Array.from({ length: rowCount }, (_, rowIndex) => {
  const explicitHeight = Number(rows?.[rowIndex]?.height || 0)
  return explicitHeight >= 22 ? Math.min(240, Math.round(explicitHeight)) : DEFAULT_ROW_HEIGHT
})

export const resolveCellStyle = (sheet, rowIndex, columnIndex, mergeInfo = null) => {
  const rawCell = sheet?.source?.rows?.[rowIndex]?.cells?.[columnIndex]
  const styleIndex = rawCell?.style
  const styleDef = Number.isInteger(styleIndex) ? sheet?.source?.styles?.[styleIndex] : null
  const css = {}

  if (styleDef) {
    const bg = String(styleDef.bgcolor || '').trim().toLowerCase()
    if (bg && bg !== '#ffffff' && bg !== '#fff') {
      css.backgroundColor = styleDef.bgcolor
    }
    const fg = String(styleDef.color || '').trim().toLowerCase()
    if (fg && fg !== '#111827' && fg !== '#000000' && fg !== '#000') {
      css.color = styleDef.color
    }
    if (styleDef.align) css.textAlign = styleDef.align
    if (styleDef.valign) css.verticalAlign = styleDef.valign
    if (styleDef.font?.bold) css.fontWeight = '600'
    if (styleDef.font?.italic) css.fontStyle = 'italic'
  } else if (mergeInfo && (mergeInfo.rowspan > 1 || mergeInfo.colspan > 1)) {
    css.textAlign = 'center'
    css.verticalAlign = 'middle'
  }

  return css
}

export const createBlankSheet = (name = 'Sheet1', options = {}) => {
  const cryptoObj = resolveCrypto(options)
  const values = Array.from({ length: MINIMUM_ROWS }, () => Array.from({ length: MINIMUM_COLUMNS }, () => ''))
  return {
    id: createSheetId(cryptoObj),
    name,
    rowCount: MINIMUM_ROWS,
    columnCount: MINIMUM_COLUMNS,
    values,
    colWidths: Array.from({ length: MINIMUM_COLUMNS }, () => DEFAULT_COLUMN_WIDTH),
    rowHeights: Array.from({ length: MINIMUM_ROWS }, () => DEFAULT_ROW_HEIGHT),
    merges: [],
    source: { name, rows: { len: 100 }, cols: { len: 26 }, merges: [], styles: [], validations: [], freeze: 'A1' }
  }
}

export const countUsedColumns = (rows = {}, merges = []) => {
  let maxCol = Object.entries(rows).reduce((maximum, [rowKey, row]) => {
    if (rowKey === 'len' || !row?.cells) return maximum
    const rowMaximum = Object.keys(row.cells).reduce((value, columnKey) => Math.max(value, Number(columnKey) + 1 || 0), 0)
    return Math.max(maximum, rowMaximum)
  }, 0)

  for (const rawRange of Array.isArray(merges) ? merges : []) {
    const parsed = parseMergeRange(rawRange)
    if (parsed) {
      maxCol = Math.max(maxCol, parsed.endCol + 1)
    }
  }
  return maxCol
}

export const countUsedRows = (rows = {}, merges = []) => {
  let maxRow = Object.keys(rows).reduce((maximum, rowKey) => (
    rowKey === 'len' ? maximum : Math.max(maximum, Number(rowKey) + 1 || 0)
  ), 0)

  for (const rawRange of Array.isArray(merges) ? merges : []) {
    const parsed = parseMergeRange(rawRange)
    if (parsed) {
      maxRow = Math.max(maxRow, parsed.endRow + 1)
    }
  }
  return maxRow
}

export const toEditableSheet = (source, index = 0, options = {}) => {
  const cryptoObj = resolveCrypto(options)
  const rows = source?.rows && typeof source.rows === 'object' ? source.rows : {}
  const rawMerges = Array.isArray(source?.merges) ? source.merges : []
  const usedRows = countUsedRows(rows, rawMerges)
  const usedCols = countUsedColumns(rows, rawMerges)
  const rowCount = Math.min(MAXIMUM_ROWS, Math.max(MINIMUM_ROWS, usedRows))
  const columnCount = Math.min(MAXIMUM_COLUMNS, Math.max(MINIMUM_COLUMNS, usedCols))
  const mergeLayout = buildMergeLayout(rawMerges, rowCount, columnCount)

  const values = Array.from({ length: rowCount }, (_, rowIndex) => (
    Array.from({ length: columnCount }, (_, columnIndex) => {
      const coveredBy = mergeLayout.covered.get(`${rowIndex}:${columnIndex}`)
      if (coveredBy) {
        const masterVal = rows?.[coveredBy.startRow]?.cells?.[coveredBy.startCol]?.text
        return masterVal == null ? '' : String(masterVal)
      }
      const value = rows?.[rowIndex]?.cells?.[columnIndex]?.text
      return value == null ? '' : String(value)
    })
  ))

  const colWidths = computeColumnWidths({
    cols: source?.cols || {},
    values,
    rowCount,
    columnCount,
    mergeLayout
  })
  const rowHeights = computeRowHeights(rows, rowCount)

  return {
    id: createSheetId(cryptoObj),
    name: String(source?.name || `Sheet${index + 1}`),
    rowCount,
    columnCount,
    values,
    colWidths,
    rowHeights,
    merges: mergeLayout.list.map((item) => item.raw),
    source: clone(source || createBlankSheet(undefined, { crypto: cryptoObj }).source)
  }
}

export const sheetPayload = (sheet) => {
  const source = clone(sheet.source || {})
  const originalRows = source.rows && typeof source.rows === 'object' ? source.rows : {}
  const mergeLayout = buildMergeLayout(sheet.merges || source.merges || [], sheet.rowCount, sheet.columnCount)
  const rows = { len: Math.max(100, sheet.rowCount) }

  for (let rowIndex = 0; rowIndex < sheet.rowCount; rowIndex += 1) {
    const originalRow = originalRows[rowIndex] && typeof originalRows[rowIndex] === 'object' ? clone(originalRows[rowIndex]) : {}
    const originalCells = originalRow.cells && typeof originalRow.cells === 'object' ? originalRow.cells : {}
    const cells = {}
    for (let columnIndex = 0; columnIndex < sheet.columnCount; columnIndex += 1) {
      const coveredBy = mergeLayout.covered.get(`${rowIndex}:${columnIndex}`)
      const masterText = coveredBy
        ? String(sheet.values[coveredBy.startRow]?.[coveredBy.startCol] ?? '')
        : String(sheet.values[rowIndex]?.[columnIndex] ?? '')
      const originalCell = originalCells[columnIndex] && typeof originalCells[columnIndex] === 'object' ? clone(originalCells[columnIndex]) : {}
      if (masterText !== '' || Object.keys(originalCell).length > 0) {
        cells[columnIndex] = { ...originalCell, text: masterText }
      }
    }
    if (Number(sheet.rowHeights?.[rowIndex]) > DEFAULT_ROW_HEIGHT) {
      originalRow.height = Number(sheet.rowHeights[rowIndex])
    }
    if (Object.keys(cells).length > 0 || Object.keys(originalRow).some((key) => key !== 'cells')) {
      rows[rowIndex] = { ...originalRow, cells }
    }
  }

  const cols = { ...(source.cols || {}), len: Math.max(26, sheet.columnCount) }
  if (Array.isArray(sheet.colWidths)) {
    sheet.colWidths.forEach((width, colIndex) => {
      if (Number(width) > 0 && (cols[colIndex]?.width || Number(width) !== DEFAULT_COLUMN_WIDTH)) {
        cols[colIndex] = { ...(cols[colIndex] || {}), width: Math.round(Number(width)) }
      }
    })
  }

  return {
    ...source,
    name: sheet.name,
    rows,
    cols,
    merges: mergeLayout.list.map((item) => item.raw),
    styles: Array.isArray(source.styles) ? source.styles : [],
    validations: Array.isArray(source.validations) ? source.validations : [],
    freeze: source.freeze || 'A1'
  }
}

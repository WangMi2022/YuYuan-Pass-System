import { createBlankSpreadsheetSheet, parseCellAddress } from './spreadsheet.js'

const legacyType = 'asset-center-excel-v1'
const storedType = 'asset-center-spreadsheet-v2'

const normalizeStoredSheet = (sheet, index) => {
  const name = `Sheet${index + 1}`
  if (!sheet || typeof sheet !== 'object' || Array.isArray(sheet)) return createBlankSpreadsheetSheet(name)
  if (!Array.isArray(sheet.rows)) return sheet

  // A blank row is still a coordinate. Never compact the legacy row array.
  const rows = { len: Math.max(100, sheet.rows.length + 20) }
  let columnCount = 26
  sheet.rows.forEach((row, rowIndex) => {
    const cells = {}
    const values = Array.isArray(row) ? row : [row]
    columnCount = Math.max(columnCount, values.length)
    values.forEach((value, colIndex) => {
      const text = String(value ?? '')
      if (text !== '') cells[colIndex] = { text }
    })
    if (Object.keys(cells).length) rows[rowIndex] = { cells }
  })
  return {
    ...createBlankSpreadsheetSheet(name),
    ...sheet,
    rows,
    cols: { ...sheet.cols, len: Math.max(Number(sheet.cols?.len || 0), columnCount) }
  }
}

export const parseStoredExcelContent = (content) => {
  try {
    const workbook = JSON.parse(content)
    if (![storedType, legacyType].includes(workbook?.type) || !Array.isArray(workbook.sheets)) return null
    const sheets = workbook.sheets.length
      ? workbook.sheets.map(normalizeStoredSheet)
      : [createBlankSpreadsheetSheet()]
    return { ...workbook, sheets }
  } catch {
    return null
  }
}

export const serializeExcelContent = (workbook) => JSON.stringify({ ...workbook, type: storedType })

// Keep the online representation within the server's MaxEditableBytes UTF-8 byte limit.
const maxOnlineSpreadsheetBytes = 2 * 1024 * 1024
export const isExcelContentTooLarge = (content) => content.length > maxOnlineSpreadsheetBytes ||
  new TextEncoder().encode(content).byteLength > maxOnlineSpreadsheetBytes

export const workbookToSpreadsheetData = (workbook) => workbook.worksheets.map((worksheet, sheetIndex) => {
  const sheet = createBlankSpreadsheetSheet(worksheet.name || `Sheet${sheetIndex + 1}`)
  const rows = { len: Math.max(100, worksheet.rowCount + 20) }
  const cols = { len: Math.max(26, worksheet.columnCount + 6) }
  const styles = []
  const styleIndexMap = new Map()
  const colorFromExcel = (color) => {
    const value = String(color?.argb || '').trim()
    return value.length >= 6 ? `#${value.slice(-6)}` : ''
  }
  const styleOfCell = (cell) => {
    if (!cell.font && !cell.fill && !cell.alignment) return undefined
    const style = {
      bgcolor: colorFromExcel(cell.fill?.fgColor) || '#ffffff',
      align: ['left', 'center', 'right'].includes(cell.alignment?.horizontal) ? cell.alignment.horizontal : 'left',
      valign: ['top', 'bottom'].includes(cell.alignment?.vertical) ? cell.alignment.vertical : 'middle',
      textwrap: !!cell.alignment?.wrapText,
      color: colorFromExcel(cell.font?.color) || '#111827',
      font: {
        name: cell.font?.name || 'Microsoft YaHei',
        size: Number(cell.font?.size || 10),
        bold: !!cell.font?.bold,
        italic: !!cell.font?.italic
      }
    }
    const key = JSON.stringify(style)
    if (!styleIndexMap.has(key)) {
      styleIndexMap.set(key, styles.length)
      styles.push(style)
    }
    return styleIndexMap.get(key)
  }

  worksheet.columns?.forEach((column, index) => {
    const width = Number(column?.width || 0)
    if (width > 0) cols[index] = { width: Math.max(60, Math.round(width * 8)) }
  })
  // ExcelJS's includeEmpty iterators create all intervening rows/cells in sparse sheets.
  // The model retains instantiated, styled-only cells and row heights without filling the gaps.
  const model = worksheet.model
  for (const row of model.rows) {
    const sparseRow = {}
    if (row.height) sparseRow.height = Math.max(24, Math.round(row.height * 1.33))
    const cells = {}
    for (const cellModel of row.cells) {
      const address = parseCellAddress(cellModel.address)
      if (!address) continue
      const cell = worksheet.getCell(row.number, address.col + 1)
      // Covered cells display the master's value; ExcelJS also throws on .text
      // for a covered cell whose master is blank.
      const text = cell.master === cell && cell.value != null ? cell.text : ''
      const style = styleOfCell(cell)
      if (text !== '' || style !== undefined) {
        cells[address.col] = style === undefined ? { text } : { text, style }
      }
    }
    if (Object.keys(cells).length) sparseRow.cells = cells
    if (Object.keys(sparseRow).length) rows[row.number - 1] = sparseRow
  }
  return { ...sheet, rows, cols, merges: model.merges, styles }
})
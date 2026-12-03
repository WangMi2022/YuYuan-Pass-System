<template>
  <div class="excel-workbook" :class="{ 'is-readonly': readonly }">
    <div class="excel-formula-bar">
      <div class="excel-name-box" :title="`当前选区 ${selectionLabel}`">
        {{ selectionLabel }}
      </div>
      <span class="excel-fx-badge" aria-hidden="true">fx</span>
      <input
        v-model="formulaText"
        type="text"
        class="excel-formula-input"
        :readonly="readonly"
        :placeholder="readonly ? '点击任意单元格查看完整内容' : '在此输入或双击下方单元格直接编辑'"
        aria-label="单元格内容编辑栏"
        @input="onFormulaInput"
        @keydown.enter.prevent="commitAndStep(1, 0)"
      />
      <div v-if="!readonly" class="excel-ribbon-tools">
        <button type="button" class="excel-tool-btn" title="在末尾插入一行" @click="addRow">
          <el-icon><Rows3 /></el-icon>
          <span>加行</span>
        </button>
        <button type="button" class="excel-tool-btn" title="在右侧插入一列" @click="addColumn">
          <el-icon><Columns3 /></el-icon>
          <span>加列</span>
        </button>
      </div>
    </div>

    <div
      ref="viewportRef"
      class="excel-viewport"
      tabindex="0"
      role="grid"
      :aria-readonly="readonly ? 'true' : 'false'"
      @keydown="onGridKeydown"
    >
      <table v-if="activeSheet" class="excel-sheet-table">
        <colgroup>
          <col class="excel-col-index" />
          <col
            v-for="(width, colIdx) in activeSheet.colWidths"
            :key="`col-${colIdx}`"
            :style="{ width: `${width}px` }"
          />
        </colgroup>
        <thead>
          <tr>
            <th class="excel-corner-cell" aria-label="全选角标" @click="selectCell(0, 0)" />
            <th
              v-for="columnIndex in activeSheet.columnCount"
              :key="`head-${columnIndex}`"
              scope="col"
              class="excel-col-header"
              :class="{ 'is-active-axis': isColumnHighlighted(columnIndex - 1) }"
              @click="selectCell(selectedCell.row, columnIndex - 1)"
            >
              <span>{{ columnLabel(columnIndex - 1) }}</span>
              <i
                class="col-resize-handle"
                role="separator"
                aria-orientation="vertical"
                title="拖拽调整列宽"
                @mousedown.stop.prevent="startColumnResize($event, columnIndex - 1)"
                @click.stop
              />
            </th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="rowIndex in activeSheet.rowCount"
            :key="`row-${rowIndex}`"
            :style="{ height: `${activeSheet.rowHeights[rowIndex - 1] || 30}px` }"
          >
            <th
              scope="row"
              class="excel-row-header"
              :class="{ 'is-active-axis': isRowHighlighted(rowIndex - 1) }"
              @click="selectCell(rowIndex - 1, selectedCell.col)"
            >
              {{ rowIndex }}
            </th>
            <template v-for="columnIndex in activeSheet.columnCount" :key="`cell-${rowIndex}-${columnIndex}`">
              <td
                v-if="!isCoveredCell(rowIndex - 1, columnIndex - 1)"
                class="excel-cell"
                :class="cellClasses(rowIndex - 1, columnIndex - 1)"
                :rowspan="mergeMaster(rowIndex - 1, columnIndex - 1)?.rowspan || undefined"
                :colspan="mergeMaster(rowIndex - 1, columnIndex - 1)?.colspan || undefined"
                :style="cellInlineStyle(rowIndex - 1, columnIndex - 1)"
                @mousedown="onCellMouseDown(rowIndex - 1, columnIndex - 1)"
                @dblclick="startInlineEdit(rowIndex - 1, columnIndex - 1)"
              >
                <textarea
                  v-if="isEditingCell(rowIndex - 1, columnIndex - 1)"
                  ref="inlineEditorRef"
                  v-model="editingDraft"
                  class="excel-inline-editor"
                  :style="editorAlignStyle(rowIndex - 1, columnIndex - 1)"
                  @blur="commitInlineEdit"
                  @keydown="onInlineEditorKeydown"
                />
                <div v-else class="excel-cell-text">{{ cellValue(rowIndex - 1, columnIndex - 1) }}</div>
                <span
                  v-if="isSelectedMaster(rowIndex - 1, columnIndex - 1) && !isEditingCell(rowIndex - 1, columnIndex - 1)"
                  class="excel-fill-handle"
                  aria-hidden="true"
                />
              </td>
            </template>
          </tr>
        </tbody>
      </table>
    </div>

    <footer class="excel-sheet-bar">
      <div class="excel-sheet-tabs" role="tablist" aria-label="工作表切换">
        <button
          v-for="(sheet, index) in sheets"
          :key="sheet.id"
          type="button"
          role="tab"
          class="excel-sheet-tab"
          :class="{ 'is-active': Number(activeSheetIndex) === index }"
          :aria-selected="Number(activeSheetIndex) === index"
          @click="switchSheet(index)"
        >
          <span>{{ sheet.name }}</span>
        </button>
        <button
          v-if="!readonly"
          type="button"
          class="excel-sheet-icon-btn"
          title="新建工作表"
          aria-label="新建工作表"
          @click="addSheet"
        >
          <el-icon><Plus /></el-icon>
        </button>
        <button
          v-if="!readonly && sheets.length > 1"
          type="button"
          class="excel-sheet-icon-btn is-danger"
          title="删除当前工作表"
          aria-label="删除当前工作表"
          @click="removeSheet"
        >
          <el-icon><Trash2 /></el-icon>
        </button>
      </div>
      <div class="excel-sheet-stats">
        <span>{{ statsSummary }}</span>
      </div>
    </footer>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { Bottom as Rows3, Delete as Trash2, Plus, Right as Columns3 } from '@element-plus/icons-vue'
import {
  buildMergeLayout,
  columnLabel,
  createBlankSheet,
  DEFAULT_COLUMN_WIDTH,
  DEFAULT_ROW_HEIGHT,
  formatCellAddress,
  MAXIMUM_COLUMNS as maximumColumns,
  MAXIMUM_ROWS as maximumRows,
  MIN_COLUMN_WIDTH,
  resolveCellStyle,
  sheetPayload,
  toEditableSheet
} from '../utils/spreadsheet'

const props = defineProps({
  modelValue: {
    type: Array,
    default: () => []
  },
  readonly: {
    type: Boolean,
    default: false
  }
})

const emits = defineEmits(['update:modelValue', 'ready'])

const sheets = ref([])
const activeSheetIndex = ref(0)
const viewportRef = ref(null)
const inlineEditorRef = ref(null)
const selectedCell = reactive({ row: 0, col: 0 })
const editingCell = reactive({ active: false, row: -1, col: -1, original: '' })
const editingDraft = ref('')
const formulaText = ref('')
let lastEmittedPayload = ''
let activeResizeCleanup = null

const activeSheet = computed(() => sheets.value[Number(activeSheetIndex.value)] || sheets.value[0])

const activeMergeLayout = computed(() => {
  const sheet = activeSheet.value
  if (!sheet) return { masters: new Map(), covered: new Map(), list: [] }
  return buildMergeLayout(sheet.merges, sheet.rowCount, sheet.columnCount)
})

const mergeMaster = (row, col) => activeMergeLayout.value.masters.get(`${row}:${col}`) || null
const isCoveredCell = (row, col) => activeMergeLayout.value.covered.has(`${row}:${col}`)

const resolveMasterCoords = (row, col) => {
  const sheet = activeSheet.value
  if (!sheet) return { row: 0, col: 0 }
  const clampedRow = Math.max(0, Math.min(row, sheet.rowCount - 1))
  const clampedCol = Math.max(0, Math.min(col, sheet.columnCount - 1))
  const covered = activeMergeLayout.value.covered.get(`${clampedRow}:${clampedCol}`)
  if (covered) {
    return { row: covered.startRow, col: covered.startCol }
  }
  return { row: clampedRow, col: clampedCol }
}

const activeSelectionRange = computed(() => {
  const master = mergeMaster(selectedCell.row, selectedCell.col)
  if (master) {
    return {
      startRow: master.startRow,
      endRow: master.endRow,
      startCol: master.startCol,
      endCol: master.endCol,
      raw: master.raw
    }
  }
  return {
    startRow: selectedCell.row,
    endRow: selectedCell.row,
    startCol: selectedCell.col,
    endCol: selectedCell.col,
    raw: formatCellAddress(selectedCell.row, selectedCell.col)
  }
})

const selectionLabel = computed(() => activeSelectionRange.value.raw)

const statsSummary = computed(() => {
  const sheet = activeSheet.value
  if (!sheet) return ''
  let nonEmptyRows = 0
  for (let r = 0; r < sheet.rowCount; r += 1) {
    if (sheet.values[r]?.some((val) => val !== '')) nonEmptyRows += 1
  }
  const mergeCount = activeMergeLayout.value.list.length
  const parts = [`有效行 ${nonEmptyRows}`, `${sheet.rowCount}×${sheet.columnCount}`]
  if (mergeCount > 0) parts.push(`合并区域 ${mergeCount}`)
  parts.push(props.readonly ? '只读预览' : '双击单元格编辑')
  return parts.join(' · ')
})

const isRowHighlighted = (rowIndex) => {
  const range = activeSelectionRange.value
  return rowIndex >= range.startRow && rowIndex <= range.endRow
}

const isColumnHighlighted = (colIndex) => {
  const range = activeSelectionRange.value
  return colIndex >= range.startCol && colIndex <= range.endCol
}

const isSelectedMaster = (row, col) => selectedCell.row === row && selectedCell.col === col
const isEditingCell = (row, col) => editingCell.active && editingCell.row === row && editingCell.col === col

const cellValue = (rowIndex, columnIndex) => activeSheet.value?.values?.[rowIndex]?.[columnIndex] ?? ''

const syncFormulaText = () => {
  formulaText.value = cellValue(selectedCell.row, selectedCell.col)
}

const emitChange = () => {
  const payload = sheets.value.map(sheetPayload)
  lastEmittedPayload = JSON.stringify(payload)
  emits('update:modelValue', payload)
}

const setCellText = (rowIndex, columnIndex, value) => {
  const sheet = activeSheet.value
  if (!sheet) return
  const { row, col } = resolveMasterCoords(rowIndex, columnIndex)
  const next = String(value ?? '')
  if (sheet.values[row][col] === next) return
  sheet.values[row][col] = next
  if (selectedCell.row === row && selectedCell.col === col) {
    formulaText.value = next
  }
  emitChange()
}

const selectCell = (row, col) => {
  if (editingCell.active) {
    commitInlineEdit()
  }
  const master = resolveMasterCoords(row, col)
  selectedCell.row = master.row
  selectedCell.col = master.col
  syncFormulaText()
}

const onCellMouseDown = (row, col) => {
  if (isEditingCell(row, col)) return
  selectCell(row, col)
}

const focusInlineEditor = () => {
  nextTick(() => {
    const target = Array.isArray(inlineEditorRef.value) ? inlineEditorRef.value[0] : inlineEditorRef.value
    if (target && typeof target.focus === 'function') {
      target.focus()
      const len = target.value?.length || 0
      target.setSelectionRange?.(len, len)
    }
  })
}

const startInlineEdit = (row, col, initialText = null) => {
  if (props.readonly) return
  const master = resolveMasterCoords(row, col)
  selectedCell.row = master.row
  selectedCell.col = master.col
  const currentVal = cellValue(master.row, master.col)
  editingCell.active = true
  editingCell.row = master.row
  editingCell.col = master.col
  editingCell.original = currentVal
  editingDraft.value = initialText === null ? currentVal : initialText
  formulaText.value = editingDraft.value
  focusInlineEditor()
}

const commitInlineEdit = () => {
  if (!editingCell.active) return
  const { row, col } = editingCell
  const nextValue = editingDraft.value
  editingCell.active = false
  editingCell.row = -1
  editingCell.col = -1
  setCellText(row, col, nextValue)
  syncFormulaText()
}

const cancelInlineEdit = () => {
  if (!editingCell.active) return
  editingDraft.value = editingCell.original
  editingCell.active = false
  editingCell.row = -1
  editingCell.col = -1
  syncFormulaText()
  nextTick(() => viewportRef.value?.focus())
}

const stepSelection = (rowDelta, colDelta) => {
  const sheet = activeSheet.value
  if (!sheet) return
  const range = activeSelectionRange.value
  let nextRow = selectedCell.row
  let nextCol = selectedCell.col
  if (rowDelta > 0) nextRow = Math.min(sheet.rowCount - 1, range.endRow + rowDelta)
  else if (rowDelta < 0) nextRow = Math.max(0, range.startRow + rowDelta)
  if (colDelta > 0) nextCol = Math.min(sheet.columnCount - 1, range.endCol + colDelta)
  else if (colDelta < 0) nextCol = Math.max(0, range.startCol + colDelta)
  selectCell(nextRow, nextCol)
}

const commitAndStep = (rowDelta, colDelta) => {
  if (editingCell.active) {
    commitInlineEdit()
  }
  stepSelection(rowDelta, colDelta)
  nextTick(() => viewportRef.value?.focus())
}

const onFormulaInput = () => {
  if (props.readonly) return
  if (editingCell.active) {
    editingDraft.value = formulaText.value
  }
  setCellText(selectedCell.row, selectedCell.col, formulaText.value)
}

const onInlineEditorKeydown = (event) => {
  if (event.key === 'Escape') {
    event.preventDefault()
    cancelInlineEdit()
    return
  }
  if (event.key === 'Enter') {
    if (event.altKey) {
      const target = event.target
      const start = target.selectionStart ?? editingDraft.value.length
      const end = target.selectionEnd ?? editingDraft.value.length
      editingDraft.value = `${editingDraft.value.slice(0, start)}\n${editingDraft.value.slice(end)}`
      nextTick(() => target.setSelectionRange?.(start + 1, start + 1))
      event.preventDefault()
      return
    }
    event.preventDefault()
    commitAndStep(event.shiftKey ? -1 : 1, 0)
    return
  }
  if (event.key === 'Tab') {
    event.preventDefault()
    commitAndStep(0, event.shiftKey ? -1 : 1)
  }
}

const onGridKeydown = (event) => {
  if (editingCell.active) return
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    stepSelection(1, 0)
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    stepSelection(-1, 0)
  } else if (event.key === 'ArrowRight') {
    event.preventDefault()
    stepSelection(0, 1)
  } else if (event.key === 'ArrowLeft') {
    event.preventDefault()
    stepSelection(0, -1)
  } else if (event.key === 'Tab') {
    event.preventDefault()
    stepSelection(0, event.shiftKey ? -1 : 1)
  } else if (event.key === 'Enter' || event.key === 'F2') {
    if (!props.readonly) {
      event.preventDefault()
      startInlineEdit(selectedCell.row, selectedCell.col)
    }
  } else if ((event.key === 'Backspace' || event.key === 'Delete') && !props.readonly) {
    event.preventDefault()
    setCellText(selectedCell.row, selectedCell.col, '')
  } else if (
    !props.readonly &&
    event.key.length === 1 &&
    !event.ctrlKey &&
    !event.metaKey &&
    !event.altKey
  ) {
    event.preventDefault()
    startInlineEdit(selectedCell.row, selectedCell.col, event.key)
  }
}

const cellClasses = (row, col) => {
  const merge = mergeMaster(row, col)
  const val = cellValue(row, col)
  return {
    'is-selected': isSelectedMaster(row, col),
    'is-editing': isEditingCell(row, col),
    'is-merged': Boolean(merge),
    'is-header-like': row === 0 && val !== '',
    'is-Numeric': val !== '' && /^-?\d+(\.\d+)?%?$/.test(val.trim())
  }
}

const cellInlineStyle = (row, col) => {
  const sheet = activeSheet.value
  if (!sheet) return {}
  return resolveCellStyle(sheet, row, col, mergeMaster(row, col))
}

const editorAlignStyle = (row, col) => {
  const base = cellInlineStyle(row, col)
  return {
    textAlign: base.textAlign || 'left',
    fontWeight: base.fontWeight || '400'
  }
}

const startColumnResize = (event, colIndex) => {
  const sheet = activeSheet.value
  if (!sheet) return
  const startX = event.clientX
  const initialWidth = Number(sheet.colWidths[colIndex] || DEFAULT_COLUMN_WIDTH)

  const onMouseMove = (moveEvent) => {
    const nextWidth = Math.max(MIN_COLUMN_WIDTH, Math.min(560, initialWidth + (moveEvent.clientX - startX)))
    sheet.colWidths[colIndex] = Math.round(nextWidth)
  }

  const onMouseUp = () => {
    window.removeEventListener('mousemove', onMouseMove)
    window.removeEventListener('mouseup', onMouseUp)
    activeResizeCleanup = null
    if (!props.readonly) {
      emitChange()
    }
  }

  activeResizeCleanup = onMouseUp
  window.addEventListener('mousemove', onMouseMove)
  window.addEventListener('mouseup', onMouseUp)
}

const syncFromProps = (value) => {
  const normalized = Array.isArray(value) && value.length ? value : [createBlankSheet().source]
  const payload = JSON.stringify(normalized)
  if (payload === lastEmittedPayload) return
  sheets.value = normalized.map((item, idx) => toEditableSheet(item, idx))
  activeSheetIndex.value = Math.min(Number(activeSheetIndex.value) || 0, Math.max(0, sheets.value.length - 1))
  const master = resolveMasterCoords(selectedCell.row, selectedCell.col)
  selectedCell.row = master.row
  selectedCell.col = master.col
  editingCell.active = false
  syncFormulaText()
}

const addRow = () => {
  const sheet = activeSheet.value
  if (!sheet || sheet.rowCount >= maximumRows) return
  sheet.values.push(Array.from({ length: sheet.columnCount }, () => ''))
  sheet.rowHeights.push(DEFAULT_ROW_HEIGHT)
  sheet.rowCount += 1
  emitChange()
}

const addColumn = () => {
  const sheet = activeSheet.value
  if (!sheet || sheet.columnCount >= maximumColumns) return
  sheet.values.forEach((row) => row.push(''))
  sheet.colWidths.push(DEFAULT_COLUMN_WIDTH)
  sheet.columnCount += 1
  emitChange()
}

const addSheet = () => {
  commitInlineEdit()
  const sheet = createBlankSheet(`Sheet${sheets.value.length + 1}`)
  sheets.value.push(sheet)
  activeSheetIndex.value = sheets.value.length - 1
  selectedCell.row = 0
  selectedCell.col = 0
  syncFormulaText()
  emitChange()
}

const removeSheet = () => {
  if (sheets.value.length <= 1) return
  commitInlineEdit()
  sheets.value.splice(Number(activeSheetIndex.value), 1)
  activeSheetIndex.value = Math.max(0, Math.min(Number(activeSheetIndex.value), sheets.value.length - 1))
  selectedCell.row = 0
  selectedCell.col = 0
  syncFormulaText()
  emitChange()
}

const switchSheet = (index) => {
  if (Number(activeSheetIndex.value) === index) return
  commitInlineEdit()
  activeSheetIndex.value = index
  const master = resolveMasterCoords(0, 0)
  selectedCell.row = master.row
  selectedCell.col = master.col
  syncFormulaText()
  emitReady()
}

const emitReady = () => emits('ready', { sheetCount: sheets.value.length })

watch(editingDraft, (val) => {
  if (editingCell.active) {
    formulaText.value = val
  }
})

watch(() => props.modelValue, syncFromProps, { deep: false, immediate: true })
onMounted(emitReady)
onBeforeUnmount(() => {
  if (activeResizeCleanup) activeResizeCleanup()
})
</script>

<style scoped lang="scss">
.excel-workbook {
  --excel-accent: #15803d;
  --excel-accent-soft: rgb(21 128 61 / 10%);
  --excel-grid-border: #dde3ec;
  --excel-header-bg: #f3f5f9;
  --excel-header-border: #cfd7e3;
  --excel-header-text: #475569;
  --excel-sheet-bg: #ffffff;
  --excel-row-head-bg: #f8fafc;

  display: flex;
  flex-direction: column;
  width: 100%;
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  border: 1px solid var(--excel-header-border);
  border-radius: 10px;
  background: var(--excel-sheet-bg);
  color: var(--na-foreground, #0f172a);
  font-size: 13px;
  user-select: none;
}

:global(html.dark) .excel-workbook {
  --excel-accent: #22c55e;
  --excel-accent-soft: rgb(34 197 94 / 15%);
  --excel-grid-border: #273042;
  --excel-header-bg: #181e2b;
  --excel-header-border: #313b52;
  --excel-header-text: #94a3b8;
  --excel-sheet-bg: #121620;
  --excel-row-head-bg: #171c28;
}

.excel-formula-bar {
  display: flex;
  align-items: center;
  min-height: 36px;
  padding: 4px 8px;
  gap: 8px;
  border-bottom: 1px solid var(--excel-header-border);
  background: var(--excel-header-bg);
}

.excel-name-box {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 72px;
  height: 26px;
  padding: 0 8px;
  border: 1px solid var(--excel-header-border);
  border-radius: 5px;
  background: var(--excel-sheet-bg);
  color: var(--na-foreground, #0f172a);
  font-family: var(--na-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  font-weight: 600;
}

.excel-fx-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  color: var(--excel-header-text);
  font-family: Georgia, "Times New Roman", serif;
  font-size: 13px;
  font-style: italic;
  font-weight: 700;
  user-select: none;
}

.excel-formula-input {
  flex: 1;
  min-width: 0;
  height: 26px;
  padding: 0 10px;
  border: 1px solid var(--excel-header-border);
  border-radius: 5px;
  background: var(--excel-sheet-bg);
  color: var(--na-foreground, #0f172a);
  font-family: inherit;
  font-size: 13px;
  outline: none;
  transition: border-color 140ms ease, box-shadow 140ms ease;
}

.excel-formula-input:focus {
  border-color: var(--excel-accent);
  box-shadow: 0 0 0 2px var(--excel-accent-soft);
}

.excel-ribbon-tools {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.excel-tool-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 9px;
  border: 1px solid var(--excel-header-border);
  border-radius: 5px;
  background: var(--excel-sheet-bg);
  color: var(--na-foreground, #0f172a);
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
  transition: border-color 140ms ease, color 140ms ease, background-color 140ms ease;
}

.excel-tool-btn:hover {
  border-color: var(--excel-accent);
  background: var(--excel-accent-soft);
  color: var(--excel-accent);
}

.excel-viewport {
  position: relative;
  height: min(620px, calc(100vh - 260px));
  min-height: 460px;
  overflow: auto;
  background: var(--excel-sheet-bg);
  outline: none;
}

.excel-sheet-table {
  width: max-content;
  border-collapse: separate;
  border-spacing: 0;
  table-layout: fixed;
  background: var(--excel-sheet-bg);
}

.excel-col-index {
  width: 46px;
  min-width: 46px;
}

.excel-corner-cell {
  position: sticky;
  top: 0;
  left: 0;
  z-index: 5;
  width: 46px;
  height: 28px;
  padding: 0;
  border-right: 1px solid var(--excel-header-border);
  border-bottom: 1px solid var(--excel-header-border);
  background: var(--excel-header-bg);
  cursor: pointer;
}

.excel-corner-cell::after {
  content: "";
  position: absolute;
  right: 5px;
  bottom: 5px;
  border-style: solid;
  border-width: 0 0 9px 9px;
  border-color: transparent transparent #94a3b8 transparent;
}

.excel-col-header {
  position: sticky;
  top: 0;
  z-index: 4;
  height: 28px;
  padding: 0 6px;
  border-right: 1px solid var(--excel-header-border);
  border-bottom: 1px solid var(--excel-header-border);
  background: var(--excel-header-bg);
  color: var(--excel-header-text);
  font-size: 12px;
  font-weight: 600;
  text-align: center;
  vertical-align: middle;
  cursor: pointer;
}

.excel-col-header.is-active-axis {
  background: color-mix(in srgb, var(--excel-accent) 11%, var(--excel-header-bg));
  color: var(--excel-accent);
  box-shadow: inset 0 -2px 0 var(--excel-accent);
}

.col-resize-handle {
  position: absolute;
  top: 0;
  right: -2px;
  z-index: 6;
  width: 5px;
  height: 100%;
  cursor: col-resize;
}

.col-resize-handle:hover {
  background: var(--excel-accent);
}

.excel-row-header {
  position: sticky;
  left: 0;
  z-index: 3;
  width: 46px;
  padding: 0 4px;
  border-right: 1px solid var(--excel-header-border);
  border-bottom: 1px solid var(--excel-header-border);
  background: var(--excel-header-bg);
  color: var(--excel-header-text);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  font-weight: 500;
  text-align: center;
  vertical-align: middle;
  cursor: pointer;
}

.excel-row-header.is-active-axis {
  background: color-mix(in srgb, var(--excel-accent) 11%, var(--excel-header-bg));
  color: var(--excel-accent);
  font-weight: 700;
  box-shadow: inset -2px 0 0 var(--excel-accent);
}

.excel-cell {
  position: relative;
  padding: 5px 9px;
  border-right: 1px solid var(--excel-grid-border);
  border-bottom: 1px solid var(--excel-grid-border);
  background: var(--excel-sheet-bg);
  color: var(--na-foreground, #0f172a);
  line-height: 1.45;
  text-align: left;
  vertical-align: middle;
  cursor: cell;
  user-select: text;
}

.excel-cell.is-header-like {
  background: var(--excel-row-head-bg);
  font-weight: 600;
}

.excel-cell.is-Numeric {
  font-variant-numeric: tabular-nums;
}

.excel-cell.is-selected {
  z-index: 2;
  outline: 2px solid var(--excel-accent);
  outline-offset: -2px;
  background-image: linear-gradient(var(--excel-accent-soft), var(--excel-accent-soft));
}

.excel-cell.is-editing {
  z-index: 3;
  padding: 0;
  outline: 2px solid var(--excel-accent);
  outline-offset: -2px;
  background-image: none;
  box-shadow: 0 6px 18px rgb(15 23 42 / 12%);
}

.excel-cell-text {
  min-height: 18px;
  white-space: pre-wrap;
  overflow-wrap: break-word;
  word-break: break-word;
}

.excel-inline-editor {
  display: block;
  width: 100%;
  height: 100%;
  min-height: 28px;
  margin: 0;
  padding: 5px 8px;
  border: 0;
  outline: none;
  resize: none;
  background: var(--excel-sheet-bg);
  color: var(--na-foreground, #0f172a);
  font-family: inherit;
  font-size: 13px;
  line-height: 1.45;
}

.excel-fill-handle {
  position: absolute;
  right: -3px;
  bottom: -3px;
  z-index: 4;
  width: 6px;
  height: 6px;
  border: 1px solid var(--excel-sheet-bg);
  background: var(--excel-accent);
  pointer-events: none;
}

.excel-sheet-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 34px;
  padding: 0 12px 0 8px;
  border-top: 1px solid var(--excel-header-border);
  background: var(--excel-header-bg);
}

.excel-sheet-tabs {
  display: flex;
  align-items: stretch;
  gap: 2px;
  min-width: 0;
  overflow-x: auto;
}

.excel-sheet-tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  height: 33px;
  padding: 0 14px;
  border: 0;
  border-right: 1px solid transparent;
  border-left: 1px solid transparent;
  background: transparent;
  color: var(--excel-header-text);
  font-size: 12.5px;
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: color 140ms ease, background-color 140ms ease;
}

.excel-sheet-tab:hover {
  background: rgb(15 23 42 / 4%);
  color: var(--na-foreground, #0f172a);
}

.excel-sheet-tab.is-active {
  border-right-color: var(--excel-header-border);
  border-left-color: var(--excel-header-border);
  background: var(--excel-sheet-bg);
  color: var(--excel-accent);
  font-weight: 600;
  box-shadow: inset 0 -2px 0 var(--excel-accent);
}

.excel-sheet-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  align-self: center;
  width: 24px;
  height: 24px;
  margin-left: 4px;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--excel-header-text);
  cursor: pointer;
  transition: background-color 140ms ease, color 140ms ease;
}

.excel-sheet-icon-btn:hover {
  background: rgb(15 23 42 / 6%);
  color: var(--na-foreground, #0f172a);
}

.excel-sheet-icon-btn.is-danger:hover {
  background: rgb(220 38 38 / 10%);
  color: #dc2626;
}

.excel-sheet-stats {
  flex-shrink: 0;
  color: var(--excel-header-text);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}

@media (max-width: 720px) {
  .excel-sheet-stats {
    display: none;
  }
}
</style>

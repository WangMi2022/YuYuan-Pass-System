<template>
  <div class="spreadsheet-editor-shell">
    <div class="spreadsheet-toolbar">
      <el-tabs v-model="activeSheetIndex" class="sheet-tabs" @tab-change="emitReady">
        <el-tab-pane v-for="(sheet, index) in sheets" :key="sheet.id" :label="sheet.name" :name="index" />
      </el-tabs>
      <div v-if="!readonly" class="spreadsheet-actions">
        <el-button :icon="Plus" title="新增工作表" @click="addSheet" />
        <el-button :icon="Rows3" title="新增行" @click="addRow" />
        <el-button :icon="Columns3" title="新增列" @click="addColumn" />
        <el-button :icon="Trash2" title="删除当前工作表" :disabled="sheets.length <= 1" @click="removeSheet" />
      </div>
    </div>

    <div class="spreadsheet-grid-wrap">
      <table v-if="activeSheet" class="spreadsheet-grid">
        <thead>
          <tr>
            <th class="row-number">#</th>
            <th v-for="columnIndex in activeSheet.columnCount" :key="columnIndex">
              {{ columnLabel(columnIndex - 1) }}
            </th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="rowIndex in activeSheet.rowCount" :key="rowIndex">
            <th class="row-number">{{ rowIndex }}</th>
            <td v-for="columnIndex in activeSheet.columnCount" :key="columnIndex">
              <span v-if="readonly">{{ cellValue(rowIndex - 1, columnIndex - 1) }}</span>
              <el-input
                v-else
                :model-value="cellValue(rowIndex - 1, columnIndex - 1)"
                @update:model-value="updateCell(rowIndex - 1, columnIndex - 1, $event)"
              />
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { Bottom as Rows3, Delete as Trash2, Plus, Right as Columns3 } from '@element-plus/icons-vue'
import {
  columnLabel,
  createBlankSheet,
  MAXIMUM_COLUMNS as maximumColumns,
  MAXIMUM_ROWS as maximumRows,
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
let lastEmittedPayload = ''

const activeSheet = computed(() => sheets.value[Number(activeSheetIndex.value)] || sheets.value[0])

const emitChange = () => {
  const payload = sheets.value.map(sheetPayload)
  lastEmittedPayload = JSON.stringify(payload)
  emits('update:modelValue', payload)
}

const syncFromProps = (value) => {
  const normalized = Array.isArray(value) && value.length ? value : [createBlankSheet().source]
  const payload = JSON.stringify(normalized)
  if (payload === lastEmittedPayload) return
  sheets.value = normalized.map(toEditableSheet)
  activeSheetIndex.value = Math.min(Number(activeSheetIndex.value) || 0, sheets.value.length - 1)
}

const cellValue = (rowIndex, columnIndex) => activeSheet.value?.values?.[rowIndex]?.[columnIndex] ?? ''

const updateCell = (rowIndex, columnIndex, value) => {
  const sheet = activeSheet.value
  if (!sheet) return
  sheet.values[rowIndex][columnIndex] = String(value ?? '')
  emitChange()
}

const addRow = () => {
  const sheet = activeSheet.value
  if (!sheet || sheet.rowCount >= maximumRows) return
  sheet.values.push(Array.from({ length: sheet.columnCount }, () => ''))
  sheet.rowCount += 1
  emitChange()
}

const addColumn = () => {
  const sheet = activeSheet.value
  if (!sheet || sheet.columnCount >= maximumColumns) return
  sheet.values.forEach((row) => row.push(''))
  sheet.columnCount += 1
  emitChange()
}

const addSheet = () => {
  const sheet = createBlankSheet(`Sheet${sheets.value.length + 1}`)
  sheets.value.push(sheet)
  activeSheetIndex.value = sheets.value.length - 1
  emitChange()
}

const removeSheet = () => {
  if (sheets.value.length <= 1) return
  sheets.value.splice(Number(activeSheetIndex.value), 1)
  activeSheetIndex.value = Math.max(0, Math.min(Number(activeSheetIndex.value), sheets.value.length - 1))
  emitChange()
}

const emitReady = () => emits('ready', { sheetCount: sheets.value.length })

watch(() => props.modelValue, syncFromProps, { deep: false, immediate: true })
onMounted(emitReady)
</script>

<style scoped lang="scss">
.spreadsheet-editor-shell {
  width: 100%;
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  border: 1px solid var(--el-border-color-light);
  border-radius: 8px;
  background: var(--el-bg-color);
}

.spreadsheet-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 52px;
  padding: 0 12px;
  border-bottom: 1px solid var(--el-border-color-light);
}

.sheet-tabs {
  min-width: 0;
  flex: 1;
}

.sheet-tabs :deep(.el-tabs__header) {
  margin: 0;
}

.spreadsheet-actions {
  display: flex;
  gap: 6px;
}

.spreadsheet-grid-wrap {
  height: min(620px, calc(100vh - 250px));
  min-height: 480px;
  overflow: auto;
}

.spreadsheet-grid {
  width: max-content;
  min-width: 100%;
  border-collapse: separate;
  border-spacing: 0;
  table-layout: fixed;
}

.spreadsheet-grid th,
.spreadsheet-grid td {
  width: 140px;
  min-width: 140px;
  height: 36px;
  padding: 0;
  border-right: 1px solid var(--el-border-color-lighter);
  border-bottom: 1px solid var(--el-border-color-lighter);
  background: var(--el-bg-color);
}

.spreadsheet-grid thead th {
  position: sticky;
  top: 0;
  z-index: 2;
  color: var(--el-text-color-secondary);
  background: var(--el-fill-color-light);
}

.spreadsheet-grid .row-number {
  position: sticky;
  left: 0;
  z-index: 1;
  width: 52px;
  min-width: 52px;
  text-align: center;
  color: var(--el-text-color-secondary);
  background: var(--el-fill-color-light);
}

.spreadsheet-grid thead .row-number {
  z-index: 3;
}

.spreadsheet-grid td > span {
  display: block;
  overflow: hidden;
  padding: 0 8px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.spreadsheet-grid :deep(.el-input__wrapper) {
  min-height: 35px;
  padding: 0 8px;
  border-radius: 0;
  box-shadow: none;
}
</style>

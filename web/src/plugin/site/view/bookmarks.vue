<template>
  <main class="na-page na-page--list site-launchpad">
    <AppPageHeader
      title-id="site-title"
      title="站点收藏"
      description="集中收纳日常高频业务系统、文档库与运维门户，点击卡片即可在新标签页直达。"
    >
      <template #actions>
        <div class="launchpad-summary" aria-label="站点收录统计">
          <span>收录 <strong>{{ total }}</strong> 站</span>
          <i aria-hidden="true" />
          <span>本页累计访问 <strong>{{ pageVisitTotal }}</strong> 次</span>
        </div>
        <el-button :icon="Refresh" :loading="loading" @click="refreshAll">刷新</el-button>
        <el-button type="primary" :icon="Plus" @click="openCreate">新增站点</el-button>
      </template>
    </AppPageHeader>

    <section class="launchpad-toolbar" aria-label="站点检索与分类切换">
      <nav class="category-pills" aria-label="按分类筛选站点">
        <button
          type="button"
          class="category-pill"
          :class="{ 'is-active': !search.category }"
          :aria-pressed="!search.category"
          @click="selectCategory('')"
        >
          <span>全部站点</span>
        </button>
        <button
          v-for="cat in categoryOptions"
          :key="cat"
          type="button"
          class="category-pill"
          :class="{ 'is-active': search.category === cat }"
          :aria-pressed="search.category === cat"
          @click="selectCategory(cat)"
        >
          <span>{{ cat }}</span>
        </button>
      </nav>

      <div class="toolbar-controls">
        <el-input
          v-model="search.keyword"
          clearable
          placeholder="搜索站点名称、域名或用途说明…"
          :prefix-icon="Search"
          class="toolbar-search"
          @clear="submitSearch"
          @keyup.enter="submitSearch"
        />
        <el-select
          v-model="search.enabled"
          clearable
          placeholder="全部状态"
          class="toolbar-status"
          @change="submitSearch"
        >
          <el-option label="启用中" :value="true" />
          <el-option label="已停用" :value="false" />
        </el-select>
        <el-button v-if="hasActiveFilters" text @click="handleReset">清除筛选</el-button>
      </div>
    </section>

    <div v-loading="loading && !loaded" class="bookmark-grid-stage">
      <div v-if="tableData.length" class="bookmark-grid">
        <article
          v-for="row in tableData"
          :key="row.ID"
          class="bookmark-card"
          :class="{ 'is-disabled': !row.enabled }"
          :style="cardAccentStyle(row)"
          role="button"
          :tabindex="row.enabled ? 0 : -1"
          :aria-disabled="!row.enabled"
          :aria-label="row.enabled ? `打开站点 ${row.name}` : `站点 ${row.name} 已停用`"
          @click="openSite(row)"
          @keyup.enter="openSite(row)"
          @keyup.space.prevent="openSite(row)"
        >
          <header class="bookmark-card__top">
            <div class="bookmark-brand">
              <div class="bookmark-monogram" aria-hidden="true">
                <span>{{ siteMonogram(row.name) }}</span>
              </div>
              <div class="bookmark-heading">
                <div class="bookmark-title-row">
                  <h3 :title="row.name">{{ row.name }}</h3>
                  <span v-if="!row.enabled" class="disabled-badge">已停用</span>
                </div>
                <div class="bookmark-domain-row" @click.stop>
                  <el-icon class="protocol-icon" :class="{ 'is-https': isHttps(row.url) }">
                    <Lock v-if="isHttps(row.url)" />
                    <Compass v-else />
                  </el-icon>
                  <span class="domain-text" :title="row.url">{{ formatDisplayHost(row.url) }}</span>
                  <button
                    type="button"
                    class="copy-url-btn"
                    :class="{ 'is-copied': copiedId === row.ID }"
                    :title="copiedId === row.ID ? '已复制链接' : '复制完整地址'"
                    aria-label="复制站点链接"
                    @click.stop="copySiteUrl(row)"
                  >
                    <el-icon><Check v-if="copiedId === row.ID" /><CopyDocument v-else /></el-icon>
                  </button>
                </div>
              </div>
            </div>

            <div class="bookmark-top-actions" @click.stop>
              <span
                v-if="row.enabled"
                class="launch-arrow"
                title="新窗口打开"
                aria-hidden="true"
                @click="openSite(row)"
              >
                <el-icon><TopRight /></el-icon>
              </span>
              <el-dropdown trigger="click" placement="bottom-end" @command="handleCardCommand($event, row)">
                <button type="button" class="card-menu-btn" aria-label="更多站点操作" title="更多操作">
                  <el-icon><MoreFilled /></el-icon>
                </button>
                <template #dropdown>
                  <el-dropdown-menu>
                    <el-dropdown-item command="open" :disabled="!row.enabled" :icon="TopRight">新窗口打开</el-dropdown-item>
                    <el-dropdown-item command="copy" :icon="CopyDocument">复制完整地址</el-dropdown-item>
                    <el-dropdown-item command="edit" divided :icon="Edit">编辑信息</el-dropdown-item>
                    <el-dropdown-item command="toggle" :icon="row.enabled ? Remove : CircleCheck">
                      {{ row.enabled ? '设为停用' : '设为启用' }}
                    </el-dropdown-item>
                    <el-dropdown-item command="delete" divided :icon="Delete" class="danger-dropdown-item">
                      删除站点
                    </el-dropdown-item>
                  </el-dropdown-menu>
                </template>
              </el-dropdown>
            </div>
          </header>

          <p class="bookmark-desc" :class="{ 'is-fallback': !row.description }">
            {{ row.description || `直达 ${formatHostOnly(row.url)} 业务工作台与在线服务` }}
          </p>

          <footer class="bookmark-card__footer">
            <span class="category-chip">{{ row.category || '常用站点' }}</span>
            <div class="visit-telemetry">
              <span class="visit-count"><strong>{{ row.visitCount || 0 }}</strong> 次访问</span>
              <span v-if="row.lastVisitedAt" class="last-visited">· {{ formatRecentVisit(row.lastVisitedAt) }}</span>
            </div>
          </footer>
        </article>

        <button
          v-if="!hasActiveFilters && tableData.length < search.pageSize"
          type="button"
          class="bookmark-add-tile"
          @click="openCreate"
        >
          <span class="add-tile-icon"><el-icon><Plus /></el-icon></span>
          <strong>添加常用站点</strong>
          <span>收纳内部系统、监控看板或知识库链接</span>
        </button>
      </div>

      <AppEmptyState
        v-else-if="!loading"
        class="site-empty-state"
        :title="hasActiveFilters ? '没有匹配的收藏站点' : '还没有收藏站点'"
        :description="hasActiveFilters ? '尝试更换搜索词或切换分类筛选条件。' : '添加常用业务系统、文档站或运维入口后，可从这里一键直达。'"
      >
        <template #actions>
          <el-button v-if="hasActiveFilters" @click="handleReset">清除筛选条件</el-button>
          <el-button type="primary" :icon="Plus" @click="openCreate">新增第一个站点</el-button>
        </template>
      </AppEmptyState>
    </div>

    <footer v-if="total > search.pageSize" class="na-pagination pagination-wrap">
      <el-pagination
        v-model:current-page="search.page"
        v-model:page-size="search.pageSize"
        :page-sizes="[12, 24, 48, 96]"
        :total="total"
        layout="total, sizes, prev, pager, next"
        @current-change="loadSites"
        @size-change="sizeChanged"
      />
    </footer>

    <el-dialog
      v-model="dialogVisible"
      :title="editing ? '编辑站点信息' : '新增收藏站点'"
      width="min(92vw, 580px)"
      :close-on-click-modal="false"
      destroy-on-close
      class="site-editor-dialog"
    >
      <div class="dialog-preview-banner" :style="{ '--site-accent': formData.color || '#6366f1' }">
        <div class="bookmark-monogram">
          <span>{{ siteMonogram(formData.name || '站') }}</span>
        </div>
        <div class="preview-banner-copy">
          <strong>{{ formData.name || '站点名称预览' }}</strong>
          <span>{{ formatDisplayHost(formData.url) || 'https://example.com' }}</span>
        </div>
        <span class="category-chip">{{ formData.category || '常用站点' }}</span>
      </div>

      <el-form ref="formRef" :model="formData" :rules="rules" label-position="top" class="site-form">
        <el-form-item label="站点名称" prop="name">
          <el-input v-model="formData.name" maxlength="120" placeholder="例如：监控大屏 / 资产门户 / 接口文档站" />
        </el-form-item>
        <el-form-item label="站点地址" prop="url">
          <el-input v-model="formData.url" maxlength="800" placeholder="https://example.com 或 http://192.168.x.x:8080" />
        </el-form-item>
        <div class="form-grid">
          <el-form-item label="所属分类" prop="category">
            <el-select
              v-model="formData.category"
              filterable
              allow-create
              default-first-option
              placeholder="选择或输入新分类"
            >
              <el-option v-for="item in suggestedCategories" :key="item" :label="item" :value="item" />
            </el-select>
          </el-form-item>
          <el-form-item label="排序权重">
            <el-input-number v-model="formData.sort" :min="0" :max="9999" controls-position="right" />
          </el-form-item>
        </div>

        <div class="form-grid compact">
          <el-form-item label="品牌主题色">
            <div class="color-swatch-row">
              <button
                v-for="preset in colorPresets"
                :key="preset"
                type="button"
                class="color-swatch"
                :class="{ 'is-selected': (formData.color || '').toLowerCase() === preset.toLowerCase() }"
                :style="{ backgroundColor: preset }"
                :aria-label="`选择颜色 ${preset}`"
                @click="formData.color = preset"
              />
              <el-color-picker v-model="formData.color" />
            </div>
          </el-form-item>
          <el-form-item label="启用状态">
            <el-switch v-model="formData.enabled" active-text="启用" inactive-text="停用" />
          </el-form-item>
        </div>

        <el-form-item label="用途说明">
          <el-input
            v-model="formData.description"
            type="textarea"
            :rows="3"
            maxlength="500"
            show-word-limit
            placeholder="选填：记录该站点的业务用途、登录网络要求或维护责任人"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="dialogVisible = false">取消</el-button>
          <el-button type="primary" :loading="saving" @click="saveSite">保存站点</el-button>
        </div>
      </template>
    </el-dialog>
  </main>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  Check,
  CircleCheck,
  Compass,
  CopyDocument,
  Delete,
  Edit,
  Lock,
  MoreFilled,
  Plus,
  Refresh,
  Remove,
  Search,
  TopRight
} from '@element-plus/icons-vue'
import { createSite, deleteSite, getSiteCategories, getSiteList, updateSite, visitSite } from '@/plugin/site/api/site'
import AppPageHeader from '@/components/page/AppPageHeader.vue'
import AppEmptyState from '@/components/page/AppEmptyState.vue'
import { usePagedList } from '@/hooks/usePagedList'

const colorPresets = ['#6366f1', '#2563eb', '#0ea5e9', '#10b981', '#14b8a6', '#f59e0b', '#f43f5e', '#475569']
const defaultCategoryPresets = ['常用站点', '业务系统', '运维监控', '开发文档']

const saving = ref(false)
const deletingId = ref(null)
const copiedId = ref(null)
const dialogVisible = ref(false)
const editing = ref(false)
const formRef = ref(null)
const categories = ref([])
let copyResetTimer = null

const formData = reactive({
  ID: 0,
  name: '',
  url: '',
  category: '常用站点',
  description: '',
  color: '#6366f1',
  sort: 0,
  enabled: true
})

const {
  search,
  items: tableData,
  total,
  loading,
  loaded,
  load: loadSites,
  submit: submitSearch,
  reset: resetSearch,
  changePageSize: sizeChanged
} = usePagedList({
  defaults: { page: 1, pageSize: 12, keyword: '', category: '', enabled: '' },
  request: (params) => {
    if (params.enabled === '') delete params.enabled
    return getSiteList(params)
  }
})

const categoryOptions = computed(() => Array.from(new Set([
  ...(categories.value || []),
  ...tableData.value.map((item) => item.category).filter(Boolean)
])))

const suggestedCategories = computed(() => Array.from(new Set([
  ...defaultCategoryPresets,
  ...categoryOptions.value
])))

const hasActiveFilters = computed(() => Boolean(
  String(search.keyword || '').trim() || search.category || search.enabled !== ''
))

const pageVisitTotal = computed(() => tableData.value.reduce((sum, item) => sum + Number(item.visitCount || 0), 0))

const cardAccentStyle = (row) => ({
  '--site-accent': row?.color || '#6366f1'
})

const siteMonogram = (name = '') => {
  const trimmed = String(name || '').trim()
  if (!trimmed) return 'S'
  const alnumMatch = /^[A-Za-z0-9]{1,2}/.exec(trimmed)
  if (alnumMatch) {
    const token = alnumMatch[0]
    return token.length === 2 ? token[0].toUpperCase() + token[1].toLowerCase() : token.toUpperCase()
  }
  return Array.from(trimmed)[0] || 'S'
}

const isHttps = (url = '') => /^https:\/\//i.test(String(url || '').trim())

const formatHostOnly = (url = '') => {
  const raw = String(url || '').trim()
  if (!raw) return '目标站点'
  try {
    return new URL(raw).host
  } catch {
    return raw.replace(/^https?:\/\//i, '').split('/')[0] || '目标站点'
  }
}

const formatDisplayHost = (url = '') => {
  const raw = String(url || '').trim()
  if (!raw) return ''
  try {
    const parsed = new URL(raw)
    const path = parsed.pathname && parsed.pathname !== '/' ? parsed.pathname.replace(/\/$/, '') : ''
    return `${parsed.host}${path}`
  } catch {
    return raw.replace(/^https?:\/\//i, '').replace(/\/$/, '')
  }
}

const formatRecentVisit = (value) => {
  if (!value) return ''
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  const diffMs = Date.now() - date.getTime()
  const diffMin = Math.floor(diffMs / 60000)
  if (diffMin < 1) return '刚刚访问'
  if (diffMin < 60) return `${diffMin} 分钟前`
  const diffHour = Math.floor(diffMin / 60)
  if (diffHour < 24) return `${diffHour} 小时前`
  const diffDay = Math.floor(diffHour / 24)
  if (diffDay < 7) return `${diffDay} 天前`
  return `${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
}

const validateHttpUrl = (_rule, value, callback) => {
  const text = String(value || '').trim()
  if (!text) return callback(new Error('请输入站点地址'))
  try {
    const parsed = new URL(text)
    if (!['http:', 'https:'].includes(parsed.protocol)) return callback(new Error('仅支持 http 或 https 地址'))
  } catch {
    return callback(new Error('站点地址格式不正确'))
  }
  callback()
}

const rules = {
  name: [{ required: true, message: '请输入站点名称', trigger: 'blur' }],
  url: [{ required: true, validator: validateHttpUrl, trigger: 'blur' }],
  category: [{ required: true, message: '请选择或输入分类', trigger: 'change' }]
}

const resetForm = () => {
  Object.assign(formData, {
    ID: 0,
    name: '',
    url: '',
    category: search.category || '常用站点',
    description: '',
    color: '#6366f1',
    sort: 0,
    enabled: true
  })
}

const loadCategories = async () => {
  const res = await getSiteCategories()
  if (res.code === 0) categories.value = res.data || []
}

const refreshAll = () => Promise.all([loadSites(), loadCategories()])

const selectCategory = (category) => {
  if (search.category === category) return
  search.category = category
  search.page = 1
  loadSites()
}

const handleReset = () => {
  resetSearch()
}

const openCreate = () => {
  editing.value = false
  resetForm()
  dialogVisible.value = true
}

const openEdit = (row) => {
  editing.value = true
  Object.assign(formData, {
    ID: row.ID,
    name: row.name || '',
    url: row.url || '',
    category: row.category || '常用站点',
    description: row.description || '',
    color: row.color || '#6366f1',
    sort: row.sort || 0,
    enabled: !!row.enabled
  })
  dialogVisible.value = true
}

const saveSite = async () => {
  await formRef.value?.validate()
  saving.value = true
  try {
    const payload = { ...formData }
    const res = editing.value ? await updateSite(payload) : await createSite(payload)
    if (res.code === 0) {
      ElMessage.success(editing.value ? '站点已更新' : '站点已添加')
      dialogVisible.value = false
      await refreshAll()
    }
  } finally {
    saving.value = false
  }
}

const toggleSiteEnabled = async (row) => {
  const nextEnabled = !row.enabled
  const res = await updateSite({
    ID: row.ID,
    name: row.name,
    url: row.url,
    category: row.category || '常用站点',
    description: row.description || '',
    color: row.color || '#6366f1',
    sort: row.sort || 0,
    enabled: nextEnabled
  })
  if (res.code === 0) {
    row.enabled = nextEnabled
    ElMessage.success(nextEnabled ? '站点已启用' : '站点已停用')
  }
}

const copySiteUrl = async (row) => {
  const text = String(row?.url || '').trim()
  if (!text) return
  let copied = false
  if (window.isSecureContext && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      copied = true
    } catch {
      copied = false
    }
  }
  if (!copied) {
    const textarea = document.createElement('textarea')
    textarea.value = text
    textarea.setAttribute('readonly', '')
    textarea.style.position = 'fixed'
    textarea.style.opacity = '0'
    document.body.appendChild(textarea)
    textarea.select()
    copied = document.execCommand('copy')
    document.body.removeChild(textarea)
  }
  if (copied) {
    copiedId.value = row.ID
    if (copyResetTimer) clearTimeout(copyResetTimer)
    copyResetTimer = setTimeout(() => { copiedId.value = null }, 1800)
    ElMessage.success('站点地址已复制')
  }
}

const openSite = async (row) => {
  if (!row?.url || !row.enabled) return
  const win = window.open('about:blank', '_blank')
  try {
    await visitSite({ id: row.ID })
    row.visitCount = Number(row.visitCount || 0) + 1
    row.lastVisitedAt = new Date().toISOString()
  } finally {
    if (win) {
      win.location.href = row.url
    } else {
      window.open(row.url, '_blank')
    }
  }
}

const removeSite = async (row) => {
  if (!row?.ID || deletingId.value !== null) return
  deletingId.value = row.ID
  try {
    const confirmed = await ElMessageBox.confirm(`确定删除站点「${row.name}」吗？`, '删除确认', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消'
    }).catch(() => false)
    if (!confirmed) return
    const res = await deleteSite({ id: row.ID })
    if (res.code === 0) {
      ElMessage.success('站点已删除')
      await refreshAll()
    }
  } finally {
    deletingId.value = null
  }
}

const handleCardCommand = (command, row) => {
  if (command === 'open') openSite(row)
  else if (command === 'copy') copySiteUrl(row)
  else if (command === 'edit') openEdit(row)
  else if (command === 'toggle') toggleSiteEnabled(row)
  else if (command === 'delete') removeSite(row)
}

onMounted(async () => {
  await refreshAll()
})

onBeforeUnmount(() => {
  if (copyResetTimer) clearTimeout(copyResetTimer)
})
</script>

<style scoped lang="scss">
.site-launchpad {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.launchpad-summary {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  height: 34px;
  padding: 0 13px;
  border: 1px solid var(--na-border);
  border-radius: 999px;
  background: var(--na-card);
  color: var(--na-muted-foreground);
  font-size: 12.5px;
  font-variant-numeric: tabular-nums;
}

.launchpad-summary strong {
  color: var(--na-foreground);
  font-weight: 650;
}

.launchpad-summary i {
  width: 1px;
  height: 12px;
  background: var(--na-border);
}

.launchpad-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  padding: 10px 14px;
  border: 1px solid var(--na-border);
  border-radius: 14px;
  background: var(--na-card);
  box-shadow: var(--na-shadow-xs);
}

.category-pills {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  min-width: 0;
}

.category-pill {
  display: inline-flex;
  align-items: center;
  height: 32px;
  padding: 0 13px;
  border: 1px solid transparent;
  border-radius: 9px;
  background: transparent;
  color: var(--na-muted-foreground);
  font-size: 13px;
  font-weight: 550;
  cursor: pointer;
  transition: color 150ms ease, background-color 150ms ease, border-color 150ms ease;
}

.category-pill:hover {
  background: var(--na-muted);
  color: var(--na-foreground);
}

.category-pill.is-active {
  border-color: color-mix(in srgb, var(--na-primary) 24%, transparent);
  background: var(--na-primary-soft);
  color: var(--na-primary);
  font-weight: 650;
}

.toolbar-controls {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-left: auto;
}

.toolbar-search {
  width: 256px;
}

.toolbar-status {
  width: 124px;
}

.bookmark-grid-stage {
  min-height: 220px;
}

.bookmark-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 16px;
}

.bookmark-card {
  position: relative;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  min-width: 0;
  min-height: 172px;
  padding: 18px 18px 15px;
  border: 1px solid var(--na-border);
  border-radius: 16px;
  background: var(--na-card);
  cursor: pointer;
  transition:
    transform 180ms var(--na-ease-snappy, ease),
    border-color 180ms ease,
    box-shadow 180ms ease;
}

.bookmark-card:hover,
.bookmark-card:focus-visible {
  border-color: color-mix(in srgb, var(--site-accent) 42%, var(--na-border));
  box-shadow:
    0 12px 28px -8px rgb(15 23 42 / 9%),
    0 4px 10px -4px color-mix(in srgb, var(--site-accent) 14%, transparent);
  transform: translateY(-2px);
  outline: none;
}

.bookmark-card.is-disabled {
  opacity: 0.62;
  cursor: default;
}

.bookmark-card.is-disabled:hover {
  transform: none;
  box-shadow: none;
  border-color: var(--na-border);
}

.bookmark-card__top {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.bookmark-brand {
  display: flex;
  align-items: center;
  gap: 13px;
  min-width: 0;
  flex: 1;
}

.bookmark-monogram {
  position: relative;
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 44px;
  height: 44px;
  border: 1px solid color-mix(in srgb, var(--site-accent) 26%, transparent);
  border-radius: 12px;
  background: linear-gradient(
    145deg,
    color-mix(in srgb, var(--site-accent) 16%, var(--na-card)),
    color-mix(in srgb, var(--site-accent) 7%, var(--na-card))
  );
  color: var(--site-accent);
  font-size: 17px;
  font-weight: 750;
  letter-spacing: -0.02em;
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 55%);
}

:global(html.dark) .bookmark-monogram {
  background: linear-gradient(
    145deg,
    color-mix(in srgb, var(--site-accent) 26%, var(--na-card)),
    color-mix(in srgb, var(--site-accent) 12%, var(--na-card))
  );
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 8%);
}

.bookmark-heading {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  flex: 1;
}

.bookmark-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.bookmark-title-row h3 {
  margin: 0;
  overflow: hidden;
  color: var(--na-foreground);
  font-size: 15.5px;
  font-weight: 680;
  line-height: 1.3;
  letter-spacing: -0.01em;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.disabled-badge {
  flex-shrink: 0;
  padding: 1px 7px;
  border-radius: 999px;
  background: var(--na-muted);
  color: var(--na-muted-foreground);
  font-size: 11px;
  font-weight: 600;
}

.bookmark-domain-row {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  max-width: 100%;
  color: var(--na-muted-foreground);
  font-size: 12px;
}

.protocol-icon {
  flex-shrink: 0;
  font-size: 12px;
  color: var(--na-muted-foreground);
}

.protocol-icon.is-https {
  color: var(--na-success);
}

.domain-text {
  overflow: hidden;
  font-family: var(--na-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  font-size: 12px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.copy-url-btn {
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  padding: 0;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--na-muted-foreground);
  opacity: 0;
  cursor: pointer;
  transition: opacity 140ms ease, background-color 140ms ease, color 140ms ease;
}

.bookmark-card:hover .copy-url-btn,
.bookmark-card:focus-within .copy-url-btn,
.copy-url-btn.is-copied {
  opacity: 1;
}

.copy-url-btn:hover {
  background: var(--na-muted);
  color: var(--na-foreground);
}

.copy-url-btn.is-copied {
  color: var(--na-success);
}

.bookmark-top-actions {
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  gap: 2px;
}

.launch-arrow {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 8px;
  color: var(--na-muted-foreground);
  font-size: 15px;
  transition: transform 180ms ease, color 180ms ease, background-color 180ms ease;
}

.bookmark-card:hover .launch-arrow {
  background: color-mix(in srgb, var(--site-accent) 12%, transparent);
  color: var(--site-accent);
  transform: translate(1.5px, -1.5px);
}

.card-menu-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--na-muted-foreground);
  font-size: 15px;
  cursor: pointer;
  transition: background-color 150ms ease, color 150ms ease;
}

.card-menu-btn:hover,
.card-menu-btn:focus-visible {
  background: var(--na-muted);
  color: var(--na-foreground);
  outline: none;
}

.bookmark-desc {
  display: -webkit-box;
  min-height: 36px;
  margin: 13px 0 14px;
  overflow: hidden;
  color: var(--na-foreground);
  font-size: 13px;
  line-height: 1.55;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
}

.bookmark-desc.is-fallback {
  color: var(--na-muted-foreground);
}

.bookmark-card__footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding-top: 11px;
  border-top: 1px solid color-mix(in srgb, var(--na-border) 75%, transparent);
}

.category-chip {
  display: inline-flex;
  align-items: center;
  max-width: 140px;
  height: 23px;
  padding: 0 9px;
  overflow: hidden;
  border-radius: 6px;
  background: color-mix(in srgb, var(--site-accent, var(--na-primary)) 10%, var(--na-muted));
  color: color-mix(in srgb, var(--site-accent, var(--na-primary)) 82%, var(--na-foreground));
  font-size: 11.5px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.visit-telemetry {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--na-muted-foreground);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.visit-count strong {
  color: var(--na-foreground);
  font-weight: 650;
}

.bookmark-add-tile {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-height: 172px;
  padding: 20px;
  border: 1.5px dashed var(--na-border-strong);
  border-radius: 16px;
  background: color-mix(in srgb, var(--na-card) 55%, transparent);
  color: var(--na-muted-foreground);
  text-align: center;
  cursor: pointer;
  transition: border-color 160ms ease, background-color 160ms ease, color 160ms ease, transform 160ms ease;
}

.bookmark-add-tile:hover,
.bookmark-add-tile:focus-visible {
  border-color: var(--na-primary);
  background: var(--na-card);
  color: var(--na-foreground);
  transform: translateY(-2px);
  outline: none;
}

.add-tile-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 38px;
  height: 38px;
  margin-bottom: 2px;
  border-radius: 11px;
  background: var(--na-primary-soft);
  color: var(--na-primary);
  font-size: 18px;
}

.bookmark-add-tile strong {
  color: var(--na-foreground);
  font-size: 14px;
  font-weight: 650;
}

.bookmark-add-tile span {
  font-size: 12px;
  color: var(--na-muted-foreground);
}

.site-empty-state {
  border: 1px solid var(--na-border);
  border-radius: 16px;
  background: var(--na-card);
}

.pagination-wrap {
  padding-top: 4px;
}

.dialog-preview-banner {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 18px;
  padding: 12px 14px;
  border: 1px solid var(--na-border);
  border-radius: 12px;
  background: var(--na-surface-subtle);
}

.preview-banner-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1;
}

.preview-banner-copy strong {
  overflow: hidden;
  color: var(--na-foreground);
  font-size: 14px;
  font-weight: 650;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.preview-banner-copy span {
  overflow: hidden;
  color: var(--na-muted-foreground);
  font-family: var(--na-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  font-size: 12px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.form-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 150px;
  gap: 14px;
}

.form-grid.compact {
  grid-template-columns: minmax(0, 1fr) 140px;
  align-items: center;
}

.color-swatch-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.color-swatch {
  width: 24px;
  height: 24px;
  padding: 0;
  border: 2px solid transparent;
  border-radius: 7px;
  cursor: pointer;
  transition: transform 140ms ease, box-shadow 140ms ease;
}

.color-swatch:hover {
  transform: scale(1.08);
}

.color-swatch.is-selected {
  border-color: var(--na-foreground);
  box-shadow: 0 0 0 2px var(--na-card) inset;
}

.site-form :deep(.el-input-number),
.site-form :deep(.el-select) {
  width: 100%;
}

.dialog-footer {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
}

:global(.danger-dropdown-item) {
  color: var(--na-danger, #dc2626) !important;
}

@media (max-width: 900px) {
  .launchpad-summary {
    display: none;
  }

  .toolbar-controls {
    width: 100%;
    margin-left: 0;
  }

  .toolbar-search {
    flex: 1;
    width: auto;
  }
}

@media (max-width: 640px) {
  .form-grid,
  .form-grid.compact,
  .bookmark-grid {
    grid-template-columns: 1fr;
  }

  .copy-url-btn {
    opacity: 1;
  }
}

@media (prefers-reduced-motion: reduce) {
  .bookmark-card,
  .bookmark-add-tile,
  .launch-arrow {
    transition: none;
  }
}
</style>

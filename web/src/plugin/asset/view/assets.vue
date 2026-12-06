<template>
  <main class="na-page na-page--list asset-page">
    <AppPageHeader
      title-id="asset-inventory-title"
      title="资产档案"
      description="统一登记资产数量、采购原值、当前估值、责任人与实物照片。"
    >
      <template #actions>
        <el-button type="primary" :icon="Plus" size="large" @click="openCreate">新增资产</el-button>
      </template>
    </AppPageHeader>

    <section class="na-panel filter-panel" aria-label="资产筛选">
      <el-form :model="search" label-position="top" @keyup.enter="submitSearch">
        <div class="filter-grid">
          <el-form-item label="关键词">
            <el-input v-model="search.keyword" clearable placeholder="编号、名称、品牌、型号、责任人" :prefix-icon="Search" />
          </el-form-item>
          <el-form-item label="资产分类">
            <el-select v-model="search.categoryId" clearable placeholder="全部分类">
              <el-option v-for="item in categories" :key="item.ID" :label="item.name" :value="item.ID" />
            </el-select>
          </el-form-item>
          <el-form-item label="资产状态">
            <el-select v-model="search.status" clearable placeholder="全部状态">
              <el-option v-for="item in statusOptions" :key="item.value" :label="statusOptionLabel(item)" :value="item.value">
                <span class="status-option"><i :style="{ background: item.color }" />{{ item.label }}<small>{{ statusCounts[item.value] || 0 }} 条</small></span>
              </el-option>
            </el-select>
          </el-form-item>
          <el-form-item label="存放位置">
            <el-input v-model="search.location" clearable placeholder="例如：A 区三楼" />
          </el-form-item>
          <div class="filter-actions">
            <el-button type="primary" :icon="Search" :loading="loading" @click="submitSearch">查询</el-button>
            <el-button :icon="Refresh" @click="resetSearch">重置</el-button>
          </div>
        </div>
      </el-form>
    </section>

    <section class="na-panel table-panel">
      <header class="na-panel-header panel-header">
        <div class="panel-heading">
          <div class="panel-title">
            <h2>资产清单</h2>
            <span>共 {{ total }} 条档案</span>
          </div>

          <nav class="status-overview" aria-label="按资产状态快速筛选">
            <button type="button" :class="{ active: !search.status }" :aria-pressed="!search.status" @click="selectStatus('')">
              <i class="all-status" />全部状态<strong>{{ statusTotal }}</strong>
            </button>
            <button
              v-for="item in statusOptions"
              :key="item.value"
              type="button"
              :class="{ active: search.status === item.value }"
              :aria-pressed="search.status === item.value"
              @click="selectStatus(item.value)"
            >
              <i :style="{ background: item.color }" />{{ item.label }}<strong>{{ statusCounts[item.value] || 0 }}</strong>
            </button>
          </nav>
        </div>
        <el-button :icon="Refresh" :loading="loading" text aria-label="刷新资产列表" @click="refreshAssets">刷新</el-button>
      </header>

      <el-table v-loading="loading && !loaded" :data="tableData" row-key="ID" stripe class="asset-table">
        <el-table-column label="资产" min-width="250" fixed="left">
          <template #default="{ row }">
            <div class="asset-identity">
              <el-image
                v-if="row.photos?.length"
                class="asset-thumb"
                :src="photoUrl(row.photos[0], row.ID)"
                :preview-src-list="row.photos.map((photo) => photoUrl(photo, row.ID))"
                preview-teleported
                fit="cover"
                lazy
                :alt="`${row.name}实物照片`"
              >
                <template #error>
                  <div class="asset-thumb asset-thumb--icon" :style="categoryThumbStyle(row)" aria-label="资产分类图标">
                    <el-icon><component :is="categoryIcon(row)" /></el-icon>
                  </div>
                </template>
              </el-image>
              <div v-else class="asset-thumb asset-thumb--icon" :style="categoryThumbStyle(row)" aria-hidden="true">
                <el-icon><component :is="categoryIcon(row)" /></el-icon>
              </div>
              <div class="identity-copy">
                <strong>{{ row.name }}</strong>
                <span>{{ row.assetCode }}</span>
              </div>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="分类" min-width="130">
          <template #default="{ row }">
            <span class="category-pill">
              <i :style="{ background: row.category?.color || 'var(--na-muted-foreground)' }" />
              {{ row.category?.name || '未分类' }}
            </span>
          </template>
        </el-table-column>
        <el-table-column label="品牌 / 型号" min-width="160">
          <template #default="{ row }">
            <div class="two-line"><span>{{ row.brand || '—' }}</span><small>{{ row.model || '—' }}</small></div>
          </template>
        </el-table-column>
        <el-table-column label="数量" min-width="100" align="right">
          <template #default="{ row }"><strong class="number">{{ row.quantity }}</strong> {{ row.unit }}</template>
        </el-table-column>
        <el-table-column label="资产原值" min-width="140" align="right">
          <template #default="{ row }"><span class="money">{{ currency(row.originalValue) }}</span></template>
        </el-table-column>
        <el-table-column label="当前估值" min-width="140" align="right">
          <template #default="{ row }">
            <span class="money money--current" :class="{ 'money--zero': Number(row.currentValue || 0) <= 0 || row.status === 'retired' }">
              {{ currency(row.currentValue) }}
            </span>
          </template>
        </el-table-column>
        <el-table-column label="状态" min-width="110" align="center">
          <template #default="{ row }">
            <el-tag :type="statusMeta(row.status).type" effect="light">{{ statusMeta(row.status).label }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="位置 / 保管人" min-width="170">
          <template #default="{ row }">
            <div class="two-line"><span>{{ row.location || '位置待补充' }}</span><small>{{ row.custodian || '未指定保管人' }}</small></div>
          </template>
        </el-table-column>
        <el-table-column label="购置日期" min-width="120">
          <template #default="{ row }">{{ dateText(row.purchaseDate) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="132" fixed="right" align="center">
          <template #default="{ row }">
            <div class="asset-actions">
              <el-button size="small" type="primary" link :icon="Edit" @click="openEdit(row)">编辑</el-button>
              <el-button size="small" link :icon="Delete" class="action-delete-quiet" :loading="deletingId === row.ID" @click="removeAsset(row)">删除</el-button>
            </div>
          </template>
        </el-table-column>
        <template #empty>
          <AppEmptyState
            compact
            title="还没有资产档案"
            description="登记第一项资产后，可继续维护分类、责任人、位置、价值和实物照片。"
            :highlights="['正式资产需人工确认']"
          >
            <template #actions><el-button type="primary" :icon="Plus" @click="openCreate">新增资产</el-button></template>
          </AppEmptyState>
        </template>
      </el-table>

      <div v-if="total > 0" class="na-pagination pagination-wrap">
        <el-pagination
          v-model:current-page="search.page"
          v-model:page-size="search.pageSize"
          :page-sizes="[10, 20, 50, 100]"
          :total="total"
          layout="total, sizes, prev, pager, next, jumper"
          @current-change="loadAssets"
          @size-change="sizeChanged"
        />
      </div>
    </section>

    <el-drawer v-model="drawerVisible" :size="drawerSize" destroy-on-close :close-on-click-modal="false" :close-on-press-escape="!saving" :show-close="!saving">
      <template #header>
        <div class="drawer-title">
          <span>{{ editing ? '编辑资产' : '新增资产' }}</span>
          <small>{{ editing ? formData.assetCode : '建立一份可统计、可追溯的资产档案' }}</small>
        </div>
      </template>
      <el-form ref="formRef" :model="formData" :rules="rules" label-position="top" class="asset-form">
        <h3>基础信息</h3>
        <div class="form-grid">
          <el-form-item label="资产编号" prop="assetCode">
            <el-input v-model="formData.assetCode" maxlength="80" placeholder="例如：IT-2026-0001" />
          </el-form-item>
          <el-form-item label="资产名称" prop="name">
            <el-input v-model="formData.name" maxlength="150" placeholder="例如：研发笔记本电脑" />
          </el-form-item>
          <el-form-item label="资产分类" prop="categoryId">
            <el-select v-model="formData.categoryId" placeholder="选择分类" filterable>
              <el-option v-for="item in categories" :key="item.ID" :label="item.name" :value="item.ID" />
            </el-select>
          </el-form-item>
          <el-form-item label="资产状态" prop="status">
            <el-select v-model="formData.status" disabled>
              <el-option v-for="item in statusOptions" :key="item.value" :label="item.label" :value="item.value" />
            </el-select>
          </el-form-item>
          <el-form-item label="品牌">
            <el-input v-model="formData.brand" maxlength="100" placeholder="品牌名称" />
          </el-form-item>
          <el-form-item label="规格型号">
            <el-input v-model="formData.model" maxlength="120" placeholder="产品型号或规格" />
          </el-form-item>
          <el-form-item label="序列号">
            <el-input v-model="formData.serialNumber" maxlength="120" placeholder="设备 SN，可选" />
          </el-form-item>
          <el-form-item label="生产日期">
            <el-date-picker v-model="formData.productionDate" type="date" placeholder="选择生产日期" />
          </el-form-item>
          <el-form-item label="计量单位">
            <el-input v-model="formData.unit" maxlength="30" placeholder="件 / 台 / 套" />
          </el-form-item>
        </div>
        <el-form-item label="规格参数">
          <el-input v-model="formData.specifications" type="textarea" :rows="2" maxlength="1000" show-word-limit placeholder="内存、容量、功率、尺寸等铭牌参数" />
        </el-form-item>

        <h3>数量与计价</h3>
        <div class="valuation-box">
          <el-form-item label="数量" prop="quantity">
            <el-input-number v-model="formData.quantity" :min="1" :max="999999" controls-position="right" @change="syncCurrentValue" />
          </el-form-item>
          <el-form-item label="采购单价（元）" prop="unitPrice">
            <el-input-number v-model="formData.unitPrice" :min="0" :precision="2" :step="100" controls-position="right" @change="syncCurrentValue" />
          </el-form-item>
          <div class="computed-value">
            <span>自动计算原值</span>
            <strong>{{ currency(originalPreview) }}</strong>
          </div>
          <el-form-item label="当前估值（元）" prop="currentValue">
            <el-input-number v-model="formData.currentValue" :min="0" :max="originalPreview || 999999999" :precision="2" :step="100" controls-position="right" />
          </el-form-item>
        </div>

        <h3>使用与责任信息</h3>
        <el-alert
          class="flow-alert"
          title="状态、位置和保管人由入库、领用、调拨、归还、维修和报废单据统一维护。"
          type="info"
          show-icon
          :closable="false"
        />
        <div class="form-grid">
          <el-form-item label="存放位置">
            <el-input v-model="formData.location" disabled placeholder="尚未通过业务单设置" />
          </el-form-item>
          <el-form-item label="保管人 / 使用人">
            <el-input v-model="formData.custodian" disabled placeholder="尚未通过领用单设置" />
          </el-form-item>
          <el-form-item label="供应商">
            <el-input v-model="formData.supplier" maxlength="150" placeholder="供应商名称" />
          </el-form-item>
          <el-form-item label="购置日期">
            <el-date-picker v-model="formData.purchaseDate" type="date" placeholder="选择购置日期" />
          </el-form-item>
          <el-form-item label="质保到期日">
            <el-date-picker v-model="formData.warrantyEndDate" type="date" placeholder="选择质保到期日" />
          </el-form-item>
        </div>

        <h3>实物照片</h3>
        <el-form-item>
          <el-upload
            :key="editorVersion"
            v-model:file-list="photoFiles"
            class="photo-uploader"
            list-type="picture-card"
            :disabled="saving"
            :http-request="uploadPhoto"
            :before-upload="beforePhotoUpload"
            :on-success="photoUploaded"
            :on-preview="previewPhoto"
            :on-remove="removePhoto"
            :on-exceed="photoExceed"
            :limit="6"
            accept="image/jpeg,image/png,image/webp,image/gif"
            multiple
          >
            <el-icon><Plus /></el-icon>
            <template #tip><div class="el-upload__tip">最多 6 张，单张不超过 10MB，文件保存到 RustFS。</div></template>
          </el-upload>
          <span v-if="hasPendingPhotos" role="status">照片上传中，请等上传完成后保存资产。</span>
        </el-form-item>
        <el-form-item label="备注">
          <el-input v-model="formData.remarks" type="textarea" :rows="3" maxlength="1000" show-word-limit placeholder="补充使用、盘点或维修说明" />
        </el-form-item>
      </el-form>
      <template #footer>
        <div class="drawer-actions">
          <el-button size="large" :disabled="saving" @click="drawerVisible = false">取消</el-button>
          <el-button type="primary" size="large" :loading="saving" :disabled="hasPendingPhotos" @click="saveAsset">保存资产</el-button>
        </div>
      </template>
    </el-drawer>

    <el-dialog v-model="previewVisible" title="资产照片" width="min(92vw, 900px)" append-to-body>
      <el-image class="preview-image" :src="previewUrl" fit="contain" alt="资产实物大图">
        <template #error><div class="preview-image--error"><el-icon><Picture /></el-icon><span>图片文件不存在或暂时无法读取</span></div></template>
      </el-image>
    </el-dialog>
  </main>
</template>

<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Box, Cpu, Delete, Edit, Key, Monitor, Picture, Plus, Refresh, Search, Van } from '@element-plus/icons-vue'
import { assetPhotoUrl } from '@/plugin/asset/utils/photo'
import {
  createAsset,
  deleteAsset,
  getAssetDashboard,
  getAssetList,
  getCategoryOptions,
  updateAsset,
  uploadAssetPhoto
} from '@/plugin/asset/api/asset'
import { formatCurrency, formatDateText } from '@/utils/format'
import AppPageHeader from '@/components/page/AppPageHeader.vue'
import AppEmptyState from '@/components/page/AppEmptyState.vue'
import { usePagedList } from '@/hooks/usePagedList'

defineOptions({ name: 'AssetInventory' })

const route = useRoute()

const statusOptions = [
  { value: 'pending_inbound', label: '待入库', type: 'primary', color: 'var(--na-info)' },
  { value: 'idle', label: '闲置', type: 'info', color: 'var(--na-muted-foreground)' },
  { value: 'in_use', label: '使用中', type: 'success', color: 'var(--na-success)' },
  { value: 'maintenance', label: '维修中', type: 'warning', color: 'var(--na-warning)' },
  { value: 'retired', label: '已处置', type: 'danger', color: 'var(--na-danger)' }
]

const emptyForm = () => ({
  ID: 0,
  assetCode: '',
  name: '',
  categoryId: undefined,
  brand: '',
  model: '',
  serialNumber: '',
  specifications: '',
  productionDate: null,
  quantity: 1,
  unit: '件',
  unitPrice: 0,
  currentValue: 0,
  status: 'pending_inbound',
  location: '',
  custodian: '',
  supplier: '',
  purchaseDate: null,
  warrantyEndDate: null,
  photos: [],
  remarks: ''
})

const categories = ref([])
const statusCounts = ref({})
const drawerVisible = ref(false)
const editing = ref(false)
const saving = ref(false)
const deletingId = ref(0)
const formRef = ref()
const formData = ref(emptyForm())
const editorVersion = ref(0)
const photoFiles = ref([])
const pendingPhotos = ref(new Map())
const hasPendingPhotos = computed(() => pendingPhotos.value.size > 0 || photoFiles.value.some(
  (file) => file.status === 'ready' || file.status === 'uploading'
))
const previewVisible = ref(false)
const previewUrl = ref('')

const drawerSize = computed(() => (window.innerWidth < 768 ? '96%' : '780px'))
const originalPreview = computed(() => Number(formData.value.quantity || 0) * Number(formData.value.unitPrice || 0))
const rules = {
  assetCode: [{ required: true, message: '请输入资产编号', trigger: 'blur' }],
  name: [{ required: true, message: '请输入资产名称', trigger: 'blur' }],
  categoryId: [{ required: true, message: '请选择资产分类', trigger: 'change' }],
  quantity: [{ required: true, message: '数量必须大于 0', trigger: 'change' }],
  unitPrice: [{ required: true, message: '请输入采购单价', trigger: 'change' }],
  currentValue: [{ required: true, message: '请输入当前估值', trigger: 'change' }]
}

const currency = formatCurrency
const dateText = formatDateText
const categoryIcon = (row) => {
  const hint = `${row?.category?.code || ''} ${row?.category?.name || ''}`.toLowerCase()
  if (/computer|network|server|display|电脑|服务器|网络|显示|终端|主机/.test(hint)) return Monitor
  if (/soft|license|软件|许可|授权|系统/.test(hint)) return Key
  if (/vehicle|car|truck|车辆|运输|叉车|搬运/.test(hint)) return Van
  if (/equip|camera|power|hvac|机电|安防|摄像|空调|设备|生产/.test(hint)) return Cpu
  return Box
}
const categoryThumbStyle = (row) => ({
  '--cat-accent': row?.category?.color || 'var(--na-primary)'
})
const statusMeta = (value) => statusOptions.find((item) => item.value === value) || { label: value || '未知', type: 'info' }
const statusTotal = computed(() => Object.values(statusCounts.value).reduce((sum, value) => sum + Number(value || 0), 0))
const statusOptionLabel = (item) => `${item.label}（${statusCounts.value[item.value] || 0}）`

const loadCategories = async () => {
  const res = await getCategoryOptions()
  if (res.code === 0) categories.value = res.data || []
}

const {
  search,
  items: tableData,
  total,
  loading,
  loaded,
  load: loadAssets,
  submit: submitSearch,
  reset: resetAssetSearch,
  changePageSize: sizeChanged
} = usePagedList({
  defaults: { page: 1, pageSize: 10, keyword: '', categoryId: undefined, status: '', location: '' },
  request: getAssetList
})

const loadStatusCounts = async () => {
  const res = await getAssetDashboard()
  if (res.code !== 0) return
  statusCounts.value = Object.fromEntries((res.data?.statusSummary || []).map((item) => [item.status, Number(item.assetKinds || 0)]))
}

const refreshAssets = () => Promise.all([loadAssets(), loadStatusCounts()])
const selectStatus = (status) => {
  search.status = status
  search.page = 1
  loadAssets()
}

const resetSearch = () => resetAssetSearch()

const resetEditor = (photos = []) => {
  editorVersion.value += 1
  saving.value = false
  pendingPhotos.value.clear()
  photoFiles.value = photos
}
watch(drawerVisible, (visible) => {
  if (!visible) resetEditor()
}, { flush: 'sync' })

const openCreate = () => {
  resetEditor()
  editing.value = false
  formData.value = emptyForm()
  drawerVisible.value = true
}

const openEdit = (row) => {
  editing.value = true
  formData.value = {
    ...emptyForm(),
    ...JSON.parse(JSON.stringify(row)),
    purchaseDate: row.purchaseDate ? new Date(row.purchaseDate) : null,
    productionDate: row.productionDate ? new Date(row.productionDate) : null,
    warrantyEndDate: row.warrantyEndDate ? new Date(row.warrantyEndDate) : null
  }
  resetEditor((row.photos || []).map((item) => ({ ...item, assetId: row.ID, url: photoUrl(item, row.ID), status: 'success' })))
  drawerVisible.value = true
}

const syncCurrentValue = () => {
  if (!editing.value || !formData.value.currentValue) formData.value.currentValue = originalPreview.value
}

const saveAsset = async () => {
  if (!drawerVisible.value || saving.value || hasPendingPhotos.value) return
  const version = editorVersion.value
  const updating = editing.value
  saving.value = true
  try {
    const valid = await formRef.value?.validate().catch(() => false)
    if (!valid || version !== editorVersion.value || hasPendingPhotos.value) return
    const photos = photoFiles.value.filter((file) => file.status === 'success').map((file) => file.response || file)
    const payload = {
      ...formData.value,
      photos: photos.map(({ name, key, url, assetId, accessToken }) => ({ name, key, url, assetId, accessToken }))
    }
    const res = updating ? await updateAsset(payload) : await createAsset(payload)
    if (res.code === 0) {
      if (version === editorVersion.value) {
        ElMessage.success(updating ? '资产已更新' : '资产已登记')
        drawerVisible.value = false
      }
      await refreshAssets()
    }
  } finally {
    if (version === editorVersion.value) saving.value = false
  }
}

const removeAsset = async (row) => {
  if (!row?.ID || deletingId.value) return
  deletingId.value = row.ID
  try {
    const confirmed = await ElMessageBox.confirm(`确定删除资产“${row.name}”吗？删除后统计数据会同步更新。`, '删除确认', {
      type: 'warning', confirmButtonText: '确认删除', cancelButtonText: '取消'
    }).catch(() => false)
    if (!confirmed) return
    const res = await deleteAsset({ id: row.ID })
    if (res.code === 0) {
      ElMessage.success('资产已删除')
      await refreshAssets()
    }
  } finally {
    deletingId.value = 0
  }
}

const beforePhotoUpload = (file) => {
  if (!drawerVisible.value || saving.value) return false
  if (!['image/jpeg', 'image/png', 'image/webp', 'image/gif'].includes(file.type)) {
    ElMessage.error('仅支持 JPG、PNG、WebP、GIF 图片')
    return false
  }
  if (file.size > 10 * 1024 * 1024) {
    ElMessage.error('单张图片不能超过 10MB')
    return false
  }
  pendingPhotos.value.set(file.uid, editorVersion.value)
  return true
}

const uploadPhoto = async ({ file }) => {
  const version = pendingPhotos.value.get(file.uid)
  if (version !== editorVersion.value) return
  const current = () => version === editorVersion.value && pendingPhotos.value.get(file.uid) === version
  try {
    const res = await uploadAssetPhoto(file, formData.value.ID || 0)
    if (!current()) return
    if (res.code !== 0 || !res.data?.key) throw new Error(res.msg || '照片上传失败')
    // Element Plus resolves the upload Promise and sets file.response/status.
    return res.data
  } finally {
    if (current()) pendingPhotos.value.delete(file.uid)
  }
}

const photoUploaded = (photo) => {
  if (photo?.key) ElMessage.success('照片已保存到 RustFS')
}
const removePhoto = (file) => { pendingPhotos.value.delete(file.uid) }
const photoUrl = (photo, assetId = 0) => assetPhotoUrl(photo, import.meta.env.VITE_BASE_API, assetId)
const previewPhoto = (file) => { previewUrl.value = photoUrl(file.response || file, formData.value.ID); previewVisible.value = true }
const photoExceed = () => ElMessage.warning('每项资产最多上传 6 张照片')

onMounted(async () => {
  if (typeof route.query.keyword === 'string') search.keyword = route.query.keyword.trim()
  await loadCategories()
  await refreshAssets()
})
watch(() => route.query.keyword, (keyword) => {
  const value = typeof keyword === 'string' ? keyword.trim() : ''
  if (search.keyword === value) return
  search.keyword = value
  search.page = 1
  refreshAssets()
})
</script>

<style scoped lang="scss">
.asset-page {
  --asset-bg: var(--na-background);
  --asset-surface: var(--na-card);
  --asset-text: var(--na-foreground);
  --asset-muted: var(--na-muted-foreground);
  --asset-border: var(--na-border);
}
.filter-panel { padding: var(--na-space-md); }
.filter-panel :deep(.el-form-item) { margin-bottom: 0; }
.filter-grid {
  display: grid;
  width: min(100%, 96rem);
  grid-template-columns: minmax(280px, 1.4fr) repeat(3, minmax(180px, 1fr)) auto;
  align-items: end;
  gap: var(--na-space-sm);
}
.filter-actions { display: flex; gap: var(--na-space-xs); }
.filter-panel + .table-panel { margin-top: var(--na-space-md); }
.table-panel { overflow: hidden; }
.panel-header { align-items: center; padding: var(--na-space-sm) var(--na-space-md); }
.panel-heading { display: flex; min-width: 0; flex: 1; align-items: center; flex-wrap: wrap; gap: var(--na-space-sm); }
.panel-title { display: flex; flex: 0 0 auto; align-items: baseline; gap: var(--na-space-xs); padding-right: var(--na-space-sm); border-right: 1px solid var(--asset-border); }
.panel-header h2 { margin: 0; font-size: 1rem; line-height: 1.4; }
.panel-header span { color: var(--asset-muted); font-size: .75rem; }
.status-overview { display: flex; min-width: 0; flex: 1; flex-wrap: wrap; gap: var(--na-space-2xs); padding: var(--na-space-2xs); border: 1px solid var(--asset-border); border-radius: var(--na-radius-sm); background: var(--na-muted); }
.status-overview button { display: inline-flex; min-height: 32px; align-items: center; gap: var(--na-space-2xs); padding: 0 var(--na-space-xs); border: 0; border-radius: 6px; background: transparent; color: var(--asset-muted); cursor: pointer; font: inherit; font-size: .75rem; transition: background-color 180ms ease, color 180ms ease; }
.status-overview button:hover { background: var(--asset-surface); color: var(--asset-text); }
.status-overview button:focus-visible { background: var(--asset-surface); color: var(--asset-text); outline: 3px solid var(--na-ring); outline-offset: 1px; }
.status-overview button.active { background: var(--na-primary-soft); color: var(--na-primary); }
.status-overview i, .status-option i { width: 8px; height: 8px; flex: 0 0 8px; border-radius: 50%; }
.status-overview .all-status { border: 2px solid var(--na-primary); background: transparent; }
.status-overview strong { min-width: 1.25rem; color: inherit; font-variant-numeric: tabular-nums; text-align: right; }
.status-option { display: flex; align-items: center; gap: 8px; }
.status-option small { margin-left: auto; color: var(--asset-muted); font-size: 12px; }
.asset-table { --el-table-header-bg-color: var(--na-table-header); --el-table-row-hover-bg-color: var(--na-table-hover); border: 0; border-radius: 0; }
.asset-table :deep(.el-table__empty-block) { min-height: 176px; }
.asset-table :deep(.el-table__empty-text) { width: min(40rem, calc(100% - var(--na-space-xl))); }
.asset-table :deep(.na-empty-state) { width: 100%; margin-inline: auto; padding: var(--na-space-md) var(--na-space-lg); background: transparent; text-align: left; }
.asset-identity { display: flex; align-items: center; gap: 12px; min-width: 0; }
.asset-thumb { width: 42px; height: 42px; flex: 0 0 42px; border-radius: 9px; border: 1px solid var(--asset-border); background: var(--na-muted); }
.asset-thumb--icon {
  display: grid;
  place-items: center;
  border-color: color-mix(in srgb, var(--cat-accent) 22%, var(--asset-border));
  background: color-mix(in srgb, var(--cat-accent) 11%, var(--asset-surface));
  color: var(--cat-accent);
  font-size: 18px;
}
.identity-copy, .two-line { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.identity-copy strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.identity-copy span, .two-line small { color: var(--asset-muted); font: 12px/1.4 ui-monospace, SFMono-Regular, Menlo, monospace; }
.category-pill { display: inline-flex; align-items: center; gap: 7px; }
.category-pill i { width: 8px; height: 8px; border-radius: 50%; }
.number, .money { font-variant-numeric: tabular-nums; }
.money--current { color: var(--asset-text); font-weight: 650; }
.money--zero { color: var(--asset-muted); font-weight: 400; }
.asset-actions { display: flex; min-width: 0; flex-wrap: nowrap; align-items: center; justify-content: center; gap: 4px; white-space: nowrap; }
.asset-actions :deep(.el-button) { min-height: 28px; flex: 0 0 auto; padding: 4px 4px; }
.asset-actions :deep(.el-button + .el-button) { margin-left: 0; }
.asset-actions :deep(.action-delete-quiet) { color: var(--asset-muted); }
.asset-actions :deep(.action-delete-quiet:hover),
.asset-actions :deep(.action-delete-quiet:focus-visible) { color: var(--na-danger); }
.drawer-title { display: flex; flex-direction: column; gap: 4px; }
.drawer-title span { color: var(--asset-text); font-size: 20px; font-weight: 700; }
.drawer-title small { color: var(--asset-muted); font-weight: 400; }
.asset-form h3 { margin: 8px 0 18px; padding-bottom: 9px; border-bottom: 1px solid var(--asset-border); font-size: 15px; }
.asset-form h3:not(:first-child) { margin-top: 26px; }
.flow-alert { margin: -4px 0 18px; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; column-gap: 18px; }
.valuation-box { display: grid; grid-template-columns: 1fr 1fr; gap: 16px; padding: 18px; border: 1px solid var(--asset-border); border-radius: var(--na-radius); background: var(--na-muted); }
.valuation-box :deep(.el-input-number), .form-grid :deep(.el-select), .form-grid :deep(.el-date-editor) { width: 100%; }
.computed-value { display: flex; flex-direction: column; justify-content: center; gap: 4px; min-height: 64px; }
.computed-value span { color: var(--asset-muted); font-size: 13px; }
.computed-value strong { color: var(--na-primary); font-size: 22px; font-variant-numeric: tabular-nums; }
.drawer-actions { display: flex; justify-content: flex-end; gap: 10px; }
.preview-image { display: block; width: 100%; height: min(70vh, 620px); border-radius: 8px; background: var(--na-muted); }
.preview-image :deep(.el-image__inner) { object-fit: contain; }
.preview-image--error { display: flex; height: 100%; min-height: 280px; flex-direction: column; align-items: center; justify-content: center; gap: 10px; color: var(--asset-muted); font-size: 13px; }
.preview-image--error .el-icon { font-size: 32px; }
:deep(.el-form-item__label) { color: var(--asset-text); font-weight: 600; }
:deep(.el-upload-list--picture-card .el-upload-list__item), :deep(.el-upload--picture-card) { width: 112px; height: 112px; }

:global(html.dark) .asset-table { --el-table-header-bg-color: var(--na-table-header); --el-table-row-hover-bg-color: var(--na-table-hover); }

@media (max-width: 1200px) {
  .filter-grid { width: 100%; grid-template-columns: repeat(2, minmax(180px, 1fr)); }
  .filter-actions { grid-column: 1 / -1; justify-content: flex-end; }
}
@media (max-width: 767px) {
  .filter-grid, .form-grid, .valuation-box { grid-template-columns: 1fr; }
  .filter-actions { grid-column: auto; display: grid; grid-template-columns: 1fr 1fr; }
  .filter-actions :deep(.el-button) { min-height: 44px; margin: 0; }
  .panel-header { align-items: flex-start; }
  .panel-heading { align-items: stretch; flex-direction: column; }
  .panel-title { padding-right: 0; border-right: 0; }
  .status-overview { width: 100%; flex-wrap: nowrap; overflow-x: auto; }
  .status-overview button { flex: 0 0 auto; min-height: 36px; }
}
@media (prefers-reduced-motion: reduce) { *, *::before, *::after { scroll-behavior: auto !important; transition-duration: .01ms !important; } }
</style>

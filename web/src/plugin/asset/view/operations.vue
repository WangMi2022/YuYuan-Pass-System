<template>
  <main class="na-page na-page--list operation-page">
    <AppPageHeader
      :title-id="`${operationType}-title`"
      :title="currentMeta.title"
      :description="currentMeta.description"
    >
      <template #actions>
        <el-button type="primary" :icon="Plus" size="large" @click="openCreate">
          新增{{ currentMeta.shortLabel }}单
        </el-button>
      </template>
    </AppPageHeader>

    <section class="na-panel filter-panel" aria-label="业务单筛选">
      <el-form :model="search" label-position="top" @keyup.enter="submitSearch">
        <div class="filter-grid">
          <el-form-item label="关键词">
            <el-input
              v-model="search.keyword"
              clearable
              placeholder="业务单号、资产编号或名称"
              :prefix-icon="Search"
            />
          </el-form-item>
          <el-form-item label="单据状态">
            <el-select v-model="search.status" clearable placeholder="全部状态">
              <el-option label="草稿" value="draft" />
              <el-option label="已完成" value="completed" />
            </el-select>
          </el-form-item>
          <el-form-item label="业务日期">
            <el-date-picker
              v-model="search.dateRange"
              type="daterange"
              value-format="YYYY-MM-DD"
              range-separator="至"
              start-placeholder="开始日期"
              end-placeholder="结束日期"
              unlink-panels
            />
          </el-form-item>
          <div class="filter-actions">
            <el-button type="primary" :icon="Search" :loading="loading" @click="submitSearch">查询</el-button>
            <el-button :icon="Refresh" @click="resetSearch">重置</el-button>
          </div>
        </div>
      </el-form>
    </section>

    <section class="na-panel table-panel" aria-label="资产业务单列表">
      <header class="na-panel-header panel-header">
        <div>
          <h2>{{ currentMeta.shortLabel }}单据</h2>
          <span>共 {{ total }} 张单据；草稿可编辑，提交完成后转为只读审计记录</span>
        </div>
        <el-button :icon="Refresh" :loading="loading" text aria-label="刷新业务单" @click="loadOrders">刷新</el-button>
      </header>

      <el-table v-loading="loading && !loaded" :data="tableData" row-key="ID" class="operation-table">
        <el-table-column label="业务单号" min-width="205" fixed="left">
          <template #default="{ row }">
            <button type="button" class="order-link" :title="row.orderNo" @click="openDetail(row)">{{ row.orderNo }}</button>
          </template>
        </el-table-column>
        <el-table-column label="业务日期" width="110">
          <template #default="{ row }"><span class="number">{{ dateText(row.businessDate) }}</span></template>
        </el-table-column>
        <el-table-column label="资产明细" min-width="185">
          <template #default="{ row }">
            <div class="asset-summary">
              <strong>{{ firstAssetName(row) }}</strong>
              <span>{{ itemSummary(row) }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="目标信息" min-width="155">
          <template #default="{ row }">
            <div class="two-line">
              <span>{{ row.targetLocation || '位置不变' }}</span>
              <small>{{ row.targetCustodian || '责任人不变或清空' }}</small>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="原因" min-width="145" show-overflow-tooltip>
          <template #default="{ row }">{{ row.reason || row.remarks || '—' }}</template>
        </el-table-column>
        <el-table-column label="经办 / 更新" min-width="152">
          <template #default="{ row }">
            <div class="two-line">
              <span>{{ row.createdByName || '系统用户' }}</span>
              <small class="number">{{ dateTimeText(row.UpdatedAt) }}</small>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="90" align="center">
          <template #default="{ row }">
            <el-tag :type="orderStatus(row.status).type" effect="light">{{ orderStatus(row.status).label }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="156" fixed="right" align="center">
          <template #default="{ row }">
            <div class="operation-actions">
              <template v-if="row.status === 'draft'">
                <el-button size="small" type="primary" link :icon="Edit" @click="openEdit(row)">编辑</el-button>
                <el-button size="small" type="success" link :loading="processingId === row.ID" @click="submitOrder(row)">提交</el-button>
                <el-button size="small" link :icon="Delete" class="action-delete-quiet" :loading="deletingId === row.ID" @click="removeOrder(row)">删除</el-button>
              </template>
              <template v-else>
                <el-button size="small" type="primary" link :icon="View" @click="openDetail(row)">查看详情</el-button>
              </template>
            </div>
          </template>
        </el-table-column>
        <template #empty>
          <AppEmptyState
            compact
            :title="hasOperationFilters ? '没有符合条件的单据' : `还没有${currentMeta.shortLabel}单据`"
            :description="hasOperationFilters ? '调整关键词、状态或日期范围后重新查询。' : currentMeta.description"
            :highlights="['草稿可继续编辑', '提交后形成只读审计记录', '资产状态同步更新']"
          >
            <template #actions>
              <el-button v-if="hasOperationFilters" :icon="Refresh" @click="resetSearch">清除筛选</el-button>
              <el-button v-else type="primary" :icon="Plus" @click="openCreate">新建第一张单据</el-button>
            </template>
          </AppEmptyState>
        </template>
      </el-table>

      <div class="na-pagination pagination-wrap">
        <el-pagination
          v-model:current-page="search.page"
          v-model:page-size="search.pageSize"
          :page-sizes="[10, 20, 50, 100]"
          :total="total"
          size="small"
          layout="total, sizes, prev, pager, next, jumper"
          @current-change="loadOrders"
          @size-change="sizeChanged"
        />
      </div>
    </section>

    <el-drawer
      v-model="drawerVisible"
      :size="drawerSize"
      destroy-on-close
      :close-on-click-modal="false"
    >
      <template #header>
        <div class="drawer-title">
          <span>{{ editing ? `编辑${currentMeta.shortLabel}单` : `新增${currentMeta.shortLabel}单` }}</span>
          <small>{{ editing ? formData.orderNo : currentMeta.description }}</small>
        </div>
      </template>

      <el-form ref="formRef" :model="formData" :rules="formRules" label-position="top" class="operation-form">
        <h3>业务信息</h3>
        <div class="form-grid">
          <el-form-item label="业务日期" prop="businessDate">
            <el-date-picker v-model="formData.businessDate" type="date" placeholder="选择业务日期" />
          </el-form-item>
          <el-form-item v-if="currentMeta.showLocation" :label="currentMeta.locationLabel" prop="targetLocation">
            <el-select
              v-model="formData.targetLocation"
              filterable
              allow-create
              default-first-option
              clearable
              :loading="locationOptionsLoading"
              :placeholder="currentMeta.locationPlaceholder"
            >
              <el-option
                v-for="location in locationOptions"
                :key="location.ID"
                :label="location.name"
                :value="location.name"
              >
                <div class="location-option">
                  <span>{{ location.name }}</span>
                  <small>{{ location.code || currentMeta.locationLabel }}</small>
                </div>
              </el-option>
            </el-select>
          </el-form-item>
          <el-form-item v-if="currentMeta.showCustodian" :label="currentMeta.custodianLabel" prop="targetCustodian">
            <el-input v-model="formData.targetCustodian" maxlength="100" :placeholder="currentMeta.custodianPlaceholder" />
          </el-form-item>
          <el-form-item label="业务原因" prop="reason">
            <el-input v-model="formData.reason" maxlength="500" :placeholder="currentMeta.reasonPlaceholder" />
          </el-form-item>
        </div>
        <el-form-item label="备注">
          <el-input v-model="formData.remarks" type="textarea" :rows="3" maxlength="1000" show-word-limit placeholder="补充审批、交接或处理说明" />
        </el-form-item>

        <h3>资产明细</h3>
        <el-form-item label="选择资产" prop="assetIds">
          <el-select
            v-model="formData.assetIds"
            multiple
            filterable
            collapse-tags
            :max-collapse-tags="3"
            :loading="optionsLoading"
            :placeholder="currentMeta.assetPlaceholder"
          >
            <el-option v-for="asset in assetOptions" :key="asset.ID" :value="asset.ID" :label="`${asset.assetCode} · ${asset.name}`">
              <div class="asset-option">
                <span><strong>{{ asset.assetCode }}</strong>{{ asset.name }}</span>
                <small>{{ assetStatus(asset.status).label }} · {{ asset.quantity }} {{ asset.unit }}</small>
              </div>
            </el-option>
          </el-select>
        </el-form-item>

        <div class="selected-assets">
          <el-table :data="selectedAssets" row-key="ID" size="small" max-height="300">
            <el-table-column label="资产" min-width="210">
              <template #default="{ row }">
                <div class="asset-summary"><strong>{{ row.name }}</strong><span>{{ row.assetCode }}</span></div>
              </template>
            </el-table-column>
            <el-table-column label="当前状态" width="100" align="center">
              <template #default="{ row }"><el-tag :type="assetStatus(row.status).type" effect="plain">{{ assetStatus(row.status).label }}</el-tag></template>
            </el-table-column>
            <el-table-column label="位置 / 保管人" min-width="170">
              <template #default="{ row }"><div class="two-line"><span>{{ row.location || '未设置位置' }}</span><small>{{ row.custodian || '无保管人' }}</small></div></template>
            </el-table-column>
            <el-table-column label="流转数量" width="110" align="right">
              <template #default="{ row }"><strong class="number">{{ row.quantity }}</strong> {{ row.unit }}</template>
            </el-table-column>
            <el-table-column width="54" align="center">
              <template #default="{ row }">
                <el-tooltip content="移除资产" placement="top">
                  <el-button :icon="Close" text circle aria-label="移除资产" @click="removeSelectedAsset(row.ID)" />
                </el-tooltip>
              </template>
            </el-table-column>
            <template #empty><el-empty :image-size="44" description="尚未选择资产" /></template>
          </el-table>
        </div>
      </el-form>

      <template #footer>
        <div class="drawer-actions">
          <el-button size="large" @click="drawerVisible = false">取消</el-button>
          <el-button size="large" :loading="saving" @click="saveOrder(false)">保存草稿</el-button>
          <el-button type="primary" size="large" :loading="submitting" @click="saveOrder(true)">保存并提交</el-button>
        </div>
      </template>
    </el-drawer>

    <el-dialog v-model="detailVisible" :title="detailOrder?.orderNo || `${currentMeta.shortLabel}单详情`" width="min(94vw, 900px)" append-to-body>
      <div v-if="detailOrder" class="order-detail">
        <el-descriptions :column="detailColumns" border>
          <el-descriptions-item label="业务类型">{{ currentMeta.shortLabel }}</el-descriptions-item>
          <el-descriptions-item label="单据状态"><el-tag :type="orderStatus(detailOrder.status).type">{{ orderStatus(detailOrder.status).label }}</el-tag></el-descriptions-item>
          <el-descriptions-item label="业务日期">{{ dateText(detailOrder.businessDate) }}</el-descriptions-item>
          <el-descriptions-item label="创建人">{{ detailOrder.createdByName || '系统用户' }}</el-descriptions-item>
          <el-descriptions-item label="目标位置">{{ detailOrder.targetLocation || '—' }}</el-descriptions-item>
          <el-descriptions-item label="目标责任人">{{ detailOrder.targetCustodian || '—' }}</el-descriptions-item>
          <el-descriptions-item label="业务原因" :span="detailColumns">{{ detailOrder.reason || '—' }}</el-descriptions-item>
          <el-descriptions-item label="备注" :span="detailColumns">{{ detailOrder.remarks || '—' }}</el-descriptions-item>
        </el-descriptions>

        <h3>资产流转明细</h3>
        <el-table :data="detailOrder.items || []" row-key="ID" border>
          <el-table-column label="资产" min-width="200">
            <template #default="{ row }"><div class="asset-summary"><strong>{{ row.assetName }}</strong><span>{{ row.assetCode }}</span></div></template>
          </el-table-column>
          <el-table-column label="数量" width="90" align="right" prop="quantity" />
          <el-table-column label="状态变化" min-width="160">
            <template #default="{ row }">{{ assetStatus(row.fromStatus).label }} → {{ assetStatus(row.toStatus).label }}</template>
          </el-table-column>
          <el-table-column label="位置变化" min-width="190">
            <template #default="{ row }">{{ row.fromLocation || '未设置' }} → {{ row.toLocation || '未设置' }}</template>
          </el-table-column>
          <el-table-column label="责任人变化" min-width="180">
            <template #default="{ row }">{{ row.fromCustodian || '无' }} → {{ row.toCustodian || '无' }}</template>
          </el-table-column>
        </el-table>
      </div>
      <template #footer><el-button type="primary" @click="detailVisible = false">关闭</el-button></template>
    </el-dialog>
  </main>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Close, Delete, Edit, Plus, Refresh, Search, View } from '@element-plus/icons-vue'
import {
  createAssetOperation,
  deleteAssetOperation,
  getAssetOperationDetail,
  getAssetOperationList,
  getOperationAssetOptions,
  submitAssetOperation,
  updateAssetOperation
} from '@/plugin/asset/api/operation'
import { getLocationOptions } from '@/plugin/asset/api/location'
import { formatDateText } from '@/utils/format'
import AppEmptyState from '@/components/page/AppEmptyState.vue'
import AppPageHeader from '@/components/page/AppPageHeader.vue'
import { usePagedList } from '@/hooks/usePagedList'

defineOptions({ name: 'AssetOperations' })

const route = useRoute()
const operationMeta = {
  assetInbound: {
    type: 'inbound', title: '入库管理', shortLabel: '入库',
    description: '将已建档的待入库资产登记到库位，提交后进入闲置待领用状态。',
    locationType: 'inbound',
    showLocation: true, locationRequired: true, locationLabel: '入库位置', locationPlaceholder: '仓库 / 库区 / 货架',
    showCustodian: false, reasonRequired: false, reasonPlaceholder: '采购入库、验收入库等', assetPlaceholder: '选择已建档的待入库资产'
  },
  assetIssue: {
    type: 'issue', title: '领用管理', shortLabel: '领用',
    description: '记录资产领用人与使用位置，提交后资产进入使用中状态。',
    locationType: 'usage',
    showLocation: true, locationRequired: false, locationLabel: '使用位置', locationPlaceholder: '部门 / 楼层 / 工位，可选',
    showCustodian: true, custodianRequired: true, custodianLabel: '领用人 / 责任人', custodianPlaceholder: '姓名或部门',
    reasonRequired: false, reasonPlaceholder: '办公领用、项目领用等', assetPlaceholder: '选择可领用的闲置资产'
  },
  assetTransfer: {
    type: 'transfer', title: '调拨管理', shortLabel: '调拨',
    description: '调整资产所在位置或责任人，保留调拨前后的完整快照。',
    locationType: 'transfer',
    showLocation: true, locationRequired: true, locationLabel: '调入位置', locationPlaceholder: '目标园区 / 楼层 / 房间',
    showCustodian: true, custodianRequired: false, custodianLabel: '新责任人', custodianPlaceholder: '不填写则保持原责任人',
    reasonRequired: false, reasonPlaceholder: '部门调整、位置变更等', assetPlaceholder: '选择闲置或使用中的资产'
  },
  assetReturn: {
    type: 'return', title: '归还管理', shortLabel: '归还',
    description: '登记使用或维修资产归还，提交后清空责任人并转为闲置。',
    locationType: 'return',
    showLocation: true, locationRequired: true, locationLabel: '归还位置', locationPlaceholder: '仓库 / 库区 / 货架',
    showCustodian: false, reasonRequired: false, reasonPlaceholder: '离职归还、项目结束、维修完成等', assetPlaceholder: '选择使用中或维修中的资产'
  },
  assetMaintenance: {
    type: 'maintenance', title: '维修管理', shortLabel: '维修',
    description: '记录故障原因和送修信息，提交后资产进入维修中状态。',
    locationType: 'maintenance',
    showLocation: true, locationRequired: false, locationLabel: '维修位置', locationPlaceholder: '维修点或服务商地址，可选',
    showCustodian: true, custodianRequired: false, custodianLabel: '维修责任人', custodianPlaceholder: '内部负责人或服务商，可选',
    reasonRequired: true, reasonPlaceholder: '请填写故障现象或送修原因', assetPlaceholder: '选择闲置或使用中的资产'
  },
  assetScrap: {
    type: 'scrap', title: '报废管理', shortLabel: '报废',
    description: '记录资产处置原因，提交后资产转为已处置且当前估值归零。',
    locationType: 'disposal',
    showLocation: true, locationRequired: false, locationLabel: '处置位置', locationPlaceholder: '报废库或处置地点，可选',
    showCustodian: false, reasonRequired: true, reasonPlaceholder: '请填写报废、损毁或处置原因', assetPlaceholder: '选择待处置资产'
  }
}

const currentMeta = computed(() => operationMeta[route.name] || operationMeta.assetInbound)
const operationType = computed(() => currentMeta.value.type)
const processingId = ref(0)
const deletingId = ref(0)
const drawerVisible = ref(false)
const editing = ref(false)
const saving = ref(false)
const submitting = ref(false)
const formRef = ref()
const assetOptions = ref([])
const optionsLoading = ref(false)
const locationOptions = ref([])
const locationOptionsLoading = ref(false)
const detailVisible = ref(false)
const detailOrder = ref(null)

const emptyForm = () => ({
  ID: 0, orderNo: '', type: operationType.value, businessDate: new Date(),
  targetLocation: '', targetCustodian: '', reason: '', remarks: '', assetIds: []
})
const formData = ref(emptyForm())
const drawerSize = computed(() => (window.innerWidth < 768 ? '96%' : '860px'))
const detailColumns = computed(() => (window.innerWidth < 640 ? 1 : 2))
const formRules = computed(() => ({
  businessDate: [{ required: true, message: '请选择业务日期', trigger: 'change' }],
  targetLocation: currentMeta.value.locationRequired ? [{ required: true, message: `请选择或输入${currentMeta.value.locationLabel}`, trigger: 'change' }] : [],
  targetCustodian: currentMeta.value.custodianRequired ? [{ required: true, message: `请填写${currentMeta.value.custodianLabel}`, trigger: 'blur' }] : [],
  reason: currentMeta.value.reasonRequired ? [{ required: true, message: '请填写业务原因', trigger: 'blur' }] : [],
  assetIds: [{ type: 'array', required: true, min: 1, message: '请至少选择一项资产', trigger: 'change' }]
}))

const assetStatusMap = {
  pending_inbound: { label: '待入库', type: 'primary' },
  in_use: { label: '使用中', type: 'success' },
  idle: { label: '闲置', type: 'info' },
  maintenance: { label: '维修中', type: 'warning' },
  retired: { label: '已处置', type: 'danger' }
}
const assetStatus = (value) => assetStatusMap[value] || { label: value || '未知', type: 'info' }
const orderStatus = (value) => value === 'completed' ? { label: '已完成', type: 'success' } : { label: '草稿', type: 'info' }
const dateText = formatDateText
const dateTimeText = (value) => value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '—'
const firstAssetName = (row) => row.items?.[0]?.assetName || '暂无资产'
const itemSummary = (row) => {
  const items = row.items || []
  const quantity = items.reduce((sum, item) => sum + Number(item.quantity || 0), 0)
  return `${items.length} 项档案，共 ${quantity} 件（套）`
}

const optionMap = computed(() => new Map(assetOptions.value.map((asset) => [asset.ID, asset])))
const selectedAssets = computed(() => formData.value.assetIds.map((id) => optionMap.value.get(id)).filter(Boolean))

const {
  search,
  items: tableData,
  total,
  loading,
  loaded,
  load: loadOrders,
  submit: submitSearch,
  reset: resetOrderSearch,
  changePageSize: sizeChanged
} = usePagedList({
  defaults: { page: 1, pageSize: 10, keyword: '', status: '', dateRange: [] },
  request: (params) => {
    const [startDate, endDate] = params.dateRange || []
    return getAssetOperationList({
      page: params.page,
      pageSize: params.pageSize,
      keyword: params.keyword,
      status: params.status,
      type: operationType.value,
      startDate,
      endDate
    })
  }
})
const hasOperationFilters = computed(() => Boolean(
  search.keyword || search.status || search.dateRange?.length
))

const loadAssetOptions = async (extraAssets = []) => {
  optionsLoading.value = true
  try {
    const res = await getOperationAssetOptions({ type: operationType.value })
    const normal = res.code === 0 ? (res.data || []) : []
    const merged = [...normal]
    const seen = new Set(normal.map((asset) => asset.ID))
    extraAssets.forEach((asset) => {
      if (asset?.ID && !seen.has(asset.ID)) {
        merged.push(asset)
        seen.add(asset.ID)
      }
    })
    assetOptions.value = merged
  } finally {
    optionsLoading.value = false
  }
}

const loadLocationOptions = async () => {
  locationOptionsLoading.value = true
  try {
    const res = await getLocationOptions({ type: currentMeta.value.locationType })
    locationOptions.value = res.code === 0 ? (res.data || []) : []
  } finally {
    locationOptionsLoading.value = false
  }
}

const resetSearch = () => resetOrderSearch()

const openCreate = async () => {
  editing.value = false
  formData.value = emptyForm()
  await Promise.all([loadAssetOptions(), loadLocationOptions()])
  drawerVisible.value = true
}

const openEdit = async (row) => {
  const res = await getAssetOperationDetail({ id: row.ID })
  if (res.code !== 0) return
  const order = res.data
  editing.value = true
  const extraAssets = (order.items || []).map((item) => item.asset || {
    ID: item.assetId, assetCode: item.assetCode, name: item.assetName, quantity: item.quantity,
    unit: '件', status: item.fromStatus, location: item.fromLocation, custodian: item.fromCustodian
  })
  await Promise.all([loadAssetOptions(extraAssets), loadLocationOptions()])
  formData.value = {
    ID: order.ID, orderNo: order.orderNo, type: order.type,
    businessDate: order.businessDate ? new Date(order.businessDate) : new Date(),
    targetLocation: order.targetLocation || '', targetCustodian: order.targetCustodian || '',
    reason: order.reason || '', remarks: order.remarks || '',
    assetIds: (order.items || []).map((item) => item.assetId)
  }
  drawerVisible.value = true
}

const payload = (submit) => ({ ...formData.value, type: operationType.value, submit })
const saveOrder = async (submit) => {
  if (saving.value || submitting.value) return
  const pendingState = submit ? submitting : saving
  pendingState.value = true
  try {
    const valid = await formRef.value?.validate().catch(() => false)
    if (!valid) return
    if (submit) {
      const confirmed = await ElMessageBox.confirm(`提交后将立即更新 ${selectedAssets.value.length} 项资产，且不能直接撤销。`, `提交${currentMeta.value.shortLabel}单`, {
        type: currentMeta.value.type === 'scrap' ? 'error' : 'warning',
        confirmButtonText: '确认提交', cancelButtonText: '取消'
      }).catch(() => false)
      if (!confirmed) return
    }
    const res = editing.value ? await updateAssetOperation(payload(submit)) : await createAssetOperation(payload(submit))
    if (res.code === 0) {
      ElMessage.success(submit ? `${currentMeta.value.shortLabel}单已提交` : '草稿已保存')
      drawerVisible.value = false
      await Promise.all([loadOrders(), loadAssetOptions(), loadLocationOptions()])
    }
  } finally {
    pendingState.value = false
  }
}

const submitOrder = async (row) => {
  if (!row?.ID || processingId.value) return
  processingId.value = row.ID
  try {
    const confirmed = await ElMessageBox.confirm(`确定提交业务单 ${row.orderNo} 吗？提交后将立即更新资产档案。`, '提交业务单', {
      type: operationType.value === 'scrap' ? 'error' : 'warning',
      confirmButtonText: '确认提交', cancelButtonText: '取消'
    }).catch(() => false)
    if (!confirmed) return
    const res = await submitAssetOperation({ id: row.ID })
    if (res.code === 0) {
      ElMessage.success('业务单已提交')
      await Promise.all([loadOrders(), loadAssetOptions(), loadLocationOptions()])
    }
  } finally {
    processingId.value = 0
  }
}

const removeOrder = async (row) => {
  if (!row?.ID || deletingId.value) return
  deletingId.value = row.ID
  try {
    const confirmed = await ElMessageBox.confirm(`确定删除草稿 ${row.orderNo} 吗？`, '删除草稿', {
      type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消'
    }).catch(() => false)
    if (!confirmed) return
    const res = await deleteAssetOperation({ id: row.ID })
    if (res.code === 0) {
      ElMessage.success('草稿已删除')
      await loadOrders()
    }
  } finally {
    deletingId.value = 0
  }
}

const openDetail = async (row) => {
  const res = await getAssetOperationDetail({ id: row.ID })
  if (res.code === 0) {
    detailOrder.value = res.data
    detailVisible.value = true
  }
}

const removeSelectedAsset = (id) => {
  formData.value.assetIds = formData.value.assetIds.filter((assetID) => assetID !== id)
}

watch(operationType, async () => {
  Object.assign(search, { page: 1, pageSize: 10, keyword: '', status: '', dateRange: [] })
  drawerVisible.value = false
  detailVisible.value = false
  await Promise.all([loadOrders(), loadAssetOptions(), loadLocationOptions()])
}, { immediate: true })
</script>

<style scoped lang="scss">
.operation-page { overflow-x: hidden; }
.filter-panel { padding: 14px 16px 0; }
.filter-grid { display: grid; grid-template-columns: minmax(240px, 1.4fr) minmax(150px, .7fr) minmax(300px, 1.2fr) auto; gap: 14px; align-items: end; }
.filter-grid :deep(.el-date-editor) { width: 100%; }
.filter-actions { display: flex; gap: 8px; padding-bottom: 14px; }
.table-panel { overflow: hidden; }
.panel-header { gap: 18px; }
.panel-header h2 { margin: 0 0 3px; font-size: 17px; }
.panel-header span { color: var(--na-muted-foreground); font-size: 12px; }
.operation-table { --el-table-header-bg-color: var(--na-table-header); --el-table-row-hover-bg-color: var(--na-table-hover); }
.order-link { max-width: 100%; overflow: hidden; padding: 0; border: 0; background: transparent; color: var(--na-primary); font: 600 12px/1.4 ui-monospace, SFMono-Regular, Menlo, monospace; text-align: left; text-overflow: ellipsis; white-space: nowrap; cursor: pointer; }
.order-link:hover { text-decoration: underline; text-underline-offset: 3px; }
.order-link:focus-visible { border-radius: 3px; }
.operation-actions { display: flex; align-items: center; justify-content: center; gap: 4px; white-space: nowrap; }
.operation-actions :deep(.el-button) { min-height: 28px; padding: 4px 4px; margin-left: 0; }
.operation-actions :deep(.action-delete-quiet) { color: var(--na-muted-foreground); }
.operation-actions :deep(.action-delete-quiet:hover),
.operation-actions :deep(.action-delete-quiet:focus-visible) { color: var(--na-danger); }
.asset-summary, .two-line { display: flex; min-width: 0; flex-direction: column; gap: 4px; }
.asset-summary strong, .asset-summary span, .two-line span, .two-line small { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.asset-summary span, .two-line small { color: var(--na-muted-foreground); font-size: 12px; }
.number { font-variant-numeric: tabular-nums; }
.drawer-title { display: flex; min-width: 0; flex-direction: column; gap: 4px; }
.drawer-title span { color: var(--na-foreground); font-size: 20px; font-weight: 700; }
.drawer-title small { overflow: hidden; color: var(--na-muted-foreground); font-weight: 400; text-overflow: ellipsis; white-space: nowrap; }
.operation-form h3, .order-detail h3 { margin: 6px 0 18px; padding-bottom: 9px; border-bottom: 1px solid var(--na-border); font-size: 15px; }
.operation-form h3:not(:first-child), .order-detail h3 { margin-top: 26px; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; column-gap: 18px; }
.form-grid :deep(.el-date-editor), .form-grid :deep(.el-select), .operation-form :deep(.el-select) { width: 100%; }
.selected-assets { overflow: hidden; border: 1px solid var(--na-border); border-radius: var(--na-radius-sm); }
.asset-option { display: flex; min-width: 0; align-items: center; justify-content: space-between; gap: 20px; }
.asset-option span { display: flex; min-width: 0; gap: 8px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.asset-option small { flex: 0 0 auto; color: var(--na-muted-foreground); }
.location-option { display: flex; min-width: 0; align-items: center; justify-content: space-between; gap: 16px; }
.location-option span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.location-option small { flex: 0 0 auto; color: var(--na-muted-foreground); font: 12px/1.4 ui-monospace, SFMono-Regular, Menlo, monospace; }
.drawer-actions { display: flex; justify-content: flex-end; gap: 10px; }
.order-detail { max-height: 68vh; overflow-y: auto; }
:deep(.el-form-item__label) { color: var(--na-foreground); font-weight: 600; }

@media (max-width: 1100px) { .filter-grid { grid-template-columns: 1fr 1fr; } }
@media (max-width: 767px) {
  .filter-grid, .form-grid { grid-template-columns: 1fr; }
  .filter-actions { padding-bottom: 16px; }
  .drawer-actions { flex-wrap: wrap; }
}
@media (prefers-reduced-motion: reduce) { *, *::before, *::after { transition-duration: .01ms !important; } }
</style>

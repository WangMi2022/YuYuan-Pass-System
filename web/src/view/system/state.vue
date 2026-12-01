<template>
  <main class="na-page na-page--list monitor-page" aria-labelledby="server-monitor-title">
    <AppPageHeader
      title-id="server-monitor-title"
      title="服务器负载"
      description="持续采集 CPU、内存、系统负载与磁盘使用情况，保留当前页面最近 30 次采样。"
      :status-text="paused ? '采集已暂停' : '实时采集中'"
      :status-tone="paused ? 'paused' : 'success'"
    >
      <template #actions>
        <el-select v-model="refreshSeconds" class="interval-select" aria-label="采集周期">
          <el-option label="每 5 秒" :value="5" />
          <el-option label="每 10 秒" :value="10" />
          <el-option label="每 30 秒" :value="30" />
          <el-option label="每 60 秒" :value="60" />
        </el-select>
        <el-button :icon="paused ? VideoPlay : VideoPause" @click="togglePause">
          {{ paused ? '继续采集' : '暂停采集' }}
        </el-button>
        <el-button type="primary" :icon="Refresh" :loading="loading" @click="reload(true)">立即采集</el-button>
      </template>
    </AppPageHeader>

    <el-alert
      v-if="errorMessage"
      class="monitor-alert"
      type="error"
      title="服务器负载采集失败"
      :description="errorMessage"
      show-icon
      :closable="false"
    />

    <section class="kpi-grid" aria-label="服务器核心负载指标">
      <AppStatCard
        label="CPU 平均使用率"
        :value="percent(cpuUsage)"
        :hint="`${state.cpu?.cores || 0} 个物理核心`"
        :icon="Cpu"
        tone="primary"
        :progress="cpuUsage"
        :progress-color="usageColor(cpuUsage)"
      />
      <AppStatCard
        label="内存使用率"
        :value="percent(ramUsage)"
        :hint="`${formatCapacity(state.ram?.usedMb)} / ${formatCapacity(state.ram?.totalMb)}`"
        :icon="Coin"
        tone="success"
        :progress="ramUsage"
        :progress-color="usageColor(ramUsage)"
      />
      <AppStatCard
        label="磁盘最高使用率"
        :value="percent(diskUsage)"
        :hint="`${diskCount} 个挂载点正在监控`"
        :icon="FolderOpened"
        tone="warning"
        :progress="diskUsage"
        :progress-color="usageColor(diskUsage)"
      />
      <AppStatCard
        label="系统 1 分钟负载"
        :value="number(state.load?.load1)"
        :hint="`5 分钟 ${number(state.load?.load5)} · 15 分钟 ${number(state.load?.load15)}`"
        :icon="DataLine"
        tone="info"
        :progress="normalizedLoad"
        :progress-color="usageColor(normalizedLoad)"
      />
    </section>

    <section class="primary-grid">
      <article class="na-panel monitor-card trend-card">
        <AmbientCanvas preset="mesh" intensity="subtle" :paused="paused" />
        <header class="na-panel-header card-header">
          <div><h2>负载采集趋势</h2><p>CPU、内存和磁盘最高使用率</p></div>
          <span>{{ history.length }} / 30 个采样点</span>
        </header>
        <div class="trend-card__body">
          <Chart v-if="history.length" :options="trendOption" height="330px" />
          <AppEmptyState
            v-else
            compact
            title="等待首次负载采样"
            :description="errorMessage || '采集完成后，这里将连续展示 CPU、内存和磁盘使用率趋势。'"
            :highlights="[`当前采集周期 ${refreshSeconds} 秒`, '最多保留 30 个采样点']"
          >
            <template #actions>
              <el-button type="primary" :icon="Refresh" :loading="loading" @click="reload(true)">立即采集</el-button>
            </template>
          </AppEmptyState>
        </div>
      </article>

      <article class="na-panel monitor-card runtime-card">
        <header class="na-panel-header card-header">
          <div><h2>运行环境</h2><p>主机与应用运行时信息</p></div>
        </header>
        <dl class="runtime-list">
          <div><dt>主机名称</dt><dd>{{ state.host?.hostname || '—' }}</dd></div>
          <div><dt>操作系统</dt><dd>{{ platformText }}</dd></div>
          <div><dt>内核版本</dt><dd>{{ state.host?.kernelVersion || '—' }}</dd></div>
          <div><dt>运行时</dt><dd>{{ state.os?.goVersion || '—' }}</dd></div>
          <div><dt>编译器</dt><dd>{{ state.os?.compiler || '—' }}</dd></div>
          <div><dt>逻辑 CPU</dt><dd>{{ state.os?.numCpu || 0 }} 核</dd></div>
          <div><dt>Goroutine</dt><dd>{{ state.os?.numGoroutine || 0 }}</dd></div>
          <div><dt>主机运行时长</dt><dd>{{ uptimeText }}</dd></div>
        </dl>
        <footer class="sample-time">最近采集：{{ collectedAtText }}</footer>
      </article>
    </section>

    <section class="detail-grid">
      <article class="na-panel monitor-card">
        <header class="na-panel-header card-header">
          <div><h2>CPU 核心负载</h2><p>各逻辑核心当前使用率</p></div>
          <span>{{ cpuCores.length }} 个逻辑核心</span>
        </header>
        <div v-if="cpuCores.length" class="core-grid">
          <div v-for="(usage, index) in cpuCores" :key="index" class="core-row">
            <span>CPU {{ String(index + 1).padStart(2, '0') }}</span>
            <el-progress :percentage="safePercent(usage)" :stroke-width="7" :color="progressColors" />
          </div>
        </div>
        <AppEmptyState
          v-else
          compact
          title="尚未取得 CPU 核心数据"
          description="采集成功后，将按逻辑核心展示当前使用率。"
          :highlights="['自动随采集周期刷新', '高负载区间使用颜色提示']"
        />
      </article>

      <article class="na-panel monitor-card">
        <header class="na-panel-header card-header">
          <div><h2>磁盘使用情况</h2><p>配置挂载点的容量与占用</p></div>
          <span>{{ diskCount }} 个挂载点</span>
        </header>
        <div v-if="disks.length" class="disk-list">
          <div v-for="disk in disks" :key="disk.mountPoint" class="disk-row">
            <div class="disk-title"><strong>{{ disk.mountPoint }}</strong><span>{{ disk.usedGb }} GB / {{ disk.totalGb }} GB</span></div>
            <el-progress :percentage="safePercent(disk.usedPercent)" :stroke-width="8" :color="progressColors" />
          </div>
        </div>
        <AppEmptyState
          v-else
          compact
          title="尚未取得磁盘数据"
          description="服务器返回挂载点信息后，将展示各磁盘容量与占用比例。"
          :highlights="['展示已用与总容量', '自动标记高占用挂载点']"
        />
      </article>
    </section>
  </main>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Coin, Cpu, DataLine, FolderOpened, Refresh, VideoPause, VideoPlay } from '@element-plus/icons-vue'
import { ElMessage } from 'element-plus'
import AppPageHeader from '@/components/page/AppPageHeader.vue'
import AppEmptyState from '@/components/page/AppEmptyState.vue'
import AppStatCard from '@/components/page/AppStatCard.vue'
import AmbientCanvas from '@/components/three/AmbientCanvas.vue'
import Chart from '@/components/charts/index.vue'
import { chartTheme } from '@/components/charts/theme'
import { getSystemState } from '@/api/system'
import { useAppStore } from '@/pinia'

defineOptions({ name: 'State' })

const appStore = useAppStore()
const state = ref({})
const history = ref([])
const loading = ref(false)
const paused = ref(false)
const refreshSeconds = ref(10)
const errorMessage = ref('')
let timer = null

const themePalette = computed(() => {
  void appStore.isDark
  void appStore.config.primaryColor
  return chartTheme()
})

const progressColors = computed(() => [
  { color: themePalette.value.success, percentage: 60 },
  { color: themePalette.value.warning, percentage: 80 },
  { color: themePalette.value.danger, percentage: 100 }
])

const usageColor = (val) => {
  if (val >= 85) return 'var(--na-danger)'
  if (val >= 65) return 'var(--na-warning)'
  return 'var(--na-success)'
}

const safePercent = (value) => Math.min(100, Math.max(0, Math.round(Number(value || 0))))
const average = (values = []) => values.length ? values.reduce((sum, value) => sum + Number(value || 0), 0) / values.length : 0
const number = (value) => Number(value || 0).toFixed(2)
const percent = (value) => `${safePercent(value)}%`
const cpuCores = computed(() => state.value.cpu?.cpus || [])
const cpuUsage = computed(() => safePercent(average(cpuCores.value)))
const ramUsage = computed(() => safePercent(state.value.ram?.usedPercent))
const disks = computed(() => state.value.disk || [])
const diskCount = computed(() => disks.value.length)
const diskUsage = computed(() => safePercent(Math.max(0, ...disks.value.map((item) => Number(item.usedPercent || 0)))))
const normalizedLoad = computed(() => safePercent((Number(state.value.load?.load1 || 0) / Math.max(Number(state.value.os?.numCpu || 1), 1)) * 100))
const platformText = computed(() => [state.value.host?.platform, state.value.host?.platformVersion].filter(Boolean).join(' ') || state.value.os?.goos || '—')
const collectedAtText = computed(() => state.value.collectedAt ? new Date(state.value.collectedAt).toLocaleString('zh-CN', { hour12: false }) : '—')
const uptimeText = computed(() => {
  let seconds = Number(state.value.host?.uptime || 0)
  const days = Math.floor(seconds / 86400); seconds %= 86400
  const hours = Math.floor(seconds / 3600); seconds %= 3600
  const minutes = Math.floor(seconds / 60)
  return `${days} 天 ${hours} 小时 ${minutes} 分钟`
})
const formatCapacity = (mb) => {
  const value = Number(mb || 0)
  return value >= 1024 ? `${(value / 1024).toFixed(1)} GB` : `${value} MB`
}

const trendOption = computed(() => {
  const colors = themePalette.value
  return {
    animationDuration: 240,
    grid: { top: 32, right: 24, bottom: 32, left: 48, containLabel: true },
    tooltip: {
      trigger: 'axis',
      backgroundColor: colors.surface,
      borderColor: colors.grid,
      textStyle: { color: colors.text },
      valueFormatter: (value) => `${Number(value).toFixed(0)}%`
    },
    legend: { top: 2, right: 18, textStyle: { color: colors.label }, data: ['CPU', '内存', '磁盘'] },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: history.value.map((item) => item.time),
      axisLabel: { color: colors.label },
      axisLine: { lineStyle: { color: colors.grid } },
      axisTick: { show: false }
    },
    yAxis: {
      type: 'value',
      min: 0,
      max: 100,
      axisLabel: { color: colors.label, formatter: '{value}%' },
      splitLine: { lineStyle: { color: colors.grid, type: 'dashed' } }
    },
    series: [
      {
        name: 'CPU',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: history.value.map((item) => item.cpu),
        lineStyle: { width: 2.2, color: colors.primary },
        itemStyle: { color: colors.primary },
        areaStyle: { opacity: 0.12, color: colors.primary }
      },
      {
        name: '内存',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: history.value.map((item) => item.ram),
        lineStyle: { width: 2.2, color: colors.success },
        itemStyle: { color: colors.success }
      },
      {
        name: '磁盘',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: history.value.map((item) => item.disk),
        lineStyle: { width: 2.2, color: colors.warning },
        itemStyle: { color: colors.warning }
      }
    ]
  }
})

const appendHistory = () => {
  const collected = state.value.collectedAt ? new Date(state.value.collectedAt) : new Date()
  history.value = [...history.value, {
    time: collected.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' }),
    cpu: cpuUsage.value, ram: ramUsage.value, disk: diskUsage.value
  }].slice(-30)
}

const reload = async (manual = false) => {
  if (loading.value) return
  loading.value = true
  try {
    const res = await getSystemState()
    if (res.code !== 0 || !res.data?.server) throw new Error(res.msg || '接口未返回有效数据')
    state.value = res.data.server
    errorMessage.value = ''
    appendHistory()
    if (manual) ElMessage.success('服务器负载采集完成')
  } catch (error) {
    errorMessage.value = error?.message || '请检查服务器状态接口与访问权限'
  } finally {
    loading.value = false
  }
}

const stopTimer = () => {
  if (timer) window.clearInterval(timer)
  timer = null
}
const startTimer = () => {
  stopTimer()
  if (!paused.value) timer = window.setInterval(() => reload(false), refreshSeconds.value * 1000)
}
const togglePause = () => {
  paused.value = !paused.value
  startTimer()
}

watch(refreshSeconds, startTimer)
onMounted(async () => {
  await reload(false)
  startTimer()
})
onUnmounted(stopTimer)
</script>

<style scoped lang="scss">
.monitor-page { overflow-x: hidden; }
.interval-select { width: 112px; }
.monitor-alert { margin-bottom: 16px; }
.kpi-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; margin-bottom: 14px; }
.primary-grid { display: grid; grid-template-columns: minmax(0, 1.8fr) minmax(300px, .7fr); gap: 14px; margin-bottom: 14px; }
.detail-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; }
.monitor-card { position: relative; overflow: hidden; }
.trend-card > .card-header,
.trend-card__body { position: relative; z-index: 1; }
.trend-card__body { padding: 8px 10px 12px; }
.card-header { gap: 16px; }
.card-header h2 { margin: 0; font-size: 15px; font-weight: 650; }
.card-header p { margin: 3px 0 0; color: var(--na-muted-foreground); font-size: 12px; }
.card-header > span { color: var(--na-muted-foreground); font-size: 12px; font-variant-numeric: tabular-nums; }
.runtime-list { margin: 0; padding: 8px 20px; }
.runtime-list div { display: grid; grid-template-columns: 112px minmax(0, 1fr); gap: 12px; padding: 10px 0; border-bottom: 1px solid var(--na-border); }
.runtime-list div:last-child { border-bottom: 0; }
.runtime-list dt { color: var(--na-muted-foreground); font-size: 12px; }
.runtime-list dd { overflow-wrap: anywhere; margin: 0; font-size: 12px; font-weight: 600; text-align: right; font-variant-numeric: tabular-nums; }
.sample-time { padding: 12px 20px; border-top: 1px solid var(--na-border); color: var(--na-muted-foreground); font-size: 11px; text-align: right; font-variant-numeric: tabular-nums; }
.core-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px 20px; max-height: 340px; overflow-y: auto; padding: 18px 20px; }
.core-row { display: grid; grid-template-columns: 64px minmax(0, 1fr); align-items: center; gap: 10px; }
.core-row > span { color: var(--na-muted-foreground); font: 11px/1.4 var(--na-font-mono); }
.disk-list { display: grid; gap: 16px; padding: 18px 20px; }
.disk-row { display: grid; gap: 9px; }
.disk-title { display: flex; justify-content: space-between; gap: 16px; }
.disk-title strong { overflow: hidden; font-size: 12px; text-overflow: ellipsis; white-space: nowrap; }
.disk-title span { flex: 0 0 auto; color: var(--na-muted-foreground); font-size: 11px; font-variant-numeric: tabular-nums; }

@media (max-width: 1200px) {
  .kpi-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .primary-grid { grid-template-columns: 1fr; }
}
@media (max-width: 800px) {
  .detail-grid { grid-template-columns: 1fr; }
  .core-grid { grid-template-columns: 1fr; }
}
@media (max-width: 520px) {
  .kpi-grid { grid-template-columns: 1fr; }
  .runtime-list div { grid-template-columns: 1fr; gap: 4px; }
  .runtime-list dd { text-align: left; }
}
</style>

# SaaS 风格前端主题

现代 SaaS 精准工作室风格（Luminous Precision SaaS Studio）：浅色为主、清晰留白、1px 细边框、克制层次、毛玻璃顶栏与精致微交互；暗色模式为深曜石灰阶与高对比度文本。核心工作台、登录视觉区、领导大屏、资产全景与服务器监控内置可复用 Three.js 动态特效，颜色跟随主题色与亮暗模式实时平滑联动。

## 产品与视觉原则

- 面向资产管理员、财务人员和内部运营人员的长时间桌面办公场景，整体保持专业、精确和克制。
- 当前任务、业务状态和可执行动作优先于装饰；高密度数据通过对齐、层级、等宽数字（`tabular-nums`）和一致控件保持可扫描。
- 自动识别和智能建议必须可解释、可复核、可撤销，权限、证据和审计记录属于业务流程本身。
- 日常办公态避免过度装饰与彩虹图表；Three.js 动效遵循统一生命周期（容器尺寸自适应、离开视口自动暂停、切标签页自动暂停、尊重 `prefers-reduced-motion` 并完整释放 GPU 资源）。
- 保持键盘可操作、清晰焦点、可读对比度、响应式布局；状态表达同时使用文字、图标与语义色。

## 设计语言

- 60px 毛玻璃顶栏、38px 历史标签条、可配置宽度侧栏（默认 220px）
- 统一中性灰阶：亮色底 `#F4F6FB` / 卡片 `#FFFFFF`；暗色底 `#0B0D13` / 卡片 `#131620`
- 默认主色 indigo `#6D5DFB`，用户可在设置面板切换 13 个预设色或自定义，并可在标准界面与 Bento Grid 质感间切换
- 语义状态色（success/warning/danger/info）附带 soft 底色令牌与高对比度暗色映射
- 六色分类图表色板（`--na-chart-1..6`，`chart-1` 跟随主色）
- 统一圆角阶梯（`--na-radius-xs: 6px` / `sm: 8px` / `base: 12px` / `lg: 16px` / `pill: 999px`）与动效曲线（`--na-ease-out` / `--na-ease-snappy`）

## 核心文件

```text
web/src/style/theme/tokens.scss              设计令牌唯一真源（:root + html.dark）
web/src/style/theme/element-bridge.scss      --el-* ← --na-* 变量桥接
web/src/style/theme/base.scss                文档基础（字体/滚动条/选区/光标/焦点）
web/src/style/theme/components.scss          Element Plus 组件精修
web/src/style/theme/shell.scss               顶栏、侧栏、标签条、通用页面外壳与布局原语
web/src/style/theme/bento.scss               Bento Grid 可选质感层
web/src/style/theme/legacy-bridge.scss       系统页换肤（maa-* 容器 + Tailwind 归一化层）
web/src/style/theme/audit-page.scss          审计日志共享工作区样式
web/src/components/page/AppPageHeader.vue    统一页头（标题、描述、实时状态胶囊与操作区）
web/src/components/page/AppEmptyState.vue    统一空状态（可自定义图标与操作按钮）
web/src/components/page/AppStatCard.vue      统一 KPI 指标卡片（语义色调、进度条、可交互态）
web/src/components/page/AppFilterBar.vue     统一列表筛选栏容器
web/src/components/three/useThreeScene.js    Three.js 场景生命周期封装（含视口暂停与显存释放）
web/src/components/three/HeroCanvas.vue      工作台与大屏 GPU Shader 波浪粒子 + 陀螺拓扑网络
web/src/components/three/AmbientCanvas.vue   通用多预设背景动效（aurora/topology/mesh/constellation）
web/src/components/three/LoginScene.vue      登录页 3D 棱晶线框与星环视差场景
web/src/view/dashboard/wallboard/AssetOrbit.vue 3D 资产状态环形轨道与动态星标
web/src/components/charts/theme.js           ECharts 从 CSS 变量实时取色
```

## 主题运行机制

- 运行时主色注入：`setBodyPrimaryColor`（`web/src/utils/format.js`）向 `documentElement` 写入 `--na-primary` 系、`--na-chart-1` 与全套 `--el-color-primary*`；令牌文件中的主色仅作首帧兜底。
- 暗色切换：`html.dark` class（`useDark`），令牌在 `tokens.scss` 与 `bento.scss` 的暗色块中整体翻转。
- 用户 12 项主题配置存于 `pinia/modules/app.js`，经 `localStorage` 与后端 `sys_user.origin_setting` 双持久化。
- Three.js 场景监听 `primaryColor`、`darkMode` 与 `isDark`，通过平滑插值实时更新材质与 Shader 颜色；ECharts 通过 `chartTheme()` 在构建 option 时解析 CSS 变量实际值。

## 全局覆盖范围

- Button、Input、Select、DatePicker、Textarea、Switch、Checkbox/Radio
- Table、Pagination、Tag、Alert、Empty、Skeleton、Loading、Tree、Steps
- Card、Dialog、Drawer、Dropdown、Popper、Message、Notification、Segmented
- `maa-search-box`、`maa-table-box`、`maa-form-box`、`maa-btn-list` 与遗留 Tailwind 类归一化（系统管理页零改码换肤）
- 四种导航布局、标准 / Bento 两种界面质感、亮 / 暗模式与移动端断点

## 调整主题

- 设计令牌：`web/src/style/theme/tokens.scss` 的 `:root` 与 `html.dark`
- 默认主色与预设色板：`web/src/pinia/modules/app.js`、`web/src/view/layout/setting/components/themeColorPicker.vue`
- 通用页面类与组件：优先复用 `.na-page / .na-panel / .na-filter-bar / .na-kpi-grid / .na-live-pill` 以及 `AppPageHeader / AppStatCard / AppFilterBar / AppEmptyState / AmbientCanvas`

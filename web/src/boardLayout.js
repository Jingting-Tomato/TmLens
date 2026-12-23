// 首页监控大屏卡片的唯一定义与本地持久化逻辑。
// 首页负责按配置渲染，首页抽屉 / 平台管理「自定义看板」负责修改配置，共用同一份定义与 localStorage key。

// 每张卡片一个 id，配置按 id 存 localStorage。新增卡片时 loadLayout 会自动补默认值。
// span 是 24 栅格下的默认权重；line 表示「第几行」，同 line 的卡片共用一行并按权重铺满整行
// （关掉某张时同行其它卡自动变大，不会让下一行的卡顶到这一行来）。
export const CARD_DEFS = [
  // 第 1 行：关键指标（物块）——本机监控放最左侧
  { id: 'kpi-device', title: '当前设备状态', span: 6, line: 1, kind: 'kpi' },
  { id: 'kpi-hosts', title: '主机监控', span: 6, line: 1, kind: 'kpi' },
  { id: 'kpi-throughput', title: '日志吞吐', span: 6, line: 1, kind: 'kpi' },
  { id: 'kpi-events', title: '事件中心', span: 6, line: 1, kind: 'kpi' },
  { id: 'kpi-security', title: '安全中心', span: 6, line: 1, kind: 'kpi' },
  // 第 2 行：趋势与汇总（全部跟随顶部时间范围）
  { id: 'chart-timeline', title: '日志量趋势', span: 6, line: 2, kind: 'chart', chartTypes: ['line', 'bar', 'area'] },
  // 日志类型汇总默认竖向柱状
  { id: 'chart-category', title: '日志类型汇总', span: 6, line: 2, kind: 'chart', chartTypes: ['bar', 'bar-h', 'pie', 'rose'] },
  // 事件数量趋势默认收起：第二行保留「日志量趋势 + 日志类型汇总」两张，
  // 各占半行等比放大；需要看事件走势时在自定义看板里打开即可。
  { id: 'chart-events', title: '事件数量趋势', span: 6, line: 2, kind: 'chart', chartTypes: ['line', 'bar', 'area'], hiddenByDefault: true },
  // 安全风险趋势默认收起：没有安全告警时整块空着，需要时在自定义看板里打开（打开后与其它趋势图并排）。
  { id: 'chart-security', title: '安全风险趋势', span: 6, line: 2, kind: 'chart', chartTypes: ['line', 'bar', 'area'], hiddenByDefault: true },
  // 第 3 行：TOP5 排行
  { id: 'top-assets', title: '日志资产 TOP5', span: 6, line: 3, kind: 'panel' },
  { id: 'top-events', title: '日志归类 TOP5', span: 6, line: 3, kind: 'panel' },
  { id: 'top-levels', title: '日志等级 TOP5', span: 6, line: 3, kind: 'panel' },
  { id: 'top-seclevels', title: '安全等级 TOP5', span: 6, line: 3, kind: 'panel' },
  // 第 4 行：运维明细默认全部收起——接入健康/主机水位在首页和投屏都不生效，
  // 告警/来源/最新事件也用不上。需要时在「自定义看板」里单独打开。
  { id: 'panel-ingest', title: '数据接入健康', span: 8, line: 4, kind: 'panel', hiddenByDefault: true },
  { id: 'panel-hosts', title: '异常主机水位', span: 16, line: 4, kind: 'panel', hiddenByDefault: true },
  { id: 'panel-alerts', title: '实时告警', span: 12, line: 5, kind: 'panel', hiddenByDefault: true },
  { id: 'panel-sources', title: '高频来源地址', span: 12, line: 5, kind: 'panel', hiddenByDefault: true },
  { id: 'panel-events', title: '最新事件', span: 24, line: 6, kind: 'panel', hiddenByDefault: true },
  // 以下默认收起，按需在自定义看板里开启
  { id: 'chart-risk', title: '风险等级分布', span: 8, line: 2, kind: 'chart', chartTypes: ['bar-h', 'pie', 'rose'], hiddenByDefault: true },
  { id: 'chart-severity', title: '日志级别分布', span: 8, line: 2, kind: 'chart', chartTypes: ['pie', 'rose', 'bar'], hiddenByDefault: true },
  { id: 'chart-alerts', title: '告警趋势（全部）', span: 8, line: 2, kind: 'chart', chartTypes: ['line', 'bar', 'area'], hiddenByDefault: true },
  { id: 'panel-storage', title: '存储水位', span: 8, line: 7, kind: 'panel', hiddenByDefault: true },
  { id: 'panel-license', title: '授权状态', span: 8, line: 7, kind: 'panel', hiddenByDefault: true },
  { id: 'panel-top-events', title: '高频事件 Top 8', span: 24, line: 8, kind: 'panel', hiddenByDefault: true }
]
export const DEF_BY_ID = Object.fromEntries(CARD_DEFS.map((c) => [c.id, c]))
export const LS_KEY = 'll.overview.layout.v14'
// 老版本本地布局迁移：保留顺序/宽度/图表类型，按新默认收起用不上的明细卡，
// 保证首页和投屏都正好一屏。需要哪张卡再到「自定义看板」打开。
const LEGACY_KEYS = ['ll.overview.layout.v13', 'll.overview.layout.v12', 'll.overview.layout.v11', 'll.overview.layout.v10']
const ONE_SCREEN_OFF = {
  'chart-events': false, 'panel-ingest': false, 'panel-hosts': false,
  'panel-alerts': false, 'panel-sources': false, 'panel-events': false
}
// 时间范围（24 小时 / 7 天 / 30 天）单独存，不跟着看板布局重置。
export const RANGE_KEY = 'll.overview.range'
export const RANGE_OPTIONS = [
  { label: '24 小时', value: '24h', sec: 24 * 3600 },
  { label: '7 天', value: '7d', sec: 7 * 24 * 3600 },
  { label: '30 天', value: '30d', sec: 30 * 24 * 3600 }
]
// 按窗口跨度给一个中文说法，自定义 from/to 也能落到最近的一档。
export function rangeLabel(sec) {
  const s = Number(sec) || 0
  if (s <= 26 * 3600) return '近 24 小时'
  if (s <= 8 * 24 * 3600) return '近 7 天'
  if (s <= 32 * 24 * 3600) return '近 30 天'
  return `近 ${Math.round(s / 86400)} 天`
}
export function loadRange() {
  try {
    const v = localStorage.getItem(RANGE_KEY)
    if (RANGE_OPTIONS.some((o) => o.value === v)) return v
  } catch { /* 存储不可用时用默认 */ }
  return '24h'
}
export function saveRange(v) {
  try { localStorage.setItem(RANGE_KEY, v) } catch { /* 忽略 */ }
}
export const WIDTH_OPTIONS = [
  { value: 6, label: '1/4 宽' }, { value: 8, label: '1/3 宽' },
  { value: 12, label: '1/2 宽' }, { value: 16, label: '2/3 宽' },
  { value: 24, label: '整行' }
]
export const TYPE_LABEL = {
  line: '折线', bar: '柱状', area: '面积',
  pie: '环形', rose: '玫瑰', 'bar-h': '横向柱状'
}

export function defaultLayout() {
  const visible = {}
  const order = []
  const chartTypes = {}
  const widths = {}
  CARD_DEFS.forEach((c) => {
    visible[c.id] = !c.hiddenByDefault
    order.push(c.id)
    widths[c.id] = c.span
    if (c.chartTypes) chartTypes[c.id] = c.chartTypes[0]
  })
  return { visible, order, chartTypes, widths }
}

export function loadLayout() {
  const def = defaultLayout()
  let saved = null
  let migrated = false
  try { saved = JSON.parse(localStorage.getItem(LS_KEY) || 'null') } catch { /* 忽略损坏配置 */ }
  if (!saved || typeof saved !== 'object') {
    // 老版本布局迁移：保留顺序/宽度/图表类型，只把新默认收起的卡片关掉。
    for (const key of LEGACY_KEYS) {
      let old = null
      try { old = JSON.parse(localStorage.getItem(key) || 'null') } catch { /* 忽略 */ }
      if (old && typeof old === 'object') {
        saved = { ...old, visible: { ...(old.visible || {}), ...ONE_SCREEN_OFF } }
        migrated = true
        break
      }
    }
  }
  if (!saved || typeof saved !== 'object') return def
  const known = (saved.order || []).filter((id) => DEF_BY_ID[id])
  // 迁移时把本机监控提到第一行最左；之后用户仍可在自定义看板里自己调顺序。
  const order = migrated ? ['kpi-device', ...known.filter((id) => id !== 'kpi-device')] : [...known]
  CARD_DEFS.forEach((c) => { if (!order.includes(c.id)) order.push(c.id) })
  const visible = { ...def.visible }
  Object.entries(saved.visible || {}).forEach(([k, v]) => {
    if (DEF_BY_ID[k]) visible[k] = v !== false
  })
  const chartTypes = { ...def.chartTypes }
  Object.entries(saved.chartTypes || {}).forEach(([k, v]) => {
    if (DEF_BY_ID[k]?.chartTypes?.includes(v)) chartTypes[k] = v
  })
  // 迁移旧布局时把「日志类型汇总」从横向柱状切到默认的竖向柱状。
  if (migrated && chartTypes['chart-category'] === 'bar-h') chartTypes['chart-category'] = 'bar'
  const widths = { ...def.widths }
  Object.entries(saved.widths || {}).forEach(([k, v]) => {
    if (DEF_BY_ID[k] && WIDTH_OPTIONS.some((o) => o.value === v)) widths[k] = v
  })
  return { visible, order, chartTypes, widths }
}

export function saveLayout(v) {
  try { localStorage.setItem(LS_KEY, JSON.stringify(v)) } catch { /* 存储不可用时仅本次生效 */ }
}

// 按看板行（line）分组，行内按默认权重铺满整行：
// 24 栅格里一行原本 3 张各 6 宽 → 铺成各 8 宽（三连）；关掉一张也不会让下一行的卡顶上来。
// cols 为 12（窄屏）时沿用原始宽度流式排列，避免一张图被压到 1/3 屏宽看不清。
export function layoutRows(cards, cols) {
  if (cols < 24) return cards.map((c) => ({ ...c, span: Math.min(c.span, cols) }))
  const groups = new Map()
  cards.forEach((c) => {
    const line = DEF_BY_ID[c.id]?.line || 99
    if (!groups.has(line)) groups.set(line, [])
    groups.get(line).push(c)
  })
  const out = []
  groups.forEach((list) => {
    const total = list.reduce((s, c) => s + (Number(c.span) || 6), 0) || 1
    let left = cols
    list.forEach((c, i) => {
      const raw = Math.max(3, Math.round(cols * (Number(c.span) || 6) / total))
      const w = i === list.length - 1 ? Math.max(3, left) : raw
      left -= w
      out.push({ ...c, span: w })
    })
  })
  return out
}

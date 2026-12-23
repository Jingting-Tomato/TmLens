import React, { useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { Card, Table, Tag, Space, Input, Select, Button, Modal, Typography, Empty, App as AntApp, Tooltip, Dropdown, DatePicker, Popover, Switch, AutoComplete, Popconfirm } from 'antd'
import { SearchOutlined, ReloadOutlined, DownloadOutlined, CopyOutlined, CheckOutlined, CloseOutlined, EditOutlined, PlusOutlined, DownOutlined, UpOutlined, ClockCircleOutlined, QuestionCircleOutlined, CalendarOutlined, LineChartOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { api, fmtTime, fmtTimeMs, copyText as copyToClipboard, severityLabel, CATEGORY_LABEL, CATEGORY_TAG, TAG_LABEL, TAG_TAG, fieldLabel, eventLabel, logRecord, rawHasLevel, logLevelOf, secLevelOf, logLevelLabel, secLevelLabel, LOG_LEVEL_LABEL, SEC_LEVEL_LABEL, LOG_LEVEL_HEX, SEC_LEVEL_HEX, logToRiskSpan, logToRisk, isFallbackLog, logCategoryLabel, logCategoryTag, logEventLabel } from '../api'
import { DualLevelHelp } from '../components/LevelHelp'
import { useColumnPrefs, ResizableTitle } from '../components/ColumnTools'
import { useCatalog } from '../components/AssetIdentity'
import MetricSnapshot from '../components/MetricSnapshot'
import LevelOverrideModal from '../components/LevelOverrideModal'
import { RuleInfoModal } from '../components/RuleInfo'
import { RuleWorkbenchModal } from '../components/ParseMatchWorkbench'

const { Text } = Typography

// 时间快捷区间：照经典日期面板的样式，左侧竖排快捷项 + 右侧双月日历 + 时间选择，默认「最近 15 分钟」
const DAY = 1440
const TIME_PRESETS = [
  { label: '最近 15 分钟', get: (now) => [now.subtract(15, 'minute'), now] },
  { label: '最近 60 分钟', get: (now) => [now.subtract(60, 'minute'), now] },
  { label: '最近 24 小时', get: (now) => [now.subtract(24, 'hour'), now] },
  { label: '最近 7 天', get: (now) => [now.subtract(7, 'day'), now] },
  { label: '最近 30 天', get: (now) => [now.subtract(30, 'day'), now] },
  { label: '今日', get: (now) => [now.startOf('day'), now] },
  { label: '本周', get: (now) => [now.startOf('week'), now] },
  { label: '本月', get: (now) => [now.startOf('month'), now] }
]
// 把URL里的 from/to 解析成具体 [from,to]；相对值(15m/1h/24h/168h)换算为绝对时间
const resolveRange = (from, to) => {
  const now = dayjs()
  if (/^\d+$/.test(from) && /^\d+$/.test(to)) return [dayjs.unix(Number(from)), dayjs.unix(Number(to))]
  const m = String(from).match(/^(\d+)(m|h|d)$/)
  if (m) {
    const unit = { m: 'minute', h: 'hour', d: 'day' }[m[2]]
    return [now.subtract(Number(m[1]), unit), now]
  }
  return [now.subtract(15, 'minute'), now]
}
// 相对时长 → 快捷项名称（按钮上显示「最近 15 分钟」这类文案，不直接摊开一串日期）
const QUICK_LABEL_BY_MIN = {
  15: '最近 15 分钟', 60: '最近 60 分钟', [DAY]: '最近 24 小时',
  [7 * DAY]: '最近 7 天', [30 * DAY]: '最近 30 天'
}
const quickLabelOf = (from, to) => {
  if (to) return ''
  const m = String(from).match(/^(\d+)(m|h|d)$/)
  if (!m) return ''
  const mins = Number(m[1]) * { m: 1, h: 60, d: DAY }[m[2]]
  return QUICK_LABEL_BY_MIN[mins] || ''
}
// 选完范围反推它属于哪个快捷项（时间有几十秒误差也算命中），否则就是自定义范围
const matchPresetLabel = ([f, t]) => {
  const now = dayjs()
  for (const p of TIME_PRESETS) {
    const [a, b] = p.get(now)
    if (Math.abs(a.diff(f, 'second')) <= 120 && Math.abs(b.diff(t, 'second')) <= 120) return p.label
  }
  return '自定义范围'
}
const CATS = ['security', 'system', 'app', 'network', 'database', 'metric', 'audit', 'unknown']
// 日志类型：额外补一项「原始日志」——兜底解析（未命中任何规则）的日志在列表里就显示成这个类型，
// 筛选值用内部哨兵 __raw__，查询时改成后端 fallback=1，与 category 互斥。
const CAT_OPTS = [
  { label: '原始日志', value: '__raw__' },
  ...CATS.map((c) => ({ label: CATEGORY_LABEL[c], value: c }))
]
// 接入方式直接用原始标识，不再套中文翻译：值就是日志 source 字段的前缀
const INGEST = [
  { label: '全部接入方式', value: '' },
  { label: 'syslog', value: 'syslog' },
  { label: 'file', value: 'file' },
  { label: 'journald', value: 'journald' },
  { label: 'winevent', value: 'winevent' },
  { label: 'kafka', value: 'kafka' },
  { label: 'agent:metrics', value: 'agent:metrics' }
]
// 等级筛选：全站统一用 Log-Level 0-7，选中即「只看这一级」。
// 界面只认 0-7；查询时由 logToRiskSpan 折成后端 risk 区间，两套口径在边界隔离。
// 安全等级 0-4 同样由日志等级推导，选中即按 Sec-Level 过滤（只看开了安全等级开关的日志）。
const LEVEL_OPTS = [
  { value: '', label: '全部等级' },
  ...LOG_LEVEL_LABEL.map((name, n) => ({ value: String(n), label: `Log-Level ${n} ${name}` }))
]
const SEC_OPTS = [
  { value: '', label: '全部安全等级' },
  ...SEC_LEVEL_LABEL.map((name, n) => ({ value: String(n), label: `Sec-Level ${n} ${name}` }))
]

// 历史日志的摘要还留着「10.0.0.201:49278」这种写法，看不出哪段是端口；
// 后端新写入的摘要已改成「源地址 …，源端口 …」。列表（不带 fields）和详情共用
// 这一份补正，免得同一页里两处文案不一致；新摘要里没有 IP:port 片段，原样返回。
// 只认「独立片段」——IP 前后必须是行首/行尾或标点、空白，
// 这样 nginx 摘要里的 http://10.0.0.28:8088 不会被误写成来源地址。
const IPC_RE = /(^|[，,；;（(：:\s])((?:\d{1,3}\.){3}\d{1,3}):(\d{2,5})(?=[，,；;。）)\s]|$)/g

// 摘要里一律写「标签 值」（用户 jingting、源地址 10.0.0.201），不加中文冒号：
// 整句本来就用逗号串成正文，再套「标签：值」会变成键值堆砌，读起来像表单导出。
// 这条正则只收拾「这一版之前写进库里的冒号摘要」和外部导入的老文案，抹成空格。
// 只认下面这些标签，避免把「会话已关闭」之类的句子改坏。
const LABEL_COLON_RE = /(源地址|源端口|目的地址|目的端口|进程号|进程|用户|会话|状态码|方法|路径|结束时间|开始时间|耗时|等级|命中策略|来源|接口|模块|PID)：/g

// 更早入库的会话日志，摘要里没有 NAT 那句话（旧解析器只在真转换时才写）。
// 字段里既然有 NAT 后的地址，就现算一句补在末尾：转换过的写明前后对照，
// 没转换的说明「一致」，避免把 NatSrc = SrcIP 误读成转换结果。
// 新摘要已带 NAT 说明，这里直接跳过，同一句不会重复两次。
function natSuffix(f) {
  if (!f) return ''
  const g = (k) => (f[k] === null || f[k] === undefined ? '' : String(f[k]))
  const natSrcIP = g('nat_src_ip'), natDstIP = g('nat_dst_ip')
  if (!natSrcIP && !natDstIP) return ''
  const srcChanged = natSrcIP !== '' && (natSrcIP !== g('src_ip') || g('nat_src_port') !== g('src_port'))
  const dstChanged = natDstIP !== '' && (natDstIP !== g('dst_ip') || g('nat_dst_port') !== g('dst_port'))
  if (!srcChanged && !dstChanged) return 'NAT 前后地址一致（未转换）'
  const side = (label, ip, port, natIP, natPort) => {
    const one = (l, i, p) => `${l} ${i}${p ? `，${l === '源地址' ? '源端口' : '目的端口'} ${p}` : ''}`
    return `NAT 前${one(label, ip, port)} → NAT 后${one(label, natIP, natPort)}`
  }
  const segs = []
  if (srcChanged) segs.push(side('源地址', g('src_ip'), g('src_port'), natSrcIP, g('nat_src_port')))
  if (dstChanged) segs.push(side('目的地址', g('dst_ip'), g('dst_port'), natDstIP, g('nat_dst_port')))
  return segs.join('；')
}

// 摘要正文的补正：补地址标签、把冒号写法抹回空格。列表（不带 fields）、详情字段表
// 和「解析后的日志」共用这一份口径，免得同一页里三处文案不一致。
function labelSpace(text) {
  if (!text) return text
  let s = text
  // 早前入库的服务类摘要写成「服务已启动: xxx.service」——半角冒号夹在中文里像残留，
  // 新生成的已经改用逗号；这里把老行也抹平，同一页里看不出前后两版差别。
  s = s.replace(/^(服务已启动|服务已停止|服务启动失败)[:：]\s*/, '$1，')
  if (s.includes(':')) s = s.replace(IPC_RE, (m, pre, ip, port) => `${pre}源地址 ${ip}，源端口 ${port}`)
  return s.replace(LABEL_COLON_RE, '$1 ')
}

function summaryText(r) {
  // 「编辑解析」里自己写的摘要模板，口径由用户决定，不再补「源地址/源端口」标签，
  // 否则模板里的 1.2.3.4:80 会被二次加工成「源地址 …，源端口 …」。
  const custom = !!(r?.fields && r.fields.summary_custom)
  const text = custom ? (r?.summary || '') : labelSpace(r?.summary || r?.message || '')
  if (!text || custom) return text
  if (/NAT (前|前后)/.test(text)) return text
  const nat = natSuffix(r?.fields)
  return nat ? text.replace(/[。]$/, '') + '，' + nat : text
}

// 列表里的来源统一用原始接入方式标识（file / syslog / journald / winevent / kafka / agent:metrics / api），
// 原始文件路径等完整值仍保留在详情里，不再硬翻成「Windows 事件」这类名字。
function sourceType(v) {
  const s = String(v || '')
  if (!s) return '-'
  if (s.startsWith('agent:metrics')) return 'agent:metrics'
  if (s.startsWith('/')) return 'file'
  if (s.startsWith('file')) return 'file'
  if (s.startsWith('winevent')) return 'winevent'
  if (s.startsWith('journald')) return 'journald'
  if (s.startsWith('kafka')) return 'kafka'
  if (s.startsWith('syslog')) return 'syslog'
  if (s.startsWith('api')) return 'api'
  if (s.startsWith('import')) return 'import'
  return s.split('/')[0].split(':')[0]
}

// URL 上的 level 只认 '' 或 0-7：分享出去的链接被改乱了也不会变成非法筛选。
function normalizeLevel(v) {
  if (v === null || v === undefined || v === '') return ''
  const n = Number(v)
  return Number.isInteger(n) && n >= 0 && n <= 7 ? String(n) : ''
}

export default function Logs() {
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const [hosts, setHosts] = useState([])
  const [rows, setRows] = useState([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(false)
  // 支持从资产管理「查看日志」跳转过来时带 host_id，直接定位到该资产
  const urlFrom = searchParams.get('from') || '15m'
  const urlTo = searchParams.get('to') || ''
  const urlView = searchParams.get('view') || ''
  const [customRange, setCustomRange] = useState(() => resolveRange(urlFrom, urlTo))
  // 当前时间窗口的显示名：快捷项名称或「自定义范围」；选完后一起更新
  const [rangeLabel, setRangeLabel] = useState(() => quickLabelOf(urlFrom, urlTo) || '自定义范围')
  const [timeOpen, setTimeOpen] = useState(false)
  const [timeDraft, setTimeDraft] = useState(() => resolveRange(urlFrom, urlTo))
  const applyTimeRange = (f, t) => {
    if (!f || !t) { message.warning('请选择开始时间和结束时间'); return }
    if (f.isAfter(t)) { message.warning('开始时间不能晚于结束时间'); return }
    setCustomRange([f, t])
    setRangeLabel(matchPresetLabel([f, t]))
    const next = { ...filters, from: String(f.unix()), to: String(t.unix()) }
    setFilters(next)
    setPage(1)
    clearSelection()
    search(1, pageSize, next)
    setTimeOpen(false)
  }
  const [filters, setFilters] = useState(() => {
    const [f, t] = resolveRange(urlFrom, urlTo)
    const urlExclude = searchParams.get('exclude_metric')
    // 常驻开关叫「显示监控日志」，默认关（不显示 Agent 性能采样）。
    // 老链接带 view=metric 时打开；带 exclude_metric=0 时尊重老链接。
    const excludeMetric = urlView === 'metric' ? false
      : (urlExclude !== null
        ? ['1', 'true', 'yes', 'on'].includes(urlExclude.toLowerCase())
        : true)
    return {
      from: String(f.unix()), to: String(t.unix()),
      host_id: searchParams.get('host_id') || '',
      host: searchParams.get('host') || '',
      category: '', severity: '', source: '', q: '', content: '',
      event: searchParams.get('event') || '',
      // 「视角」下拉已去掉，老链接只保留 view=metric 对监控开关的含义。
      unparsed: ['1', 'true', 'yes', 'on'].includes((searchParams.get('unparsed') || '').toLowerCase()),
      excludeMetric,
      level: normalizeLevel(searchParams.get('level')),
      sec_level: normalizeLevel(searchParams.get('sec_level')) && Number(searchParams.get('sec_level')) <= 4 ? searchParams.get('sec_level') : ''
    }
  })
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(50)
  const [detail, setDetail] = useState(null)
  const [selectedMap, setSelectedMap] = useState({}) // 表格多选：缓存选中行对象，跨页保留
  const [selectingAll, setSelectingAll] = useState(false) // 全选所有匹配时的拉取进度
  const [copied, setCopied] = useState(false)
  const [copiedSummary, setCopiedSummary] = useState(false)
  const [attrEdit, setAttrEdit] = useState(null) // 行内修改日志属性：{ key, value }
  const [attrSaving, setAttrSaving] = useState(false)
  const [levelModal, setLevelModal] = useState(false) // 自定义日志等级弹窗
  const [ruleModal, setRuleModal] = useState(false) // 命中规则的详情 / 自定义解析
  // 解析失败时「给这条日志建规则」：只带 sample（这条日志原文），打开编辑弹窗就填好样例
  const [newRule, setNewRule] = useState(null)
  const [newRuleBusy, setNewRuleBusy] = useState(false)
  const [sources, setSources] = useState([])
  // 事件归类候选项：按近 30 天触发次数从多到少排，同时允许直接输入任意值。
  // 每一项保留 count，下拉里直接写出「出现 N 次」，一眼看出哪个是高频事件。
  const [eventOptions, setEventOptions] = useState([])
  // 从日志详情新建规则时，也要能选到规则库和资产标识库里已有的厂商/设备/型号。
  const catalog = useCatalog()
  const [parserRules, setParserRules] = useState([])
  const ruleCatalog = useMemo(() => {
    const items = catalog.items || []
    const uniq = (xs) => [...new Set(xs.filter((x) => x !== null && x !== undefined && String(x).trim() !== ''))]
      .map((x) => String(x).trim())
      .sort((a, b) => a.localeCompare(b, 'zh-CN'))
    return {
      // 厂商：标识库的 vendor + 型号条目上挂的 vendor + 规则库里已有的 vendor
      vendors: uniq([
        ...items.filter((x) => x.kind === 'vendor').map((x) => x.name),
        ...items.filter((x) => x.kind === 'model').map((x) => x.vendor),
        ...parserRules.map((r) => r.vendor)
      ]),
      devices: uniq([
        ...items.filter((x) => x.kind === 'device_type' || x.kind === 'device_node').map((x) => x.name),
        ...parserRules.map((r) => r.device)
      ]),
      models: uniq([
        ...items.filter((x) => x.kind === 'model').map((x) => x.name),
        ...parserRules.map((r) => r.model)
      ])
    }
  }, [catalog.items, parserRules])
  // 事件归类候选：API 已按触发次数降序返回，这里不重排；规则库里配了但暂时没日志的
  // 事件补在后面，既能选也能直接输入。下拉同时显示中文名、出现次数和原始 key。
  const eventOptionList = useMemo(() => {
    const seen = new Set()
    const out = []
    const add = (ev, count) => {
      const value = String(ev || '').trim()
      if (!value || seen.has(value)) return
      seen.add(value)
      const label = eventLabel(value)
      out.push({
        value,
        count,
        searchText: `${value} ${label}`.toLowerCase(),
        label: (
          <span className="ll-ev-option">
            <span className="t">{label}</span>
            {count > 0 && <span className="n">{count} 次</span>}
            {label !== value && <code>{value}</code>}
          </span>
        )
      })
    }
    eventOptions.forEach((e) => add(e.event, e.count || 0))
    parserRules.forEach((r) => add(r.event, 0))
    return out
  }, [eventOptions, parserRules])
  // 查询条件默认只露一行，其余收在「更多条件」里；带进来的高级条件自动展开，
  // 否则用户会看到结果被过滤却找不到过滤在哪。
  const [moreOpen, setMoreOpen] = useState(() => !!(
    searchParams.get('category') || searchParams.get('level') || searchParams.get('event') ||
    searchParams.get('source') || searchParams.get('content') || searchParams.get('unparsed')
  ))
  const { message } = AntApp.useApp()

  // 解析规则由后端写入 fields：parser 是规则 key，parser_rule 是规则库显示名。
  const ruleKey = String(detail?.fields?.parser || detail?.fields?.parser_key || '')
  const ruleName = String(detail?.fields?.parser_rule || ruleKey || '')
  // 解析失败：后端只把「结构化 / 关键词兜底」写进 parser=fallback，说明正文没被任何规则认出。
  // 这类日志的事件归类、摘要都只能靠原文，所以要显式标出来，别让它混在已解析的日志里。
  const parseFailed = !!detail && ruleKey === 'fallback'
  // 性能采样没有「正文」，也不走解析规则：把它当普通日志渲染，
  // 只会得到一块重复的摘要、一串 key: value 和一个空的原始日志框。
  const isMetric = detail?.category === 'metric'
  // 两级：日志等级必有；安全等级在规则打开开关、且日志属于安全类时才非 null。
  const ll = logLevelOf(detail)
  const sl = secLevelOf(detail)
  // 设备类型同样按 host_id 从资产台账回填（设备类型 · 设备子项），
  // 台账没登记时整枚标签不出现，不占位也不显示「未分类」这种假值。
  const devLabel = [detail?.device_type, detail?.device_node].filter(Boolean).join(' · ')

  // 标准化后的完整日志 JSON（解析结果），供详情里展示与复制。
  // 结构由 logRecord 统一给出：时间用带时区的 ISO，资产带 IP，导出走同一份定义。
  const detailJson = useMemo(() => {
    if (!detail) return ''
    return JSON.stringify(logRecord(detail), null, 2)
  }, [detail])

  // 完整的日志详情：把「标准字段」（logRecord 顶层）和「解析字段」（fields）合成一张表，
  // 一处看全整条日志，不再左右分栏、也不再拆成「日志详情 / 结构化字段」两块。
  // log_id 单独放弹窗页脚（用户要求「编号放下边、不要在详情里重复」），这里不重复。
  const allDetailFields = useMemo(() => {
    if (!detail) return []
    const fmt = (v) => v === null || v === undefined ? '' :
      (typeof v === 'object' ? JSON.stringify(v) : String(v))
    // 标准字段优先，保持入库顺序
    const out = Object.entries(logRecord(detail))
      // sec_on 是内部开关标记，详情里已用「安全等级」标签表达，不再当普通字段重复显示；
      // 设备类型/子项来自台账，没登记就整行不出现，别留个空值占位。
      // event_original / log_level_override / risk_override / risk_original / classify_rule_id
      // 是覆盖规则用的内部溯源键，详情字段表不展示，避免看起来像日志原始字段。
      .filter(([k, v]) => k !== 'fields' && k !== 'raw' && k !== 'log_id' && k !== 'field_map'
        && k !== 'sec_on' && k !== 'summary_custom' && k !== 'facility'
        && k !== 'event_original' && k !== 'log_level_override' && k !== 'risk_override'
        && k !== 'risk_original' && k !== 'classify_rule_id')
      .filter(([k, v]) => !((k === 'device_type' || k === 'device_node') && !v))
      // 摘要没写进库时，「解析后的日志」会用正文兜底；字段表必须显示同一句话，
      // 否则上面有结论、下面却写「解析结果（空）」，看着像解析失败。
      // 日志类型/事件归类展示为中文名（system → 系统日志），与列表/顶部标签口径一致；编辑时仍回填英文 key。
      .map(([k, v]) => [k, k === 'summary' ? summaryText(detail) : (k === 'category' ? logCategoryLabel(detail) : (k === 'event' ? logEventLabel(detail) : fmt(v)))])
    // 解析字段补充标准字段里没有的 key（同名不重复）
    const seen = new Set(out.map(([k]) => k))
    for (const [k, v] of Object.entries(detail.fields || {})) {
      // sec_on 是内部开关键，已在信息条用「安全等级」标签表达，字段表不再重复；
      // 覆盖规则内部溯源键同样不在字段表里出现。
      if (k === 'field_map' || k === 'sec_on' || k === 'summary_custom' || k === 'facility'
        || k === 'event_original' || k === 'log_level_override' || k === 'risk_override'
        || k === 'risk_original' || k === 'classify_rule_id' || seen.has(k)) continue
      seen.add(k)
      out.push([k, Array.isArray(v) ? v.join(', ') : fmt(v)])
    }
    // 更早入库的会话日志没有 nat 这一项（旧解析器只在真转换时写），
    // 但 NAT 前后字段在，就补一行「地址转换」，和解析后的日志说法保持一致。
    if (!seen.has('nat')) {
      const nat = natSuffix(detail.fields)
      if (nat) out.push(['nat', nat])
    }
    // 正文/结论类长字段和键值字段混排会把整行撑高、邻列留一大片空白：
    // 这类字段固定放到字段表末尾（结论 → 地址转换 → 原文），渲染时独占整行。
    const tailKeys = ['summary', 'nat', 'message']
    const tail = tailKeys.map((k) => out.find(([x]) => x === k)).filter(Boolean)
    return [...out.filter(([k]) => !tailKeys.includes(k)), ...tail]
  }, [detail])

  // 字段映射溯源：标准字段 → 原始捕获组 / JSON key。详情里只显示一行映射说明，
  // 不把内部 field_map 当普通字段塞进字段表，避免和标准化 JSON 重复。
  const fieldMapPairs = useMemo(() => {
    const m = detail?.fields?.field_map || detail?.field_map || {}
    return Object.entries(m).map(([target, raw]) => `${raw} → ${target}`)
  }, [detail])

  // 解析后的日志：一整段可读的话 = 时间 + 解析结论 + 关键字段。
  // 只放日志正文信息（时间/用户/会话/动作/进程…），不加「资产…经…上报、归类为、
  // 命中规则、日志等级」这类元信息套话——那些在字段表和 JSON 里都有，重复且像 AI 凑字。
  const parsedLogText = useMemo(() => {
    if (!detail) return ''
    const f = detail.fields || {}
    const seg = []

    // ① 时间：和列表/顶部信息条一致的人读格式（不带毫秒）
    if (detail.ts) seg.push(fmtTime(detail.ts))

    // ② 解析结论：规则归一化出的一句话（正文核心）；历史行经 summaryText 补上地址说明
    const core = summaryText(detail).replace(/[。；]$/, '').trim()
    if (core) seg.push(core)

    // ③ 关键字段：正文里的用户/会话/动作等，跳过已在结论里出现过的值，避免重复。
    // action 是判定用的内部口径（accepted / failed / access），结论里已经说清楚了，
    // 再补一句「动作 accepted」是把机器口径当正文，读起来像凑字。
    const KEYS = ['user', 'username', 'session', 'session_id', 'src_ip', 'dst_ip',
      'status', 'service', 'task', 'command', 'cmd', 'proc', 'pid',
      'port', 'file', 'url', 'result', 'group', 'reason', 'duration']
    const extras = []
    for (const k of KEYS) {
      const v = f[k]
      if (v === null || v === undefined || v === '') continue
      const s = Array.isArray(v) ? v.join('、') : String(v)
      // 结论里已经写了这个值（如「用户 root」）就不再重复列
      if (core && core.includes(s)) continue
      extras.push(fieldLabel(k) + ' ' + s)
      if (extras.length >= 10) break
    }
    if (extras.length) seg.push(extras.join('，'))

    return seg.length ? seg.join('，') + '。' : (detail.raw || '（无内容）')
  }, [detail])

  // 走 HTTP 内网访问时 navigator.clipboard 不可用（非安全上下文），
  // 退回到 textarea + execCommand，保证「复制」按钮在哪都能用。
  const copyText = async (text) => {
    if (navigator.clipboard && window.isSecureContext) {
      try { await navigator.clipboard.writeText(text); return true } catch { /* 继续降级 */ }
    }
    try {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.setAttribute('readonly', '')
      ta.style.cssText = 'position:fixed;top:-1000px;left:-9999px;opacity:0'
      document.body.appendChild(ta)
      ta.select()
      ta.setSelectionRange(0, text.length)
      const ok = document.execCommand('copy')
      document.body.removeChild(ta)
      return ok
    } catch { return false }
  }

  const copySummary = async () => {
    if (await copyText(parsedLogText)) {
      setCopiedSummary(true)
      setTimeout(() => setCopiedSummary(false), 1500)
    } else {
      message.error('复制失败，请手动选择复制')
    }
  }

  const copyJson = async () => {
    if (await copyText(detailJson)) {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } else {
      message.error('复制失败，请手动选择复制')
    }
  }

  // 标准化 JSON 区块：紧跟在完整字段表之后，独占整行；性能采样没有字段列表时直接用它。
  // 两处共用同一份，避免复制按钮两套实现。
  const jsonSection = (
    <div className="ll-lgd-sec">
      <div className="ll-lgd-h">
        <span className="t">标准化 JSON</span>
        <Tooltip title="复制 JSON">
          <Button size="small" type="text"
            icon={copied ? <CheckOutlined style={{ color: '#16a34a' }} /> : <CopyOutlined />}
            onClick={copyJson}>{copied ? '已复制' : '复制'}</Button>
        </Tooltip>
      </div>
      <pre className="ll-code ll-lgd-json">{detailJson}</pre>
    </div>
  )

  // 可调整的日志属性（日志原文与解析字段不动）：只允许改类型/事件归类/等级/用途标签，
  // 保存为一条按「当前资产 IP + 作用域」的查询覆盖规则，历史与后续日志一起生效。
  const ATTR_EDIT_KEYS = ['category', 'event', 'log_level', 'tags']
  const attrScope = useMemo(() => {
    if (!detail) return null
    const origEvent = detail.fields?.event_original || detail.event || ''
    const parserKey = detail.fields?.parser || ''
    const scope = origEvent ? 'event' : (parserKey && parserKey !== 'fallback' ? 'parser' : 'host')
    return {
      origEvent, parserKey, scope,
      matchKey: scope === 'event' ? origEvent : (scope === 'parser' ? parserKey : ''),
      hostIP: detail.host_ip || ''
    }
  }, [detail])
  const attrScopeText = useMemo(() => {
    if (!attrScope) return ''
    if (attrScope.scope === 'event') return `「${eventLabel(attrScope.origEvent) || attrScope.origEvent}」这类日志`
    if (attrScope.scope === 'parser') return `命中解析规则 ${attrScope.parserKey} 的日志`
    return '全部日志'
  }, [attrScope])
  const eventEditOpts = useMemo(() => {
    const seen = new Set()
    const out = []
    const add = (ev) => {
      const v = String(ev || '').trim()
      if (!v || seen.has(v)) return
      seen.add(v)
      const cn = eventLabel(v)
      out.push({ value: v, label: cn && cn !== v ? `${cn} · ${v}` : v })
    }
    add(detail?.fields?.event_original)
    add(detail?.event)
    ;(eventOptions || []).forEach((e) => add(e && e.event ? e.event : e))
    return out
  }, [eventOptions, detail])
  const tagEditOpts = useMemo(() => {
    const out = Object.entries(TAG_LABEL).map(([value, label]) => ({ value, label }))
    const known = new Set(out.map((o) => o.value))
    String(detail?.fields?.tags || '').split(',').map((s) => s.trim()).filter(Boolean)
      .forEach((t) => { if (!known.has(t)) { known.add(t); out.push({ value: t, label: TAG_LABEL[t] || t }) } })
    return out
  }, [detail])

  const startAttrEdit = (key) => {
    if (!detail) return
    let value = ''
    if (key === 'category') value = detail.category || ''
    else if (key === 'event') value = detail.event || ''
    else if (key === 'log_level') value = logLevelOf(detail)
    else if (key === 'tags') {
      value = String(detail.fields?.tags || '').split(',').map((s) => s.trim()).filter(Boolean)
    }
    setAttrEdit({ key, value })
  }

  const saveAttrEdit = async () => {
    if (!detail || !attrEdit || !attrScope) return
    const { hostIP, scope, matchKey, origEvent } = attrScope
    if (!hostIP) { message.warning('这条日志没有关联资产 IP，无法按 IP 调整'); return }
    const cur = {
      category: detail.category || '',
      event: detail.event || '',
      log_level: logLevelOf(detail),
      tags: String(detail.fields?.tags || '').split(',').map((s) => s.trim()).filter(Boolean)
    }
    const next = { ...cur, [attrEdit.key]: attrEdit.value }
    const eventVal = String(next.event || '').trim()
    if (!next.category) { message.warning('请选择日志类型'); return }
    if (!eventVal) { message.warning('请填写事件归类（事件名）'); return }
    setAttrSaving(true)
    try {
      await api('/logs/attr-override', {
        method: 'POST',
        body: {
          host_ip: hostIP,
          scope,
          match_key: matchKey,
          category: next.category,
          event: eventVal,
          log_level: Number(next.log_level),
          tags: next.tags || [],
          note: ''
        }
      })
      message.success(`已保存：仅对 ${hostIP} 生效，历史与后续日志一起更新`)
      setAttrEdit(null)
      const level = Number(next.log_level)
      setDetail((d) => {
        if (!d) return d
        return {
          ...d,
          category: next.category,
          event: eventVal,
          risk: logToRisk(level),
          fields: {
            ...(d.fields || {}),
            tags: (next.tags || []).join(','),
            risk_override: true,
            log_level_override: level,
            event_original: origEvent
          }
        }
      })
      search(page, pageSize)
    } catch (e) {
      message.error(e.message)
    } finally {
      setAttrSaving(false)
    }
  }

  useEffect(() => {
    // scope=all：日志页要能选全部资产。默认的 /hosts 只给开了「主机监控」的机器，
    // 只发 syslog 的防火墙/交换机（没装 Agent、没开监控）会被筛掉，下拉就只剩一两台。
    api('/hosts?scope=all').then((d) => setHosts(d.items || [])).catch(() => {})
    // 事件候选按触发次数优先展示；筛选本身是包含匹配，输入任意关键字也能查。
    api('/logs/events', { params: { from: '720h', limit: 60 } })
      .then((d) => setEventOptions((d.items || []).filter((e) => e && e.event)))
      .catch(() => {})
    api('/parsers').then((d) => setParserRules(d.items || [])).catch(() => {})
  }, [])

  // 列表查询条件：搜索、分页、导出、全选都走同一份，避免筛选条件漏项导致「全选结果不一致」。
  const logParams = (fs, limit, offset) => ({
    from: fs.from, to: fs.to || undefined, host_id: fs.host_id, host: fs.host || undefined,
    category: fs.category === '__raw__' ? '' : fs.category,
    severity: fs.severity, source: fs.source, q: fs.q,
    // 内容过滤和关键词分开：关键词走全文 + JSON 字段，内容只扫正文三列
    event: fs.event || undefined, content: fs.content || undefined,
    // 「未解析」= 没命中任何解析规则；性能采样本来就不解析，后端单独排除。
    unparsed: fs.unparsed ? 1 : undefined,
    // 常驻开关「显示监控日志」关着时排除 Agent 性能采样，只影响查询
    exclude_metric: fs.excludeMetric ? 1 : undefined,
    // 界面按 Log-Level 0-7 选；折成后端 risk 区间（L0 对应 risk 0-1）
    risk_min: fs.level === '' ? undefined : logToRiskSpan(Number(fs.level))[0],
    risk_max: fs.level === '' ? undefined : logToRiskSpan(Number(fs.level))[1],
    // 安全等级 0-4 直接交给后端按 Sec-Level 推导区间（只看开了安全等级开关的日志）
    sec_level: fs.sec_level === '' || fs.sec_level === undefined ? undefined : Number(fs.sec_level),
    // 日志类型选「原始日志」时改查 fallback=1，不再带 category
    fallback: fs.category === '__raw__' ? 1 : undefined,
    limit, offset
  })

  const search = async (p = page, size = pageSize, fs = filters) => {
    setLoading(true)
    try {
      const data = await api('/logs', { params: logParams(fs, size, (p - 1) * size) })
      setRows(data.items || [])
      setTotal(data.total || 0)
    } catch (e) {
      message.error(e.message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => { search(1) }, [])
  useEffect(() => { search(page, pageSize) }, [page, pageSize])

  const set = (k, v) => setFilters((f) => ({ ...f, [k]: v }))

  // 打开时间面板时把当前窗口带入草稿，取消不改动筛选条件
  const openTimePop = (o) => {
    if (o) setTimeDraft(customRange)
    setTimeOpen(o)
  }

  // 资产名不再做成链接：列表里频繁点行看详情，链接容易误触跳到资产管理。
  // 需要看资产信息请从左侧「资产管理」进入。

  const reset = () => {
    const [f, t] = resolveRange('15m', '')
    const next = { from: String(f.unix()), to: String(t.unix()), host_id: '', host: '', category: '', severity: '', source: '', q: '', content: '', event: '', unparsed: false, excludeMetric: true, level: '', sec_level: '' }
    setCustomRange([f, t])
    setRangeLabel('最近 15 分钟')
    setFilters(next)
    // 清掉 URL 上的 host/host_id，否则刷新页面又会回到上一次的主机视图
    if (searchParams.get('host') || searchParams.get('host_id')) navigate('/logs?from=15m', { replace: true })
    setPage(1)
    clearSelection()
    search(1, pageSize, next)
  }

  // 只在「按主机看日志」视图下出现：清掉主机过滤，回到全部资产
  const clearHost = () => {
    const next = { ...filters, host: '' }
    setFilters(next)
    setPage(1)
    navigate('/logs?from=30d', { replace: true })
    search(1, pageSize, next)
  }

  // 日志号行内复制：值班同事常要把编号贴到工单里
  const copyCode = async (code) => {
    if (await copyToClipboard(code)) message.success(`已复制 ${code}`)
    else message.error('复制失败，请手动选择')
  }

  // 打开「给这条日志建规则」：顺便拉一次日志源，弹窗里的「生效日志源」才能选。
  // 名称先给一个能认出来的初值（规则库里名字就是这条规则的身份证，别留空让人现填），
  // 厂商/系统/型号留空——原文里看不出来的东西不要凭空编。
  const openNewRule = () => {
    if (!sources.length) {
      api('/syslog/sources').then((d) => setSources((d.sources || []).filter((s) => s.id))).catch(() => {})
    }
    // 样例直接用整行原文（raw），让用户看到设备真正发来的全部内容；
    // 解析引擎按正文匹配，工作台里提示用户「正则写正文那段」即可，样例保留完整原文更利于识别字段。
    const msg = String(detail?.raw || detail?.message || '').trim()
    const brief = msg.length > 20 ? `${msg.slice(0, 20)}…` : msg
    const app = String(detail?.app || '').trim()
    // 事件归类给个 custom.<应用> 的初值：解析成功的日志都该有归类，
    // 留空等于又造一条「解析了但不知道是什么」的日志。
    const slug = (app.toLowerCase().replace(/[^a-z0-9_.-]+/g, '_').replace(/^_+|_+$/g, '') || 'app')
    // 先给一条「转义后的精确匹配」兜底，工作台打开后会自动按样例重新识别并覆盖它；
    // 这样识别接口慢或没配 AI 时也不会出现空白正则。
    const literal = `^${msg.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`
    setNewRule({
      sample: msg,
      pattern: literal,
      // 日志类型是必填：这条日志当前被判成什么类就先带过来（兜底判定给的也是结论），
      // 用户在建规则时可以改
      category: detail?.category && detail.category !== 'unknown' ? detail.category : 'app',
      name: `自定义解析 · ${app || '未知应用'} · ${brief}`,
      event: `custom.${slug}`,
      patternHint: '已按样例自动识别正则和字段；识别得不对可以在下面直接改正则或字段映射。样例改动后会自动重新识别。'
    })
  }

  // 保存新规则：与规则库页面同一套入参（日志等级折回 risk，安全档位由等级推导）。
  // 存完即热加载，之后进来的同类日志就按它解析；已入库的这条不会回溯改历史数据。
  const saveNewRule = async (v) => {
    setNewRuleBusy(true)
    try {
      await api('/parsers', {
        method: 'POST',
        body: {
          ...v,
          risk: v.log_level >= 0 ? logToRisk(v.log_level) : -1,
          sec_enabled: !!v.sec_enabled,
          sec_level: -1
        }
      })
      message.success('解析规则已保存并立即生效：新进来的同类日志按它解析；已入库的这条是历史数据，不会被改写')
      setNewRule(null)
    } catch (e) { message.error(e.message) } finally { setNewRuleBusy(false) }
  }

  const exportLogs = (list, format) => {
    if (!list.length) { message.warning('没有可导出的日志'); return }
    const download = (content, mime, ext) => {
      const blob = new Blob([content], { type: mime })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = `loglens-logs-${Date.now()}.${ext}`
      a.click()
      URL.revokeObjectURL(url)
    }
    if (format === 'json') {
      const payload = list.map(logRecord)
      download(JSON.stringify(payload, null, 2), 'application/json;charset=utf-8', 'json')
    } else {
      // 列顺序与列表一致：时间优先；日志号不作为列表列，只在导出末尾留作追溯
      const header = ['时间', '资产名称', '资产IP', '内容', '等级', '日志类型', '事件归类', '来源', '设备原始级别', '解析规则', '字段(JSON)', '日志号']
      const lines = list.map((r) => [
        fmtTime(r.ts), r.hostname, r.host_ip || '',
        summaryText(r).replace(/\s+/g, ' '),
        // 等级列与列表同口径：有安全等级优先显示安全等级，否则日志等级
        (() => { const sl = secLevelOf(r); return sl !== null
          ? `Sec-Level ${sl} ${secLevelLabel(sl)}`
          : `Log-Level ${logLevelOf(r)} ${logLevelLabel(logLevelOf(r))}` })(), logCategoryLabel(r),
        logEventLabel(r),
        `${sourceType(r.source)} (${r.source || '-'})`,
        rawHasLevel(r) ? severityLabel(r.severity) : '',
        String(r.fields?.parser_rule || r.fields?.parser || ''),
        JSON.stringify(r.fields || {}),
        r.log_id || ''
      ])
      const csv = [header, ...lines].map((l) => l.map((c) => `"${String(c ?? '').replace(/"/g, '""')}"`).join(',')).join('\n')
      download('\ufeff' + csv, 'text/csv;charset=utf-8', 'csv')
    }
    message.success(`已导出 ${list.length} 条日志（${format.toUpperCase()}）`)
  }

  // 选中行的日志对象（跨页缓存）
  const selectedRows = Object.values(selectedMap)
  const selectedKeys = selectedRows.map((r) => r.id)
  const onSelectChange = (keys, selected) => {
    // keys 是全部选中 key；selected 是当前页选中的行。用当前页覆盖，跨页已缓存的保留。
    setSelectedMap((prev) => {
      const next = { ...prev }
      // key 一律按字符串比较：日志 ID 是 64 位整数，转 Number 会丢精度；
      // antd 回传的 keys 可能是数字，缓存对象的 key 一定是字符串，统一 String 才不会误删。
      const currentKeys = new Set(keys.map(String))
      Object.keys(prev).forEach((k) => { if (!currentKeys.has(k)) delete next[k] })
      selected.forEach((r) => { next[r.id] = r })
      return next
    })
  }
  const clearSelection = () => setSelectedMap({})

  // 表头「全选」下拉的两个动作：
  // - 本页：只把当前页 rows 覆盖进选择（和 antd 原生全选当前页一致）。
  // - 所有匹配：后端单次上限 500，按 filters + total 分批把全部命中行拉回来缓存，
  //   这样导出选中时拿到的就是完整数据集，而不是只有当前页/已翻过的页。
  const selectCurrentPage = () => {
    setSelectedMap(() => {
      const next = {}
      rows.forEach((r) => { next[r.id] = r })
      return next
    })
  }
  const selectAllMatched = async () => {
    if (!total) { message.info('当前没有匹配的日志'); return }
    setSelectingAll(true)
    try {
      const next = {}
      const STEP = 500
      for (let off = 0; off < total; off += STEP) {
        const data = await api('/logs', { params: logParams(filters, STEP, off) })
        ;(data.items || []).forEach((r) => { next[r.id] = r })
        if ((data.items || []).length < STEP) break
      }
      setSelectedMap(next)
      message.success(`已全选 ${Object.keys(next).length.toLocaleString()} 条匹配日志`)
    } catch (e) {
      message.error(e.message)
    } finally {
      setSelectingAll(false)
    }
  }
  const selectAllMenu = {
    items: [
      { key: 'page', label: `全选本页（${rows.length} 条）` },
      { key: 'all', label: `全选所有匹配（${total.toLocaleString()} 条）` }
    ],
    onClick: ({ key }) => key === 'page' ? selectCurrentPage() : selectAllMatched()
  }

  // 有勾选时只导出选中内容（全选已确认过），菜单里只给 CSV / JSON 两项；
  // 没勾选时才提供导出本页，避免把「导出本页」和「导出选中」混在一个菜单里让人选错
  const exportMenu = selectedRows.length
    ? {
        items: [
          { key: 'csv', label: `导出 CSV（${selectedRows.length} 条）` },
          { key: 'json', label: `导出 JSON（${selectedRows.length} 条）` }
        ],
        onClick: ({ key }) => exportLogs(selectedRows, key)
      }
    : {
        items: [
          { key: 'csv', label: `导出本页 CSV（${rows.length} 条）`, disabled: !rows.length },
          { key: 'json', label: `导出本页 JSON（${rows.length} 条）`, disabled: !rows.length }
        ],
        onClick: ({ key }) => exportLogs(rows, key)
      }

  // 列表列定义：时间 → 资产 → 内容 为主视线，剩下的等级/类型/归类作为辅助列。
  // 「来源」列去掉了：一整列都是「Agent」重复信息；详情里仍可按日志来源溯源，高级筛选也照常用。
  // 「详情」列去掉了：整行可点开详情，再放一个「详情」按钮既占宽又重复。
  // 日志号只在详情弹窗里展示（可点击复制），列表不放。
  // 字体统一由 styles.css 的 .ll-log-table 控制（统一字号、列头标题单独加粗），
  // 对齐一律居中，列之间用竖线分隔，字段边界一眼能看清。
  // 每列带 key，交给 useColumnPrefs 做显隐与列宽持久化。

  // 列宽固定；表格内部滚动区按视口真实测量填满到分页条上方，底部只留一点空隙。
  // 行高保持紧凑（由 CSS 统一给 8px 上下内边距），不再为了凑高度去拉伸每一行。
  // 底部留白压小一点，空间都留给分页条本身
  const BOTTOM_GAP = 8
  const BASE_ROW_PAD = 6
  const tableCardRef = useRef(null)
  const [bodyY, setBodyY] = useState(420)
  const [rowPad, setRowPad] = useState(BASE_ROW_PAD)
  const rowPadRef = useRef(BASE_ROW_PAD)
  const applyLayout = () => {
    const card = tableCardRef.current
    const h = window.innerHeight || 900
    const top = card?.getBoundingClientRect().top ?? 228
    // 表头、分页条都按真实渲染高度扣掉，不再靠写死的预留值猜
    const headH = card?.querySelector('.ant-table-thead')?.getBoundingClientRect().height || 35
    const pag = card?.querySelector('.ant-pagination')
    let pagH = 40
    if (pag) {
      const cs = window.getComputedStyle(pag)
      pagH = pag.getBoundingClientRect().height + (parseFloat(cs.marginTop) || 0) + (parseFloat(cs.marginBottom) || 0)
    }
    const border = 2
    const avail = Math.max(240, Math.floor(h - top - headH - pagH - BOTTOM_GAP - border))
    // 默认单行行高下按整行取整：最后一行始终完整显示，不露半行；多行内容不强制
    const trs = card?.querySelectorAll('.ant-table-tbody tr.ant-table-row')
    let rowH = 35
    if (trs && trs.length) {
      const hs = Array.from(trs).map((tr) => tr.getBoundingClientRect().height).filter((v) => v > 20)
      // 量到的行高含当前已均摊的内边距，先还原成基准行高，避免反复测量越撑越高
      if (hs.length) rowH = Math.max(20, Math.min(...hs) - 2 * (rowPadRef.current - BASE_ROW_PAD))
    }
    const nVis = Math.max(1, Math.floor(avail / rowH))
    let y = nVis * rowH
    // 满屏时把取整余量均摊进可见行（每行总高最多 +2px，即上下各 +1px 左右）：
    // 行保持完整不截半行，分页条上方也不留空隙；数据不满一屏时不拉伸
    let pad = BASE_ROW_PAD
    if (rows.length >= nVis) {
      const extra = Math.min(2, (avail - y) / nVis)
      if (extra > 0) {
        pad = +(BASE_ROW_PAD + extra / 2).toFixed(2)
        y = Math.round(nVis * (rowH + extra))
      }
    }
    rowPadRef.current = pad
    setRowPad(pad)
    setBodyY(Math.min(y, avail))
  }
  useEffect(() => {
    const measure = () => applyLayout()
    measure()
    window.addEventListener('resize', measure)
    return () => window.removeEventListener('resize', measure)
  }, [moreOpen, rows.length])
  // 表格容器真实宽度：富余宽度按列分配（不再任由「内容」列吃掉全部多余宽度）
  const [tableW, setTableW] = useState(0)
  useEffect(() => {
    const el = tableCardRef.current
    if (!el) return
    const sync = () => setTableW(el.clientWidth)
    sync()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  // 进日志页回到顶部，否则从长页面切过来时会带着上一页的滚动位置
  useEffect(() => { window.scrollTo(0, 0) }, [])
  // 从别处带高级条件跳进来时自动展开，条件收在折叠区里会让人以为没生效
  useEffect(() => {
    if (filters.category || filters.level || filters.sec_level || filters.event || filters.source) {
      setMoreOpen(true)
    }
  }, [filters.category, filters.level, filters.sec_level, filters.event, filters.source])
  // 列宽全部固定：打开页面时不再按容器宽度重新计算，避免每次进入都“自动拉伸”。
  // 全选 64（表头按钮约 41px + 内边距）、时间 160（19 字符等宽约 136px + 内边距）。
  const SEL_W = 64
  const TS_W = 160
  // 内容列固定宽，多出的空间留白、窄屏靠表格内横向滚动；进度条在日志区内提示位置。
  const MSG_W = 560

  const baseColumns = [
    {
      // 时间单独占最左侧一列；格式与顶部选择器/详情一致（不带毫秒），悬停看精确毫秒
      title: '时间', dataIndex: 'ts', key: 'ts', width: TS_W, align: 'center',
      render: (v, r) => r.ts
        ? <Tooltip title={`精确到毫秒：${fmtTimeMs(r.ts)}`}><span className="ll-msg-ts ll-mono">{fmtTime(r.ts)}</span></Tooltip>
        : <Text type="secondary">-</Text>
    },
    {
      // 纯文本展示：点行是看详情，资产名做成链接容易误点跳走；不加粗，避免和内容抢视线
      title: '资产名称', dataIndex: 'hostname', key: 'hostname', width: 232, ellipsis: true, align: 'center',
      render: (v, r) => v
        ? <Tooltip title={r.host_ip ? `${v} · ${r.host_ip}` : v}><span>{v}</span></Tooltip>
        : <Text type="secondary">-</Text>
    },
    {
      title: '内容', dataIndex: 'message', key: 'message', width: MSG_W, align: 'center',
      render: (v, r) => (
        <span className="ll-msg" title={summaryText(r)}>{summaryText(r)}</span>
      )
    },
    {
      // 等级列：带安全等级（sec_on）就优先显示安全等级，否则退回日志等级。
      // 设备原始 syslog 级别只在详情里溯源，不在这里显示。
      title: '等级',
      dataIndex: 'risk', key: 'risk', width: 92, align: 'center',
      render: (_, r) => {
        const sl = secLevelOf(r)
        if (sl !== null) {
          return (
            <Tooltip title={`Sec-Level ${sl} ${secLevelLabel(sl)}（按日志等级推导；点开看详情）`}>
              <span className="ll-lv-badge" style={{ background: SEC_LEVEL_HEX[sl] }}>S{sl}</span>
            </Tooltip>
          )
        }
        const lv = logLevelOf(r)
        return (
          <Tooltip title={`Log-Level ${lv} ${logLevelLabel(lv)}（点开看详情）`}>
            <span className="ll-lv-badge" style={{ background: LOG_LEVEL_HEX[lv] }}>L{lv}</span>
          </Tooltip>
        )
      }
    },
    {
      title: '日志类型', dataIndex: 'category', key: 'category', width: 106, align: 'center',
      render: (v, r) => <Tag color={logCategoryTag(r)} style={{ marginInlineEnd: 0 }}>{logCategoryLabel(r)}</Tag>
    },
    {
      title: '事件归类', dataIndex: 'event', key: 'event', width: 112, ellipsis: true, align: 'center',
      render: (v, r) => {
        if (isFallbackLog(r)) {
          return (
            <Tooltip title="兜底解析：未命中任何解析规则，已用兜底规则提取基础字段，打开详情可新增解析策略">
              <span style={{ color: '#64748b' }}>兜底解析</span>
            </Tooltip>
          )
        }
        if (v) return <span style={{ color: '#2563eb' }}>{eventLabel(v)}</span>
        return <Text type="secondary">-</Text>
      }
    },
  ]

  // 列显隐 / 列宽按浏览器本地保存，刷新后保持；沿用 v2 配置，时间列恢复后默认显示（旧配置里没有 ts 这个 key）。
  const { columns, totalWidth, picker } = useColumnPrefs('ll:log-cols-v2', baseColumns, SEL_W)
  // 容器比列宽合计更宽时，把富余宽度按优先级补给资产名 / 归类 / 时间，内容列最多只加 60px，
  // 剩余再多才给内容列；这样一条日志不会在超宽屏上横跨大半个屏幕，同时整行仍铺满不留白边。
  const fitColumns = useMemo(() => {
    const avail = tableW > 12 ? tableW - 10 : 0
    if (!avail || avail <= totalWidth) return columns
    let left = avail - totalWidth
    const grow = { hostname: 128, event: 88, ts: 40, message: 60 }
    const add = {}
    for (const key of ['hostname', 'event', 'ts', 'message']) {
      if (left <= 0) break
      if (!columns.some((c) => c.key === key)) continue
      const d = Math.min(grow[key], left)
      add[key] = d
      left -= d
    }
    if (left > 0) add.message = (add.message || 0) + left
    return columns.map((c) => (add[c.key] ? { ...c, width: (c.width || 0) + add[c.key] } : c))
  }, [columns, totalWidth, tableW])
  const fitWidth = Math.max(totalWidth, tableW > 12 ? tableW - 10 : 0)

  // 收起状态下也要能看出「有几个条件在生效」：重置不清空时这些条件仍然生效
  const moreN = [filters.category, filters.event, filters.level, filters.sec_level, filters.source]
    .filter(Boolean).length

  // 查询区与列表之间收紧到 6px：原来 14px 的间距足够再塞下一整行日志，
  // 表格底部却还空着一小截，看着像没触底。
  return (
    <Space direction="vertical" size={10} style={{ width: '100%' }}>
      <Card className="ll-card ll-q-card" size="small">
        <div className="ll-q-row">
          {/* 时间窗口：外观是「日历图标 + 窗口名」按钮（默认「最近 15 分钟」），
              点击弹出面板：左侧快捷范围，右侧开始/结束时间并列选择，可精确到秒 */}
          <Popover
            open={timeOpen}
            onOpenChange={openTimePop}
            trigger="click"
            placement="bottomLeft"
            arrow={false}
            overlayClassName="ll-time-popover"
            content={(
              <div className="ll-time-pop">
                <div className="ll-time-presets">
                  <div className="ll-time-pop-h">快捷范围</div>
                  {TIME_PRESETS.map((p) => {
                    const [a, b] = p.get(dayjs())
                    return (
                      <button key={p.label} type="button"
                        className={`ll-time-preset${rangeLabel === p.label ? ' on' : ''}`}
                        onClick={() => applyTimeRange(a, b)}>
                        {p.label}
                      </button>
                    )
                  })}
                </div>
                <div className="ll-time-custom">
                  <div className="ll-time-pop-h">自定义时间范围 <span className="hint">精确到秒，选完点「应用」</span></div>
                  <div className="ll-time-fields">
                    <div className="ll-time-field">
                      <span className="ll-time-field-l">开始时间</span>
                      <DatePicker
                        value={timeDraft[0]}
                        onChange={(v) => setTimeDraft([v, timeDraft[1]])}
                        showTime={{ format: 'HH:mm:ss' }}
                        format="YYYY-MM-DD HH:mm:ss"
                        placeholder="开始时间"
                        disabledDate={(d) => d && d.isAfter(dayjs(), 'day')}
                        allowClear={false}
                        getPopupContainer={(node) => node.closest('.ll-time-pop') || document.body}
                      />
                    </div>
                    <span className="ll-time-sep">至</span>
                    <div className="ll-time-field">
                      <span className="ll-time-field-l">结束时间</span>
                      <DatePicker
                        value={timeDraft[1]}
                        onChange={(v) => setTimeDraft([timeDraft[0], v])}
                        showTime={{ format: 'HH:mm:ss' }}
                        format="YYYY-MM-DD HH:mm:ss"
                        placeholder="结束时间"
                        disabledDate={(d) => d && d.isAfter(dayjs(), 'day')}
                        allowClear={false}
                        getPopupContainer={(node) => node.closest('.ll-time-pop') || document.body}
                      />
                    </div>
                  </div>
                  <div className="ll-time-pop-foot">
                    <Button size="small" onClick={() => setTimeOpen(false)}>取消</Button>
                    <Button size="small" type="primary" onClick={() => applyTimeRange(timeDraft[0], timeDraft[1])}>应用</Button>
                  </div>
                </div>
              </div>
            )}
          >
            <button type="button" className="ll-time-trigger"
              title={`${customRange[0].format('YYYY-MM-DD HH:mm:ss')} ~ ${customRange[1].format('YYYY-MM-DD HH:mm:ss')}`}>
              <CalendarOutlined />
              <span className="ll-time-trigger-txt">{rangeLabel}</span>
              <DownOutlined style={{ fontSize: 9, opacity: .55 }} />
            </button>
          </Popover>
          {/* 日期之后第一件事就是选资产：日志页最常见的动作就是「先看这台机器」。 */}
          <Select className="ll-q-asset" value={filters.host_id || undefined} allowClear placeholder="IP / 名称 / 编号"
            showSearch popupMatchSelectWidth={false} popupClassName="ll-q-asset-pop"
            filterOption={(input, opt) => {
              const kw = String(input || '').trim().toLowerCase()
              if (!kw) return true
              return [opt?.hostname, opt?.ip, opt?.asset_code, opt?.device_type, opt?.device_node]
                .some((x) => String(x || '').toLowerCase().includes(kw))
            }}
            options={hosts.map((h) => ({
              label: h.hostname || h.ip || h.asset_code || h.id,
              value: h.id, hostname: h.hostname, ip: h.ip, asset_code: h.asset_code,
              device_type: h.device_type, device_node: h.device_node
            }))}
            optionRender={(opt) => {
              const d = opt?.data || opt || {}
              const dev = [d.device_type, d.device_node].filter(Boolean).join(' · ')
              return (
                <div className="ll-q-asset-opt">
                  <span className="nm">{d.hostname || d.ip || d.asset_code || d.label}</span>
                  {dev && <span className="dv">{dev}</span>}
                </div>
              )
            }}
            onChange={(v) => {
              // 选中资产时把 IP / 主机名一并带上：syslog 设备的历史日志常常没写 host_id
              // （设备名对不上台账时入库为空），后端会按「host_id 或主机名」OR 兜住这部分。
              const h = hosts.find((x) => x.id === v)
              setFilters((f) => ({ ...f, host_id: v || '', host: v ? (h?.ip || h?.hostname || '') : '' }))
            }} />
          {filters.host && !filters.host_id && (
            <Tooltip title="来自「资产确认 / 资产台账」的主机日志视图，点 × 看全部资产">
              <Tag color="blue" closable style={{ marginInlineEnd: 0 }}
                onClose={clearHost}>仅看：{filters.host}</Tag>
            </Tooltip>
          )}
          <Input className="ll-q-kw" prefix={<SearchOutlined />} allowClear
            placeholder="关键词 / /正则/i / $.user:值 / 日志号" value={filters.q}
            suffix={
              <Tooltip title={
                <div style={{ lineHeight: 1.7 }}>
                  <div>普通词：正文、原文、摘要和 JSON 字段里包含即命中</div>
                  <div><code>/error|fail/i</code>：正则（i 忽略大小写）</div>
                  <div><code>$.user:jingting</code>：按 JSON 字段查找，值也支持 <code>/正则/i</code></div>
                  <div><code>LOG-2026…</code>：按日志号精确查找</div>
                </div>
              }><QuestionCircleOutlined style={{ color: 'var(--ll-text-3)' }} /></Tooltip>
            }
            onChange={(e) => set('q', e.target.value)} onPressEnter={() => { setPage(1); search(1) }} />
          <span className={`ll-q-switch${!filters.excludeMetric ? ' is-on' : ''}`}
            title="打开后同时显示 Agent 性能采样日志（监控数据）；默认关闭，只看业务与系统日志">
            <LineChartOutlined className="ll-q-switch-ico" />
            <span>显示监控日志</span>
            <Switch size="small" checked={!filters.excludeMetric}
              onChange={(checked) => setFilters((f) => ({ ...f, excludeMetric: !checked }))} />
          </span>
          <Button type="primary" onClick={() => { setPage(1); search(1); clearSelection() }} loading={loading}>查询</Button>
          <Button icon={<ReloadOutlined />} onClick={reset}>重置</Button>
          <Button type="text" className="ll-q-more-btn" onClick={() => setMoreOpen((v) => !v)}
            icon={moreOpen ? <UpOutlined /> : <DownOutlined />}>
            更多条件{moreN > 0 && <span className="n">{moreN}</span>}
          </Button>
          <span className="ll-q-spacer" />
          {picker}
          <Dropdown menu={exportMenu} trigger={['click']}>
            <Button icon={<DownloadOutlined />}>
              导出{selectedRows.length ? `（已选 ${selectedRows.length}）` : ''} <DownOutlined />
            </Button>
          </Dropdown>
          {selectedRows.length > 0 && (
            <Button type="link" size="small" onClick={clearSelection}>清空选择</Button>
          )}
        </div>
        {moreOpen && (
          <div className="ll-q-row ll-q-more">
            {/* 9 个选项（全部 + 0-7）要一屏看全，不藏到滚动条后面；下拉宽度随选项文字自适应，不能截断 */}
            <Select style={{ width: 190 }} value={filters.level} options={LEVEL_OPTS} listHeight={420}
              popupMatchSelectWidth={false}
              onChange={(v) => set('level', v ?? '')} />
            <Select style={{ width: 190 }} value={filters.sec_level ?? ''} options={SEC_OPTS} listHeight={280}
              popupMatchSelectWidth={false}
              onChange={(v) => set('sec_level', v ?? '')} />
            <Select style={{ width: 136 }} value={filters.category || undefined} allowClear placeholder="全部日志类型"
              options={CAT_OPTS} popupMatchSelectWidth={false}
              onChange={(v) => set('category', v || '')} />
            <AutoComplete style={{ width: 176 }} value={filters.event || undefined} allowClear
              placeholder="事件归类（可输入关键字）"
              options={eventOptionList}
              // 中文名和原始 key 都能搜到；搜不到就保留输入内容，按关键字模糊查
              filterOption={(input, opt) => String(opt?.searchText || '').includes(String(input || '').trim().toLowerCase())}
              onChange={(v) => set('event', (v || '').trim())}
              // 选中候选就直接查；自由输入保留输入内容，点「查询」后按关键字模糊查
              onSelect={(v) => {
                const next = { ...filters, event: String(v || '').trim() }
                setFilters(next); setPage(1); clearSelection(); search(1, pageSize, next)
              }} />
            <Select style={{ width: 132 }} value={filters.source || ''} options={INGEST}
              onChange={(v) => set('source', v)} />
          </div>
        )}
      </Card>

      {/* 标题里的「匹配 X 条」去掉：分页栏已有「共 X 条」，不必重复占一行 */}
      <Card ref={tableCardRef} className="ll-card" size="small" styles={{ body: { padding: 0 } }}>
        <Table
          size="small"
          rowKey="id"
          className="ll-log-table"
          style={{ '--ll-log-body-y': `${bodyY}px`, '--ll-log-row-pad': `${rowPad}px` }}
          loading={loading}
          dataSource={rows}
          tableLayout="fixed"
          scroll={{ x: fitWidth, y: bodyY }}
          components={{ header: { cell: ResizableTitle } }}
          rowSelection={{
            selectedRowKeys: selectedKeys,
            onChange: onSelectChange,
            columnWidth: SEL_W,
            // 表头不再用原生「勾选框」，改成一个「全选」下拉：本页 / 所有匹配。
            // 原生 checkbox 仍保留在行内（单行勾选照常用），只用 CSS 隐藏表头那一个。
            columnTitle: (
              <Dropdown menu={selectAllMenu} trigger={['click']} disabled={selectingAll}>
                <button type="button" className="ll-select-all" title="全选本页或所有匹配的日志">
                  {selectingAll ? '…' : '全选'} <DownOutlined style={{ fontSize: 9 }} />
                </button>
              </Dropdown>
            ),
            // 翻页时保留其他页已勾选的行，导出选中才能跨页累计
            preserveSelectedRowKeys: true
          }}
          onRow={(r) => ({ onClick: () => setDetail(r), style: { cursor: 'pointer' } })}
          pagination={{
            current: page, pageSize, total, showSizeChanger: true,
            pageSizeOptions: [20, 50, 100, 200], showTotal: (t) => `共 ${t} 条`,
            onChange: (p, s) => { setPage(p); setPageSize(s) }
          }}
          locale={{ emptyText: <Empty description="没有匹配的日志，换个时间范围或关键词试试" /> }}
          columns={fitColumns}
        />
      </Card>

      <Modal
        open={!!detail}
        width={1280}
        style={{ top: 24, maxWidth: '96vw' }}
        styles={{ body: { paddingTop: 8, paddingBottom: 4 } }}
        onCancel={() => setDetail(null)}
        destroyOnClose
        title={<span style={{ fontSize: 15, fontWeight: 600 }}>日志详情</span>}
        footer={detail ? (
          <div className="ll-lgd-foot">
            {/* 日志编号已在信息条里，页脚只留操作 */}
            <Space size={8}>
              {!isMetric && detail.host_ip && (
                <Button onClick={() => setLevelModal(true)}>调整等级</Button>
              )}
              {ruleKey && (
                <Button onClick={() => setRuleModal(true)}>规则详情</Button>
              )}
              <Button icon={copied ? <CheckOutlined style={{ color: '#16a34a' }} /> : <CopyOutlined />}
                onClick={copyJson}>{copied ? '已复制' : '复制 JSON'}</Button>
              <Button type="primary" onClick={() => setDetail(null)}>关闭</Button>
            </Space>
          </div>
        ) : null}
      >
        {/* tabIndex：详情是一整块可滚动区域，给个焦点位让键盘 PageDown / 方向键也能翻 */}
        {detail && (
          <div className={isMetric ? 'll-lgd ll-lgd-metric' : 'll-lgd'} tabIndex={0}>
            {/* 信息条按重要性分三层，不再是一格一格的等权网格：
                ① 谁、在哪一刻 —— 资产名（可跳台账）+ IP + 设备类型，时间靠右；
                ② 有多严重、什么类型、说的是什么 —— 等级/类型标签 + 事件归类结论；
                ③ 从哪来、怎么解析出来的 —— 来源、应用、命中规则，弱化成小字旁注。
                这样第一眼落在机器和结论上，溯源信息退到第三层，不再和主信息抢位置。 */}
            <div className="ll-lgd-meta">
              <div className="ll-mda-row ll-mda-id">
                <div className="ll-mda-who">
                  {/* 每个字段带自己的小标签：资产名再长也不会和 IP 粘成一条 */}
                  <span className="ll-mda-field">
                    <span className="k">资产</span>
                    {detail.hostname ? (
                      <Tooltip title="在资产管理中查看该资产">
                        <a className="ll-mda-name"
                          onClick={() => { setDetail(null); navigate(`/assets/manage?asset=${encodeURIComponent(detail.hostname)}`) }}>
                          {detail.hostname}
                        </a>
                      </Tooltip>
                    ) : <span className="ll-mda-name is-empty">未知资产</span>}
                  </span>
                  {/* IP 是独立字段（来自资产台账，日志行里不存 IP），不再挂在资产名后面 */}
                  <span className={'ll-mda-field' + (detail.host_ip ? '' : ' is-empty')}>
                    <span className="k">IP</span>
                    {detail.host_ip ? (
                      <Tooltip title="资产台账登记的 IP">
                        <span className="v ll-mono">{detail.host_ip}</span>
                      </Tooltip>
                    ) : <span className="v is-empty">-</span>}
                  </span>
                  {/* 设备类型同样取自资产台账；有子项时并成「服务器 · 华为 RH2288」 */}
                  <span className="ll-mda-field">
                    <span className="k">设备类型</span>
                    {devLabel ? (
                      <Tooltip title={detail.device_node ? `${detail.device_type || '未分类'} · ${detail.device_node}` : (detail.device_type || '未分类')}>
                        <span className="v dev">{devLabel}</span>
                      </Tooltip>
                    ) : <span className="v is-empty">-</span>}
                  </span>
                </div>
                <div className="ll-mda-time">
                  <span className="k">时间</span>
                  <ClockCircleOutlined />
                  <Tooltip title={`精确到毫秒：${fmtTimeMs(detail.ts)}（精确值见 ts_unix_ms）`}>
                    <span className="ll-mono">{fmtTime(detail.ts)}</span>
                  </Tooltip>
                </div>
              </div>

              <div className="ll-mda-row ll-mda-verdict">
                {/* 等级是同一件事：Log-Level 是原文/规则给的，Sec-Level 是按它推导的，
                    两个标签收在一组里，中间只隔一个说明图标，别让它们看着像两个维度。 */}
                <span className="ll-mda-levels">
                  {/* 日志等级 0-7：规则给定时用 log_rule，否则由内部 risk 折下来。
                      设备原始 syslog 级别只在原文真带等级时提示，不凭推断造一个 */}
                  <Tooltip title={rawHasLevel(detail)
                    ? `Log-Level ${ll} ${logLevelLabel(ll)}；设备原始级别 ${severityLabel(detail.severity)}（level ${detail.level}）`
                    : `Log-Level ${ll} ${logLevelLabel(ll)}；原文未携带等级数字`}>
                    <Tag color={LOG_LEVEL_HEX[ll]} style={{ marginInlineEnd: 0 }}>
                      <span className="ll-lv-no">Log-Level {ll}</span> {logLevelLabel(ll)}
                    </Tag>
                  </Tooltip>
                  {/* 等级说明紧贴等级标签：放在这一行末尾会看成是「事件归类」的说明 */}
                  <span className="ll-mda-lv-help"><DualLevelHelp logLevel={ll} secLevel={sl} /></span>
                  {/* 只有日志真的参与安全判定（规则勾了安全等级开关）才显示这一档，
                      否则整档不出现；档位不由规则单独指定，直接按日志等级推导 */}
                  {sl !== null && (
                    <Tooltip title={`Sec-Level ${sl} ${secLevelLabel(sl)}：按日志等级 Log-Level ${ll} 推导`}>
                      <Tag className="ll-mda-sec-tag"
                        style={{
                          marginInlineEnd: 0, background: 'transparent',
                          color: SEC_LEVEL_HEX[sl], borderColor: SEC_LEVEL_HEX[sl], borderStyle: 'dashed'
                        }}>
                        <span className="ll-lv-no">Sec-Level {sl}</span> {secLevelLabel(sl)}
                      </Tag>
                    </Tooltip>
                  )}
                </span>
                {/* 日志类型是「这条日志属于哪一类」，不是处置结论：用描边浅标，
                    红底实心会让一条普通会话看着像安全告警。
                    标签直接取字段表的中文名（fieldLabel），写全「日志类型」而不是缩写
                    「类型」——不然和下面字段表里的行名对不上，还得猜是不是另一个维度 */}
                <span className="ll-mda-type">
                  <span className="k">{fieldLabel('category')}</span>
                  <Tag color={logCategoryTag(detail)}>{logCategoryLabel(detail)}</Tag>
                </span>
                <span className="ll-mda-event">
                  <span className="k">事件归类</span>
                  {isFallbackLog(detail)
                    ? <span className="v">兜底解析</span>
                    : detail.event
                      ? <span className="v" title={detail.event}>{eventLabel(detail.event)}</span>
                      : <span className="v is-empty">未归一化</span>}
                </span>
              </div>

              <div className="ll-mda-row ll-mda-facts">
                {/* 日志编号是追溯主键：放在信息条里，不用滚到页脚才看得到 */}
                <span className="f f-id">
                  <span className="k">日志编号</span>
                  {detail.log_id ? (
                    <Tooltip title="点击复制">
                      <code className="ll-mda-idcode" onClick={() => copyCode(detail.log_id)}>{detail.log_id}</code>
                    </Tooltip>
                  ) : <span className="dim">-</span>}
                </span>
                <span className="f">
                  {/* 同样用字段表的行名（日志来源），别缩成「来源」 */}
                  <span className="k">{fieldLabel('source')}</span>
                  <Tag bordered={false} color={sourceType(detail.source) === 'syslog' ? 'gold' : 'blue'} style={{ marginInlineEnd: 4 }}>
                    {sourceType(detail.source)}
                  </Tag>
                  <span className="ll-mono" title={detail.source}>{detail.source}</span>
                </span>
                <span className="f">
                  {/* syslog facility 在库里基本都是空，详情字段表和这条信息条都不再展示 */}
                  <span className="k">应用</span>
                  {detail.app ? <span>{detail.app}</span> : <span className="dim">-</span>}
                </span>
                {/* 采样不走解析规则：这条对 metric 是废话，留着只会挤掉别的信息 */}
                {!isMetric && (parseFailed ? (
                  /* 解析失败：后端只留 parser=fallback（结构化/关键词兜底），正文没被任何规则认出。
                     这时候再把「结构化 / 关键词兜底」当一个规则名显示，等于把失败说成成功，
                     直接标红并把下一步写出来：给这条日志建一条规则，样例就是它的原文。 */
                  <span className="f f-fail">
                    <Tooltip title="兜底规则已尽量提取时间、地址等关键字段，但没有命中专门的解析规则；建议新增解析策略">
                      <Tag color="default" style={{ marginInlineEnd: 0 }}>兜底解析</Tag>
                    </Tooltip>
                    <span className="ll-fail-hint">已用兜底规则提取基础字段，可新增解析策略</span>
                    <Button type="link" size="small" className="ll-fail-add" icon={<PlusOutlined />}
                      onClick={openNewRule}>
                      新增解析策略
                    </Button>
                  </span>
                ) : (
                  <span className="f">
                    <span className="k">命中解析规则</span>
                    {ruleName ? (
                      <Tooltip title="点开看这条规则的正则、命中情况，或按这台资产 / 这类日志做自定义解析">
                        <button type="button" className="ll-rule-link" onClick={() => setRuleModal(true)}>
                          <Tag color="blue" style={{ marginInlineEnd: 0 }}>{ruleName}</Tag>
                          {detail.fields?.parser_rule_id
                            ? <span className="ll-mono">#{detail.fields.parser_rule_id}</span>
                            : <span className="ll-rule-link-open">详情</span>}
                        </button>
                      </Tooltip>
                    ) : <span className="dim">未命中规则库（内置解析或关键词兜底）</span>}
                  </span>
                ))}
              </div>
            </div>

            {/* 一条完整的日志详情：解析结论 + 关键字段 + 全量字段合在同一块，一处看全；
                后面依次是标准化 JSON 和原始日志。不再拆成「解析结果 / 字段 / 结构化字段」多块。 */}
            {isMetric ? (
              <>
                <MetricSnapshot fields={detail.fields || {}} />
                {jsonSection}
              </>
            ) : (
              <>
                {/* 完整日志详情：解析结论 + 全量字段在同一块，中文名后括号带 key，两列铺开 */}
                <div className="ll-lgd-sec ll-lgd-detail">
                  <div className="ll-lgd-h">
                    <span className="t">日志详情</span>
                    <Text type="secondary" style={{ fontSize: 11.5 }}>解析结果 + 全量字段，共 {allDetailFields.length} 项</Text>
                  </div>

                  {/* 解析后的日志：时间 + 结论 + 关键字段，一整段完整可读；不加元信息套话 */}
                  <div className="ll-lgd-summary">
                    <div className="ll-lgd-cap">
                      <span className="t">解析后的日志</span>
                      <Tooltip title="时间 + 归一化结论 + 关键字段，一整段完整可读">
                        <QuestionCircleOutlined className="ll-lgd-help" />
                      </Tooltip>
                      <Tooltip title="复制这段解析后的日志">
                        <Button size="small" type="text" className="ll-lgd-copy"
                          icon={copiedSummary ? <CheckOutlined style={{ color: '#16a34a' }} /> : <CopyOutlined />}
                          onClick={copySummary}>{copiedSummary ? '已复制' : '复制'}</Button>
                      </Tooltip>
                    </div>
                    <div className="ll-lgd-narrative">{parsedLogText}</div>
                  </div>

                  {fieldMapPairs.length > 0 && (
                    <div className="ll-lgd-mapnote" title="原始字段名 → 归一后的标准字段名；规则级映射优先于全局字段字典">
                      <span>字段映射</span>
                      {fieldMapPairs.map((pair) => <code key={pair}>{pair}</code>)}
                    </div>
                  )}

                  <div className="ll-lgd-fields ll-lgd-all">
                    {allDetailFields.map(([k, v]) => {
                      const label = fieldLabel(k)
                      // 正文类长字段独占整行：窄格里换行会挤成一条竖条，也没法读
                      const wide = ['summary', 'nat', 'message', 'raw'].includes(k)
                      const editable = ATTR_EDIT_KEYS.includes(k)
                      const editing = editable && attrEdit?.key === k
                      return (
                        <div className={`ll-lgd-field${wide ? ' wide' : ''}${editable ? ' is-edit' : ''}${editing ? ' editing' : ''}`} key={k}>
                          <span className="k">
                            {label}
                            {label !== k && <span className="ll-mono">（{k}）</span>}
                          </span>
                          {editing ? (
                            <span className="ll-attr-editor">
                              {k === 'category' && (
                                <Select size="small" value={attrEdit.value} style={{ width: 172 }}
                                  options={Object.entries(CATEGORY_LABEL).map(([val, lb]) => ({ value: val, label: lb }))}
                                  onChange={(val) => setAttrEdit({ key: k, value: val })} />
                              )}
                              {k === 'event' && (
                                <AutoComplete size="small" value={attrEdit.value} style={{ width: 216 }}
                                  options={eventEditOpts}
                                  filterOption={(input, opt) => String(opt?.value || '').toLowerCase().includes(String(input || '').toLowerCase())
                                    || String(opt?.label || '').toLowerCase().includes(String(input || '').toLowerCase())}
                                  onChange={(val) => setAttrEdit({ key: k, value: val })}>
                                  <Input size="small" className="ll-mono" placeholder="如 ssh.disconnected" />
                                </AutoComplete>
                              )}
                              {k === 'log_level' && (
                                <Select size="small" value={attrEdit.value} style={{ width: 172 }}
                                  options={LOG_LEVEL_LABEL.map((name, n) => ({ value: n, label: `Log-Level ${n} ${name}` }))}
                                  onChange={(val) => setAttrEdit({ key: k, value: val })} />
                              )}
                              {k === 'tags' && (
                                <Select size="small" mode="multiple" allowClear value={attrEdit.value}
                                  style={{ minWidth: 220, maxWidth: 360 }} placeholder="选择用途标签"
                                  options={tagEditOpts}
                                  onChange={(val) => setAttrEdit({ key: k, value: val })} />
                              )}
                              <Popconfirm
                                title="确认保存这项修改？"
                                description={(
                                  <span style={{ display: 'inline-block', maxWidth: 300 }}>
                                    仅对资产 <b>{detail.host_ip || '（未知 IP）'}</b> 的{attrScopeText}生效，历史与后续日志一起更新；日志原文和解析字段不变。
                                  </span>
                                )}
                                okText="保存" cancelText="取消"
                                onConfirm={saveAttrEdit}
                                disabled={attrSaving}
                              >
                                <Button size="small" type="primary" icon={<CheckOutlined />} loading={attrSaving} />
                              </Popconfirm>
                              <Button size="small" icon={<CloseOutlined />} onClick={() => setAttrEdit(null)} disabled={attrSaving} />
                            </span>
                          ) : (
                            <>
                              <span className="v ll-mono">
                                {k === 'tags' && v ? String(v).split(',').filter(Boolean).map((x) => (
                                  <Tag key={x} color={TAG_TAG[x] || 'default'} style={{ marginInlineEnd: 4 }}>
                                    {TAG_LABEL[x] || x}
                                  </Tag>
                                )) : (v || <Text type="secondary">（空）</Text>)}
                              </span>
                              {editable && (
                                <Tooltip title="修改此项（仅对当前资产 IP 生效）">
                                  <Button size="small" type="text" className="ll-attr-pen"
                                    icon={<EditOutlined />} onClick={() => startAttrEdit(k)} />
                                </Tooltip>
                              )}
                            </>
                          )}
                        </div>
                      )
                    })}
                  </div>
                </div>

                {jsonSection}
              </>
            )}

            {/* 原始日志放到最后：用户要「就显示原始日志」，含时间戳/主机名/进程号的整行原文 */}
            {!isMetric && (
              <div className="ll-lgd-sec">
                <div className="ll-lgd-h">
                  <span className="t">原始日志</span>
                  <Text type="secondary" style={{ fontSize: 11.5 }}>设备上报的整行原文，未做任何解析</Text>
                </div>
                <pre className="ll-raw-body">{detail.raw || detail.message || '(无)'}</pre>
              </div>
            )}
          </div>
        )}
      </Modal>

      <LevelOverrideModal
        open={levelModal} detail={detail}
        onClose={() => setLevelModal(false)}
        onChanged={() => search(page, pageSize)}
      />

      <RuleInfoModal
        open={ruleModal}
        ruleKey={ruleKey}
        ruleName={ruleName}
        hostIp={detail?.host_ip}
        entry={detail}
        fallback={{ category: detail?.category, event: detail?.event }}
        onClose={() => setRuleModal(false)}
        onAdjustSaved={() => search(page, pageSize)}
      />

      {/* 解析失败 → 直接给这条日志建规则：样例就是它的原文，AI 生成与试算都能立刻跑 */}
      {newRule && (
        <RuleWorkbenchModal
          rule={newRule}
          busy={newRuleBusy}
          vendors={ruleCatalog.vendors}
          devices={ruleCatalog.devices}
          models={ruleCatalog.models}
          sources={sources}
          hosts={hosts || []}
          title="给这条日志添加解析规则"
          patternHint={newRule.patternHint}
          onClose={() => setNewRule(null)}
          onOk={saveNewRule}
        />
      )}
    </Space>
  )
}

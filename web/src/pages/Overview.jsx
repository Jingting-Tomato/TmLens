import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Row, Col, Card, Table, Tag, Empty, Progress, Space, Typography, Spin,
  Alert, Tooltip, Select, Drawer, Button, Badge, Segmented
} from 'antd'
import {
  CloudServerOutlined, FileTextOutlined, SafetyCertificateOutlined,
  FullscreenOutlined, FullscreenExitOutlined, AppstoreOutlined, DashboardOutlined,
  CalendarOutlined, AlertOutlined, ApiOutlined, ThunderboltOutlined,
  HddOutlined, GlobalOutlined
} from '@ant-design/icons'
import { useNavigate } from 'react-router-dom'
import {
  api, fmtAgo, fmtTime, fmtBytes, fmtBps, SEVERITY_COLOR, severityLabel, CATEGORY_LABEL,
  CATEGORY_COLOR, eventLabel, editionLabel, editionShowCustomer, LOG_LEVEL_LABEL
} from '../api'
import Chart, { baseGrid, axisStyle } from '../components/Chart'
import BoardConfig from '../components/BoardConfig'
import BrandMark from '../components/BrandMark'
import { useBrand } from '../brand'
import {
  DEF_BY_ID, LS_KEY, TYPE_LABEL, loadLayout, layoutRows,
  RANGE_OPTIONS, rangeLabel, loadRange, saveRange
} from '../boardLayout'

const { Text } = Typography

const RISK_COLORS = ['#94a3b8', '#64748b', '#2563eb', '#f59e0b', '#fb923c', '#f97316', '#ef4444', '#b91c1c']
// syslog 八级与日志等级 L0-L7 一一对应（debug…emerg），排行榜里要带上 L 编号。
const SEVERITY_LEVEL = {
  debug: 0, info: 1, notice: 2, warning: 3, warn: 3,
  error: 4, err: 4, critical: 5, crit: 5, alert: 6, emergency: 7, emerg: 7
}
const riskName = (v) => LOG_LEVEL_LABEL[Number(v)] || `风险 ${v}`

// 图表数值直接可见：折线显示最新值与峰值标记，柱状显示每根柱的数值；悬浮提示只作补充。
function trendOption({ labels, series, type = 'line', unit = '' }) {
  const isBar = type === 'bar'
  const isArea = type === 'area'
  const colorOf = (s) => s.color || '#2563eb'
  return {
    grid: { ...baseGrid, right: isBar ? 16 : 54, top: series.length > 1 ? 30 : 18, bottom: 28 },
    tooltip: { trigger: 'axis', valueFormatter: (v) => `${v}${unit}` },
    legend: { show: series.length > 1, top: 0, textStyle: { fontSize: 11, color: '#64748b' } },
    xAxis: {
      type: 'category', boundaryGap: isBar, data: labels,
      axisLine: axisStyle.axisLine, axisLabel: { ...axisStyle.axisLabel, hideOverlap: true }
    },
    yAxis: {
      type: 'value', min: 0, axisLine: { show: false },
      axisLabel: { ...axisStyle.axisLabel, formatter: `{value}${unit}` },
      splitLine: axisStyle.splitLine
    },
    series: series.map((s) => {
      const color = colorOf(s)
      const base = { name: s.name, data: s.data, type: isBar ? 'bar' : 'line' }
      if (isBar) return {
        ...base, barMaxWidth: 22,
        label: { show: true, position: 'top', fontSize: 10, color: '#64748b', formatter: (p) => `${p.value}${unit}` },
        itemStyle: { color, borderRadius: [3, 3, 0, 0] }
      }
      return {
        ...base, smooth: true, symbol: isArea ? 'none' : 'circle',
        symbolSize: 5, showSymbol: labels.length <= 6,
        lineStyle: { width: 1.8, color },
        areaStyle: isArea ? { opacity: 0.18, color } : undefined,
        endLabel: { show: true, color, fontSize: 11, fontWeight: 600, formatter: (p) => `${p.value}${unit}` },
        labelLayout: { hideOverlap: true },
        markPoint: labels.length > 6 ? {
          symbol: 'circle', symbolSize: 30,
          itemStyle: { color: '#475467' },
          label: { color: '#fff', fontSize: 10, formatter: (p) => `${p.value}${unit}` },
          data: [{ type: 'max', name: '峰值' }]
        } : undefined
      }
    })
  }
}

const compactNum = (v) => {
  const n = Number(v) || 0
  return n >= 10000 ? `${(n / 10000).toFixed(1)}万` : n.toLocaleString('zh-CN')
}

// 趋势图横轴：24 小时看时分，7 天看「日期 时」，30 天只看日期。
function bucketLabel(ts, windowSec) {
  const d = new Date(ts)
  const p = (n) => String(n).padStart(2, '0')
  if (windowSec <= 26 * 3600) return `${p(d.getHours())}:${p(d.getMinutes())}`
  if (windowSec <= 8 * 86400) return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}时`
  return `${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

// 每秒量：按当前分桶粒度折算（24h=1 小时桶，7d=6 小时，30d=1 天）。
const epsText = (count, stepSec) => {
  const v = (Number(count) || 0) / (stepSec || 3600)
  if (v >= 10) return v.toFixed(0)
  if (v >= 1) return v.toFixed(1)
  return v.toFixed(2)
}

// 占比图：中心直接显示总量，右侧图例逐项显示数值与百分比，不用 hover 也能读数。
// compact 给首页四分之一宽的小卡用：横向柱状图压窄左侧留白，避免标签把图挤没。
function shareOption(entries, type = 'pie', compact = false) {
  const colors = entries.map((e, i) => e.color || ['#2563eb', '#7c3aed', '#0891b2', '#059669', '#f59e0b', '#94a3b8'][i % 6])
  const total = entries.reduce((sum, e) => sum + (Number(e.value) || 0), 0)
  if (type === 'bar' || type === 'bar-h') {
    const horizontal = type === 'bar-h'
    const items = [...entries].sort((a, b) => a.value - b.value)
    return {
      grid: horizontal
        ? { left: compact ? 80 : 96, right: compact ? 36 : 44, top: 4, bottom: compact ? 24 : 20 }
        : { left: 40, right: 16, top: 12, bottom: 56 },
      tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
      xAxis: horizontal
        ? {
          type: 'value', minInterval: 1, axisLine: { show: false }, splitLine: axisStyle.splitLine,
          axisLabel: {
            ...axisStyle.axisLabel, fontSize: compact ? 10 : 11,
            // 窄卡里 20,000 这种刻度会挤，超过千位改成 20k。
            formatter: compact ? (v) => (v >= 10000 ? `${Math.round(v / 1000)}k` : v >= 1000 ? `${(v / 1000).toFixed(1).replace('.0', '')}k` : `${v}`) : undefined
          }
        }
        : { type: 'category', data: items.map((e) => e.name), axisLine: axisStyle.axisLine, axisLabel: { ...axisStyle.axisLabel, interval: 0, rotate: items.length > 5 ? 24 : 0 } },
      yAxis: horizontal
        ? { type: 'category', data: items.map((e) => e.name), axisLine: axisStyle.axisLine, axisLabel: { ...axisStyle.axisLabel, fontSize: compact ? 11 : 12 } }
        : { type: 'value', minInterval: 1, axisLine: { show: false }, axisLabel: axisStyle.axisLabel, splitLine: axisStyle.splitLine },
      series: [{
        type: 'bar', data: items.map((e, i) => ({ value: e.value, itemStyle: { color: colors[i], borderRadius: horizontal ? [0, 3, 3, 0] : [3, 3, 0, 0] } })),
        label: { show: true, position: horizontal ? 'right' : 'top', fontSize: compact ? 10 : 11, fontWeight: 600, color: '#475467', formatter: (p) => `${p.value}` },
        barMaxWidth: compact ? 16 : 22
      }]
    }
  }
  return {
    tooltip: { trigger: 'item', formatter: '{b}: {c} ({d}%)' },
    title: {
      text: compactNum(total), subtext: '总计',
      left: '31%', top: '39%', textAlign: 'center',
      textStyle: { fontSize: 19, fontWeight: 700, color: '#1e293b' },
      subtextStyle: { fontSize: 11, color: '#94a3b8', lineHeight: 16 },
      itemGap: 2
    },
    legend: {
      orient: 'vertical', right: 2, top: 'middle', icon: 'circle', itemWidth: 8, itemHeight: 8,
      type: entries.length > 7 ? 'scroll' : 'plain',
      formatter: (name) => {
        const e = entries.find((x) => x.name === name)
        if (!e) return name
        return `${name}  ${compactNum(e.value)} (${total ? Math.round((Number(e.value) || 0) / total * 100) : 0}%)`
      },
      textStyle: { fontSize: 11, color: '#64748b' }
    },
    series: [{
      type: 'pie',
      radius: type === 'rose' ? ['20%', '54%'] : ['38%', '58%'],
      center: ['31%', '50%'],
      roseType: type === 'rose' ? 'radius' : undefined,
      itemStyle: { borderColor: '#fff', borderWidth: 2 },
      label: { show: false },
      labelLine: { show: false },
      data: entries.map((e, i) => ({ name: e.name, value: e.value, itemStyle: { color: colors[i] } }))
    }]
  }
}

// ---------------- 主机健康判定 ----------------
function hostHealth(h) {
  if (h.status !== 'online') return { key: 'offline', text: '离线', color: '#94a3b8', score: 1000 }
  const peak = Math.max(Number(h.cpu_pct) || 0, Number(h.mem_pct) || 0, Number(h.disk_pct) || 0)
  if (peak >= 85) return { key: 'bad', text: '压力过高', color: '#dc2626', score: 900 + peak }
  if (peak >= 70) return { key: 'warn', text: '压力偏高', color: '#d97706', score: 800 + peak }
  return { key: 'ok', text: '正常', color: '#16a34a', score: peak }
}

function HealthBar({ pct }) {
  const p = Math.max(0, Math.min(100, Number(pct) || 0))
  const tone = p >= 85 ? '#dc2626' : p >= 70 ? '#f59e0b' : '#2563eb'
  return (
    <div className="ll-health">
      <span className="ll-bar"><i style={{ width: `${p > 0 ? Math.max(2, p) : 0}%`, background: tone }} /></span>
      <span className="v">{p > 0 && p < 1 ? '<1%' : `${Math.round(p)}%`}</span>
    </div>
  )
}

// 关键指标卡：大数字 + 状态色调 + 一行明细，投屏时一眼可读。
function KpiShell({ tone = 'blue', icon, label, sub, children, onClick, className = '' }) {
  return (
    <div className={`ll-kpi ll-kpi-${tone}${onClick ? ' clickable' : ''}${className ? ` ${className}` : ''}`} onClick={onClick}>
      <div className="ll-kpi-top">
        <span className="ll-kpi-ico">{icon}</span>
        <span className="ll-kpi-label">{label}</span>
        {sub && <span className="ll-kpi-sub">{sub}</span>}
      </div>
      {children}
    </div>
  )
}

const pctText = (v) => {
  const p = Number(v) || 0
  return p > 0 && p < 1 ? '<1%' : `${Math.round(p)}%`
}
const shortBps = (v) => {
  const n = Number(v || 0)
  if (n < 1024) return `${Math.round(n)}B`
  if (n < 1024 ** 2) return `${(n / 1024).toFixed(n < 10240 ? 1 : 0)}K`
  return `${(n / 1024 ** 2).toFixed(1)}M`
}

// 主机监控：以整体健康状态为主视觉（健康 / 存在异常 / 存在离线 / 全部离线），
// 台数只作补充说明，底部三格细分正常 / 状态异常 / 异常离线；未接入时仍展示 0 台引导接入。
function HostMonitorKpi({ total, ok, warn, off, onClick }) {
  const bad = warn + off > 0
  let stateText = '健康'
  let stateCls = ' is-ok'
  if (total > 0 && bad) {
    if (off >= total) { stateText = '全部离线'; stateCls = ' is-bad' }
    else if (off > 0) { stateText = '存在离线'; stateCls = ' is-bad' }
    else { stateText = '存在异常'; stateCls = ' is-warn' }
  }
  if (total === 0) {
    return (
      <KpiShell tone="blue" icon={<CloudServerOutlined />} label="主机监控" onClick={onClick}>
        <div className="ll-kpi-main">
          <span className="ll-kpi-val is-none">暂无</span>
        </div>
      </KpiShell>
    )
  }
  return (
    <KpiShell tone={bad ? 'orange' : 'green'} icon={<CloudServerOutlined />} label="主机监控" onClick={onClick}>
      <div className="ll-host-state">
        <i className={`ll-host-dot${stateCls}`} />
        <span className={`ll-host-state-txt${stateCls}`}>{stateText}</span>
      </div>
      <div className="ll-kpi-foot">
        <div className="ll-host-stats">
          <div className={ok > 0 ? 'ok' : 'zero'}><span>正常</span><b>{ok}</b></div>
          <div className={warn > 0 ? 'warn' : 'zero'}><span>状态异常</span><b>{warn}</b></div>
          <div className={off > 0 ? 'off' : 'zero'}><span>异常离线</span><b>{off}</b></div>
        </div>
      </div>
    </KpiShell>
  )
}

// 日志吞吐：所选范围的总量 + 每秒（当前 / 峰值），不再展示错误日志这类派生数字。
function FlowKpi({ total, now, peak, sub, onClick }) {
  return (
    <KpiShell tone="blue" icon={<FileTextOutlined />} label="日志吞吐" sub={sub} onClick={onClick}>
      <div className="ll-kpi-main">
        <span className="ll-kpi-val">{compactNum(total)}</span>
        <span className="ll-kpi-unit">条</span>
      </div>
      <div className="ll-kpi-foot">
        <div className="ll-flow-stats">
          <div><span>当前</span><b>{now}<small>条/秒</small></b></div>
          <div><span>峰值</span><b>{peak}<small>条/秒</small></b></div>
        </div>
      </div>
    </KpiShell>
  )
}

// TOP5 排行卡：名次、名称、占比条、数量，四张卡共用一套排版。
function TopRank({ title, items, onClick, extra, empty = '暂无数据' }) {
  const max = items[0]?.value || 1
  return (
    <Card className="ll-card ll-top-card" size="small" style={{ height: '100%' }}
      title={title} extra={extra}>
      {items.length === 0
        ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={empty} style={{ padding: '26px 0' }} />
        : items.map((it, i) => (
          <div className="ll-top-row" key={it.key ?? it.name} onClick={onClick}
            style={onClick ? { cursor: 'pointer' } : undefined}>
            <span className={`rank r${i + 1}`}>{i + 1}</span>
            <span className="nm" title={it.name}>{it.name}</span>
            <div className="ll-bar"><i style={{ width: `${Math.max(2, (it.value / max) * 100)}%`, background: it.color || (i === 0 ? '#dc2626' : i < 3 ? '#f97316' : '#2563eb') }} /></div>
            <span className="cnt">{compactNum(it.value)}</span>
          </div>
        ))}
    </Card>
  )
}

// 事件中心 / 安全中心：各占一块，只放待处理数量与处置进度，细节进对应中心看。
function CountKpi({ icon, label, sub, count, unit = '条', stats = [], danger = false, onClick }) {
  const hot = count > 0
  return (
    <KpiShell icon={icon} label={label} sub={sub} onClick={onClick}>
      <div className="ll-kpi-main">
        <span className={`ll-kpi-val${hot ? (danger ? ' is-bad' : ' is-warn') : ''}`}>{compactNum(count)}</span>
        <span className="ll-kpi-unit">{unit}</span>
      </div>
      <div className="ll-kpi-foot">
        <div className="ll-kpi-meta">
          {stats.map((s) => <span key={s.k}>{s.k} <b>{compactNum(s.v)}</b></span>)}
        </div>
      </div>
    </KpiShell>
  )
}

// 当前设备状态：平台所在宿主机的实时 CPU / 内存 / 磁盘 / 网络。
// 四行对齐的指标条：左侧图标+名称、中间占用进度条、右侧数值，告警只用颜色区分。
function DeviceKpi({ host }) {
  if (!host) {
    return (
      <KpiShell tone="blue" icon={<DashboardOutlined />} label="当前设备状态">
        <div className="ll-kpi-foot" style={{ marginTop: 'auto' }}>
          <div className="ll-kpi-hint">本机指标采集未启用</div>
        </div>
      </KpiShell>
    )
  }
  const items = [
    { k: 'CPU', pct: host.cpu_pct, text: pctText(host.cpu_pct), ico: <ApiOutlined />, tip: `${host.hostname || '本机'} · ${host.cores || '-'} 核 · 负载 ${host.load1 ?? 0}` },
    { k: '内存', pct: host.mem_pct, text: pctText(host.mem_pct), ico: <ThunderboltOutlined />, tip: `已用 ${fmtBytes(host.mem_used)} / ${fmtBytes(host.mem_total)}` },
    { k: '磁盘', pct: host.disk_pct, text: pctText(host.disk_pct), ico: <HddOutlined />, tip: `${host.disk_mount || '/'} 已用 ${fmtBytes(host.disk_used)} / ${fmtBytes(host.disk_total)}` },
    { k: '网络', pct: host.net_pct, net: true, text: `↓${shortBps(host.net_rx_bps)} ↑${shortBps(host.net_tx_bps)}`, ico: <GlobalOutlined />, tip: `下行 ${fmtBps(host.net_rx_bps)} · 上行 ${fmtBps(host.net_tx_bps)}` }
  ]
  return (
    <KpiShell tone="blue" icon={<DashboardOutlined />} label="当前设备状态">
      <div className="ll-device-list">
        {items.map((it) => {
          const p = Math.max(0, Math.min(100, Number(it.pct) || 0))
          // 与主机详情同一档阈值：≥90 告警、≥75 偏高。
          const tone = p >= 90 ? 'bad' : p >= 75 ? 'warn' : ''
          return (
            <Tooltip key={it.k} title={it.tip} placement="top">
              <div className={`ll-dev-row${it.net ? ' is-net' : ''}`}>
                <span className="k">{it.ico}{it.k}</span>
                {!it.net && (
                  <span className="bar">
                    <i className={tone} style={{ width: `${p > 0 ? Math.max(2, p) : 0}%` }} />
                  </span>
                )}
                <b className={`v ${tone}`}>{it.text}</b>
              </div>
            </Tooltip>
          )
        })}
      </div>
    </KpiShell>
  )
}

// ---------------- 主页面 ----------------
export default function Overview() {
  const brand = useBrand()
  const [data, setData] = useState(null)
  const [error, setError] = useState('')
  const [layout, setLayout] = useState(() => loadLayout())
  const [range, setRange] = useState(() => loadRange())
  const [fullscreen, setFullscreen] = useState(false)
  const [configOpen, setConfigOpen] = useState(false)
  const [lastUpdated, setLastUpdated] = useState(null)
  const [vw, setVw] = useState(() => (typeof window === 'undefined' ? 1440 : window.innerWidth))
  const [vh, setVh] = useState(() => (typeof window === 'undefined' ? 1080 : window.innerHeight))
  const boardRef = useRef(null)
  const navigate = useNavigate()

  // 常规 20s；全屏投屏时 10s 刷新，方便大屏常驻展示。
  const intervalMs = fullscreen ? 10000 : 20000
  const load = useCallback(() => api(`/overview?range=${range}`)
    .then((d) => { setData(d); setLastUpdated(new Date()); setError('') })
    .catch((e) => setError(e.message)), [range])
  useEffect(() => {
    load()
    const t = setInterval(load, intervalMs)
    return () => clearInterval(t)
  }, [load, intervalMs])

  useEffect(() => {
    const onChange = () => setFullscreen(!!document.fullscreenElement)
    document.addEventListener('fullscreenchange', onChange)
    return () => document.removeEventListener('fullscreenchange', onChange)
  }, [])

  // 看板栅格随窗口收窄：>1400 用 24 栅格（四块一行），其余用 12 栅格（两块一行），
  // 820 以下每块整行。span 在渲染时按当前栅格截断，避免 span 24 把隐式列撑出来。
  useEffect(() => {
    const onResize = () => { setVw(window.innerWidth); setVh(window.innerHeight) }
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])
  // 60 栅格能被 2/3/4/5/6 整除：第一排 5 块、第二排 3~4 块都能严格等宽铺满整行。
  const cols = vw > 1400 ? 60 : 12
  const spanFor = (span) => (vw <= 820 ? 12 : Math.min(span, cols))

  const toggleFullscreen = async () => {
    const el = boardRef.current
    if (!el) return
    try {
      if (document.fullscreenElement) await document.exitFullscreen()
      else await el.requestFullscreen()
    } catch { /* 浏览器不支持或用户拒绝时保持原状 */ }
  }

  useEffect(() => {
    const sync = (e) => {
      if (e && e.type === 'storage' && e.key && e.key !== LS_KEY) return
      setLayout(loadLayout())
    }
    window.addEventListener('ll-layout-changed', sync)
    window.addEventListener('storage', sync)
    return () => {
      window.removeEventListener('ll-layout-changed', sync)
      window.removeEventListener('storage', sync)
    }
  }, [])

  const setChartType = (id, type) => {
    // 图表类型改在内存里即可，不写回布局：刷新后跟随自定义看板里的配置。
    setLayout((l) => ({ ...l, chartTypes: { ...l.chartTypes, [id]: type } }))
  }

  // 时间范围变化：记住选择，并立刻重新拉数（不用等下一次轮询）。
  const changeRange = (v) => {
    if (v === range) return
    setRange(v)
    saveRange(v)
  }

  const cards = useMemo(() => {
    if (!data) return []
    return layout.order
      .filter((id) => layout.visible[id])
      .map((id) => {
        const def = DEF_BY_ID[id]
        return def ? {
          ...def,
          span: layout.widths[id] || def.span,
          chartType: layout.chartTypes[id] || def.chartTypes?.[0]
        } : null
      })
      .filter(Boolean)
  }, [data, layout])

  // 一行没填满（比如关掉「安全风险趋势」后第二行只剩 3 张）时，按看板行把整行铺满，
  // 三张图自动变成三连；关掉某张也不会让下一行的卡顶上来。
  const gridCards = useMemo(() => layoutRows(cards, cols), [cards, cols])

  if (error) return <Alert type="error" showIcon message={error} />
  if (!data) return <div style={{ padding: 80, textAlign: 'center' }}><Spin size="large" /></div>

  const lic = data.license || {}
  const mon = data.monitor || {}
  const ingest = mon.ingest || {}
  const storage = mon.storage || {}
  const byRisk = data.logs?.by_risk || {}
  const riskHigh = Object.entries(byRisk).reduce((s, [k, v]) => s + (Number(k) >= 5 ? (v || 0) : 0), 0)
  const eventNew = data.events?.new || 0
  const quotaPct = lic.max_hosts ? Math.round((lic.used / lic.max_hosts) * 100) : 0

  // 顶部时间范围：窗口、分桶粒度、横轴格式全部由后端返回的 range 决定。
  const rangeSec = data.range?.window_sec || 86400
  const stepSec = data.range?.step_sec || 3600
  const rLabel = rangeLabel(rangeSec)
  const axisLabel = (ts) => bucketLabel(ts, rangeSec)

  const tl = data.logs?.timeline || []
  const tlPeak = tl.reduce((m, p) => Math.max(m, p.count || 0), 0)
  const tlLast = tl.length ? tl[tl.length - 1].count : 0
  // 每秒量按分桶粒度折算：当前 = 最后一个桶，峰值 = 窗口内最高桶。
  const nowEps = epsText(tlLast, stepSec)
  const peakEps = epsText(tlPeak, stepSec)
  const timelineOption = trendOption({
    labels: tl.map((p) => axisLabel(p.ts)),
    series: [{ name: '日志量', data: tl.map((p) => p.count), color: '#2563eb' }],
    type: layout.chartTypes['chart-timeline'] || 'line'
  })
  const riskEntries = Object.entries(byRisk)
    .sort((a, b) => Number(a[0]) - Number(b[0]))
    .map(([k, v]) => ({ name: riskName(k), value: v, color: RISK_COLORS[Number(k)] || '#94a3b8' }))
  const riskOption = shareOption(riskEntries, layout.chartTypes['chart-risk'] || 'bar-h')

  const catEntries = Object.entries(data.logs?.by_category || {}).map(([k, v]) => ({
    name: CATEGORY_LABEL[k] || k, value: v, color: CATEGORY_COLOR[k]
  }))
  const categoryOption = shareOption(catEntries, layout.chartTypes['chart-category'] || 'bar', true)
  const sevEntries = Object.entries(data.logs?.by_severity || {}).map(([k, v]) => ({
    key: k, name: severityLabel(k), value: v, level: SEVERITY_LEVEL[String(k).toLowerCase()],
    color: { emergency: '#dc2626', alert: '#ef4444', critical: '#f43f5e', error: '#ea580c', warning: '#f59e0b', notice: '#2563eb', info: '#0891b2', debug: '#94a3b8' }[k]
  }))
  const severityOption = shareOption(sevEntries, layout.chartTypes['chart-severity'] || 'pie')

  // 安全风险趋势：安全类告警（与安全中心同口径），窗口与日志趋势一致。
  const alertTrend = data.trend || []
  const securityOption = trendOption({
    labels: alertTrend.map((p) => axisLabel(p.ts)),
    series: [{ name: '安全告警', data: alertTrend.map((p) => p.count), color: '#dc2626' }],
    type: layout.chartTypes['chart-security'] || 'line'
  })
  const allAlertTrend = data.trend_all || []
  const alertOption = trendOption({
    labels: allAlertTrend.map((p) => axisLabel(p.ts)),
    series: [{ name: '告警', data: allAlertTrend.map((p) => p.count), color: '#dc2626' }],
    type: layout.chartTypes['chart-alerts'] || 'line'
  })
  // 事件数量趋势
  const eventTrend = data.event_trend || []
  const eventTrendOption = trendOption({
    labels: eventTrend.map((p) => axisLabel(p.ts)),
    series: [{ name: '事件', data: eventTrend.map((p) => p.count), color: '#7c3aed' }],
    type: layout.chartTypes['chart-events'] || 'line'
  })

  // ---- 四张 TOP5 排行 ----
  const topAssets = (data.logs?.by_host || []).slice(0, 5)
    .map((h) => ({ key: h.hostname || '未知主机', name: h.hostname || '未知主机', value: h.count }))
  const topEvents = (data.logs?.top_events || []).slice(0, 5)
    .map((e) => ({ key: e.event, name: eventLabel(e.event), value: e.count }))
  // 日志等级 TOP5：名称统一成「L5 高级风险」这种口径，和列表、详情、安全等级排行一致。
  const topLevels = [...sevEntries].filter((e) => e.value > 0).sort((a, b) => b.value - a.value).slice(0, 5)
    .map((e) => ({
      key: e.key, name: Number.isInteger(e.level) ? `L${e.level} ${LOG_LEVEL_LABEL[e.level] || '风险'}` : e.name,
      value: e.value, color: e.color
    }))
  const topSecLevels = Object.entries(data.alert_levels || {})
    .filter(([, v]) => v > 0)
    .sort((a, b) => b[1] - a[1])
    .slice(0, 5)
    .map(([k, v]) => {
      const lv = Number(k)
      return { key: k, name: `L${lv} ${LOG_LEVEL_LABEL[lv] || '风险'}`, value: v, color: RISK_COLORS[lv] || '#94a3b8' }
    })

  const hosts = data.host_list || []
  const ranked = hosts.map((h) => ({ ...h, health: hostHealth(h) }))
    .sort((a, b) => b.health.score - a.health.score)
  const abnormalHosts = ranked.filter((h) => h.health.key !== 'ok')
  const hostRows = (abnormalHosts.length ? abnormalHosts : ranked.slice(0, 5)).slice(0, 8)
  // 主机状态分项：正常 / 资源压力异常（在线但占用偏高）/ 离线。首页只展示非零项。
  const hostStats = ranked.reduce((acc, h) => {
    if (h.health.key === 'offline') acc.off += 1
    else if (h.health.key === 'ok') acc.ok += 1
    else acc.warn += 1
    return acc
  }, { ok: 0, warn: 0, off: 0 })

  // 第二行关掉事件趋势后只剩两张图，宽度各占半行；高度按「首页/全屏一屏放得下」收一档。
  // 明细行默认收起后只剩三行：图表吃下释放出来的高度，1920×1080 正好铺满一屏；
  // 矮屏按高度差收窄，≤950px 的紧凑模式由 CSS 压缩指标/TOP 行，图表维持较大尺寸。
  const shortBy = Math.max(0, 1116 - vh - 32)
  // 中间图表收矮、底部 TOP5 加高：让两块的视觉重量接近，同时仍在一屏内。
  const chartH = vh <= 950
    ? (fullscreen ? 235 : 225)
    : Math.max(260, (fullscreen ? 322 : 316) - shortBy)

  const render = (card) => {
    const typeCtrl = card.chartTypes ? (
      <Select size="small" style={{ width: 96 }} value={card.chartType}
        onChange={(v) => setChartType(card.id, v)}
        options={card.chartTypes.map((t) => ({ value: t, label: TYPE_LABEL[t] || t }))} />
    ) : null

    switch (card.id) {
      // -------- 关键指标 --------
      case 'kpi-hosts':
        return <HostMonitorKpi total={data.hosts.total} ok={hostStats.ok} warn={hostStats.warn}
          off={hostStats.off} onClick={() => navigate('/hosts')} />
      case 'kpi-throughput':
        return <FlowKpi total={data.logs?.total || 0} now={nowEps} peak={peakEps} sub={rLabel}
          onClick={() => navigate('/logs')} />
      case 'kpi-events':
        return <CountKpi icon={<AlertOutlined />} label="事件中心" sub="未读"
          count={eventNew} onClick={() => navigate('/events')}
          stats={[{ k: '已读', v: data.events?.read || 0 }, { k: '已处置', v: data.events?.acked || 0 }]} />
      case 'kpi-security':
        return <CountKpi icon={<SafetyCertificateOutlined />} label="安全中心" sub="待处置" danger
          count={data.alerts?.open || 0} onClick={() => navigate('/alerts')}
          stats={[{ k: '已认领', v: data.alerts?.acked || 0 }, { k: '已处置', v: data.alerts?.resolved || 0 }]} />
      case 'kpi-device':
        return <DeviceKpi host={data.host} />

      // -------- 趋势图表（全部跟随顶部时间范围） --------
      case 'chart-timeline':
        return <Card className="ll-card" size="small" title={card.title} style={{ height: '100%' }}
          extra={<Space size={6}><Text type="secondary" style={{ fontSize: 10.5 }}>峰值 {compactNum(tlPeak)}</Text>{typeCtrl}</Space>}>
          {tl.length ? <Chart option={timelineOption} height={chartH} /> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={`${rLabel}没有日志`} style={{ padding: '60px 0' }} />}
        </Card>
      case 'chart-category':
        return <Card className="ll-card" size="small" title={card.title} style={{ height: '100%' }}
          extra={typeCtrl}>
          {catEntries.length ? <Chart option={categoryOption} height={chartH} /> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={`${rLabel}没有日志`} style={{ padding: '52px 0' }} />}
        </Card>
      case 'chart-events':
        return <Card className="ll-card" size="small" title={card.title} style={{ height: '100%' }}
          extra={<Space size={6}><Text type="secondary" style={{ fontSize: 10.5 }}>共 {compactNum(eventTrend.reduce((s, p) => s + (p.count || 0), 0))} 条</Text>{typeCtrl}</Space>}>
          {eventTrend.length ? <Chart option={eventTrendOption} height={chartH} />
            : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={`${rLabel}没有事件`} style={{ padding: '52px 0' }} />}
        </Card>
      case 'chart-security':
        return <Card className="ll-card" size="small" title={card.title} style={{ height: '100%' }}
          extra={<Space size={6}><Text type="secondary" style={{ fontSize: 10.5 }}>共 {compactNum(alertTrend.reduce((s, p) => s + (p.count || 0), 0))} 条</Text>{typeCtrl}</Space>}>
          {alertTrend.length ? <Chart option={securityOption} height={chartH} />
            : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={`${rLabel}没有安全告警`} style={{ padding: '52px 0' }} />}
        </Card>
      case 'chart-risk':
        return <Card className="ll-card" size="small" title={card.title} style={{ height: '100%' }}
          extra={<Space size={6}><Text type="secondary" style={{ fontSize: 10.5 }}>高危以上 {riskHigh}</Text>{typeCtrl}</Space>}>
          {riskEntries.length ? <Chart option={riskOption} height={chartH} /> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无风险数据" style={{ padding: '52px 0' }} />}
        </Card>
      case 'chart-alerts':
        return <Card className="ll-card" size="small" title={card.title} style={{ height: '100%' }} extra={typeCtrl}>
          {allAlertTrend.length ? <Chart option={alertOption} height={chartH} /> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无告警" style={{ padding: '52px 0' }} />}
        </Card>
      case 'chart-severity':
        return <Card className="ll-card" size="small" title={card.title} style={{ height: '100%' }} extra={typeCtrl}>
          {sevEntries.length ? <Chart option={severityOption} height={chartH} /> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无日志" style={{ padding: '52px 0' }} />}
        </Card>

      // -------- TOP5 排行（全部按时间范围统计） --------
      case 'top-assets':
        return <TopRank title={card.title} items={topAssets} empty={`${rLabel}没有日志`}
          extra={<a onClick={() => navigate('/hosts')}>主机列表</a>} />
      case 'top-events':
        return <TopRank title={card.title} items={topEvents} empty={`${rLabel}没有事件归类`}
          extra={<a onClick={() => navigate('/logs')}>查看日志</a>} />
      case 'top-levels':
        return <TopRank title={card.title} items={topLevels} empty={`${rLabel}没有日志`}
          extra={<a onClick={() => navigate('/logs')}>查看日志</a>} />
      case 'top-seclevels':
        return <TopRank title={card.title} items={topSecLevels} empty={`${rLabel}没有安全告警`}
          extra={<a onClick={() => navigate('/alerts')}>安全中心</a>} />

      // -------- 监控明细 --------
      case 'panel-ingest': {
        const recv = ingest.received || 0
        const ins = ingest.inserted || 0
        const fail = ingest.failed || 0
        const drop = ingest.dropped || 0
        const okRate = recv ? Math.round(ins / recv * 100) : 100
        const uptime = ingest.uptime_sec || 0
        const rate = uptime ? (ins / uptime).toFixed(2) : '0'
        return <Card className="ll-card" size="small" style={{ height: '100%' }}
          title={<Space size={8}><span>数据接入健康</span>
            <Badge status={ingest.enabled ? (fail + drop > 0 ? 'warning' : 'processing') : 'default'}
              text={ingest.enabled ? (fail + drop > 0 ? '存在丢弃' : '接收正常') : '未启用'} />
          </Space>}
          extra={<a onClick={() => navigate('/ingest')}>接入管理</a>}>
          <div className="ll-monitor-figures">
            <div><span>已接收</span><b>{compactNum(recv)}</b></div>
            <div><span>已入库</span><b className="ok">{compactNum(ins)}</b></div>
            <div><span>入库速率</span><b>{rate}<small> 条/秒</small></b></div>
            <div><span>成功率</span><b className={okRate < 99 ? 'bad' : 'ok'}>{okRate}<small>%</small></b></div>
          </div>
          <div className="ll-monitor-lines">
            <div><span>失败 / 丢弃</span><b className={fail + drop > 0 ? 'bad' : ''}>{fail} / {drop}</b></div>
            <div><span>队列积压</span><b className={ingest.queue_depth > 0 ? 'warn' : ''}>{ingest.queue_depth || 0}</b></div>
            <div><span>最近一条</span><b>{ingest.last_message_at && new Date(ingest.last_message_at).getFullYear() > 2000 ? fmtAgo(ingest.last_message_at) : '暂无'}</b></div>
            <div><span>来源 IP</span><b className="ll-mono">{ingest.last_source_ip || '—'}</b></div>
          </div>
          <Text type="secondary" style={{ fontSize: 11 }}>
            运行 {Math.floor(uptime / 3600)} 小时 {Math.floor((uptime % 3600) / 60)} 分 · syslog 监听{ingest.enabled ? '中' : '未开启'}
          </Text>
        </Card>
      }
      case 'panel-hosts':
        return <Card className="ll-card" size="small" style={{ height: '100%' }}
          title={<Space size={8}>
            <span>{abnormalHosts.length ? '异常主机水位' : '主机资源水位'}</span>
            <Text type="secondary" style={{ fontSize: 11.5, fontWeight: 400 }}>
              {abnormalHosts.length ? `${abnormalHosts.length} 台异常 · 优先展示` : '全部正常 · 按资源占用排序'}
            </Text>
          </Space>}
          extra={<a onClick={() => navigate('/hosts')}>全部主机</a>}
          styles={{ body: { padding: 0 } }}>
          <Table size="small" rowKey="id" pagination={false} dataSource={hostRows}
            onRow={(r) => ({ onDoubleClick: () => navigate(`/hosts/${r.id}`), style: { cursor: 'pointer' } })}
            locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有主机接入，按「收发管理 → 接入指南」安装 Agent" /> }}
            columns={[
              {
                title: '主机', dataIndex: 'hostname', width: 200,
                render: (v, r) => <div style={{ lineHeight: 1.35 }}>
                  <div style={{ fontWeight: 500 }}>{v || '-'}</div>
                  <div style={{ color: '#94a3b8', fontSize: 11.5 }}>{r.ip || '-'}{r.mode === 'syslog' ? ' · 仅日志' : ''}</div>
                </div>
              },
              {
                title: '状态', dataIndex: 'status', width: 96,
                render: (_, r) => <span>
                  <i className="ll-dot" style={{ background: r.health.color, marginRight: 6 }} />
                  <span style={{ fontSize: 12, color: r.health.color }}>{r.health.text}</span>
                </span>
              },
              { title: 'CPU', dataIndex: 'cpu_pct', width: 140, render: (v) => <HealthBar pct={v} /> },
              { title: '内存', dataIndex: 'mem_pct', width: 140, render: (v) => <HealthBar pct={v} /> },
              { title: '磁盘', dataIndex: 'disk_pct', width: 140, render: (v) => <HealthBar pct={v} /> },
              { title: '最近上报', dataIndex: 'last_seen', width: 104, render: (v) => <span style={{ color: '#64748b', fontSize: 12 }}>{v ? fmtAgo(v) : '从未上报'}</span> }
            ]} />
        </Card>
      case 'panel-alerts':
        return <Card className="ll-card" size="small" style={{ height: '100%' }}
          title={<Space size={8}><span className="ll-live-dot" />实时告警</Space>}
          extra={<a onClick={() => navigate('/alerts')}>全部安全事件</a>}
          styles={{ body: { padding: 0 } }}>
          <div className="ll-alert-feed">
            {(data.recent || []).length === 0 && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="当前没有未处置告警" />}
            {(data.recent || []).map((a) => (
              <div className="ll-alert-item" key={a.id} onClick={() => navigate(`/alerts/${a.id}`)}>
                <Tag color={SEVERITY_COLOR[a.severity]} className="ll-alert-sev">{severityLabel(a.severity)}</Tag>
                <div className="ll-alert-body">
                  <div className="ll-alert-title">{a.title}</div>
                  <div className="ll-alert-meta">{a.hostname || '—'} · 命中 {a.hit_count || 0} 次 · {fmtAgo(a.last_seen)}</div>
                </div>
              </div>
            ))}
          </div>
        </Card>
      case 'panel-sources': {
        const sources = data.logs?.top_sources || []
        const max = sources[0]?.count || 1
        return <Card className="ll-card" size="small" style={{ height: '100%' }}
          title="高频来源地址" extra={<a onClick={() => navigate('/logs')}>查看日志</a>}>
          {sources.length === 0 && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无带源地址的日志" />}
          {sources.slice(0, 8).map((s, i) => (
            <div className="ll-source-row" key={s.name}>
              <span className="rank">{i + 1}</span>
              <span className="ip ll-mono" title={s.name}>{s.name}</span>
              <div className="ll-bar"><i style={{ width: `${s.count / max * 100}%`, background: i < 3 ? '#dc2626' : '#2563eb' }} /></div>
              <span className="cnt">{s.count}</span>
            </div>
          ))}
        </Card>
      }
      case 'panel-events':
        return <Card className="ll-card" size="small" style={{ height: '100%' }}
          title={<Space size={8}><span>最新事件</span>
            <Text type="secondary" style={{ fontSize: 11.5, fontWeight: 400 }}>最近 {(data.recent_events || []).length} 条 · 未读 {eventNew}</Text>
          </Space>}
          extra={<a onClick={() => navigate('/events')}>事件中心</a>}>
          {(data.recent_events || []).length === 0
            ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无事件，先添加订阅" style={{ padding: '30px 0' }} />
            : <Row gutter={[10, 10]}>
              {(data.recent_events || []).slice(0, 8).map((e) => (
                <Col xs={24} sm={12} lg={8} xxl={6} key={e.id}>
                  <div className="ll-event-tile" onClick={() => navigate('/events')}>
                    <div className="ttl">{e.title}</div>
                    <div className="meta">
                      <span>{e.hostname || '—'} · {fmtAgo(e.created_at)}</span>
                      <Tag color={e.status === 'new' ? 'red' : e.status === 'acked' ? 'green' : 'default'} style={{ marginInlineEnd: 0 }}>
                        {{ new: '未读', read: '已读', acked: '已处置' }[e.status] || e.status}
                      </Tag>
                    </div>
                  </div>
                </Col>
              ))}
            </Row>}
        </Card>
      case 'panel-top-events':
        return <Card className="ll-card" size="small" title="高频事件 Top 8">
          <Row gutter={[12, 12]}>
            {(data.logs.top_events || []).map((e) => (
              <Col xs={12} md={6} key={e.event}>
                <div style={{ background: '#f8fafc', borderRadius: 10, padding: '10px 12px' }}>
                  <div style={{ color: '#334155', fontSize: 13 }}>{eventLabel(e.event)}</div>
                  <div className="ll-mono" style={{ color: '#94a3b8', fontSize: 11 }}>{e.event}</div>
                  <div style={{ fontSize: 20, fontWeight: 700 }}>{e.count}</div>
                </div>
              </Col>
            ))}
            {(data.logs.top_events || []).length === 0 && (
              <Col span={24}><Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无事件" /></Col>
            )}
          </Row>
        </Card>
      case 'panel-storage':
        return <Card className="ll-card" size="small" title="存储水位" extra={<a onClick={() => navigate('/settings?tab=storage')}>存储策略</a>}>
          <div className="ll-storage-dial">
            <Progress type="dashboard" percent={Math.round(storage.disk_pct || 0)} size={118}
              strokeColor={(storage.disk_pct || 0) >= 85 ? '#dc2626' : (storage.disk_pct || 0) >= 70 ? '#f59e0b' : '#2563eb'} />
            <div><b>{(storage.disk_pct || 0).toFixed(1)}%</b><span>磁盘已用</span></div>
          </div>
          <div className="ll-monitor-lines">
            <div><span>在线日志</span><b>{compactNum(storage.online_rows || 0)} 条 · {fmtBytes(storage.online_bytes || 0)}</b></div>
            <div><span>归档</span><b>{storage.archive_files || 0} 个 · {fmtBytes(storage.archive_bytes || 0)}</b></div>
            <div><span>最早在线</span><b>{storage.oldest || '—'}</b></div>
            <div><span>留存</span><b>在线 {storage.online_days || 0} 天 / 离线 {storage.offline_days || 0} 天</b></div>
          </div>
        </Card>
      case 'panel-license':
        return <Card className="ll-card" size="small" title="授权状态">
          <Space direction="vertical" size={6} style={{ width: '100%' }}>
            <div style={{ display: 'flex', justifyContent: 'space-between' }}>
              <Text strong>
                {editionShowCustomer(lic.edition) && lic.customer && lic.customer !== editionLabel(lic.edition)
                  ? lic.customer : editionLabel(lic.edition)}
              </Text>
              <Tag color={lic.edition === 'community' ? 'default' : 'blue'}>{editionLabel(lic.edition)}</Tag>
            </div>
            <Progress percent={quotaPct} size="small" status={quotaPct >= 100 ? 'exception' : 'active'} />
            <Text type="secondary" style={{ fontSize: 12 }}>
              已用资产 {lic.used} / {lic.max_hosts} 台（含 syslog 接入）
              {lic.expires_at ? ` · 到期 ${lic.expires_at}` : ' · 长期有效'}
            </Text>
          </Space>
        </Card>
      default:
        return null
    }
  }

  return (
    <div ref={boardRef} className={`ll-board${fullscreen ? ' ll-board-full' : ''}`}>
      <div className="ll-board-bar">
        <Space size={12} wrap>
          {/* 全屏后原生顶栏被盖住，这里在左侧补回品牌标识，和主机监控顶栏一致 */}
          {fullscreen && (
            <span className="ll-board-brand">
              <BrandMark brand={brand} className="ll-board-wordmark" />
              <span className="txt">
                <small>{brand.subtitle}</small>
              </span>
            </span>
          )}
          <span className="ll-live"><i className="ll-live-dot" />实时监控{fullscreen ? ' · 投屏模式' : ''}</span>
          <span className="ll-range-pick">
            <CalendarOutlined />
            <Segmented size="small" value={range} onChange={changeRange}
              options={RANGE_OPTIONS.map((o) => ({ label: o.label, value: o.value }))} />
          </span>
          {lastUpdated && <Text type="secondary" style={{ fontSize: 12 }}>{rLabel} · 更新于 {fmtTime(lastUpdated)}</Text>}
        </Space>
        <Space size={4}>
          <Text type="secondary" style={{ fontSize: 12, marginRight: 4 }}>每 {intervalMs / 1000} 秒刷新</Text>
          <Tooltip title="自定义看板">
            <Button type="text" size="small" icon={<AppstoreOutlined />} onClick={() => setConfigOpen(true)} />
          </Tooltip>
          <Tooltip title={fullscreen ? '退出全屏（Esc）' : '全屏投屏'}>
            <Button type="text" size="small"
              icon={fullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
              onClick={toggleFullscreen} />
          </Tooltip>
        </Space>
      </div>
      <div className="ll-dashboard-grid" style={{ gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))` }}>
        {gridCards.map((card) => (
          <div className="ll-dash-item" data-line={DEF_BY_ID[card.id]?.line}
            style={{ gridColumn: `span ${spanFor(card.span)}` }} key={card.id}>
            {render(card)}
          </div>
        ))}
      </div>
      <Drawer title="自定义看板" placement="right" width={440} open={configOpen}
        onClose={() => setConfigOpen(false)}>
        <BoardConfig />
      </Drawer>
    </div>
  )
}

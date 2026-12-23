import React from 'react'
import { Tag, Tooltip } from 'antd'
import {
  DashboardOutlined, DatabaseOutlined, SwapOutlined, HddOutlined,
  ThunderboltOutlined, ArrowDownOutlined, ArrowUpOutlined,
  AppstoreOutlined, ApartmentOutlined, ClockCircleOutlined, ApiOutlined
} from '@ant-design/icons'
import { fieldLabel, TAG_LABEL, TAG_TAG } from '../api'

// 指标卡已经消费掉的字段，剩下的才进「其他字段」——避免同一个数值在
// 卡片里显示一遍、下面的表格里又列一遍，看起来像两份数据。
// agent_version / agent_mode 也算在内：它们显示在标题行右侧的 meta 里。
const METRIC_KEYS = [
  'cpu_pct', 'cpu_max_pct', 'cpu_count',
  'mem_pct', 'mem_max_pct', 'mem_total_mb',
  'swap_pct',
  'disk_pct', 'disk_max_pct', 'disk_mount', 'disk_mount_pct', 'disk_parts',
  'load1', 'load5', 'load15',
  'net_rx_bps', 'net_tx_bps', 'net_ifaces',
  'proc_count', 'proc_max',
  'tcp_conns',
  'uptime_s',
  'window_s', 'sample_count',
  'agent_version', 'agent_mode'
]

const num = (v) => {
  if (v === undefined || v === null || v === '') return null
  const x = Number(v)
  return Number.isFinite(x) ? x : null
}

const px = (v, d = 1) => (v === null ? '-' : `${v.toFixed(d)}`)

const bytesRate = (v) => {
  if (v === null) return '-'
  if (v >= 1024 * 1024) return `${(v / 1024 / 1024).toFixed(1)} MB/s`
  if (v >= 1024) return `${(v / 1024).toFixed(1)} KB/s`
  return `${Math.round(v)} B/s`
}

// 老日志里的网口地址可能是被二次编码的 JSON 文本，取出可读地址。
const ifAddr = (a) => {
  const s = String(a || '')
  if (s.startsWith('{')) {
    try { return JSON.parse(s).addr || s } catch { return s }
  }
  return s
}

const dur = (s) => {
  if (s === null || s <= 0) return '-'
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.round((s % 3600) / 60)
  if (d > 0) return `${d} 天 ${h} 小时`
  if (h > 0) return `${h} 小时 ${m} 分`
  return `${m} 分`
}

// 使用率三档：80% 以上是真正要处理的，70% 起预警，其余正常。
// 用同一套色，扫一眼就知道哪块红——比逐行读数字快得多。
const barColor = (p) => (p >= 80 ? 'var(--ll-pct-high)' : p >= 70 ? 'var(--ll-pct-warn)' : 'var(--ll-pct-ok)')

// 卡片两种形态：默认小卡（一格一个数值），wide 长条卡（整行宽，放分区/网口这类多条明细）。
function Card({ icon, title, value, unit, pct, sub, extra, wide, children }) {
  // sub 里常有「字段缺失时不渲染」的条件表达式，先滤掉假值再判断是否成行
  const items = (sub || []).filter(Boolean)
  return (
    <div className={`ll-mt-card${wide ? ' is-wide' : ''}`}>
      <div className="ll-mt-h">
        <span className="ic">{icon}</span>
        <span className="t" title={title}>{title}</span>
        {extra && <span className="hx">{extra}</span>}
      </div>
      {children || (
        <>
          <div className="ll-mt-v">
            <b>{value}</b>
            {unit && <i>{unit}</i>}
          </div>
          {pct !== null && pct !== undefined && (
            <div className="ll-mt-bar">
              <i style={{ width: `${Math.min(100, Math.max(0, pct))}%`, background: barColor(pct) }} />
            </div>
          )}
          {items.length > 0 && <div className="ll-mt-sub">{items}</div>}
        </>
      )}
    </div>
  )
}

/**
 * 性能采样（event=metric.snapshot）的专用详情视图。
 *
 * 采样的字段天然是「一组可比较的数值」，按普通日志那样 key: value 一条一行
 * 排下去，只能读出数字、读不出状态——看不出 4.6% 是好还是坏，也看不出
 * 峰值 23.3% 已经过去。所以这里按主机监控页的口径做成指标卡：
 * 图标 + 主值 + 使用率条 + 峰值，一行扫完。
 */
export default function MetricSnapshot({ fields = {} }) {
  const g = (k) => num(fields[k])

  const cpu = g('cpu_pct')
  const mem = g('mem_pct')
  const swap = g('swap_pct')
  const disk = g('disk_pct')
  const load1 = g('load1')
  const rx = g('net_rx_bps')
  const tx = g('net_tx_bps')
  const proc = g('proc_count')
  const conns = g('tcp_conns')
  const uptime = g('uptime_s')

  const peak = (k) => {
    const v = g(k)
    return v === null ? null : <span>峰值 <b>{px(v)}%</b></span>
  }

  // 网口明细：新版 Agent 把每张网卡的上下行速率写进 net_ifaces（JSON 字符串）。
  // 老日志没有这个字段，退回原来两张「入向 / 出向」小卡。
  let ifaces = []
  try {
    const raw = fields.net_ifaces
    const parsed = typeof raw === 'string' ? JSON.parse(raw) : raw
    if (Array.isArray(parsed)) ifaces = parsed
  } catch { /* 字段格式不对就不展示网口明细 */ }

  const cards = []      // 小卡：一格一个数值
  const wideCards = []  // 长条卡：分区 / 网口这类多条明细，放最后整行展示

  if (cpu !== null) {
    cards.push(
      <Card key="cpu" icon={<DashboardOutlined />} title="CPU 使用率" value={px(cpu)} unit="%" pct={cpu}
        sub={[peak('cpu_max_pct'), g('cpu_count') !== null && <span><b>{g('cpu_count')}</b> 核</span>]} />
    )
  }
  if (mem !== null) {
    const total = g('mem_total_mb')
    cards.push(
      <Card key="mem" icon={<DatabaseOutlined />} title="内存使用率" value={px(mem)} unit="%" pct={mem}
        sub={[
          peak('mem_max_pct'),
          total !== null && <span>总量 <b>{total >= 1024 ? `${(total / 1024).toFixed(1)} GB` : `${total} MB`}</b></span>
        ]} />
    )
  }
  if (swap !== null) {
    cards.push(
      <Card key="swap" icon={<SwapOutlined />} title="Swap 使用率" value={px(swap)} unit="%" pct={swap}
        sub={[swap > 0 && <span>在用 swap，留意内存压力</span>]} />
    )
  }
  if (disk !== null) {
    const mount = fields.disk_mount
    const mountPct = g('disk_mount_pct')
    // 全部分区：新 Agent 会把每块盘写进 disk_parts（JSON 字符串）。
    // 逐块列出，避免只显示「最满 /」让人以为机器只有一块盘。
    let parts = []
    try {
      const raw = fields.disk_parts
      const parsed = typeof raw === 'string' ? JSON.parse(raw) : raw
      if (Array.isArray(parsed)) parts = parsed
    } catch { /* 老日志字段格式不对时退回单分区展示 */ }

    const gb = (v) => (Number(v) / 1024 / 1024 / 1024).toFixed(1)
    // 长条卡：每块分区一行（名字 + 进度条 + 已用/总量 + 百分比）。
    // 只给一个「最满 60.3%」看不出是哪块盘满、还差多少，逐块排开一眼扫完。
    const rows = parts.length > 0
      ? parts
      : [{ mount: mount || '最满分区', pct: mountPct ?? disk, device: '', fstype: '' }]
    wideCards.push(
      <Card key="disk" wide icon={<HddOutlined />} title="磁盘使用率"
        extra={<span>最满 <b>{px(disk)}%</b>{mount ? ` · ${mount}` : ''}</span>}>
        <div className="ll-mt-rows">
          {rows.map((d) => {
            const p = Number(d.pct) || 0
            return (
              <div className="ll-mt-row" key={d.mount}>
                <span className="m ll-mono" title={`${d.device || ''} ${d.fstype || ''}`.trim()}>{d.mount}</span>
                <span className="bar"><i style={{ width: `${Math.min(100, Math.max(0, p))}%`, background: barColor(p) }} /></span>
                <span className="c">{d.total ? `${gb(d.used)} / ${gb(d.total)} GB` : ''}</span>
                <b className={p >= 80 ? 'hi' : p >= 70 ? 'warn' : ''}>{p.toFixed(1)}%</b>
              </div>
            )
          })}
        </div>
      </Card>
    )
  }
  if (load1 !== null) {
    const l5 = g('load5')
    const l15 = g('load15')
    const cores = g('cpu_count')
    // 负载是绝对值不是百分比：超过核数才代表排队，条按 load1/核数 折算
    const ratio = cores ? (load1 / cores) * 100 : null
    cards.push(
      <Card key="load" icon={<ThunderboltOutlined />} title="系统负载" unit="1m" value={px(load1, 2)} pct={ratio}
        sub={[
          l5 !== null && <span>5m <b>{px(l5, 2)}</b></span>,
          l15 !== null && <span>15m <b>{px(l15, 2)}</b></span>,
          cores && <span>核数 <b>{cores}</b></span>
        ].filter(Boolean)} />
    )
  }
  // 网口流量：整行长条，逐口列出上下行速率；有明细时总量收进标题右侧，
  // 不再单独占两张「入向 / 出向」卡，卡片整体少两张、更紧凑。
  if (ifaces.length > 0) {
    wideCards.push(
      <Card key="net" wide icon={<ApiOutlined />} title="网口流量"
        extra={<span>合计 <em className="d">↓</em><b>{bytesRate(rx)}</b> <em className="u">↑</em><b>{bytesRate(tx)}</b></span>}>
        <div className="ll-mt-ifs">
          {ifaces.map((i) => (
            <div className="ll-mt-if" key={i.name}>
              <div className="top">
                <span className="n ll-mono" title={i.name}>{i.name}</span>
                <span className={i.state === 'up' ? 'll-dot on' : 'll-dot'} title={i.state || ''} />
                <span className="a" title={ifAddr(i.addr)}>{ifAddr(i.addr) || '无地址'}</span>
              </div>
              <div className="rates">
                <span className="rt"><em className="d">↓</em>{bytesRate(num(i.rx_bps))}</span>
                <span className="rt"><em className="u">↑</em>{bytesRate(num(i.tx_bps))}</span>
              </div>
            </div>
          ))}
        </div>
      </Card>
    )
  } else {
    if (rx !== null) {
      cards.push(<Card key="rx" icon={<ArrowDownOutlined />} title="入向流量" value={bytesRate(rx)} />)
    }
    if (tx !== null) {
      cards.push(<Card key="tx" icon={<ArrowUpOutlined />} title="出向流量" value={bytesRate(tx)} />)
    }
  }
  if (proc !== null) {
    const max = g('proc_max')
    cards.push(
      <Card key="proc" icon={<AppstoreOutlined />} title="进程数" value={px(proc, 0)}
        sub={[max !== null && <span>峰值 <b>{px(max, 0)}</b></span>]} />
    )
  }
  if (conns !== null) {
    cards.push(
      <Card key="conns" icon={<ApartmentOutlined />} title="TCP 连接数" value={px(conns, 0)}
        sub={[<span>窗口内峰值</span>]} />
    )
  }
  if (uptime !== null) {
    cards.push(
      <Card key="uptime" icon={<ClockCircleOutlined />} title="运行时长" value={dur(uptime)}
        sub={[<span>{uptime.toLocaleString()} 秒未重启</span>]} />
    )
  }

  const window = g('window_s')
  const samples = g('sample_count')
  const version = fields.agent_version
  const mode = fields.agent_mode

  const rest = Object.entries(fields).filter(([k]) => !METRIC_KEYS.includes(k))

  return (
    <div className="ll-mt-wrap">
      <div className="ll-mt-head">
        <span className="t">性能指标</span>
        <span className="meta">
          {window !== null && <>统计窗口 <b>{window}</b> 秒</>}
          {samples !== null && <> · <b>{samples}</b> 个采样点</>}
          {version && <> · Agent <b>{version}</b>{mode ? `（${mode}）` : ''}</>}
        </span>
      </div>

      {cards.length + wideCards.length > 0
        ? <div className="ll-mt">{cards}{wideCards}</div>
        : <div className="ll-mt-empty">这条采样没有数值型指标（老版本 Agent 只上报基础字段）</div>}

      {rest.length > 0 && (
        <>
          <div className="ll-lgd-h" style={{ marginTop: 4 }}>
            <span className="t">其他字段</span>
            <Tooltip title="指标卡已展示的字段不在这里重复">
              <span style={{ fontSize: 11.5, color: 'var(--ll-text-3)' }}>{rest.length} 个</span>
            </Tooltip>
          </div>
          <div className="ll-mt-rest">
            {rest.map(([k, v]) => (
              <div className="it" key={k}>
                <span className="k" title={k}>{fieldLabel(k)}</span>
                <span className="v">
                  {k === 'tags'
                    ? String(v).split(',').filter(Boolean).map((x) => (
                      <Tag key={x} color={TAG_TAG[x] || 'default'} style={{ marginInlineEnd: 4 }}>
                        {TAG_LABEL[x] || x}
                      </Tag>
                    ))
                    : typeof v === 'object' ? JSON.stringify(v) : String(v)}
                </span>
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  )
}

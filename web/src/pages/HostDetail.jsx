import React, { useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import { useParams, useNavigate } from 'react-router-dom'
import {
  Card, Row, Col, Tag, Space, Segmented, Descriptions, Table, Empty, Typography,
  Button, Spin, Alert, Tooltip, Dropdown, Badge, App as AntApp
} from 'antd'
import {
  ArrowLeftOutlined, ReloadOutlined, FullscreenOutlined, FullscreenExitOutlined,
  CloseOutlined, AppstoreOutlined
} from '@ant-design/icons'
import { api, fmtAgo, fmtTime, fmtBytes, fmtBps, SEVERITY_COLOR, severityLabel } from '../api'
import Chart, { timeSeriesOption } from '../components/Chart'
import OSLogo from '../components/OSLogo'
import BrandMark from '../components/BrandMark'

const { Text } = Typography

const RANGES = [
  { label: '实时', value: 'realtime' },
  { label: '1 小时', value: '1h' },
  { label: '6 小时', value: '6h' },
  { label: '24 小时', value: '24h' },
  { label: '7 天', value: '7d' }
]

// 实时模式：窗口 15 分钟、每 10 秒刷新一次（Agent 默认就是 10s 一采）。
const LIVE_WINDOW = '15m'
const LIVE_STEP = '10s'
const LIVE_REFRESH_MS = 10 * 1000

// 实时快照的保鲜期：超过 2 分钟没有新采样就按离线展示。
const STALE_MS = 2 * 60 * 1000

export default function HostDetail() {
  const { id } = useParams()
  const navigate = useNavigate()
  const [host, setHost] = useState(null)
  const [metrics, setMetrics] = useState(null)
  const [range, setRange] = useState('1h')
  const [procTop, setProcTop] = useState(5)
  const [procSort, setProcSort] = useState('cpu')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [full, setFull] = useState(false)
  // 全屏底部要显示「本机最近告警 / 本机最近事件」，进全屏时一次拉齐并每 20 秒刷新。
  const [hostAlerts, setHostAlerts] = useState([])
  const [hostEvents, setHostEvents] = useState([])
  useEffect(() => {
    if (!full) return
    let stop = false
    const pull = () => Promise.all([
      api('/alerts', { params: { host_id: id, limit: 50 } }),
      api('/events', { params: { host_id: id, limit: 50 } })
    ]).then(([a, e]) => {
      if (stop) return
      setHostAlerts(a.items || [])
      setHostEvents(e.items || [])
    }).catch(() => {})
    pull()
    const t = setInterval(pull, 20000)
    return () => { stop = true; clearInterval(t) }
  }, [full, id])
  const { message } = AntApp.useApp()

  const loadHost = () => api(`/hosts/${id}`).then(setHost).catch((e) => setError(e.message))
  const loadMetrics = (r = range) => api(`/hosts/${id}/metrics`, {
    params: r === 'realtime' ? { from: LIVE_WINDOW, step: LIVE_STEP } : { from: r }
  }).then(setMetrics).catch(() => {})

  useEffect(() => {
    setLoading(true)
    Promise.all([loadHost(), loadMetrics(range)]).finally(() => setLoading(false))
  }, [id])

  // 实时页每 10 秒重拉曲线和快照；其他区间只跟心跳，曲线不重复拉。
  useEffect(() => {
    const live = range === 'realtime'
    const t = setInterval(() => {
      loadHost()
      if (live) loadMetrics('realtime')
    }, live ? LIVE_REFRESH_MS : 20000)
    return () => clearInterval(t)
  }, [id, range])

  const changeRange = (r) => {
    setRange(r)
    loadMetrics(r)
  }

  // 与首页一致：走浏览器全屏（隐藏地址栏/标签栏），Esc 由浏览器接管退出。
  // 浏览器不支持或被拒绝时，退回页面内覆盖层，Esc 仍然可用。
  const enterFull = () => {
    setFull(true)
    const el = document.documentElement
    if (el.requestFullscreen && !document.fullscreenElement) {
      el.requestFullscreen().catch(() => {})
    }
  }
  const exitFull = () => {
    if (document.fullscreenElement) document.exitFullscreen().catch(() => {})
    setFull(false)
  }

  // 监听浏览器全屏状态：用户按 Esc / 系统手势退出时同步关闭覆盖层。
  useEffect(() => {
    const onChange = () => { if (!document.fullscreenElement) setFull(false) }
    document.addEventListener('fullscreenchange', onChange)
    return () => document.removeEventListener('fullscreenchange', onChange)
  }, [])

  // 覆盖层期间锁住背景滚动；浏览器全屏失败时 Esc 仍能退出。
  useEffect(() => {
    if (!full) return
    const onKey = (e) => { if (e.key === 'Escape') exitFull() }
    document.addEventListener('keydown', onKey)
    const prev = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.removeEventListener('keydown', onKey)
      document.body.style.overflow = prev
    }
  }, [full])

  // 分别设置默认磁盘分区 / 默认网口；空值恢复自识别。修改后概况与历史曲线同步重算。
  const setDefault = async (kind, value) => {
    try {
      await api(`/hosts/${id}/monitor-defaults`, { method: 'PUT', body: { kind, value } })
      message.success(value ? '已设为默认，使用率按该监控项计算' : '已恢复自动识别')
      await Promise.all([loadHost(), loadMetrics()])
    } catch (e) {
      message.error(e.message)
    }
  }

  const labels = useMemo(() => {
    const s = metrics?.series || []
    const opts = range === '7d'
      ? { month: '2-digit', day: '2-digit', hour: '2-digit' }
      : range === 'realtime'
        ? { hour: '2-digit', minute: '2-digit', second: '2-digit' }
        : { hour: '2-digit', minute: '2-digit' }
    return s.map((p) => new Date(p.ts).toLocaleString('zh-CN', opts))
  }, [metrics, range])

  const cpuOption = useMemo(() => {
    if (!metrics) return null
    return timeSeriesOption({
      data: labels,
      series: [{ name: 'CPU %', data: (metrics.series || []).map((p) => +Number(p.cpu_pct).toFixed(2)), color: '#2563eb' }],
      unit: '%'
    })
  }, [metrics, labels])

  // 内存单列，物理内存与交换分区一起看：交换用得多说明物理内存吃紧。
  const memOption = useMemo(() => {
    if (!metrics) return null
    const s = metrics.series || []
    return timeSeriesOption({
      data: labels,
      series: [
        { name: '内存 %', data: s.map((p) => +Number(p.mem_pct).toFixed(2)), color: '#7c3aed' },
        { name: '交换 %', data: s.map((p) => +Number(p.swap_pct || 0).toFixed(2)), color: '#db2777' }
      ],
      unit: '%'
    })
  }, [metrics, labels])

  const diskOption = useMemo(() => {
    if (!metrics) return null
    return timeSeriesOption({
      data: labels,
      series: [{ name: '磁盘占用 %', data: (metrics.series || []).map((p) => +Number(p.disk_pct).toFixed(2)), color: '#f59e0b' }],
      unit: '%'
    })
  }, [metrics, labels])

  const netOption = useMemo(() => {
    if (!metrics) return null
    const s = metrics.series || []
    return {
      grid: { left: 58, right: 16, top: 30, bottom: 28 },
      tooltip: { trigger: 'axis', valueFormatter: (v) => `${fmtBps(v)}` },
      legend: { top: 0, textStyle: { fontSize: 11, color: '#64748b' } },
      xAxis: { type: 'category', boundaryGap: false, data: labels, axisLabel: { color: '#94a3b8', fontSize: 11, hideOverlap: true }, axisLine: { lineStyle: { color: '#e2e8f0' } } },
      yAxis: {
        type: 'value', axisLine: { show: false },
        axisLabel: { color: '#94a3b8', fontSize: 11, formatter: (v) => fmtBps(v).replace('/s', '') },
        splitLine: { lineStyle: { color: '#f1f5f9' } }
      },
      series: [
        { name: '入站', type: 'line', smooth: true, symbol: 'none', data: s.map((p) => Math.round(p.net_rx_bps)), lineStyle: { width: 1.6, color: '#0891b2' }, areaStyle: { opacity: 0.1, color: '#0891b2' } },
        { name: '出站', type: 'line', smooth: true, symbol: 'none', data: s.map((p) => Math.round(p.net_tx_bps)), lineStyle: { width: 1.6, color: '#059669' }, areaStyle: { opacity: 0.1, color: '#059669' } }
      ]
    }
  }, [metrics, labels])

  // 进程榜：默认 CPU 降序 Top5，可切 Top10 / 按内存排序
  const procRows = useMemo(() => {
    const list = [...(host?.details?.top_procs || [])]
    list.sort((a, b) => procSort === 'cpu'
      ? (Number(b.cpu) || 0) - (Number(a.cpu) || 0)
      : (Number(b.rss) || 0) - (Number(a.rss) || 0))
    return list.slice(0, procTop)
  }, [host, procSort, procTop])

  if (error) return <Alert type="error" showIcon message={error} />
  if (!host) return <div style={{ padding: 80, textAlign: 'center' }}><Spin size="large" /></div>

  const h = host.host
  const d = host.details || {}
  const md = host.monitor_defaults || h.monitor_defaults || {}
  const cpuCores = Number(h.cpu_count || d.cpu_count || (d.core_pct || []).length || 0)
  const alerts = host.alerts || []

  // 快照新鲜度：详情接口每 20 秒会带回最新采样时间；超过 2 分钟就按离线展示。
  const sampleTs = host.sample_ts || metrics?.sample_ts || h.last_seen
  const stale = !sampleTs || (Date.now() - new Date(sampleTs).getTime()) > STALE_MS || h.status !== 'online'
  const lastUpdate = sampleTs ? clockTime(sampleTs) : '-'
  const muted = stale ? '#94a3b8' : null

  // 实时带宽：优先取最新采样（按默认网口聚合），没有采样时回退到心跳明细里的接口速率
  const latestPoint = (metrics?.series || []).slice(-1)[0] || {}
  const liveIface = (d.interfaces || []).find((x) => x.name === md.iface_name)
    || (d.interfaces || []).find((x) => x.name && x.name !== 'lo' && x.state === 'up')
    || (d.interfaces || [])[0]
  const rxBps = Number(latestPoint.net_rx_bps ?? liveIface?.rx_bps ?? h.net_rx_bps ?? 0) || 0
  const txBps = Number(latestPoint.net_tx_bps ?? liveIface?.tx_bps ?? h.net_tx_bps ?? 0) || 0

  // 四块图共用的容量口径：内存/交换、默认磁盘的「已用 / 总量」
  const memTotal = Number(d.mem_total || h.mem_total || 0)
  const memUsed = Number(d.mem_used || 0)
  const swapTotal = Number(d.swap_total || 0)
  const swapPct = Number(d.swap_pct ?? latestPoint.swap_pct ?? 0)
  const swapUsed = swapTotal * swapPct / 100
  const curDisk = (d.disks || []).find((x) => md.disk_mount && x.mount === md.disk_mount)
  const diskTotal = Number(curDisk?.total || 0)
  const diskUsed = Number(curDisk?.used || 0)
  const loadNow = Number(d.load1 ?? 0)
  // 单位相同就合并成「1.44 / 7.71 GB」，省一半字数，四块并排也不至于被截断
  const pair = (used, total) => {
    if (!(total > 0)) return '—'
    const u = fmtBytes(used)
    const t = fmtBytes(total)
    const tu = t.split(' ')[1]
    return u.endsWith(` ${tu}`) ? `${u.slice(0, -(tu.length + 1))} / ${t}` : `${u} / ${t}`
  }

  // CPU / 内存 / 网络 / 磁盘各占一块，副标题补「已用 / 总量」这类上下文
  const perf = [
    {
      key: 'cpu', title: 'CPU 占用率',
      sub: `${cpuCores || '-'} 核 · 负载 ${loadNow.toFixed(2)}`, option: cpuOption
    },
    {
      key: 'mem', title: '内存使用率',
      sub: `已用 ${pair(memUsed, memTotal)} · 交换 ${swapTotal > 0 ? `${swapPct.toFixed(2)}%` : '未启用'}`,
      option: memOption
    },
    {
      key: 'net', title: '网络吞吐',
      sub: `${md.iface_name || '自动识别'} · 入 ${stale ? '离线' : fmtBps(rxBps)} · 出 ${stale ? '离线' : fmtBps(txBps)}`,
      option: netOption
    },
    {
      key: 'disk', title: '磁盘占用率',
      sub: `${md.disk_mount || '自动识别'}${diskTotal > 0 ? ` · 已用 ${pair(diskUsed, diskTotal)}` : ''}`,
      option: diskOption
    }
  ]
  const perfCards = (height) => perf.map((p) => (
    <PerfCard key={p.key} title={p.title} sub={p.sub} option={p.option}
      height={height} stale={stale} lastUpdate={lastUpdate} />
  ))

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Card className="ll-card" size="small">
        <Row gutter={[16, 12]} align="middle" wrap={false}>
          <Col flex="1 1 0" style={{ minWidth: 0 }}>
            <Space size={10} wrap>
              <Button type="text" icon={<ArrowLeftOutlined />} onClick={() => navigate('/hosts')} />
              <Tooltip title={h.hostname}>
                <span style={{
                  display: 'inline-block', maxWidth: 320, overflow: 'hidden',
                  textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                  fontSize: 18, fontWeight: 700, verticalAlign: 'bottom'
                }}>{h.hostname}</span>
              </Tooltip>
              <Tooltip title="资产统一识别码">
                <Tag className="ll-mono" style={{ fontSize: 11.5, letterSpacing: '.04em' }}>
                  {h.asset_code || '-'}
                </Tag>
              </Tooltip>
              <Tag color={h.status === 'online' ? 'success' : 'default'}>
                {h.status === 'online' ? '在线' : '离线'}
              </Tag>
              <Tag style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                <OSLogo os={h.os} osName={h.os_name} size={15} /> {h.os_name || h.os} / {archLabel(h.arch)}
              </Tag>
              <Tag bordered={false} color={h.mode === 'snmp' ? 'green' : 'blue'}>
                {h.mode === 'snmp' ? 'SNMP 采集' : `Agent ${h.agent_version || '-'}`}
              </Tag>
            </Space>
          </Col>
          <Col flex="none">
            <Space>
              <Segmented options={RANGES} value={range} onChange={changeRange} size="small" />
              <Tooltip title="全屏监控（浏览器全屏，Esc 退出）">
                <Button icon={<FullscreenOutlined />} size="small" onClick={enterFull} />
              </Tooltip>
              <Button icon={<ReloadOutlined />} size="small" onClick={() => { loadHost(); loadMetrics() }} />
            </Space>
          </Col>
        </Row>
        {/* 固定硬件信息与默认监控项统一放在这一区，3 列对齐（窄屏 2 列） */}
        <div className="ll-host-meta-grid">
          <span>IP <b className="ll-mono">{h.ip || '-'}</b></span>
          <span>内核 <b className="ll-mono">{h.kernel || '-'}</b></span>
          <span>架构 <b>{archLabel(h.arch)}</b>{h.arch ? <Text type="secondary" style={{ fontSize: 11 }}>（{h.arch}）</Text> : null}</span>
          <span>CPU <b>{cpuCores || '-'} 核</b></span>
          <span>物理内存 <b>{fmtBytes(d.mem_total || h.mem_total)}</b></span>
          <span>开机时间 <b className="ll-mono">{bootLabel(d.boot_time || h.boot_time, d.uptime_s || h.uptime_s)}</b></span>
          <span>最后心跳 <b>{fmtAgo(h.last_seen)}</b></span>
          <span>采样时间 <b className="ll-mono">{fmtTime(sampleTs)}</b></span>
          <span className="ll-host-meta-defaults">
            <Tag bordered={false} color="blue" style={{ marginInlineEnd: 0 }}>默认磁盘 {md.disk_mount || '自动识别'}</Tag>
            <Tag bordered={false} color="cyan" style={{ marginInlineEnd: 0 }}>默认网口 {md.iface_name || '自动识别'}</Tag>
          </span>
        </div>
      </Card>

      {/* 主机概况：整宽大框，放在性能图上方 */}
      <Card className="ll-card" size="small"
        title={<Space size={8}><span>主机概况</span>{stale && <Tag color="default">离线</Tag>}</Space>}
        extra={<Text type="secondary" style={{ fontSize: 11.5, fontWeight: 400 }}>
          {stale ? `数据已离线 · 最后更新 ${fmtTime(sampleTs)}`
            : range === 'realtime'
              ? `实时监控 · 每 10 秒采集 · 最近 15 分钟 · 更新于 ${lastUpdate}`
              : `实时快照 · 每 20 秒刷新 · 更新于 ${lastUpdate}`}
        </Text>}>
        <Row gutter={[16, 14]} align="middle">
          <Col xs={24} md={8}>
            <div className="ll-host-figures">
              <div><span>CPU 占用</span><b style={{ color: muted || (Number(h.cpu_pct) >= 75 ? '#dc2626' : '#2563eb') }}>{Number(h.cpu_pct || 0).toFixed(1)}%</b></div>
              <div><span>内存占用</span><b style={{ color: muted || (Number(h.mem_pct) >= 75 ? '#dc2626' : '#7c3aed') }}>{Number(h.mem_pct || 0).toFixed(1)}%</b></div>
              <div><span>磁盘占用</span><b style={{ color: muted || (Number(h.disk_pct) >= 75 ? '#dc2626' : '#f59e0b') }}>{Number(h.disk_pct || 0).toFixed(1)}%</b>
                <Text type="secondary" style={{ fontSize: 10, marginInlineStart: 4 }}>{lastUpdate}</Text></div>
              <div className="net-live">
                <span>实时带宽</span>
                <span>入站 <b style={{ color: muted || '#0891b2' }}>{stale ? '离线' : fmtBps(rxBps)}</b></span>
                <span>出站 <b style={{ color: muted || '#059669' }}>{stale ? '离线' : fmtBps(txBps)}</b></span>
                <Text type="secondary" style={{ fontSize: 10 }}>{lastUpdate}</Text>
              </div>
            </div>
          </Col>
          <Col xs={24} md={16}>
            <Descriptions size="small" column={2} colon={false}
              styles={{ label: { color: '#64748b', width: 92 } }}>
              <Descriptions.Item label="内存已用">{fmtBytes(d.mem_used)} / {fmtBytes(d.mem_total)}</Descriptions.Item>
              <Descriptions.Item label="交换区">{d.swap_total ? fmtBytes(d.swap_total) : '未启用'}</Descriptions.Item>
              <Descriptions.Item label="负载">{Number(d.load1 || h.load1 || 0).toFixed(2)}</Descriptions.Item>
              <Descriptions.Item label="进程数">{fmtNum(d.proc_count ?? h.proc_count)}</Descriptions.Item>
              <Descriptions.Item label="TCP 连接">{d.tcp_conns ?? '-'}</Descriptions.Item>
              <Descriptions.Item label="运行时长">{fmtDur(d.uptime_s || h.uptime_s)}</Descriptions.Item>
              <Descriptions.Item label="网卡数量">{(d.interfaces || []).length}</Descriptions.Item>
              <Descriptions.Item label="磁盘数量">{(d.disks || []).length}</Descriptions.Item>
            </Descriptions>
            <div style={{ marginTop: 8 }}>
              <Text type="secondary" style={{ fontSize: 12 }}>CPU 核心占用：</Text>
              <Space size={4} wrap style={{ marginTop: 6 }}>
                {(d.core_pct || []).map((v, i) => (
                  <Tag key={i} color={v > 80 ? 'red' : v > 50 ? 'orange' : 'blue'} style={{ marginInlineEnd: 0 }}>
                    #{i} {Number(v).toFixed(0)}%
                  </Tag>
                ))}
              </Space>
            </div>
          </Col>
        </Row>
      </Card>

      {/* 性能占用：CPU / 内存 / 网络 / 磁盘 四块，两行两列 */}
      <div className="ll-perf-grid">
        {perfCards(190)}
      </div>

      <Card className="ll-card" size="small"
        title={procSort === 'cpu' ? 'CPU 占用最高的进程' : '内存占用最高的进程'}
        extra={<Space size={8}>
          <Text type="secondary" style={{ fontSize: 11.5 }}>排序</Text>
          <Segmented size="small" options={[{ label: 'CPU', value: 'cpu' }, { label: '内存', value: 'mem' }]}
            value={procSort} onChange={setProcSort} />
          <Segmented size="small" options={[{ label: 'Top 5', value: 5 }, { label: 'Top 10', value: 10 }]}
            value={procTop} onChange={setProcTop} />
        </Space>}
        styles={{ body: { padding: 0 } }}>
        <Table
          size="small" rowKey="pid" pagination={false} dataSource={procRows}
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无进程数据" /> }}
          columns={[
            { title: 'PID', dataIndex: 'pid', width: 110, align: 'center' },
            { title: '进程', dataIndex: 'name', render: (v) => <span className="ll-mono">{v}</span> },
            { title: '用户', dataIndex: 'user', width: 140, align: 'center', render: (v) => <span style={{ fontSize: 12, color: '#64748b' }}>{v || '-'}</span> },
            { title: 'CPU', dataIndex: 'cpu', width: 120, align: 'center', render: (v) => `${Number(v).toFixed(1)}%` },
            { title: '内存', dataIndex: 'rss', width: 140, align: 'center', render: (v) => fmtBytes(v) }
          ]}
        />
      </Card>

      {/* 存储分区与网口信息都整宽展示，分区在上、网口在下 */}
      <Card className="ll-card" size="small" title="存储分区使用情况"
        extra={<Space size={8}>
          <Text type="secondary" style={{ fontSize: 11.5 }}>默认：{md.disk_mount || '自动识别'}</Text>
          <Text type="secondary" style={{ fontSize: 11.5 }}>最后数据更新 {fmtTime(sampleTs)}</Text>
          {md.disk_manual && (
            <Button type="link" size="small" style={{ padding: 0 }} onClick={() => setDefault('disk', '')}>恢复自识别</Button>
          )}
        </Space>}
        styles={{ body: { padding: 0 } }}>
        <Table
          size="small" rowKey="mount" pagination={false} dataSource={d.disks || []}
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无磁盘信息" /> }}
          columns={[
            { title: '挂载点', dataIndex: 'mount', render: (v) => <span className="ll-mono">{v}</span> },
            { title: '设备', dataIndex: 'device', render: (v) => <span className="ll-mono" style={{ fontSize: 11, color: '#64748b' }}>{v}</span> },
            { title: '类型', dataIndex: 'fstype', width: 100, align: 'center' },
            { title: '容量', dataIndex: 'total', width: 120, align: 'center', render: (v) => fmtBytes(v) },
            {
              title: '使用率', dataIndex: 'used_pct', width: 200, align: 'center',
              render: (v) => (
                <div className="ll-mini-chart">
                  <div className="ll-bar"><i style={{ width: `${Math.min(100, v)}%`, background: v >= 90 ? '#dc2626' : v >= 75 ? '#f59e0b' : '#2563eb' }} /></div>
                  <span style={{ fontSize: 12, width: 42, textAlign: 'right' }}>{Number(v).toFixed(1)}%</span>
                </div>
              )
            },
            {
              title: '默认', dataIndex: 'mount', width: 132, align: 'center',
              render: (v, r) => v === md.disk_mount
                ? <Tag bordered={false} color={md.disk_manual ? 'blue' : 'green'}>{md.disk_manual ? '手动默认' : '自识别'}</Tag>
                : <Button type="link" size="small" onClick={() => setDefault('disk', r.mount)}>设为默认</Button>
            }
          ]}
        />
      </Card>

      <Card className="ll-card" size="small" title="网卡接口"
        extra={<Space size={8}>
          <Text type="secondary" style={{ fontSize: 11.5 }}>默认：{md.iface_name || '自动识别'}</Text>
          <Text type="secondary" style={{ fontSize: 11.5 }}>最后数据更新 {fmtTime(sampleTs)}</Text>
          {md.iface_manual && (
            <Button type="link" size="small" style={{ padding: 0 }} onClick={() => setDefault('iface', '')}>恢复自识别</Button>
          )}
        </Space>}
        styles={{ body: { padding: 0 } }}>
        <Table
          size="small" rowKey="name" pagination={false} dataSource={d.interfaces || []}
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无接口信息" /> }}
          columns={[
            { title: '接口', dataIndex: 'name', render: (v, r) => <Space size={6}><b>{v}</b><Tag bordered={false} color={r.state === 'up' ? 'success' : 'default'}>{r.state}</Tag></Space> },
            {
              title: '地址', dataIndex: 'addrs',
              render: (v) => {
                // 历史样本里 addrs 可能是对象、也可能是被二次编码的 JSON 字符串，统一取出地址
                const list = (Array.isArray(v) ? v : [])
                  .map((a) => {
                    if (a && typeof a === 'object') return a.addr || a.Addr || ''
                    const str = String(a || '')
                    if (str.startsWith('{')) {
                      try {
                        const o = JSON.parse(str)
                        return o.addr || o.Addr || str
                      } catch { return str }
                    }
                    return str
                  })
                  .filter(Boolean)
                return <span className="ll-mono">{list.join(', ') || '-'}</span>
              }
            },
            { title: 'MAC', dataIndex: 'mac', width: 160, render: (v) => <span className="ll-mono">{v || '-'}</span> },
            { title: 'MTU', dataIndex: 'mtu', width: 80 },
            { title: '累计接收', dataIndex: 'rx_bytes', width: 120, render: (v) => fmtBytes(v) },
            { title: '累计发送', dataIndex: 'tx_bytes', width: 120, render: (v) => fmtBytes(v) },
            { title: '实时速率', width: 170, render: (_, r) => stale
              ? <span style={{ color: '#94a3b8' }}>离线（{lastUpdate}）</span>
              : <span className="ll-mono" style={{ color: '#475569' }}>↓{fmtBps(r.rx_bps)} ↑{fmtBps(r.tx_bps)}</span> },
            {
              title: '默认', dataIndex: 'name', width: 132, align: 'center',
              render: (v, r) => v === md.iface_name
                ? <Tag bordered={false} color={md.iface_manual ? 'blue' : 'green'}>{md.iface_manual ? '手动默认' : '自识别'}</Tag>
                : <Button type="link" size="small" onClick={() => setDefault('iface', r.name)}>设为默认</Button>
            }
          ]}
        />
      </Card>

      <Card className="ll-card" size="small" title="该主机最近告警" styles={{ body: { padding: 0 } }}>
        <Table
          size="small" rowKey="id" pagination={false} dataSource={alerts}
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无告警" /> }}
          columns={[
            { title: '级别', dataIndex: 'severity', width: 90, render: (v) => <Tag color={SEVERITY_COLOR[v]}>{v}</Tag> },
            { title: '告警', dataIndex: 'title' },
            { title: '状态', dataIndex: 'status', width: 90, render: (v) => ({ open: '未处置', acked: '已认领', resolved: '已处置' }[v] || v) },
            { title: '命中', dataIndex: 'hit_count', width: 70 },
            { title: '最近发生', dataIndex: 'last_seen', width: 170, render: (v) => fmtTime(v) }
          ]}
        />
      </Card>

      {full && createPortal(
        <MonitorFullscreen
          h={h} d={d} md={md} metrics={metrics}
          perf={perf}
          range={range} onRange={changeRange}
          lastUpdate={lastUpdate} sampleTs={sampleTs} stale={stale}
          rxBps={rxBps} txBps={txBps} procRows={procRows}
          alertRows={hostAlerts.length ? hostAlerts : alerts} eventRows={hostEvents}
          onExit={exitFull}
        />,
        document.body
      )}
    </Space>
  )
}

// 全屏监控：值班大屏用。顶部保留产品名与这台资产的身份信息（名称/编号/IP/系统），
// 正文是概况数字与四张曲线，底部补进程、存储分区，以及可在全屏里关掉的告警/事件订阅。
function MonitorFullscreen({
  h, d, md, metrics, perf, range, onRange, alertRows, eventRows,
  lastUpdate, sampleTs, stale, rxBps, txBps, procRows, onExit
}) {
  const pct = (v) => Number(v || 0).toFixed(1)
  // 曲线高度跟视口走，但只占三成左右，剩下的高度留给下面四张表，比例更接近大屏看板
  const [vh, setVh] = useState(() => (typeof window === 'undefined' ? 900 : window.innerHeight))
  useEffect(() => {
    const onResize = () => setVh(window.innerHeight)
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  const [showAlerts, setShowAlerts] = useState(true)
  const [showEvents, setShowEvents] = useState(true)
  const subPanels = (showAlerts ? 1 : 0) + (showEvents ? 1 : 0)
  // 1080p 一张表 5 行刚好铺满；窗口矮一些依次降到 4 行、3 行，不出现半行被裁掉
  const rows = vh >= 1000 ? 5 : vh >= 850 ? 4 : 3
  // 曲线高度不再拍脑袋按比例算：先算出下面表格真正需要多少高度，
  // 剩下的才给曲线，保证表格不会被卡片裁掉半行。
  const FIXED = 286 // 上下内边距 + 顶栏 + 指标条（数值放大到 42px）+ 三处间距 + 曲线卡标题栏
  const cardNeed = 44 + 31 + rows * 29 + 14 // 卡片标题 + 表头 + N 行 + 余量
  const bottomNeed = subPanels > 0 ? cardNeed * 2 + 12 : cardNeed
    // 订阅面板都在时曲线最多 440px（避免又高又窄）；全部关掉后让曲线吃掉空出来的高度
  // 下限 140：矮屏（800 高）指标条变大后余量变少，160 会把底部表格挤掉半行
  const chartH = Math.max(140, Math.min(subPanels === 0 ? 640 : 440, vh - FIXED - bottomNeed - 6))

  // 用量类指标按平台默认告警线分档：≥90% 直接标红「告警」，75%~90% 标「偏高」，
  // 与「CPU / 内存 / 磁盘使用率过高」这三条内置规则（阈值 90）口径保持一致。
  const levelOf = (v) => {
    const n = Number(v || 0)
    return n >= 90 ? 'alert' : n >= 75 ? 'warn' : ''
  }
  const STAT_TONE = { '': '', warn: '#d97706', alert: '#dc2626' }
  const stat = (k, v, color, cls, level = '') => (
    <div className={`ll-fs-stat${cls ? ` ${cls}` : ''}${level ? ` is-${level}` : ''}`} key={k}>
      <div className="k">
        <span>{k}</span>
        {level ? (
          <span className={`lv lv-${level}`}
            title={level === 'alert'
              ? `已达 ${v}，超过 90% 告警线，会命中平台的「${k.replace('占用', '使用率过高')}」规则`
              : `已达 ${v}，超过 75% 注意线，再往上会触发告警`}>
            {level === 'alert' ? '告警' : '偏高'}
          </span>
        ) : null}
      </div>
      <div className="v" style={{ color: STAT_TONE[level] || color }}>{v}</div>
    </div>
  )

  const disks = d.disks || []
  // 底部两张卡展示的是「本机真实发生过的记录」，不是全局订阅规则：
  // 告警来自 /hosts/{id} 带回的最近 10 条，事件按 host_id 单独查。
  const alertList = [...(alertRows || [])].sort((a, b) => new Date(b.last_seen) - new Date(a.last_seen))
  const eventList = [...(eventRows || [])].sort((a, b) => new Date(b.created_at) - new Date(a.created_at))
  const openAlerts = alertList.filter((a) => a.status === 'open').length
  const ALERT_STATUS = { open: '未处置', acked: '已认领', resolved: '已处置' }
  const ALERT_BADGE = { open: 'error', acked: 'warning', resolved: 'success' }

  const scroller = (n) => (n > rows ? { y: rows * 29 } : undefined)

  const hideBtn = (onClick) => (
    <Tooltip title="在全屏中隐藏该面板">
      <Button size="small" type="text" icon={<CloseOutlined />} onClick={onClick} />
    </Tooltip>
  )

  const procCard = (
    <Card key="proc" className="ll-card ll-fs-panel" size="small"
      title="资源占用最高的进程"
      extra={<Text type="secondary" style={{ fontSize: 11 }}>Top {rows}</Text>}>
      <Table
        size="small" rowKey="pid" pagination={false} dataSource={procRows.slice(0, rows)}
        locale={{ emptyText: '暂无进程数据' }}
        columns={[
          { title: 'PID', dataIndex: 'pid', width: 92, align: 'center' },
          { title: '进程', dataIndex: 'name', ellipsis: true, render: (v) => <span className="ll-mono">{v}</span> },
          { title: '用户', dataIndex: 'user', width: 120, align: 'center', ellipsis: true },
          { title: 'CPU', dataIndex: 'cpu', width: 76, align: 'center', render: (v) => `${Number(v).toFixed(1)}%` },
          { title: '内存', dataIndex: 'rss', width: 84, align: 'center', render: (v) => fmtBytes(v) }
        ]}
      />
    </Card>
  )

  const diskCard = (
    <Card key="disk" className="ll-card ll-fs-panel" size="small"
      title="存储分区使用情况"
      extra={<Text type="secondary" style={{ fontSize: 11 }}>
        {disks.length > rows ? `${rows} / ${disks.length} 个·可滚动` : `${disks.length} 个分区`}
      </Text>}>
      <Table
        size="small" rowKey="mount" pagination={false} dataSource={disks}
        scroll={scroller(disks.length)}
        locale={{ emptyText: '暂无磁盘信息' }}
        columns={[
          {
            title: '挂载点', dataIndex: 'mount', ellipsis: true,
            render: (v) => <span className="ll-mono">{v}</span>
          },
          {
            title: '容量', dataIndex: 'total', width: 92, align: 'center',
            render: (v) => <span style={{ fontSize: 11.5 }}>{fmtBytes(v)}</span>
          },
          {
            title: '使用率', dataIndex: 'used_pct', width: 136, align: 'center',
            render: (v) => (
              <div className="ll-mini-chart">
                <div className="ll-bar"><i style={{ width: `${Math.min(100, v)}%`, background: v >= 90 ? '#dc2626' : v >= 75 ? '#f59e0b' : '#2563eb' }} /></div>
                <span style={{ fontSize: 11.5, width: 40, textAlign: 'right' }}>{Number(v).toFixed(1)}%</span>
              </div>
            )
          }
        ]}
      />
    </Card>
  )

  const alertCard = (
    <Card key="alerts" className="ll-card ll-fs-panel" size="small"
      title={<>主机告警</>}
      extra={<Space size={6}>
        <Text type="secondary" style={{ fontSize: 11 }}>
          未处置 {openAlerts}{alertList.length > rows ? ` · 还有 ${alertList.length - rows} 条` : ''}
        </Text>
        {hideBtn(() => setShowAlerts(false))}
      </Space>}>
      <Table
        size="small" rowKey="id" pagination={false} dataSource={alertList.slice(0, rows)}
        scroll={scroller(alertList.length)}
        locale={{ emptyText: '该主机最近没有告警' }}
        columns={[
          {
            title: '级别', dataIndex: 'severity', width: 66,
            render: (v) => <Tag color={SEVERITY_COLOR[v] || 'default'} style={{ marginInlineEnd: 0, fontSize: 11 }}>{severityLabel(v)}</Tag>
          },
          {
            title: '告警', dataIndex: 'title', ellipsis: true,
            render: (v, r) => (
              <Tooltip title={`${r.rule_name || ''}${r.hit_count > 1 ? ` · 命中 ${r.hit_count} 次` : ''}`}>
                <span style={{ fontSize: 12 }}>{v}</span>
              </Tooltip>
            )
          },
          {
            title: '最近', dataIndex: 'last_seen', width: 74, align: 'center',
            render: (v) => <span className="ll-mono" style={{ fontSize: 11 }}>{clockTime(v)}</span>
          },
          {
            title: '状态', dataIndex: 'status', width: 70, align: 'center',
            render: (v) => <Badge status={ALERT_BADGE[v] || 'default'}
              text={<span style={{ fontSize: 11 }}>{ALERT_STATUS[v] || v}</span>} />
          }
        ]}
      />
    </Card>
  )

  const eventCard = (
    <Card key="events" className="ll-card ll-fs-panel" size="small"
      title={<>主机事件</>}
      extra={<Space size={6}>
        <Text type="secondary" style={{ fontSize: 11 }}>
          {eventList.length > rows ? `最近 ${rows} / 加载 ${eventList.length} 条` : `最近 ${eventList.length} 条`}
        </Text>
        {hideBtn(() => setShowEvents(false))}
      </Space>}>
      <Table
        size="small" rowKey="id" pagination={false} dataSource={eventList.slice(0, rows)}
        scroll={scroller(eventList.length)}
        locale={{ emptyText: '该主机最近没有事件' }}
        columns={[
          {
            title: '级别', dataIndex: 'severity', width: 66,
            render: (v) => <Tag color={SEVERITY_COLOR[v] || 'default'} style={{ marginInlineEnd: 0, fontSize: 11 }}>{severityLabel(v)}</Tag>
          },
          { title: '事件', dataIndex: 'sub_name', width: 132, ellipsis: true, render: (v, r) => <span style={{ fontSize: 12 }}>{v || r.title}</span> },
          {
            title: '内容', dataIndex: 'summary', ellipsis: true,
            render: (v, r) => <span style={{ fontSize: 11.5 }}>{v || r.detail?.['消息'] || r.title}</span>
          },
          {
            title: '时间', dataIndex: 'created_at', width: 74, align: 'center',
            render: (v) => <span className="ll-mono" style={{ fontSize: 11 }}>{clockTime(v)}</span>
          }
        ]}
      />
    </Card>
  )

  const selected = [showAlerts && 'alerts', showEvents && 'events'].filter(Boolean)

  return (
    <div className="ll-fs-overlay">
      <div className="ll-fs-head">
        <div className="ll-fs-brand">
          <BrandMark className="ll-fs-wordmark" />
          <div>
            <div className="ll-fs-sub">日志审计与主机监控平台</div>
          </div>
        </div>
        <div className="ll-fs-host">
          <div className="ll-fs-host-name" title={h.hostname}>{h.hostname}</div>
          <div className="ll-fs-meta">
            <span>资产编号 <b className="ll-mono">{h.asset_code || '-'}</b></span>
            <span>IP <b className="ll-mono">{h.ip || '-'}</b></span>
            <span>{h.os_name || h.os} / {archLabel(h.arch)}</span>
            <Tag color={h.status === 'online' ? 'success' : 'default'} style={{ marginInlineEnd: 0 }}>
              {h.status === 'online' ? '在线' : '离线'}
            </Tag>
            <span>{h.mode === 'snmp' ? 'SNMP 采集' : `Agent ${h.agent_version || '-'}`}</span>
          </div>
        </div>
        <Space size={10} className="ll-fs-tools">
          <Segmented size="small" options={RANGES} value={range} onChange={onRange} />
          <Text className="ll-fs-updated">
            {stale ? `离线 · ${fmtTime(sampleTs)}` : `更新于 ${lastUpdate}`}
          </Text>
          <Dropdown
            trigger={['click']}
            menu={{
              selectable: true,
              selectedKeys: selected,
              items: [
                { key: 'alerts', label: '主机告警' },
                { key: 'events', label: '主机事件' }
              ],
              onClick: ({ key }) => (key === 'alerts'
                ? setShowAlerts((v) => !v)
                : setShowEvents((v) => !v))
            }}>
            <Tooltip title="显示 / 隐藏底部面板" placement="left">
              <Button size="small" type="text" className="ll-fs-exit" icon={<AppstoreOutlined />} />
            </Tooltip>
          </Dropdown>
          <Tooltip title="退出全屏（Esc）">
            <Button size="small" type="text" className="ll-fs-exit"
              icon={<FullscreenExitOutlined />} onClick={onExit} />
          </Tooltip>
        </Space>
      </div>

      <div className="ll-fs-stats">
        {stat('CPU 占用', `${pct(h.cpu_pct)}%`, '#2563eb', '', levelOf(h.cpu_pct))}
        {stat('内存占用', `${pct(h.mem_pct)}%`, '#7c3aed', '', levelOf(h.mem_pct))}
        {stat('磁盘占用', `${pct(h.disk_pct)}%`, '#0d9488', '', levelOf(h.disk_pct))}
        {stat('实时入站', stale ? '离线' : fmtBps(rxBps), '#0891b2', 'fs-bps')}
        {stat('实时出站', stale ? '离线' : fmtBps(txBps), '#059669', 'fs-bps')}
        {stat('负载', Number(d.load1 || h.load1 || 0).toFixed(2), 'var(--ll-text)')}
        {stat('进程数', fmtNum(d.proc_count ?? h.proc_count), 'var(--ll-text)')}
        {stat('运行时长', fmtDur(d.uptime_s || h.uptime_s), 'var(--ll-text)', 'fs-dur')}
      </div>

      <div className="ll-fs-charts">
        {perf.map((p) => (
          <PerfCard key={p.key} title={p.title} sub={p.sub} option={p.option}
            height={chartH} stale={stale} lastUpdate={lastUpdate} compact />
        ))}
      </div>

      <div className={`ll-fs-bottom${subPanels === 0 ? ' only-two' : ''}`}>
        {procCard}
        {diskCard}
        {showAlerts && alertCard}
        {showEvents && eventCard}
      </div>
    </div>
  )
}

function clockTime(v) {  if (!v) return '-'
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return String(v)
  const p = (n) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

function archLabel(v) {
  const s = String(v || '').toLowerCase()
  if (!s) return '-'
  if (/x86_64|amd64|x64|i[3-6]86/.test(s)) return 'X86'
  if (/aarch64|arm64|armv/.test(s)) return 'ARM'
  return String(v)
}

function bootLabel(bootTime, uptimeSec) {
  const ts = Number(bootTime || 0)
  if (ts > 0) return fmtTime(ts * 1000)
  const up = Number(uptimeSec || 0)
  if (up > 0) return fmtTime(Date.now() - up * 1000)
  return '-'
}

// 单张性能曲线卡：标题 + 一行容量上下文（已用/总量、网口速率）+ 曲线
function PerfCard({ title, sub, option, height, stale, lastUpdate, compact }) {
  return (
    <Card className="ll-card" size="small" style={{ height: '100%' }}
      title={(
        <div className="ll-chart-head">
          <span className="ll-chart-title">{title}</span>
          <span className="ll-chart-sub" title={sub}>{sub}</span>
        </div>
      )}
      extra={compact ? null : <Text type="secondary" style={{ fontSize: 11, fontWeight: 400 }}>最后更新 {lastUpdate}</Text>}
      styles={compact ? { body: { padding: '2px 8px 4px' } } : undefined}>
      {option ? <Chart option={option} height={height} />
        : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={stale ? '离线 · 暂无采样' : '暂无采样'} />}
    </Card>
  )
}

// 进程数等整数：0 也要显示 0，只有缺值才用占位符
function fmtNum(v) {
  return v === null || v === undefined || v === '' ? '-' : String(v)
}

function fmtDur(sec) {
  const s = Number(sec || 0)
  if (!s) return '-'
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  return d > 0 ? `${d} 天 ${h} 小时` : h > 0 ? `${h} 小时 ${m} 分` : `${m} 分`
}

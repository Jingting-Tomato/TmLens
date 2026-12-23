import React, { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import {
  Card, Table, Tag, Space, Button, Popconfirm, App as AntApp,
  Typography, Empty, Tooltip, Switch, Collapse, Drawer,
  Modal, Form, Input, InputNumber, Select, Alert, Tabs
} from 'antd'
import {
  CheckOutlined, CloseOutlined, ReloadOutlined, SafetyCertificateOutlined, StopOutlined,
  UndoOutlined, ThunderboltOutlined, FileTextOutlined, HistoryOutlined,
  CloudDownloadOutlined, ImportOutlined, PlusOutlined, DeleteOutlined
} from '@ant-design/icons'
import { api, fmtTime, fmtAgo, SEVERITY_COLOR, severityLabel, CATEGORY_LABEL, CATEGORY_TAG, eventLabel } from '../api'
import AutoConfirmRules from './AutoConfirmRules'

const { Text } = Typography
const { TextArea } = Input

// 与资产台账、资产探测共用同一套网段判定，避免"台账里已登记网段却被判为未确认"。
const ipToInt = (s) => String(s).split('.').reduce((n, o) => (n << 8) | (Number(o) & 255), 0) >>> 0
const hitCidr = (ip, cidr) => {
  if (!ip || !cidr) return false
  if (cidr === ip) return true
  if (!cidr.includes('/')) return false
  const [net, bits] = cidr.split('/')
  const mask = parseInt(bits, 10)
  if (Number.isNaN(mask)) return false
  const m = mask === 0 ? 0 : (0xffffffff << (32 - mask)) >>> 0
  return (ipToInt(ip) & m) === (ipToInt(net) & m)
}

// 资产发现方式：一台机器可能被多条链路同时发现，一律列出来而不是只留一条，
// 排查"为什么这台在待确认里"时不用再猜。
const VIA = {
  scan: { label: '主动探测', color: 'blue' },
  syslog: { label: 'syslog 上报', color: 'geekblue' },
  agent: { label: 'Agent 上报', color: 'cyan' },
  history: { label: '历史日志', color: 'purple' }
}

const SOURCE_KINDS = [
  { value: 'remotefile', label: '远程日志文件（SFTP / FTP / NFS）' },
  { value: 'api', label: '日志接口（HTTP 拉取）' },
  { value: 'paste', label: '手工粘贴' }
]

export default function AssetConfirm({
  sources = [], onChanged, onPendingChange, onAddAsset, refreshTick = 0
}) {
  const { message } = AntApp.useApp()
  const navigate = useNavigate()
  const [assets, setAssets] = useState([])
  const [syslogHosts, setSyslogHosts] = useState([])
  const [ignored, setIgnored] = useState([])
  const [historyStamps, setHistoryStamps] = useState([])
  const [loading, setLoading] = useState(false)
  const [onlyPending, setOnlyPending] = useState(true)
  const [selected, setSelected] = useState([])
  const [busy, setBusy] = useState(false)
  // 历史日志抽屉：暂存（未入库）+ 已入库两段
  const [logHost, setLogHost] = useState(null)
  const [logTab, setLogTab] = useState('stored')
  const [logRows, setLogRows] = useState([])
  const [logTotal, setLogTotal] = useState(0)
  const [logLoading, setLogLoading] = useState(false)
  const [staged, setStaged] = useState(null)
  const [stagedLoading, setStagedLoading] = useState(false)
  const [fetchOpen, setFetchOpen] = useState(false)
  const [fetching, setFetching] = useState(false)
  const [committing, setCommitting] = useState(false)
  const [fetchForm] = Form.useForm()
  const [fetchKind, setFetchKind] = useState('remotefile')

  const load = () => {
    setLoading(true)
    Promise.all([
      api('/assets'), api('/assets/ignored'), api('/syslog/sources'),
      api('/assets/history/pending').catch(() => ({ items: [] }))
    ])
      .then(([d, ig, sg, hs]) => {
        setAssets(d.items || [])
        setIgnored(ig.items || [])
        //  syslog 上报的主机也纳入待确认，避免"日志收了但资产发现看不到"
        setSyslogHosts((sg.hosts || []).filter((h) => h.mode === 'syslog' && h.ip))
        setHistoryStamps(hs.items || [])
      })
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
  }
  // 资产台账保存新增/修改后要重新拉一次发现结果，否则刚确认的还在"待确认"里。
  useEffect(() => { load() }, [refreshTick])

  // 台账里已占用的 IP / CIDR，命中即视为"已确认"
  const taken = useMemo(() => {
    const s = new Set()
    ;(sources || []).forEach((r) => {
      if (!r.match_ip) return
      String(r.match_ip).split(/[,\n]/).map((x) => x.trim()).filter(Boolean).forEach((x) => s.add(x))
    })
    return [...s]
  }, [sources])

  // 历史日志暂存按 IP 建索引：暂存主键可能是 s<id>（台账条目）或 IP（探测结果），
  // 列表这边手里只有 IP，所以要两头都翻一遍。
  const historyByIP = useMemo(() => {
    const m = new Map()
    ;(historyStamps || []).forEach((s) => { if (s.ip) m.set(s.ip, s) })
    ;(sources || []).forEach((r) => {
      if (!r.id) return
      const st = (historyStamps || []).find((x) => x.host_key === `s${r.id}`)
      if (!st) return
      String(r.match_ip || '').split(/[,\n]/).map((x) => x.trim()).filter(Boolean)
        .forEach((ip) => { if (!ip.includes('/')) m.set(ip, st) })
    })
    return m
  }, [historyStamps, sources])

  // 资产探测结果 + syslog 上报主机 + 只靠历史日志露过面的设备，按 IP 去重。
  const candidates = useMemo(() => {
    const seen = new Map()
    const out = []
    const push = (a, via) => {
      if (!a.ip) return
      const hit = seen.get(a.ip)
      if (hit) {
        if (via && !hit._via.includes(via)) hit._via.push(via)
        // 探测结果自带的主机名/系统信息优先，syslog 只补空字段
        if (!hit.hostname && a.hostname) hit.hostname = a.hostname
        if (!hit.os_guess && a.os_guess) hit.os_guess = a.os_guess
        return
      }
      const row = { ...a, _via: via ? [via] : [] }
      seen.set(a.ip, row)
      out.push(row)
    }
    ;(assets || []).forEach((a) => push(a, 'scan'))
    ;(syslogHosts || []).forEach((h) => push({
      ip: h.ip, hostname: h.hostname, os_guess: h.os_name || h.os || '',
      first_seen: h.last_seen, last_seen: h.last_seen,
      open_count: 0, source: 'syslog', ports: []
    }, h.mode === 'agent' ? 'agent' : 'syslog'))
    // 只拉过历史日志、既没被扫到也没推 syslog 的设备同样算"发现了"，
    // 否则这批资产会永远卡在看不见的地方。
    ;(historyStamps || []).forEach((st) => {
      const ip = st.ip || (st.host_key && !st.host_key.startsWith('s') ? st.host_key : '')
      if (!ip) return
      push({ ip, hostname: st.hostname, os_guess: '', source: 'history',
        first_seen: st.fetched_at, last_seen: st.fetched_at, ports: [] }, 'history')
    })
    // 数据库/历史日志命中的也要补上「历史日志」标签
    out.forEach((r) => {
      if (historyByIP.has(r.ip) && !r._via.includes('history')) r._via.push('history')
    })
    return out
  }, [assets, syslogHosts, historyStamps, historyByIP])

  const ignoredIPs = useMemo(() => new Set(ignored.map((x) => x.ip)), [ignored])
  const isConfirmed = (ip) => taken.some((c) => hitCidr(ip, c))
  const isIgnored = (ip) => ignoredIPs.has(ip)
  const pending = useMemo(() => candidates.filter((a) => !isIgnored(a.ip) && !isConfirmed(a.ip)),
    [candidates, taken, ignoredIPs])
  const shown = onlyPending ? pending : candidates
  useEffect(() => { onPendingChange?.(pending.length) }, [pending.length, onPendingChange])

  // 忽略：只从待确认列表移除，不删除探测记录；再次扫描仍可在「查看全部」里看到。
  const doIgnore = async (rows) => {
    const ips = rows.map((r) => r.ip).filter((ip) => ip && !isIgnored(ip) && !isConfirmed(ip))
    if (!ips.length) return
    setBusy(true)
    try {
      const r = await api('/assets/ignored', { method: 'POST', body: { ips, note: '手动忽略' } })
      message.success(`已忽略 ${r.affected ?? ips.length} 台主机，可在「查看全部」里取消忽略`)
      setSelected([])
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const doUnignore = async (ip) => {
    try {
      await api(`/assets/ignored/${encodeURIComponent(ip)}`, { method: 'DELETE' })
      message.success('已取消忽略，主机重新进入待确认列表')
      load()
    } catch (e) { message.error(e.message) }
  }

  // 单条确认：不再静默登记一条只有名字的记录，直接打开「新增资产」
  // 弹框并把已经发现的信息填好（IP / 主机名 / 系统 / 厂商 / 来源备注），
  // 厂商、位置、负责人这些正好一次填完。
  const prefillOf = (r) => ({
    name: r.hostname || r.ip,
    match_ip: r.ip,
    match_host: r.hostname || '',
    os_name: r.os_guess || '',
    vendor: r.vendor || '',
    source_type: 'other',
    note: `由${(VIA[r._via?.[0]] || {}).label || '资产发现'}登记` +
      (r.os_guess ? `（${r.os_guess}）` : '') +
      (r._via?.includes('history') ? '，含历史日志' : '')
  })

  const askConfirm = (r) => {
    if (!onAddAsset) { doConfirm([r]); return }
    onAddAsset(prefillOf(r))
  }

  // 批量确认：一次登记多台，逐台补全信息不现实，仍按发现到的信息直接登记。
  const doConfirm = async (rows) => {
    if (!rows.length) return
    setBusy(true)
    let n = 0
    try {
      for (const r of rows) {
        await api('/syslog/sources', {
          method: 'POST',
          body: {
            name: r.hostname || r.ip,
            match_ip: r.ip,
            match_host: r.hostname || '',
            source_type: 'other',
            kind: 'server',
            encoding: 'utf-8',
            category: '',
            note: `由资产确认登记（${r.os_guess || '系统未知'}${r.vendor ? ' · ' + r.vendor : ''}）`
          }
        })
        n++
      }
      message.success(`已确认 ${n} 台资产，可在「资产台账」补全信息`)
      setSelected([])
      load()
      onChanged?.()
    } catch (e) {
      message.error(e.message)
      load()
    } finally { setBusy(false) }
  }

  // 暂存主键要与后端 store.AssetHistoryKeyFor 一致：台账条目用 s<id>，否则用 IP。
  const historyKeyOf = (r) => {
    const ip = r.ip
    const src = (sources || []).find((s) => {
      if (!s.match_ip || !ip) return false
      return String(s.match_ip).split(/[,\n]/).map((x) => x.trim()).includes(ip)
    })
    if (src?.id) return `s${src.id}`
    const st = historyByIP.get(ip)
    return st?.host_key || ip
  }

  // 拉一次资产的历史日志：已入库的走日志查询，未入库的读暂存。
  const openHistory = async (r, prefer = '') => {
    setLogHost(r)
    setLogRows([]); setLogTotal(0)
    setStaged(null)
    setLogTab(prefer || 'stored')
    const key = historyKeyOf(r)
    const host = String(r.hostname || r.ip || '').trim()
    const to = Math.floor(Date.now() / 1000)
    setStagedLoading(true); setLogLoading(true)
    const [st, d] = await Promise.all([
      api('/assets/history', { params: { key, limit: 1000 } }).catch(() => null),
      host ? api('/logs', { params: { host, from: to - 30 * 86400, to, limit: 50 } }).catch(() => null) : null
    ])
    if (st?.exists) setStaged(st)
    if (d) { setLogRows(d.items || []); setLogTotal(d.total || 0) }
    setStagedLoading(false); setLogLoading(false)
    // 有暂存就先让人看暂存——那才是"还没进日志分析"的那批
    if (!prefer && st?.exists && (st.parsed || 0) > 0 && !st.committed) setLogTab('staged')
  }

  const reloadStaged = async () => {
    if (!logHost) return
    const key = historyKeyOf(logHost)
    setStagedLoading(true)
    const st = await api('/assets/history', { params: { key, limit: 1000 } }).catch(() => null)
    setStaged(st?.exists ? st : null)
    setStagedLoading(false)
    return st
  }

  const reloadStamp = async () => {
    try {
      const hs = await api('/assets/history/pending')
      setHistoryStamps(hs.items || [])
    } catch { /* 列表标记失败不影响主流程 */ }
  }

  const openFetch = () => {
    setFetchKind('remotefile')
    fetchForm.resetFields()
    fetchForm.setFieldsValue({
      source_kind: 'remotefile', protocol: 'sftp', host: logHost?.ip || '',
      path: '/var/log/syslog', limit: 1000
    })
    setFetchOpen(true)
  }

  const doFetch = async () => {
    const v = await fetchForm.validateFields()
    setFetching(true)
    try {
      const r = await api('/assets/history/fetch', {
        method: 'POST',
        body: {
          ...v,
          key: historyKeyOf(logHost),
          ip: logHost?.ip || '',
          hostname: logHost?.hostname || logHost?.ip || ''
        }
      })
      message.success(`已解析 ${r.parsed} 条（原始 ${r.total} 行），先暂存未入库`)
      setFetchOpen(false)
      await reloadStaged()
      await reloadStamp()
      setLogTab('staged')
    } catch (e) { message.error(e.message) } finally { setFetching(false) }
  }

  const doCommit = async () => {
    if (!logHost) return
    setCommitting(true)
    try {
      const r = await api('/assets/history/commit', {
        method: 'POST',
        body: { key: historyKeyOf(logHost), hostname: logHost.hostname || logHost.ip }
      })
      message.success(`已入库 ${r.imported} 条，现在到「日志分析」能查到了`)
      await reloadStaged()
      await reloadStamp()
      const to = Math.floor(Date.now() / 1000)
      const d = await api('/logs', {
        params: { host: String(logHost.hostname || logHost.ip), from: to - 30 * 86400, to, limit: 50 }
      }).catch(() => null)
      if (d) { setLogRows(d.items || []); setLogTotal(d.total || 0) }
      onChanged?.()
    } catch (e) { message.error(e.message) } finally { setCommitting(false) }
  }

  const doDropStaged = async () => {
    if (!logHost) return
    try {
      await api('/assets/history', { method: 'DELETE', params: { key: historyKeyOf(logHost) } })
      message.success('已丢弃这批暂存，日志库不受影响')
      setStaged(null)
      await reloadStamp()
    } catch (e) { message.error(e.message) }
  }

  const stagedItems = staged?.items || []
  const storedCount = staged?.imported || 0

  return (
    <>
    <Card
      className="ll-card" size="small"
      title={<Space size={10}>
        <SafetyCertificateOutlined />
        <span>待确认资产</span>
        <Text type="secondary" style={{ fontSize: 12 }}>探测、syslog 上报或历史日志发现的主机，确认后纳入资产台账</Text>
        {pending.length > 0 && <Tag color="orange">{pending.length} 台待确认</Tag>}
      </Space>}
      extra={
        <Space wrap size={8}>
          <Tooltip title="关闭后可查看全部发现结果，包括已确认的主机">
            <Space size={6}>
              <Text type="secondary" style={{ fontSize: 12 }}>只看未确认</Text>
              <Switch size="small" checked={onlyPending} onChange={setOnlyPending} />
            </Space>
          </Tooltip>
          <Button size="small" icon={<ReloadOutlined />} onClick={load} loading={loading}>刷新</Button>
          <Button size="small" icon={<PlusOutlined />} onClick={() => onAddAsset?.({})}>新增资产</Button>
          <Popconfirm
            title={`确认这 ${selected.length} 台主机为资产？`}
            description="按发现到的 IP / 主机名直接登记；要逐台补全厂商、位置请用行内「确认」。"
            onConfirm={() => doConfirm(selected)}
          >
            <Button type="primary" size="small" icon={<CheckOutlined />}
              disabled={!selected.length} loading={busy}>批量确认</Button>
          </Popconfirm>
          <Popconfirm
            title={`忽略这 ${selected.length} 台主机？`}
            description="不再出现在待确认列表，之后可在「查看全部」里取消忽略。"
            onConfirm={() => doIgnore(selected)}
          >
            <Button size="small" icon={<StopOutlined />}
              disabled={!selected.length} loading={busy}>批量忽略</Button>
          </Popconfirm>
        </Space>
      }
      styles={{ body: { padding: 0 } }}
    >
      <Table
        size="small" rowKey="ip" dataSource={shown} loading={loading}
        rowSelection={{
          selectedRowKeys: selected,
          onChange: (keys) => setSelected(keys.map(String)),
          getCheckboxProps: (r) => ({ disabled: isConfirmed(r.ip) || isIgnored(r.ip) })
        }}
        pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (n) => `共 ${n} 条` }}
        locale={{ emptyText: <Empty description={onlyPending ? '没有待确认资产，探测、syslog 上报或历史日志发现的主机都已处理' : '暂无发现结果，可执行「资产探测」、让设备推 syslog，或拉一次历史日志'} /> }}
        columns={[
          { title: 'IP', dataIndex: 'ip', width: 152, render: (v) => <span className="ll-mono" style={{ fontWeight: 600 }}>{v}</span> },
          { title: '主机名', dataIndex: 'hostname', width: 190, render: (v) => v || <Text type="secondary">-</Text> },
          {
            // 这一列回答「这台是怎么被发现的」：同一台可能同时被扫描、syslog、
            // 历史日志发现，全列出来，不用再去猜为什么它在待确认里。
            title: '发现方式', key: 'via', width: 200,
            render: (_, r) => (
              <Space size={4} wrap>
                {(r._via || []).map((v) => (
                  <Tag key={v} color={(VIA[v] || {}).color} bordered={false}
                    style={{ marginInlineEnd: 0, fontSize: 11.5 }}>
                    {(VIA[v] || {}).label || v}
                  </Tag>
                ))}
                {!r._via?.length && <Text type="secondary">-</Text>}
              </Space>
            )
          },
          { title: '首次发现', dataIndex: 'first_seen', width: 156, render: (v) => <span style={{ fontSize: 12 }}>{fmtTime(v)}</span> },
          { title: '最近发现', dataIndex: 'last_seen', width: 96, render: (v) => <span style={{ fontSize: 12, color: '#64748b' }}>{fmtAgo(v)}</span> },
          {
            title: '状态', key: 'confirm', width: 100,
            render: (_, r) => isConfirmed(r.ip)
              ? <Tag color="green">已确认</Tag>
              : isIgnored(r.ip)
                ? <Tag color="default">已忽略</Tag>
                : <Tag color="orange">待确认</Tag>
          },
          {
            title: '操作', key: 'op', width: 200,
            render: (_, r) => {
              const logBtn = (
                <Tooltip title="查看历史日志：已入库的、以及拉回来还没入库的">
                  <Button type="text" size="small" icon={<FileTextOutlined />}
                    onClick={() => openHistory(r)} />
                </Tooltip>
              )
              if (isConfirmed(r.ip)) return logBtn
              if (isIgnored(r.ip)) return (
                <Space size={2}>
                  {logBtn}
                  <Button type="link" size="small" icon={<UndoOutlined />} onClick={() => doUnignore(r.ip)}>取消忽略</Button>
                </Space>
              )
              return (
                <Space size={4}>
                  {logBtn}
                  <Tooltip title="打开「新增资产」并自动填入已发现的信息">
                    <Button type="primary" size="small" icon={<CheckOutlined />}
                      loading={busy} onClick={() => askConfirm(r)}>确认</Button>
                  </Tooltip>
                  <Button size="small" icon={<CloseOutlined />} loading={busy} onClick={() => doIgnore([r])}>忽略</Button>
                </Space>
              )
            }
          }
        ]}
      />
    </Card>

    <Collapse style={{ marginTop: 12 }}>
      <Collapse.Panel
        key="rules"
        header={
          <Space size={8}>
            <ThunderboltOutlined />
            <span>自动确认规则</span>
            <Text type="secondary" style={{ fontSize: 12 }}>按 IP / 主机名批量确认或忽略探测结果</Text>
          </Space>
        }
      >
        <AutoConfirmRules onApplied={() => { load(); onChanged?.() }} />
      </Collapse.Panel>
    </Collapse>

    <Drawer
      open={!!logHost} onClose={() => setLogHost(null)} width={900}
      title={<Space size={8} wrap>
        <FileTextOutlined />
        <span style={{ fontWeight: 600 }}>{logHost?.hostname || logHost?.ip}</span>
        {logHost?.ip && logHost?.hostname && <Text type="secondary" className="ll-mono" style={{ fontSize: 12 }}>{logHost.ip}</Text>}
        <Tag color="blue" style={{ marginInlineEnd: 0 }}>历史日志</Tag>
      </Space>}
      extra={<Space size={8}>
        <Button size="small" icon={<CloudDownloadOutlined />} onClick={openFetch}>拉取历史日志</Button>
        <Popconfirm
          title={`把这批 ${staged?.parsed || 0} 条日志入库？`}
          description="入库后才会出现在「日志分析」，并参与事件与告警；同一批只能入一次。"
          onConfirm={doCommit}
          disabled={!staged?.exists || !(staged?.parsed > 0) || staged?.committed}
        >
          <Button size="small" type="primary" icon={<ImportOutlined />}
            loading={committing} disabled={!staged?.exists || !(staged?.parsed > 0) || !!staged?.committed}>
            入库
          </Button>
        </Popconfirm>
        <Button size="small" icon={<ReloadOutlined />} loading={logLoading || stagedLoading}
          onClick={() => openHistory(logHost, logTab)}>刷新</Button>
      </Space>}
    >
      <Tabs
        activeKey={logTab} onChange={setLogTab} className="ll-tabs"
        items={[
          {
            key: 'staged',
            label: <Space size={6}><HistoryOutlined />待入库
              {staged?.parsed > 0 && <Tag color={staged?.committed ? 'default' : 'purple'}
                style={{ marginInlineEnd: 0 }}>{staged.parsed} 条</Tag>}
            </Space>,
            children: (
              <div>
                {staged?.exists ? (
                  <>
                    <Alert
                      type={staged.committed ? 'success' : 'info'} showIcon style={{ marginBottom: 10 }}
                      message={staged.committed
                        ? `这批日志已于 ${fmtTime(staged.committed_at)} 由 ${staged.committed_by || '系统'} 入库 ${staged.imported} 条`
                        : '这批日志已经按当前规则解析，但还没有入库：日志分析里查不到，也不会触发事件与告警。'}
                      description={staged.committed
                        ? '暂存只用于回看，重复入库会被拒绝；需要补收请重新拉取。'
                        : `拉取 ${fmtTime(staged.fetched_at)} · ${staged.source_desc || staged.source_kind} · 原始 ${staged.total} 行，保留最近 ${staged.parsed} 条`}
                      action={!staged.committed && (
                        <Space direction="vertical" size={4}>
                          <Button size="small" type="primary" icon={<ImportOutlined />}
                            loading={committing} onClick={doCommit}>入库</Button>
                          <Popconfirm title="丢弃这批暂存？" description="只删暂存，日志库不受影响。"
                            onConfirm={doDropStaged}>
                            <Button size="small" danger icon={<DeleteOutlined />}>丢弃</Button>
                          </Popconfirm>
                        </Space>
                      )}
                    />
                    <Table
                      size="small" rowKey={(r, i) => `${r.ts}-${i}`} dataSource={stagedItems}
                      loading={stagedLoading} pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (n) => `共 ${n} 条` }}
                      scroll={{ x: 760 }}
                      locale={{ emptyText: <Empty description="暂存里没有条目" /> }}
                      columns={[
                        { title: '时间', dataIndex: 'ts', width: 156, render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{fmtTime(v)}</span> },
                        {
                          title: '级别', dataIndex: 'severity', width: 86,
                          render: (v) => <Tag color={SEVERITY_COLOR[v]} style={{ marginInlineEnd: 0 }}>{severityLabel(v)}</Tag>
                        },
                        {
                          title: '日志类型', dataIndex: 'category', width: 106,
                          render: (v) => <Tag color={CATEGORY_TAG[v]} style={{ marginInlineEnd: 0 }}>{CATEGORY_LABEL[v] || v}</Tag>
                        },
                        {
                          title: '事件归类', dataIndex: 'event', width: 140,
                          render: (v) => v ? <span style={{ color: '#2563eb', fontSize: 12.5 }}>{eventLabel(v)}</span> : <Text type="secondary">-</Text>
                        },
                        {
                          title: '内容', dataIndex: 'message', ellipsis: { showTitle: true },
                          render: (v, r) => <span style={{ fontSize: 12.5 }}>{r.summary || v}</span>
                        }
                      ]}
                    />
                  </>
                ) : (
                  <Empty
                    description={stagedLoading ? '读取暂存…' : '还没有拉过历史日志'}
                    image={Empty.PRESENTED_IMAGE_SIMPLE}
                  >
                    <Button type="primary" icon={<CloudDownloadOutlined />} onClick={openFetch}>拉取历史日志</Button>
                    <div style={{ marginTop: 8, fontSize: 12, color: '#94a3b8' }}>
                      从设备的日志文件或日志接口取最近 1000 条，解析后先暂存，确认后再入库。
                    </div>
                  </Empty>
                )}
              </div>
            )
          },
          {
            key: 'stored',
            label: <Space size={6}><FileTextOutlined />已入库
              <Text type="secondary" style={{ fontSize: 11.5 }}>最近 30 天 · {logTotal}</Text>
            </Space>,
            children: (
              <>
                <Table
                  size="small" rowKey={(r) => r.id} dataSource={logRows} loading={logLoading}
                  pagination={false} scroll={{ y: 'calc(100vh - 300px)' }}
                  locale={{ emptyText: <Empty description="该资产最近 30 天没有已入库的日志" /> }}
                  columns={[
                    { title: '时间', dataIndex: 'ts', width: 156, render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{fmtTime(v)}</span> },
                    {
                      title: '级别', dataIndex: 'severity', width: 86,
                      render: (v) => <Tag color={SEVERITY_COLOR[v]} style={{ marginInlineEnd: 0 }}>{severityLabel(v)}</Tag>
                    },
                    {
                      title: '日志类型', dataIndex: 'category', width: 106,
                      render: (v) => <Tag color={CATEGORY_TAG[v]} style={{ marginInlineEnd: 0 }}>{CATEGORY_LABEL[v] || v}</Tag>
                    },
                    {
                      title: '事件归类', dataIndex: 'event', width: 140,
                      render: (v) => v ? <span style={{ color: '#2563eb', fontSize: 12.5 }}>{eventLabel(v)}</span> : <Text type="secondary">-</Text>
                    },
                    { title: '内容', dataIndex: 'message', ellipsis: { showTitle: true }, render: (v, r) => <span style={{ fontSize: 12.5 }}>{r.summary || v}</span> }
                  ]}
                />
                <div style={{ marginTop: 10, display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <Text type="secondary" style={{ fontSize: 12 }}>
                    {logTotal > logRows.length
                      ? `只显示最近 ${logRows.length} 条（共 ${logTotal} 条）`
                      : (storedCount > 0 ? `其中 ${storedCount} 条由历史日志入库` : '')}
                  </Text>
                  <Button size="small" type="link"
                    onClick={() => navigate(`/logs?from=30d&host=${encodeURIComponent(logHost?.hostname || logHost?.ip || '')}`)}>
                    在日志分析中查看
                  </Button>
                </div>
              </>
            )
          }
        ]}
      />
    </Drawer>

    <Modal
      open={fetchOpen} title={<Space size={8}><CloudDownloadOutlined />拉取历史日志</Space>}
      onCancel={() => setFetchOpen(false)} onOk={doFetch} okText="拉取并解析"
      confirmLoading={fetching} width={620} destroyOnClose
    >
      <Alert type="info" showIcon style={{ marginBottom: 12 }}
        message="最多保留最近 1000 条，重复拉取会覆盖上一次暂存"
        description="拉回来的日志会按当前解析规则解析成条目先暂存，不进日志库，所以「日志分析」里看不到；点「入库」后才和正常采集的日志一样可检索、可触发事件与告警。" />
      <Form form={fetchForm} layout="vertical" initialValues={{ source_kind: 'remotefile', protocol: 'sftp', limit: 1000, path: '/var/log/syslog' }}>
        <Form.Item name="source_kind" label="日志来源">
          <Select options={SOURCE_KINDS} onChange={(v) => setFetchKind(v)} />
        </Form.Item>
        {fetchKind === 'remotefile' && (
          <>
            <div style={{ display: 'flex', gap: 10 }}>
              <Form.Item name="protocol" label="协议" style={{ flex: '0 0 150px' }}>
                <Select options={[
                  { value: 'sftp', label: 'SFTP / SSH' },
                  { value: 'ftp', label: 'FTP' },
                  { value: 'ftps', label: 'FTPS' },
                  { value: 'nfs', label: 'NFS（服务器已挂载）' }
                ]} />
              </Form.Item>
              <Form.Item name="host" label="设备地址" style={{ flex: 1 }}>
                <Input placeholder="10.0.0.31" />
              </Form.Item>
              <Form.Item name="port" label="端口" style={{ flex: '0 0 100px' }}>
                <InputNumber min={1} max={65535} style={{ width: '100%' }} placeholder="22" />
              </Form.Item>
            </div>
            <div style={{ display: 'flex', gap: 10 }}>
              <Form.Item name="user" label="用户名" style={{ flex: 1 }}>
                <Input placeholder="root" autoComplete="off" />
              </Form.Item>
              <Form.Item name="password" label="密码" style={{ flex: 1 }}>
                <Input.Password placeholder="留空表示用免密（密钥）" autoComplete="new-password" />
              </Form.Item>
            </div>
            <Form.Item name="path" label="日志文件路径"
              extra="支持通配（/var/log/*.log）；匹配到多个文件时取最近修改的那个">
              <Input placeholder="/var/log/syslog" />
            </Form.Item>
          </>
        )}
        {fetchKind === 'api' && (
          <>
            <Form.Item name="url" label="日志接口地址"
              rules={[{ required: true, message: '请填写接口地址' }]}>
              <Input placeholder="http://10.0.0.31:8080/api/logs?limit=1000" />
            </Form.Item>
            <Form.Item name="headers" label="请求头" extra="每行一个，如 Authorization: Bearer xxx">
              <TextArea rows={2} placeholder="可选" />
            </Form.Item>
          </>
        )}
        {fetchKind === 'paste' && (
          <Form.Item name="content" label="日志内容"
            rules={[{ required: true, message: '请粘贴日志内容' }]}>
            <TextArea rows={8} placeholder={'每行一条原始日志，例如：\n<38>Dec  3 07:06:38 fw-core sshd[2153]: Failed password for root from 10.0.0.9 port 51234 ssh2'}
              style={{ fontFamily: 'ui-monospace, Menlo, monospace', fontSize: 12 }} />
          </Form.Item>
        )}
        <Form.Item name="limit" label="最多保留条数" extra="上限 1000 条，取日志末尾（最新的那段）">
          <InputNumber min={1} max={1000} style={{ width: 160 }} />
        </Form.Item>
      </Form>
    </Modal>
    </>
  )
}

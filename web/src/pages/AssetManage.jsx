import React, { useEffect, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import {
  Card, Row, Col, Table, Tag, Button, Space, Form, Input, InputNumber, Select, Switch,
  Tooltip, Popconfirm, App as AntApp, Typography, Modal, Empty, Upload, Tabs, Badge
} from 'antd'
import {
  PlusOutlined, ReloadOutlined, ImportOutlined,
  ExportOutlined, ClusterOutlined, ApiOutlined,
  ExperimentOutlined, DeleteOutlined, CopyOutlined,
  FileSearchOutlined, DashboardOutlined, EditOutlined, CheckOutlined, SettingOutlined
} from '@ant-design/icons'
import { api, BASE, getToken, fmtAgo, copyText, CATEGORY_LABEL, CATEGORY_TAG, severityLabel, eventLabel } from '../api'
import AgentPanel from '../components/AgentPanel'
import { useColumnPrefs, ResizableTitle } from '../components/ColumnTools'
import { AssetIdent, IdentAuto, useCatalog, identOptions } from '../components/AssetIdentity'
import DeviceTypePicker from '../components/DeviceTypePicker'
import Assets from './Assets'
import AssetConfirm from './AssetConfirm'
import HelpTip from '../components/HelpTip'

const { Text, Paragraph } = Typography
const { TextArea } = Input

// 接入方式：前四种会真的参与接收链路；agent/snmp 才具备主机监控能力，
// 其余资产只有日志审计能力，后三种只用于资产盘点。
const TYPE_MAP = {
  syslog: { label: 'syslog 上报', color: 'blue', live: true },
  kafka: { label: 'Kafka 采集', color: 'purple', live: true },
  agent: { label: 'Agent 采集', color: 'cyan', live: true, monitor: true },
  snmp: { label: 'SNMP 采集', color: 'green', live: true, monitor: true },
  network: { label: '网络设备', color: 'geekblue', live: false },
  app: { label: '业务系统', color: 'orange', live: false },
  other: { label: '其他', color: 'default', live: false }
}

// 一台资产可以同时有多条日志采集通道；接入方式仍保留为台账主分类。
// 本地文件读取（file）已移除：服务端读不到资产本机文件，是无效配置。
// FTP / SFTP 合并为「远程文件读取」，在配置框里自己选协议。
const COLLECT_MODES = [
  { value: 'syslog', label: 'syslog 上报' },
  { value: 'api', label: 'API 采集' },
  { value: 'kafka', label: 'Kafka 采集' },
  { value: 'agent', label: 'Agent 日志' },
  { value: 'remotefile', label: '远程文件读取' }
]
// 需要单独配置框的采集方式：api/kafka 走推送或订阅，remotefile 走远程目录读日志
const NEED_CONFIG_MODES = ['api', 'kafka', 'remotefile']
const COLLECT_LABEL = Object.fromEntries(COLLECT_MODES.map((x) => [x.value, x.label]))
const FILE_PROTOCOLS = [
  { value: 'sftp', label: 'SFTP / SSH' },
  { value: 'ftp', label: 'FTP' },
  { value: 'ftps', label: 'FTPS（显式 TLS）' },
  { value: 'nfs', label: 'NFS（服务器已挂载目录）' }
]
const MONITOR_MODES = [
  { value: 'agent', label: 'Agent 指标' },
  { value: 'snmp', label: 'SNMP 指标' },
  { value: 'api', label: 'API 指标' }
]
const MONITOR_LABEL = Object.fromEntries(MONITOR_MODES.map((x) => [x.value, x.label]))

// 「资产标识」六项的候选全部来自「资产标识库」，但一律允许手写：
// 标识库是候选池，不是白名单——现场总有来不及入库的设备。
const IDENT_TIP = '候选项来自「资产标识库」，也可以直接输入库里还没有的值'

const CATEGORY_OPTS = [
  { value: '', label: '跟随解析结果' },
  { value: 'security', label: '安全日志' },
  { value: 'system', label: '系统日志' },
  { value: 'metric', label: '性能监控' },
  { value: 'app', label: '应用日志' },
  { value: 'database', label: '数据库日志' },
  { value: 'network', label: '网络设备日志' },
  { value: 'audit', label: '审计日志' }
]

// 资产信息只读视图：只展示已经填写的字段，空字段留到点「编辑」后再出现
const ASSET_INFO_FIELDS = [
  { name: 'owner', label: '资产负责人' },
  { name: 'location', label: '地理位置' },
  { name: 'room_location', label: '机房位置' },
  { name: 'rack_location', label: '上架位置' },
  { name: 'vendor', label: '设备厂商' },
  { name: 'model', label: '设备型号' },
  { name: 'os_name', label: '系统版本' },
  { name: 'db_name', label: '数据库' },
  { name: 'device_node', label: '设备子项' },
  { name: 'note', label: '备注' }
]

const IMPORT_SAMPLE = `name,match_ip,match_host,source_type,device_type,device_node,vendor,model,os_name,db_name,encoding,category,location,owner,note
fw-core-01,10.0.1.1,,syslog,安全设备,Web应用防火墙,华为,USG6320,,,utf-8,security,机房 A / A01,张三,出口防火墙
sw-acc-02,10.0.2.0/24,,syslog,网络设备,交换机,新华三,S5130,,,gbk,network,机房 A / A12,李四,接入交换机（GBK 编码）
db-prod-01,10.0.3.21,,agent,服务器,,戴尔,PowerEdge R750,Ubuntu 24.04 LTS,MySQL 8.0,utf-8,system,机房 B / B03,王五,订单库主
` 

export default function AssetManage() {
  const { message } = AntApp.useApp()
  const [searchParams, setSearchParams] = useSearchParams()
  const rawTab = searchParams.get('tab')
  // 旧链接里的 tab=auto-confirm 已并入「资产确认」，统一跳过去
  const tab = rawTab === 'auto-confirm' ? 'confirm'
    : ['assets', 'confirm', 'scan'].includes(rawTab) ? rawTab : 'assets'
  const setTab = (v) => setSearchParams(v === 'assets' ? {} : { tab: v }, { replace: true })
  const [confirmPending, setConfirmPending] = useState(0)
  useEffect(() => {
    if (rawTab === 'auto-confirm') setSearchParams({ tab: 'confirm' }, { replace: true })
  }, [rawTab, setSearchParams])
  const [data, setData] = useState({ sources: [], hosts: [], charsets: [], types: [] })
  const [loading, setLoading] = useState(false)
  const [kw, setKw] = useState('')
  const [type, setType] = useState('')
  const [vendor, setVendor] = useState('')
  const [onlyLive, setOnlyLive] = useState(false)
  const [edit, setEdit] = useState(null)
  const [busy, setBusy] = useState(false)
  const [imp, setImp] = useState(null)
  const [impText, setImpText] = useState('')
  const [selected, setSelected] = useState([])
  const [batchCat, setBatchCat] = useState('')
  const [agentHost, setAgentHost] = useState(null) // { hostId, host } 打开 Agent 管理抽屉
  // 资产确认里新增资产后要让「待确认」列表重新拉一次，否则刚确认的还挂在待办里
  const [confirmTick, setConfirmTick] = useState(0)
  // 资产标识库：列表要按类型上色、按 IP/类型搜，编辑弹窗要拿候选，统一在页面取一次。
  const catalog = useCatalog()

  const load = () => {
    setLoading(true)
    api('/syslog/sources')
      .then((d) => setData({
        sources: d.sources || [], hosts: d.hosts || [],
        charsets: d.charsets || [], types: d.types || []
      }))
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
  }
  useEffect(() => { load() }, [])

  // 从日志审计页点资产名跳过来：按名称定位资产并直接打开编辑抽屉。
  useEffect(() => {
    const asset = searchParams.get('asset')
    if (!asset || !data.sources.length) return
    const hit = data.sources.find((s) => (s.name || '') === asset)
      || data.sources.find((s) => (s.match_host || '').split(',').some((m) => m.trim() === asset))
    if (hit) setEdit({ ...hit })
    else {
      message.info(`台账里还没有「${asset}」，可据此新增资产`)
      setEdit({ name: asset })
    }
    const next = new URLSearchParams(searchParams)
    next.delete('asset')
    setSearchParams(next, { replace: true })
  }, [searchParams, data.sources])

  // 资产编号是人工抄进工单/表格的东西，点一下就能复制比选中再复制省事。
  const copyCode = async (code) => {
    if (await copyText(code)) message.success(`已复制 ${code}`)
    else message.error('复制失败，请手动选中复制')
  }

  // match_ip 支持多值与 CIDR，逐个比对；不能只做字符串相等。
  const ipIn = (hostIp, matchIp) => {
    if (!hostIp || !matchIp) return false
    const target = String(matchIp).trim()
    if (!target.includes('/')) return hostIp === target
    const [net, bits] = target.split('/')
    const maskLen = parseInt(bits, 10)
    if (Number.isNaN(maskLen)) return false
    const toInt = (s) => String(s).split('.').reduce((n, o) => (n << 8) | (Number(o) & 255), 0) >>> 0
    const m = maskLen === 0 ? 0 : (0xffffffff << (32 - maskLen)) >>> 0
    return (toInt(hostIp) & m) === (toInt(net) & m)
  }

  const hostOf = (r) => {
    const name = (r?.name || '').toLowerCase()
    const matchIps = String(r?.match_ip || '').split(/[,\n]/).map((x) => x.trim()).filter(Boolean)
    return (data.hosts || []).find((h) => {
      if (name && (h.hostname || '').toLowerCase() === name) return true
      return matchIps.some((m) => ipIn((h.ip || '').trim(), m))
    })
  }

  const vendors = useMemo(() => {
    const s = new Set()
    ;(data.sources || []).forEach((r) => r.vendor && s.add(r.vendor))
    return [...s].sort()
  }, [data.sources])

  // 「有在采」的判定随功能开关走：接入方式只说明当初怎么接的，
  // 真正决定这台机器现在有没有数据的，是日志审计 / 主机监控这两个开关。
  const isOn = (r) => r.enabled !== false
    && (r.log_enabled !== false || (!!r.monitor_enabled && !!r.monitor_mode))

  const rows = useMemo(() => {
    const k = kw.trim().toLowerCase()
    return (data.sources || []).filter((r) => {
      if (onlyLive && !isOn(r)) return false
      if (type && (r.source_type || 'syslog') !== type) return false
      if (vendor && r.vendor !== vendor) return false
      if (!k) return true
      // 关键词覆盖资产标识：「安全设备」「Ubuntu」「MySQL」都能搜到，不用先切筛选器
      return [r.name, r.asset_code, r.match_ip, r.match_host, r.vendor, r.model, r.category,
        r.device_type, r.device_node, r.os_name, r.db_name,
        r.location, r.room_location, r.rack_location, r.owner, r.note,
        r.encoding, r.collect_modes, r.monitor_mode]
        .join(' ').toLowerCase().includes(k)
    })
  }, [data.sources, kw, type, vendor, onlyLive])

  const summary = useMemo(() => {
    const all = data.sources || []
    // 两个功能各自计数：接入方式已经退居次要，「开了哪些能力」才是台账要回答的问题
    const on = all.filter((r) => r.enabled !== false)
    const logs = on.filter((r) => r.log_enabled !== false).length
    const mons = on.filter((r) => !!r.monitor_enabled && !!r.monitor_mode).length
    return { total: all.length, logs, mons }
  }, [data.sources])

  const save = async (v) => {
    setBusy(true)
    try {
      const body = { ...v, enabled: v.enabled !== false }
      if (edit?.id) {
        await api(`/syslog/sources/${edit.id}`, { method: 'PUT', body })
      } else {
        await api('/syslog/sources', { method: 'POST', body })
      }
      message.success(edit?.id ? '已保存' : '已新增')
      setEdit(null)
      load()
      setConfirmTick((t) => t + 1)
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 资产确认里点「确认」不再静默登记一条只有名字的记录，而是直接打开
  // 「新增资产」并把发现到的信息预填进来。设备类型按厂商 / 系统名粗判一次，
  // 判不出来就留「其他」，不猜得太细——填错比留空更麻烦。
  const openFromDiscovery = (r) => {
    const names = (catalog.deviceTypes || []).map((t) => t.name)
    // os_guess 是探测结果的字段名，os_name 是台账字段名，两个都读一遍：
    // 资产确认传过来的是已映射好的台账字段，别只认其中一个。
    const txt = `${r.hostname || r.name || ''} ${r.os_name || r.os_guess || ''} ${r.vendor || ''}`.toLowerCase()
    const pick = (want, re) => (re.test(txt) && (!names.length || names.includes(want)) ? want : '')
    const guess = pick('网络设备', /huawei|h3c|cisco|ruijie|juniper|fortinet|sangfor|深信服|防火墙|交换机|路由器|f[ws]-/)
      || pick('安全设备', /waf|ips|ids|堡垒机|vpn|审计|防病毒/)
      || pick('服务器', /linux|ubuntu|centos|debian|redhat|windows|kernel|vmware/)
      || pick('终端', /macos|打印机/)
    setEdit({ ...r, device_type: guess || '其他' })
  }

  const remove = async (r) => {
    try {
      await api(`/syslog/sources/${r.id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  // 批量操作：删除 / 启用 / 停用 / 改分类。
  const bulk = async (action, category) => {
    const ids = selected.map((x) => x.id)
    if (!ids.length) return
    setBusy(true)
    try {
      const r = await api('/syslog/sources/bulk', {
        method: 'POST', body: { action, ids, category: category || '' }
      })
      message.success(`已处理 ${r.affected ?? ids.length} 项`)
      setSelected([])
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 行选择配置：只有登记过（有 id）的资产可多选，自动登记的「自动」条目除外。
  // key 与 rowKey 保持一致：正式资产用 s{id}，虚拟资产用 name。
  const rowKeyOf = (r) => (r.id ? `s${r.id}` : `v-${r.name || r.match_ip || ''}`)
  const rowSelection = {
    fixed: true,
    columnWidth: 40,
    selectedRowKeys: selected.map(rowKeyOf),
    onChange: (_keys, rows) => setSelected(rows),
    getCheckboxProps: (r) => ({ disabled: !r.id })
  }

  const toggle = async (r, on) => {
    try {
      await api(`/syslog/sources/${r.id}`, { method: 'PUT', body: { ...r, enabled: on } })
      setData((d) => ({
        ...d,
        sources: d.sources.map((x) => (x.id === r.id ? { ...x, enabled: on } : x))
      }))
    } catch (e) { message.error(e.message) }
  }

  const doImport = async () => {
    setBusy(true)
    try {
      const r = await api('/syslog/sources/import', { method: 'POST', body: { csv: impText } })
      message.success(`导入完成：新增 ${r.imported} 条，更新 ${r.updated} 条` +
        (r.errors?.length ? `，${r.errors.length} 行有问题` : ''))
      setImp(null)
      setImpText('')
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 导出走真实文件下载：直接拼 URL 会丢 Authorization，所以用 fetch 取 blob。
  const doExport = async () => {
    try {
      const res = await fetch(`${BASE}/api/syslog/sources/export`, {
        headers: { Authorization: `Bearer ${getToken()}` }
      })
      if (!res.ok) throw new Error('导出失败')
      const blob = await res.blob()
      const a = document.createElement('a')
      a.href = URL.createObjectURL(blob)
      a.download = 'asset-inventory.csv'
      a.click()
      URL.revokeObjectURL(a.href)
    } catch (e) { message.error(e.message) }
  }

  // 列定义：key 同时是「列显隐 / 列宽」偏好的存储标识，改标题不会重置用户布局。
  const baseColumns = [
    {
      key: 'name', title: '资产', dataIndex: 'name', width: 168, always: true, fixed: 'left',
      render: (v, r) => (
        <Tooltip title={v}>
          <span style={{ display: 'inline-block', maxWidth: 190, verticalAlign: 'middle', lineHeight: 1.5 }}>
            <a style={{ fontWeight: 500, cursor: 'pointer', whiteSpace: 'normal', wordBreak: 'break-all' }}
              onClick={() => setEdit({ ...r })}>{v}</a>
            {!r.id && <Tag color="cyan" style={{ marginLeft: 6, fontSize: 10 }}>自动</Tag>}
          </span>
        </Tooltip>
      )
    },
    {
      key: 'asset_code', title: '资产编号', dataIndex: 'asset_code', width: 118, fixed: 'left',
      render: (v) => (v
        ? (
          <Tooltip title="点击复制资产编号">
            <span className="ll-code-cell" style={{ cursor: 'copy' }} onClick={() => copyCode(v)}>
              {v}
            </span>
          </Tooltip>
        )
        : <Text type="secondary" style={{ fontSize: 12 }}>待分配</Text>)
    },
    {
      // 这一列回答的是「这台资产现在在干什么」，不是「当初怎么接进来的」：
      // 只看两个独立开关的结果，接入方式挪进日志审计的悬停说明里。
      key: 'access', title: '功能模式', width: 160,
      render: (_, r) => {
        const logOn = r.log_enabled !== false && r.enabled !== false
        const monOn = !!r.monitor_enabled && !!r.monitor_mode
        // 采集通道去掉与主分类相同的那一路，避免「Agent 采集 / Agent 日志」重复
        const st = r.source_type || 'syslog'
        const modes = [...new Set(String(r.collect_modes || '').split(',').filter(Boolean))]
          .filter((m) => m !== st)
        const logTip = logOn
          ? `日志审计：${[TYPE_MAP[st]?.label, ...modes.map((m) => COLLECT_LABEL[m] || m)]
            .filter(Boolean).join(' · ')}`
          : '这台资产已关闭日志审计，上报的日志一律丢弃'
        if (!logOn && !monOn) {
          return <Text type="secondary" style={{ fontSize: 12 }}>未开启</Text>
        }
        return (
          <Space size={4} wrap>
            {logOn && (
              <Tooltip title={logTip}>
                <Tag color="blue" bordered={false} className="ll-mode-tag">
                  <FileSearchOutlined />日志审计
                </Tag>
              </Tooltip>
            )}
            {monOn && (
              <Tooltip title={`主机监控：${MONITOR_LABEL[r.monitor_mode] || r.monitor_mode}`}>
                <Tag color="green" bordered={false} className="ll-mode-tag">
                  <DashboardOutlined />主机监控
                </Tag>
              </Tooltip>
            )}
          </Space>
        )
      }
    },
    {
      // 资产归类只按日志源 IP；主机名仅兼容老数据，不再在台账里展示。
      key: 'match', title: 'IP 地址', width: 122,
      render: (_, r) => {
        if (!r.match_ip) {
          return <Text type="secondary" style={{ fontSize: 12 }}>—</Text>
        }
        return (
          <Tooltip title={`按日志源 IP 匹配：${r.match_ip}`}>
            <span className="ll-mono" style={{ fontSize: 12 }}>{r.match_ip}</span>
          </Tooltip>
        )
      }
    },
    {
      // 「这是什么设备」按资产标识呈现：类型 / 子项在上，厂商型号与系统、数据库在下。
      // key 用新的 ident：这一列的内容从原来的「厂商 + 分类」换成了六项标识，
      // 沿用旧 key 会让用户存的 128px 列宽直接套上来，把两行内容挤成省略号。
      key: 'ident', width: 192,
      title: (
        <Space size={4}>
          设备类型
          <HelpTip title="设备类型" width={420}>
            <div>这一列只显示最终选中的名称：选了具体设备名称就显示设备名称，否则显示设备类型。</div>
            <div>厂商、型号、系统、数据库等明细放在悬停提示里；候选项来自「资产标识库」，在「资产编辑」里可挑选或现场新建。</div>
          </HelpTip>
        </Space>
      ),
      render: (_, r) => <AssetIdent row={r} />
    },
    {
      key: 'live', title: '最后活跃', width: 104,
      render: (_, r) => {
        const h = hostOf(r)
        if (!h) return <Text type="secondary" style={{ fontSize: 12 }}>从未上报</Text>
        return (
          <Space size={6}>
            <span className={h.status === 'online' ? 'll-dot on' : 'll-dot'} />
            <span style={{ fontSize: 12, color: '#64748b' }}>
              {h.last_seen ? fmtAgo(h.last_seen) : (h.mode === 'syslog' ? '仅日志' : '从未上报')}
            </span>
          </Space>
        )
      }
    },
    {
      key: 'enabled', title: '启用', dataIndex: 'enabled', width: 64,
      render: (v, r) => <Switch size="small" checked={v} onChange={(c) => toggle(r, c)} />
    },
    {
      // 三个操作按钮必须同一行：换行会把行高从 54 撑到 63，整张表高矮不齐。
      // 不做 fixed:'right'——左右都固定会把中间的「启用」列夹住遮挡；压缩列宽让整表装进视口即可。
      key: 'op', title: '操作', width: 210,
      render: (_, r) => {
        const h = hostOf(r)
        return (
          <Space size={2} wrap={false}>
            {/* 只有真正装了 Agent 的资产（hosts.mode=agent）才给管理入口：
                SNMP / syslog 接入的主机没有 Agent 进程，弹窗里也没有任何可操作项 */}
            {h?.id && h.mode === 'agent' && (
              <Tooltip title="日志采集、主机监控采集、熔断配置、运行日志，和资产编辑里的是同一个弹窗">
                <Button type="link" size="small"
                  onClick={() => setAgentHost({ hostId: h.id, host: h })}>Agent 管理</Button>
              </Tooltip>
            )}
            <Button type="link" size="small" onClick={() => setEdit({ ...r })}>资产编辑</Button>
            {r.id
              ? (
                <Popconfirm
                  title="删除这条资产？"
                  description="只删除登记信息，历史日志不受影响。"
                  onConfirm={() => remove(r)}
                >
                  <Button type="link" size="small" danger>删除</Button>
                </Popconfirm>
              )
              : (
                <Tooltip title="自动登记的主机，编辑保存后转为正式资产">
                  <Button type="link" size="small" disabled>删除</Button>
                </Tooltip>
              )}
          </Space>
        )
      }
    }
  ]

  // 列宽/显隐沿用上一次的调整（localStorage），「资产」列固定可见。
  // v2：列宽默认值调整过（操作列、勾选列），旧 key 里存的旧宽度会和 scroll.x 不一致，
  // 导致固定右列定位错乱、启用/操作列重叠。换 key 让坏偏好自动失效。
  const { columns, totalWidth, picker } = useColumnPrefs('ll:asset-cols-v2', baseColumns)

  return (
    <>
    <Tabs
      className="ll-tabs"
      activeKey={tab} onChange={setTab}
      items={[
        {
          key: 'assets', label: '资产台账', children: (
    <div className="ll-asset-pane">
      {/* 汇总只留「资产总数 / 功能开启」，紧凑一行 */}
      <Row gutter={[10, 10]} style={{ marginBottom: 2 }}>
        <Col xs={12} sm={6}>
          <div className="ll-stat ll-stat-compact">
            <div className="label"><ClusterOutlined />资产总数</div>
            <div className="value">{summary.total}</div>
            <div className="hint">已登记条目</div>
          </div>
        </Col>
        <Col xs={12} sm={6}>
          <div className="ll-stat ll-stat-compact">
            <div className="label"><ApiOutlined />功能开启</div>
            <div className="value">{summary.logs}<span className="ll-stat-sep">/</span>{summary.mons}</div>
            <div className="hint">日志审计 / 主机监控</div>
          </div>
        </Col>
      </Row>

      <Card
        className="ll-card ll-asset-list-card"
        size="small"
        title={<Space size={10} wrap><ClusterOutlined /><span>资产清单</span>
          <Text type="secondary" style={{ fontSize: 12 }}>
            共 {rows.length} 条{rows.length !== data.sources.length ? `（全部 ${data.sources.length}）` : ''}
          </Text>
          {selected.length > 0 && (
            <Space size={6} style={{ marginLeft: 4 }}>
              <Tag color="blue">已选 {selected.length} 项</Tag>
              <Select
                size="small" placeholder="批量改分类" style={{ width: 120 }}
                value={batchCat || undefined} onChange={(v) => setBatchCat(v)}
                options={CATEGORY_OPTS.filter((o) => o.value)}
              />
              <Button size="small" disabled={!batchCat} onClick={() => bulk('category', batchCat)}>应用</Button>
              <Popconfirm
                title={`启用这 ${selected.length} 项？`} onConfirm={() => bulk('enable')}
              >
                <Button size="small">批量启用</Button>
              </Popconfirm>
              <Popconfirm
                title={`停用这 ${selected.length} 项？`} onConfirm={() => bulk('disable')}
              >
                <Button size="small">批量停用</Button>
              </Popconfirm>
              <Popconfirm
                title={`删除这 ${selected.length} 项？`}
                description="只删除登记信息，历史日志不受影响。"
                onConfirm={() => bulk('delete')}
              >
                <Button size="small" danger loading={busy}>批量删除</Button>
              </Popconfirm>
              <Button size="small" type="text" onClick={() => setSelected([])}>取消选择</Button>
            </Space>
          )}
        </Space>}
        extra={
          <Space wrap>
            <Input.Search
              allowClear placeholder="名称 / IP / 设备类型 / 厂商 / 型号"
              style={{ width: 220 }} value={kw} onChange={(e) => setKw(e.target.value)}
            />
            <Select
              style={{ width: 130 }} value={type} onChange={setType}
              options={[{ value: '', label: '全部接入方式' },
                ...(data.types.length ? data.types.map((t) => ({ value: t.key, label: t.label }))
                  : Object.entries(TYPE_MAP).map(([k, v]) => ({ value: k, label: v.label })))]}
            />
            <Select
              style={{ width: 140 }} value={vendor || undefined} onChange={setVendor} allowClear placeholder="全部厂商"
              options={vendors.map((v) => ({ value: v, label: v }))}
            />
            <Tooltip title="只看至少开启了一个功能的资产（日志审计或主机监控）">
              <Tag.CheckableTag checked={onlyLive} onChange={setOnlyLive}>仅功能开启</Tag.CheckableTag>
            </Tooltip>
            {picker}
            <Button icon={<ReloadOutlined />} onClick={load} loading={loading} />
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setEdit({})}>新增资产</Button>
            <Button icon={<ImportOutlined />} onClick={() => setImp({})}>导入</Button>
            <Button icon={<ExportOutlined />} onClick={doExport}>导出</Button>
          </Space>
        }
      >
        <Table
          size="small" rowKey={rowKeyOf} className="ll-asset-table"
          columns={columns} dataSource={rows} loading={loading}
          rowSelection={rowSelection}
          tableLayout="fixed"
          components={{ header: { cell: ResizableTitle } }}
          scroll={{ x: totalWidth }}
          pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (n) => `共 ${n} 条` }}
          locale={{ emptyText: <Empty description="还没有登记资产，点右上「新增资产」或「导入」" /> }}
        />
      </Card>
    </div>
        )
        },
        {
          key: 'confirm',
          label: <Space size={6}>
            <Badge count={confirmPending} size="small" offset={[10, -3]}>资产确认</Badge>
            <HelpTip title="资产确认说明" width={440} placement="bottomLeft">
              <div>确认写入台账，忽略则只从待办里移除。</div>
              <div>已登记或已忽略的 IP 不会出现在待确认列表（关掉「只看未确认」仍可查看）。要批量处理可展开下方「自动确认规则」并点「应用规则」。</div>
            </HelpTip>
          </Space>,
          children: (
            <AssetConfirm
              sources={data.sources} onChanged={load}
              onPendingChange={setConfirmPending}
              refreshTick={confirmTick}
              onAddAsset={openFromDiscovery}
            />
          )
        },
        { key: 'scan', label: '资产探测', children: <Assets /> }
      ]}
    />

    <AssetDrawer
      state={edit} onClose={() => setEdit(null)} onOk={save} busy={busy}
      charsets={data.charsets} types={data.types} catalog={catalog}
      agentHost={edit ? hostOf(edit) : null} onSaved={load}
      onOpenAgent={() => {
        const h = edit ? hostOf(edit) : null
        if (!h?.id) return
        setAgentHost({ hostId: h.id, host: h })
      }}
    />

    <AgentPanel
      host={agentHost?.host} hostId={agentHost?.hostId}
      open={!!agentHost} onClose={() => setAgentHost(null)}
    />

    <Modal
      open={!!imp} title="批量导入资产" width={720} confirmLoading={busy}
      onCancel={() => setImp(null)} onOk={doImport} okText="开始导入" destroyOnClose
    >
      <Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 8 }}>
        支持 CSV 或从 Excel 直接粘贴（制表符分隔）。表头可用中英文，列顺序不限；
        同名资产会被更新而不是重复新增。
      </Paragraph>
      <Space direction="vertical" size={8} style={{ width: '100%' }}>
        <Space>
          <Button size="small" onClick={() => setImpText(IMPORT_SAMPLE)}>填入示例</Button>
          <Text type="secondary" style={{ fontSize: 12 }}>
            可用列：name / match_ip / match_host / source_type / kind / device_type / device_node / vendor / model / os_name / db_name / encoding / category / location / owner / note / collect_modes / monitor_enabled / monitor_mode / monitor_config
          </Text>
        </Space>
        <TextArea
          rows={12} value={impText} onChange={(e) => setImpText(e.target.value)}
          placeholder={IMPORT_SAMPLE} style={{ fontFamily: 'ui-monospace, Menlo, monospace', fontSize: 12 }}
        />
        </Space>
      </Modal>
    </>
  )
}

// 单条采集项：自己监听本行的 mode，切换方式时配置框随之出现/消失。
// 必须在子组件里 useWatch，放在 Form.List 的 map 中直接 getFieldValue 不会触发重渲染。
function CollectItemRow({ f, form, remove, csOpts, onTest, testBusy }) {
  const mode = Form.useWatch(['collect_items', f.name, 'mode'], form)
  const apiMode = Form.useWatch(['collect_items', f.name, 'config', 'api_mode'], form) || 'push'
  const protocol = Form.useWatch(['collect_items', f.name, 'config', 'protocol'], form) || 'sftp'
  const apiEndpoint = Form.useWatch(['collect_items', f.name, 'config', 'endpoint'], form) || ''
  const probeKey = `${f.name}:${mode}`
  const doTest = () => onTest?.(f.name, mode)
  const testBtn = NEED_CONFIG_MODES.includes(mode) && (
    <Button size="small" icon={<ApiOutlined />} loading={testBusy === probeKey}
      onClick={doTest} style={{ marginLeft: 'auto' }}>测试</Button>
  )
  return (
    <div className="ll-collect-item" key={f.key}>
      <Form.Item {...f} name={[f.name, 'mode']} style={{ marginBottom: 0, flex: '1 1 0', minWidth: 0 }}>
        <Select options={COLLECT_MODES} placeholder="采集方式" />
      </Form.Item>
      <Form.Item {...f} name={[f.name, 'encoding']} style={{ marginBottom: 0, flex: '1 1 0', minWidth: 0 }}>
        <Select options={csOpts} placeholder="编码方式" />
      </Form.Item>
      <Button type="text" danger icon={<DeleteOutlined />} title="删除这条采集"
        style={{ flex: '0 0 32px', width: 32, marginTop: 1, paddingInline: 0 }}
        onClick={() => remove(f.name)} />
      {NEED_CONFIG_MODES.includes(mode) && (
        <div className="ll-collect-extra">
          {mode === 'api' && (
            <>
              <div className="ll-collect-cfg-row">
                <Form.Item {...f} name={[f.name, 'config', 'api_mode']} label="采集方式" style={{ marginBottom: 0, flex: '0 0 180px' }}>
                  <Select options={[
                    { value: 'push', label: '接收外部推送' },
                    { value: 'pull', label: '平台主动拉取' }
                  ]} />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'name']} label="接口名称" style={{ marginBottom: 0, flex: '1 1 180px' }}>
                  <Input placeholder="例如：业务系统 API 日志" />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'format']} label="数据格式" style={{ marginBottom: 0, flex: '0 0 150px' }}>
                  <Select options={[
                    { value: 'auto', label: '自动识别' }, { value: 'json', label: 'JSON' },
                    { value: 'syslog', label: 'Syslog' }, { value: 'text', label: '纯文本' }
                  ]} />
                </Form.Item>
              </div>
              {apiMode === 'pull' ? (
                <div className="ll-collect-cfg-row">
                  <Form.Item {...f} name={[f.name, 'config', 'url']} label="拉取地址" style={{ marginBottom: 0, flex: '1 1 260px' }}>
                    <Input placeholder="https://api.example.com/logs?token={token}" />
                  </Form.Item>
                  <Form.Item {...f} name={[f.name, 'config', 'interval']} label="轮询间隔（秒）" style={{ marginBottom: 0, flex: '0 0 130px' }}>
                    <InputNumber min={5} max={86400} style={{ width: '100%' }} placeholder="60" />
                  </Form.Item>
                  <Form.Item {...f} name={[f.name, 'config', 'headers']} label="请求头" style={{ marginBottom: 0, flex: '1 1 200px' }}>
                    <Input placeholder="Authorization: Bearer xxx（可选）" />
                  </Form.Item>
                </div>
              ) : (
                <div className="ll-collect-extra-hint">
                  {apiEndpoint ? (
                    <span className="ll-collect-endpoint">
                      专属推送地址：<code>{apiEndpoint}</code>
                      <Button type="link" size="small" icon={<CopyOutlined />}
                        onClick={() => copyText(apiEndpoint)}>复制</Button>
                      <span className="ll-collect-hint-sep">外部系统向该地址 POST 日志即可入库。</span>
                    </span>
                  ) : (
                    <span>专属推送地址：保存资产后自动生成，届时可直接复制使用。</span>
                  )}
                </div>
              )}
              <div className="ll-collect-extra-foot">
                <span className="ll-collect-extra-hint">接口在「采集管理」里真实创建，保存后即可接收/拉取日志。</span>
                {testBtn}
              </div>
            </>
          )}
          {mode === 'kafka' && (
            <>
              <div className="ll-collect-cfg-row">
                <Form.Item {...f} name={[f.name, 'config', 'brokers']} label="Kafka 地址" style={{ marginBottom: 0, flex: '1 1 260px' }}>
                  <Input placeholder="10.0.0.9:9092,10.0.0.10:9092" />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'topic']} label="Topic" style={{ marginBottom: 0, flex: '1 1 180px' }}>
                  <Input placeholder="日志 topic" />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'group']} label="消费组" style={{ marginBottom: 0, flex: '1 1 160px' }}>
                  <Input placeholder="可选" />
                </Form.Item>
              </div>
              <div className="ll-collect-cfg-row">
                <Form.Item {...f} name={[f.name, 'config', 'format']} label="数据格式" style={{ marginBottom: 0, flex: '0 0 150px' }}>
                  <Select options={[
                    { value: 'auto', label: '自动识别' }, { value: 'json', label: 'JSON' },
                    { value: 'syslog', label: 'Syslog' }, { value: 'text', label: '纯文本' }
                  ]} />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'default_host']} label="默认主机名" style={{ marginBottom: 0, flex: '1 1 180px' }}>
                  <Input placeholder="取不到主机名时使用" />
                </Form.Item>
              </div>
              <div className="ll-collect-extra-foot">
                <span className="ll-collect-extra-hint">采集源在「采集管理」里真实创建，创建后持续消费该 topic。</span>
                {testBtn}
              </div>
            </>
          )}
          {mode === 'remotefile' && (
            <>
              <div className="ll-collect-cfg-row">
                <Form.Item {...f} name={[f.name, 'config', 'protocol']} label="协议" style={{ marginBottom: 0, flex: '0 0 170px' }}>
                  <Select options={FILE_PROTOCOLS} />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'host']} label="服务器地址" style={{ marginBottom: 0, flex: '1 1 180px' }}>
                  <Input placeholder="10.0.0.32" />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'port']} label="端口" style={{ marginBottom: 0, flex: '0 0 100px' }}>
                  <InputNumber min={1} max={65535} style={{ width: '100%' }} placeholder={protocol === 'ftp' || protocol === 'ftps' ? '21' : '22'} />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'user']} label="用户名" style={{ marginBottom: 0, flex: '1 1 130px' }}>
                  <Input placeholder="可选" />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'password']} label="密码" style={{ marginBottom: 0, flex: '1 1 130px' }}>
                  <Input.Password placeholder="可选" />
                </Form.Item>
              </div>
              <div className="ll-collect-cfg-row">
                <Form.Item {...f} name={[f.name, 'config', 'path']} label="日志文件路径" style={{ marginBottom: 0, flex: '1 1 300px' }}>
                  <Input placeholder="/var/log/*.log，支持 * 通配" />
                </Form.Item>
                <Form.Item {...f} name={[f.name, 'config', 'interval']} label="轮询间隔（秒）" style={{ marginBottom: 0, flex: '0 0 140px' }}>
                  <InputNumber min={5} max={86400} style={{ width: '100%' }} placeholder="60" />
                </Form.Item>
                {testBtn}
              </div>
            </>
          )}
        </div>
      )}
    </div>
  )
}

// 资产编辑：整窗 Modal，分成「基本信息 / 资产标识 / 接入与匹配 / 主机监控 / 资产属性」。
function AssetDrawer({ state, onClose, onOk, busy, charsets, types, catalog, agentHost, onSaved, onOpenAgent }) {
  const [form] = Form.useForm()
  const editing = !!state?.id
  const { message, modal } = AntApp.useApp()
  const [logText, setLogText] = useState('')
  const [logBusy, setLogBusy] = useState(false)
  const [logResult, setLogResult] = useState(null)
  const [logOpen, setLogOpen] = useState(false) // 底部「导入日志」按钮弹出的测试窗
  const [testBusy, setTestBusy] = useState('')
  const [testInfo, setTestInfo] = useState(null) // { ok, detail }
  const [agentLive, setAgentLive] = useState(null) // 测试后同步的 Agent 在线状态
  const [assetInfoEditing, setAssetInfoEditing] = useState(false) // 资产信息：只读摘要 / 完整编辑
  const [nodePickTick, setNodePickTick] = useState(0) // 子项字段在只读态未挂载，用它强制刷新提示
  // 顶部资产简介：资产信息区默认只读态时，vendor/model/owner/location 等 Form.Item 未挂载，
  // useWatch 读不到未挂载字段（曾导致简介只剩 IP 和设备类型）。useWatch 仅用于触发重渲染，
  // 值统一从 form store 读取，编辑态输入/切换编辑态/打开弹窗都会重渲染后拿到最新值。
  Form.useWatch((v) => ({
    name: v?.name, match_ip: v?.match_ip, device_type: v?.device_type,
    vendor: v?.vendor, model: v?.model, owner: v?.owner,
    location: v?.location, room_location: v?.room_location,
    rack_location: v?.rack_location, note: v?.note
  }), form)
  const formAll = form.getFieldsValue(true)
  const briefValues = {
    name: formAll.name, match_ip: formAll.match_ip, device_type: formAll.device_type,
    vendor: formAll.vendor, model: formAll.model, owner: formAll.owner,
    location: formAll.location, room_location: formAll.room_location,
    rack_location: formAll.rack_location, note: formAll.note
  }
  const briefBits = [
    briefValues.match_ip,
    briefValues.device_type,
    [briefValues.vendor, briefValues.model].filter(Boolean).join(' '),
    [briefValues.location, briefValues.room_location, briefValues.rack_location].filter(Boolean).join(' '),
    briefValues.owner && `负责人 ${briefValues.owner}`
  ].filter(Boolean)
  const monitorEnabled = Form.useWatch('monitor_enabled', form)
  const monitorMode = Form.useWatch('monitor_mode', form)
  const logEnabled = Form.useWatch('log_enabled', form)
  // 资产标识的级联：子项跟着设备类型走，型号跟着厂商走
  const deviceType = Form.useWatch('device_type', form)
  const deviceNode = Form.useWatch('device_node', form) || form.getFieldValue('device_node')
  const vendorName = Form.useWatch('vendor', form)
  // 已装 Agent 的主机自动识别：只在从未配置过监控时预填，用户手动关掉后不再覆盖
  const autoAgent = agentHost?.mode === 'agent' ? agentHost : null
  const agentOnline = (agentLive ?? autoAgent?.status) === 'online'

  useEffect(() => {
    if (!state) return
    let cfg = {}
    try { cfg = state.monitor_config ? JSON.parse(state.monitor_config) : {} } catch { cfg = {} }
    const neverConfigured = !state.monitor_mode && !state.monitor_config
    // 采集项优先读结构化 collect_items；旧数据按 collect_modes + 全局 encoding 派生，避免升级后丢失
    // 老数据迁移：file / ftp / sftp 收敛到 remotefile；API 旧的 endpoint/token 收敛到新结构。
    const migrateItem = (x) => {
      let mode = x.mode
      let config = { ...(x.config || {}) }
      if (mode === 'file' || mode === 'ftp' || mode === 'sftp') {
        mode = 'remotefile'
        if (!config.protocol) config.protocol = mode === 'ftp' ? 'ftp' : 'sftp'
      }
      if (mode === 'api') {
        if (!config.api_mode) config.api_mode = config.url ? 'pull' : 'push'
        if (config.endpoint && !config.url) config.url = config.endpoint
        if (!config.format) config.format = 'auto'
      }
      if (mode === 'kafka' && !config.format) config.format = 'auto'
      return { mode, encoding: x.encoding || state.encoding || 'utf-8', config }
    }
    let items = []
    try {
      const parsed = state.collect_items ? JSON.parse(state.collect_items) : []
      if (Array.isArray(parsed)) items = parsed.map(migrateItem)
    } catch { items = [] }
    if (!items.length) {
      items = String(state.collect_modes || '').split(',').filter(Boolean)
        .map((m) => migrateItem({ mode: m }))
    }
    // 服务端已不再接受 file/ftp/sftp：把历史 mode 兜底成 remotefile，避免出现下拉里选不中的空值。
    items = items.filter((x) => COLLECT_MODES.some((o) => o.value === x.mode))
    // Agent 在线时两处默认都优先 Agent；否则日志审计兜底 syslog。
    // 离线但已装 Agent 不强行默认，避免用户以为一定走 Agent。
    const agentReady = !!autoAgent && (agentLive ?? autoAgent.status) === 'online'
    if (!items.length) {
      items = [{ mode: agentReady ? 'agent' : 'syslog', encoding: state.encoding || 'utf-8', config: {} }]
    }
    if (neverConfigured && agentReady) {
      cfg = { ...cfg, host: cfg.host || autoAgent.ip || autoAgent.hostname }
    }
    form.setFieldsValue({
      name: state.name || '',
      source_type: state.source_type || 'syslog',
      kind: state.kind || 'other',
      match_ip: state.match_ip || '',
      match_host: state.match_host || '',
      // 设备类型留空按「其他」处理，列表与规则里不再出现空类型
      device_type: state.device_type || '其他',
      device_node: state.device_node || '',
      os_name: state.os_name || '',
      db_name: state.db_name || '',
      vendor: state.vendor || '',
      model: state.model || '',
      category: state.category || '',
      location: state.location || '',
      room_location: state.room_location || '',
      rack_location: state.rack_location || '',
      owner: state.owner || '',
      note: state.note || '',
      enabled: state.enabled !== false,
      // 老数据没有这一列时按「开」处理：默认收日志才对，不能因为缺字段静默关掉
      log_enabled: state.log_enabled !== false,
      collect_items: items,
      monitor_enabled: neverConfigured && agentReady ? true : !!state.monitor_enabled,
      monitor_mode: state.monitor_mode || (neverConfigured && agentReady ? 'agent' : ''),
      monitor_cfg: cfg
    })
    setLogText('')
    setLogResult(null)
    setTestInfo(null)
    setAgentLive(null)
  }, [state, autoAgent])

  // 整窗提交：把每条采集项分别带上编码写入 collect_items，同时派生 collect_modes 供旧查询使用。
  const submit = async () => {
    const v = await form.validateFields()
    const { monitor_cfg, ...rest } = v
    const cfg = monitorConfigOf(v)
    const items = (v.collect_items || []).map((it) => ({
      mode: (it.mode === 'file' || it.mode === 'ftp' || it.mode === 'sftp') ? 'remotefile' : it.mode,
      encoding: it.encoding || 'utf-8',
      ...(it.config && Object.keys(it.config).length ? { config: it.config } : {})
    }))
    onOk({
      ...rest,
      encoding: items[0]?.encoding || 'utf-8', // syslog 解码仍用主编码，取第一条
      collect_items: items,
      collect_modes: items.map((x) => x.mode).join(','),
      monitor_config: JSON.stringify(cfg)
    })
  }

  // 收集当前表单里的监控参数（跳过空值）。
  const monitorConfigOf = (v) => {
    const cfg = {}
    if (v.monitor_enabled && v.monitor_mode) {
      Object.entries(v.monitor_cfg || {}).forEach(([k, val]) => {
        if (val !== undefined && val !== null && val !== '') cfg[k] = val
      })
    }
    return cfg
  }

  // 每个监控方式各自的「测试连接」：后端按方式真实探测并回状态。
  const testMonitor = async () => {
    const v = form.getFieldsValue()
    if (!v.monitor_mode) { message.warning('请先选择监控方式'); return }
    const cfg = monitorConfigOf(v)
    setTestBusy('test')
    try {
      const r = await api('/monitor/test', {
        method: 'POST',
        body: { mode: v.monitor_mode, config: cfg, host: autoAgent?.id || '' }
      })
      setTestInfo({ ok: true, detail: r.detail || '连接正常' })
      if (v.monitor_mode === 'agent') setAgentLive('online')
      message.success(r.detail || '连接正常')
    } catch (e) {
      setTestInfo({ ok: false, detail: e.message })
      if (v.monitor_mode === 'agent') setAgentLive('offline')
      message.error(e.message)
    } finally { setTestBusy('') }
  }

  // 采集项连通性探测：把这一行的配置发给后端真实连一次（API 拉取 / Kafka / 远程文件）。
  const testCollect = async (name, mode) => {
    const all = form.getFieldsValue()
    const item = (all.collect_items || [])[name] || {}
    const cfg = item.config || {}
    // 推模式的地址可留空，后端给出用法说明；其余模式缺关键参数时先提示。
    if (mode === 'kafka' && !String(cfg.brokers || '').trim()) { message.warning('请先填写 Kafka 地址'); return }
    if (mode === 'remotefile' && !String(cfg.host || '').trim()) { message.warning('请先填写服务器地址'); return }
    if (mode === 'remotefile' && !String(cfg.path || '').trim()) { message.warning('请先填写日志文件路径'); return }
    const key = `${name}:${mode}`
    setTestBusy(key)
    try {
      const r = await api('/collect/probe', { method: 'POST', body: { mode, config: cfg } })
      modal.info({ title: `采集测试 · ${COLLECT_LABEL[mode] || mode}`, content: (
        <pre className="ll-probe-detail">{r.detail || '连接正常'}</pre>
      ), width: 560 })
    } catch (e) {
      modal.error({ title: `采集测试失败 · ${COLLECT_LABEL[mode] || mode}`, content: (
        <pre className="ll-probe-detail">{e.message}</pre>
      ), width: 560 })
    } finally { setTestBusy('') }
  }

  // 每个监控方式各自的「保存配置」：只更新监控列，不影响台账基本信息。
  const saveMonitor = async () => {
    if (!editing) { message.warning('请先保存资产基本信息，再单独保存监控配置'); return }
    const v = form.getFieldsValue()
    setTestBusy('save')
    try {
      await api(`/syslog/sources/${state.id}/monitor`, {
        method: 'PUT',
        body: {
          monitor_enabled: !!v.monitor_enabled,
          monitor_mode: v.monitor_mode || '',
          monitor_config: JSON.stringify(monitorConfigOf(v))
        }
      })
      message.success('监控配置已保存')
      setAgentLive(null)
      onSaved?.()
    } catch (e) { message.error(e.message) } finally { setTestBusy('') }
  }

  // 导入日志测试：把原文逐行解析入库，验证这台资产的解析/编码/分类配置。
  const importLog = async () => {
    if (!logText.trim()) { message.warning('请先粘贴或选择日志内容'); return }
    setLogBusy(true)
    try {
      const hostname = form.getFieldValue('name') || state?.name || 'imported'
      const r = await api('/logs/import', {
        method: 'POST', body: { content: logText, hostname, source: 'import' }
      })
      message.success(`导入成功：解析 ${r.total} 条，入库 ${r.imported} 条`)
      setLogResult(r.sample || null)
    } catch (e) { message.error(e.message) } finally { setLogBusy(false) }
  }

  const csOpts = charsets?.length
    ? charsets.map((c) => ({ value: c.key, label: `${c.label} — ${c.note}` }))
    : [{ value: 'utf-8', label: 'UTF-8' }]
  const typeOpts = types?.length
    ? types.map((t) => ({ value: t.key, label: t.label }))
    : Object.entries(TYPE_MAP).map(([k, v]) => ({ value: k, label: v.label }))

  const identNodeOpts = identOptions(catalog.nodesOf(deviceType), (it) => it.alias)
  const identOSOpts = identOptions(catalog.osList, (it) => [it.alias, it.vendor].filter(Boolean).join(' · '))
  const identDBOpts = identOptions(catalog.dbList, (it) => [it.version, it.vendor].filter(Boolean).join(' · '))
  const identVendorOpts = identOptions(catalog.vendorList, (it) => it.alias)
  // 型号跟着厂商收窄；没填厂商时给全量，方便先挑型号再回填厂商
  const identModelOpts = identOptions(
    vendorName ? catalog.modelsOf(vendorName) : catalog.items.filter((it) => it.kind === 'model'),
    (it) => it.vendor
  )
  // 只读态只列已填字段，空字段不占位
  const formValues = form.getFieldsValue(true)
  const filledInfo = ASSET_INFO_FIELDS
    .map((f) => ({ ...f, value: formValues[f.name] }))
    .filter((f) => f.value !== undefined && f.value !== null && String(f.value).trim() !== '')

  return (
    <Modal
      className="ll-asset-modal"
      open={!!state} onCancel={onClose} width={920} centered destroyOnClose
      title={
        <Space size={10} wrap>
          <span>{editing ? `编辑资产 · ${state?.name || ''}` : '新增资产'}</span>
        </Space>
      }
      styles={{ body: { maxHeight: '68vh', overflowY: 'auto' } }}
      footer={
        <div className="ll-modal-footer ll-asset-footer">
          <Button onClick={onClose}>取消</Button>
          <Button icon={<FileSearchOutlined />} onClick={() => setLogOpen(true)}>导入日志</Button>
          <Button type="primary" loading={busy} onClick={submit}>保存</Button>
        </div>
      }
    >
      <Form form={form} layout="vertical" requiredMark={(label, { required }) => (
        <span>
          {required && <span className="ll-required-star">*</span>}
          {label}
          {!required && <span className="ll-optional-mark">（可选）</span>}
        </span>
      )}>
        {/* 顶部一个框：左侧资产简介一眼看清设备，右侧决定是否参与归并/规则 */}
        <div className="ll-asset-glass ll-asset-head">
          <div className="ll-asset-brief">
            <div className="ll-asset-glass-t">资产简介</div>
            <div className="ll-asset-brief-name">
              {briefValues.name || (editing ? (state?.name || '') : '') || '新增资产'}
              {agentOnline && (
                <span className="ll-asset-agent-badge" role="button" tabIndex={0}
                  title="打开 Agent 管理与配置：日志采集、主机监控采集、熔断配置、运行日志"
                  onClick={onOpenAgent}
                  onKeyDown={(e) => { if (e.key === 'Enter') onOpenAgent?.() }}>
                  <span className="ll-dot on" />Agent 在线
                  <span className="ll-asset-agent-cfg"><SettingOutlined /> 配置</span>
                </span>
              )}
            </div>
            <div className="ll-asset-brief-desc">
              {briefBits.length ? briefBits.join(' · ')
                : '填写名称、IP 与设备类型后，这里会自动生成简介'}
            </div>
          </div>
          <div className="ll-asset-enabled-pane">
            <Form.Item name="enabled" label="启用资产" valuePropName="checked" required
              extra="停用后不再参与归并与规则匹配">
              <Switch checkedChildren="启用" unCheckedChildren="停用" />
            </Form.Item>
          </div>
        </div>

        {/* 前四个字段统一两列对称排布：编号 / 名称、IP / 设备类型 */}
        <Row gutter={12} className="ll-asset-top-grid">
          <Col span={12}>
            {/* 编号只读、由平台发号：固定成一块文本，不再伪装成可编辑输入框 */}
            <Form.Item label="资产编号" required extra="系统自动生成，不可修改">
              <div className="ll-asset-code-readonly">
                <span>{editing ? (state?.asset_code || '—') : '保存后自动生成'}</span>
                {editing && state?.asset_code && (
                  <Tooltip title="点击复制编号">
                    <Button type="text" size="small" icon={<CopyOutlined />}
                      onClick={() => copyText(state.asset_code).then((ok) => ok
                        ? message.success(`已复制 ${state.asset_code}`)
                        : message.error('复制失败，请手动选中复制'))} />
                  </Tooltip>
                )}
              </div>
            </Form.Item>
          </Col>
          <Col span={12}>
            <Form.Item
              name="name" label="资产名称" rules={[{ required: true, message: '请填写资产名称' }]}
              extra="改名后日志审计和主机监控一起更新，历史日志仍按原名留痕"
            >
              <Input placeholder="fw-core-01 / 支付系统应用集群" maxLength={64} />
            </Form.Item>
          </Col>
        </Row>

        <Row gutter={12} className="ll-asset-top-grid">
          <Col span={12}>
            <Form.Item name="match_ip" label="IP 地址"
              rules={[{ required: true, message: '请填写 IP 地址' }]}
              extra="按日志源 IP 归类；IP 或网段（CIDR），多个用逗号分隔">
              <Input placeholder="10.0.1.1, 10.0.2.0/24" />
            </Form.Item>
          </Col>
          <Col span={12}>
            <Form.Item name="device_type" label="设备类型"
              rules={[{ required: true, message: '请选择设备类型' }]}
              extra={deviceNode ? `已选设备名称：${deviceNode}` : '点开选择设备类型与设备名称，可现场新建'}>
              <DeviceTypePicker catalog={catalog} node={deviceNode}
                onChange={(v) => form.setFieldsValue({ device_type: v })}
                onNodeChange={(v) => { form.setFieldsValue({ device_node: v }); setNodePickTick((x) => x + 1) }} />
            </Form.Item>
          </Col>
        </Row>

        {/* 老字段 kind 已由设备类型取代，保留原值避免规则/导入的历史分类被清掉 */}
        <Form.Item name="kind" hidden><Input /></Form.Item>

        <section className="ll-asset-glass ll-asset-feature">
          <div className="ll-asset-glass-t">日志审计</div>
          <Form.Item name="log_enabled" label="启用日志审计" valuePropName="checked"
            extra="关闭后这台资产上报的日志一律丢弃（syslog 与 Agent 上报都算），不影响主机监控">
            <Switch checkedChildren="开启" unCheckedChildren="关闭" />
          </Form.Item>
        {logEnabled ? (
          <>
            <Form.Item label={<Space size={6}>
              日志采集方式与编码
              <HelpTip title="采集项怎么配" width={430}>
                <div>一条采集项 = 一种采集方式 + 这一路自己的编码。可添加多条，例如设备推 syslog（GBK）、业务系统走 API（UTF-8）。</div>
                <div>API / Kafka / 远程文件可现场填完整参数并点「测试」验证；真正的接口在「收发管理 → 采集管理」里创建后持续生效。</div>
              </HelpTip>
            </Space>}
              extra="可添加多条，每条独立配置编码">
              <Form.List name="collect_items">
                {(fields, { add, remove }) => (
                  <div className="ll-collect-list">
                    {fields.map((f) => (
                      <CollectItemRow key={f.key} f={f} form={form} remove={remove} csOpts={csOpts}
                        onTest={testCollect} testBusy={testBusy} />
                    ))}
                    <Button type="dashed" block icon={<PlusOutlined />}
                      onClick={() => add({ mode: 'syslog', encoding: 'utf-8', config: {} })}>
                      添加一条采集
                    </Button>
                  </div>
                )}
              </Form.List>
            </Form.Item>
            {/* 报文主机名不再暴露编辑：资产归类只按日志源 IP；
                保留隐藏字段，避免编辑保存时把历史值冲掉，也兼容老数据的主机名兜底匹配 */}
            <Form.Item name="match_host" hidden><Input /></Form.Item>
            {/* 默认分类不再暴露编辑：日志类型由原始字段/解析规则决定，
                但保留隐藏字段，避免编辑保存时把已有的分类值冲掉 */}
            <Form.Item name="category" hidden><Input /></Form.Item>
          </>
        ) : (
          <div className="ll-form-note">
            日志审计已关闭：这台资产上报的日志会直接丢弃，采集配置无需填写。
          </div>
        )}
        </section>

        <section className="ll-asset-glass ll-asset-feature">
          <div className="ll-asset-glass-t">主机监控</div>
          <Form.Item name="monitor_enabled" label="启用主机监控" valuePropName="checked"
            extra="关闭后不再采集 CPU / 内存 / 指标，这台主机也不会出现在主机监控页；与日志审计互不影响">
            <Switch checkedChildren="开启" unCheckedChildren="关闭" />
          </Form.Item>
        {monitorEnabled ? (
          <>
            <Form.Item name="monitor_mode" label="监控方式">
              <Select options={MONITOR_MODES} allowClear placeholder="请选择" />
            </Form.Item>
            {monitorMode && (
              <div className="ll-monitor-box">
                {monitorMode === 'agent' && (
                  <div className="ll-agent-status">
                    {autoAgent ? (
                      <>
                        <div className="ll-agent-line">
                          <span className={`ll-dot ${agentOnline ? 'on' : 'off'}`} />
                          <b>{agentOnline ? 'Agent 当前可用' : 'Agent 当前离线'}</b>
                          <Text type="secondary" style={{ fontSize: 12 }}>
                            {agentOnline ? '· 正在按心跳同步指标' : '· 等待主机重新上线'}
                          </Text>
                        </div>
                        <div style={{ fontSize: 12, color: 'var(--ll-text-2, #667085)', marginTop: 6 }}>
                          {autoAgent.hostname} · {autoAgent.ip || '—'} · 版本 {autoAgent.agent_version || '未知'} · 最后心跳 {fmtAgo(autoAgent.last_seen)}
                        </div>
                        <Form.Item name={['monitor_cfg', 'host']} hidden><Input /></Form.Item>
                      </>
                    ) : (
                      <Text type="secondary" style={{ fontSize: 12 }}>
                        未发现关联的 Agent 主机。请先安装 Agent，或检查资产的 IP / 报文主机名是否与主机匹配。
                      </Text>
                    )}
                  </div>
                )}
                {monitorMode === 'snmp' && (
                  <Row gutter={12}>
                    <Col span={8}>
                      <Form.Item label="设备地址" name={['monitor_cfg', 'host']}>
                        <Input placeholder="10.0.0.32" />
                      </Form.Item>
                    </Col>
                    <Col span={8}>
                      <Form.Item label="端口" name={['monitor_cfg', 'port']}>
                        <InputNumber min={1} max={65535} style={{ width: '100%' }} placeholder="161" />
                      </Form.Item>
                    </Col>
                    <Col span={8}>
                      <Form.Item label="SNMP 版本" name={['monitor_cfg', 'version']}>
                        <Select options={[{ value: 'v2c', label: 'v2c' }, { value: 'v1', label: 'v1' }, { value: 'v3', label: 'v3' }]} />
                      </Form.Item>
                    </Col>
                    <Col span={8}>
                      <Form.Item label="Community" name={['monitor_cfg', 'community']}>
                        <Input placeholder="public" />
                      </Form.Item>
                    </Col>
                    <Col span={8}>
                      <Form.Item label="采集间隔（秒）" name={['monitor_cfg', 'interval']}>
                        <InputNumber min={10} max={86400} style={{ width: '100%' }} placeholder="60" />
                      </Form.Item>
                    </Col>
                  </Row>
                )}
                {monitorMode === 'api' && (
                  <Row gutter={12}>
                    <Col span={16}>
                      <Form.Item label="指标 API 地址" name={['monitor_cfg', 'url']}>
                        <Input placeholder="http://10.0.0.32:9100/metrics" />
                      </Form.Item>
                    </Col>
                    <Col span={8}>
                      <Form.Item label="采集间隔（秒）" name={['monitor_cfg', 'interval']}>
                        <InputNumber min={10} max={86400} style={{ width: '100%' }} placeholder="60" />
                      </Form.Item>
                    </Col>
                    <Col span={24}>
                      <Form.Item label="Token / 请求头" name={['monitor_cfg', 'token']}
                        extra="需要鉴权时填写，平台会按 Bearer Token 带上">
                        <Input placeholder="可选" />
                      </Form.Item>
                    </Col>
                  </Row>
                )}
                <div className="ll-monitor-actions">
                  {testInfo && (
                    <span className={testInfo.ok ? 'll-test-ok' : 'll-test-fail'} title={testInfo.detail}>
                      {testInfo.ok ? '✓ 连接正常' : '✗ 连接失败'}
                    </span>
                  )}
                  <Button size="small" icon={<ApiOutlined />} loading={testBusy === 'test'} onClick={testMonitor}>测试连接</Button>
                  <Button size="small" type="primary" loading={testBusy === 'save'} onClick={saveMonitor}>保存配置</Button>
                </div>
              </div>
            )}
          </>
        ) : (
          <div className="ll-form-note">
            主机监控已关闭：不再采集指标，这台主机也不会出现在主机监控页。
          </div>
        )}
        </section>

        <div className="ll-form-sect ll-form-sect-action">
          <span>资产信息</span>
          <Button type="link" size="small"
            icon={assetInfoEditing ? <CheckOutlined /> : <EditOutlined />}
            onClick={() => setAssetInfoEditing((v) => !v)}>
            {assetInfoEditing ? '完成' : '编辑'}
          </Button>
        </div>
        {assetInfoEditing ? (
          <>
            <div className="ll-form-hint">以下信息均可留空；填写后用于资产标识展示与检索。</div>
            <Row gutter={12}>
              <Col span={8}>
                <Form.Item name="owner" label="资产负责人">
                  <Input placeholder="张三" maxLength={32} />
                </Form.Item>
              </Col>
              <Col span={8}>
                <Form.Item name="location" label="地理位置">
                  <Input placeholder="深圳 / 福田" maxLength={64} />
                </Form.Item>
              </Col>
              <Col span={8}>
                <Form.Item name="room_location" label="机房位置">
                  <Input placeholder="机房 A" maxLength={64} />
                </Form.Item>
              </Col>
            </Row>
            <Row gutter={12}>
              <Col span={8}>
                <Form.Item name="rack_location" label="上架位置">
                  <Input placeholder="A01 机柜 U12-U14" maxLength={64} />
                </Form.Item>
              </Col>
              <Col span={8}>
                <Form.Item name="vendor" label="设备厂商">
                  <IdentAuto options={identVendorOpts} placeholder="华为 / 新华三 / 深信服" />
                </Form.Item>
              </Col>
              <Col span={8}>
                <Form.Item name="model" label="设备型号"
                  tooltip={vendorName ? `「${vendorName}」名下登记的型号` : '不选厂商也可以直接挑型号或手写'}>
                  <IdentAuto options={identModelOpts} placeholder="USG6000E / SecPath F1000" />
                </Form.Item>
              </Col>
            </Row>
            <Row gutter={12}>
              <Col span={8}>
                <Form.Item name="os_name" label="系统版本">
                  <IdentAuto options={identOSOpts} placeholder="Ubuntu 24.04 LTS" />
                </Form.Item>
              </Col>
              <Col span={8}>
                <Form.Item name="db_name" label="数据库">
                  <IdentAuto options={identDBOpts} placeholder="MySQL 8.0 / 达梦 DM8" />
                </Form.Item>
              </Col>
              <Col span={8}>
                <Form.Item name="device_node" label="设备子项"
                  tooltip={deviceType ? `「${deviceType}」下面登记的设备` : '先定设备类型，子项候选会跟着变'}>
                  <IdentAuto options={identNodeOpts}
                    placeholder={deviceType ? 'Web应用防火墙 / 交换机' : '先选设备类型'} />
                </Form.Item>
              </Col>
            </Row>
            <Form.Item name="note" label="备注">
              <TextArea rows={2} maxLength={200} placeholder="用途、所属业务、特殊说明" />
            </Form.Item>
          </>
        ) : (
          filledInfo.length ? (
            <div className="ll-info-view">
              {filledInfo.map((f) => (
                <div className={`ll-info-item${f.name === 'note' ? ' full' : ''}`} key={f.name}>
                  <span className="ll-info-k">{f.label}</span>
                  <span className="ll-info-v">{f.value}</span>
                </div>
              ))}
            </div>
          ) : (
            <div className="ll-info-empty">尚未填写资产信息，点右侧「编辑」补充。</div>
          )
        )}
      </Form>

      <Modal
        open={logOpen} onCancel={() => { setLogOpen(false); setLogResult(null) }} width={760}
        title="导入日志测试" destroyOnClose
        footer={
          <div className="ll-modal-footer">
            <Button onClick={() => setLogOpen(false)}>关闭</Button>
            <Button type="primary" icon={<ExperimentOutlined />} loading={logBusy} onClick={importLog}>
              解析并导入
            </Button>
          </div>
        }
      >
        <Paragraph type="secondary" style={{ fontSize: 12 }}>
          粘贴一段该设备的原始日志（或每行一条 JSON），按当前配置解析并入库。中文乱码多半是编码没配对。
        </Paragraph>
        <Upload.Dragger
          accept=".log,.txt,.json,.csv" showUploadList={false}
          beforeUpload={(file) => {
            const r = new FileReader()
            r.onload = () => { setLogText(String(r.result || '')); setLogResult(null) }
            r.readAsText(file, 'utf-8')
            return false
          }}
          style={{ marginBottom: 10 }}
        >
          <p style={{ margin: 0, fontSize: 12, color: '#667085' }}>拖入日志文件，或点击选择（.log / .txt / .json）</p>
        </Upload.Dragger>
        <TextArea rows={8} value={logText} onChange={(e) => { setLogText(e.target.value); setLogResult(null) }}
          placeholder={'例如：\n<38>Dec  3 07:06:38 fw-core sshd[2153]: Failed password for root from 10.0.0.9 port 51234 ssh2'}
          style={{ fontFamily: 'ui-monospace, Menlo, monospace', fontSize: 12 }} />
        {logResult && (
          <div style={{
            marginTop: 12, background: '#0f172a', borderRadius: 8, padding: 12,
            fontFamily: 'ui-monospace, Menlo, monospace', fontSize: 12, color: '#e2e8f0'
          }}>
            <div style={{ color: '#38bdf8', marginBottom: 6 }}>解析结果（首条）</div>
            <div>日志类型：<Tag color="blue" style={{ marginRight: 4 }}>{CATEGORY_LABEL[logResult.category] || logResult.category}</Tag>
              级别：<Tag color={logResult.severity === 'info' ? 'green' : 'orange'}>{severityLabel(logResult.severity)}</Tag></div>
            {logResult.event && <div>事件归类：{eventLabel(logResult.event)}（{logResult.event}）</div>}
            {logResult.summary && <div style={{ color: '#a5f3fc' }}>摘要：{logResult.summary}</div>}
            {logResult.message && <div style={{ color: '#94a3b8' }}>消息：{logResult.message}</div>}
            {logResult.fields && Object.keys(logResult.fields).length > 0 && (
              <div style={{ color: '#94a3b8', marginTop: 4 }}>
                字段：{JSON.stringify(logResult.fields)}
              </div>
            )}
          </div>
        )}
      </Modal>

    </Modal>
  )
}

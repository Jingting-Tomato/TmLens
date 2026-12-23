import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  Modal, Form, Input, Select, Switch, Tag, Button, Space, Row, Col,
  InputNumber, AutoComplete, Typography, App as AntApp, Steps, Segmented,
  Alert, Tooltip, Empty, Divider
} from 'antd'
import {
  PlusOutlined, DeleteOutlined, ExperimentOutlined, ArrowLeftOutlined,
  ArrowRightOutlined, CheckCircleFilled, CloseCircleFilled, CopyOutlined,
  BulbOutlined, CodeOutlined, BranchesOutlined, FileTextOutlined,
  SafetyCertificateOutlined, ThunderboltOutlined
} from '@ant-design/icons'
import {
  api, getUser, FIELD_LABELS, CATEGORY_LABEL, LOG_LEVEL_LABEL, logToRisk, riskToLog
} from '../api'
// 字段中文名：内置字典 + 常见别名，正则抽出的字段名都尽量显示成人话。
const FIELD_CN = {
  ...FIELD_LABELS,
  pri: '优先级', ts: '时间', timestamp: '时间', time: '时间', hostname: '主机名', host: '主机',
  app: '程序名', program: '程序名', pid: '进程号', src_ip: '源地址', dst_ip: '目的地址',
  src_port: '源端口', dst_port: '目的端口', user: '用户', username: '用户', action: '动作',
  status: '状态', result: '结果', reason: '原因', proto: '协议', method: '方法', path: '路径',
  url: 'URL', bytes: '字节数', duration: '时长', mac: 'MAC 地址', session: '会话',
  service: '服务', tag: '标签', message: '正文',
  systemd: '系统服务', unit: '服务单元', comm: '命令', label: '标签', name: '名称',
  uid: '用户编号', gid: '组编号', device: '设备', proc: '进程'
}
// labels 是 AI/规则里保存的「字段中文名」，优先于内置字典；没有才回退 key。
const fieldCn = (k, labels) => {
  const key = String(k || '').trim()
  return labels?.[key] || FIELD_CN[key] || key
}

// 生效范围里「全部」用一个显式的已选项表示，避免Select空白让人以为没选。
// 保存时还原成空数组（后端口径：空 = 全部）。
const ALL_SCOPE = '__all__'
// 判定条件里用这个特殊字段直接读整条原始日志（不写进 fields）。
const RAW_MATCH_FIELD = '__raw__'
const withAllOption = (options, label) => [{ value: ALL_SCOPE, label }, ...options]
const cleanScope = (ids) => (ids || []).filter((v) => v !== ALL_SCOPE)

const TIME_FMT_OPTS = [
  { value: '', label: '不转换（保留原文）' },
  { value: '2006-01-02 15:04:05', label: '年-月-日 时:分:秒' },
  { value: '2006/01/02 15:04:05', label: '年/月/日 时:分:秒' },
  { value: '2006-01-02', label: '年-月-日' },
  { value: '15:04:05', label: '时:分:秒' },
  { value: 'RFC3339', label: 'RFC3339（不带时区）' }
]

const DECIDE_OPS = [
  { value: 'has', label: '字段有值' },
  { value: 'eq', label: '等于' },
  { value: 'ne', label: '不等于' },
  { value: 'contains', label: '包含' },
  { value: 'prefix', label: '开头是' },
  { value: 'suffix', label: '结尾是' },
  { value: 're', label: '正则匹配' }
]
import { DualLevelHelp, logFallbackHint } from './LevelHelp'

const { Text, Paragraph } = Typography
const { TextArea } = Input

const CATEGORY_OPTS = [
  { value: 'security', label: '安全日志' },
  { value: 'system', label: '系统日志' },
  { value: 'metric', label: '性能监控' },
  { value: 'app', label: '应用日志' },
  { value: 'database', label: '数据库日志' },
  { value: 'network', label: '网络设备日志' },
  { value: 'audit', label: '审计日志' }
]

const TAG_OPTS = [
  { value: 'audit', label: '审计留痕' },
  { value: 'security', label: '安全关注' }
]

/* ---------------- 设备身份：设备类型 → 系统/数据库类型 → 版本 ----------------
 * 设备类型不是一堆平铺的名字：服务器、终端后面该跟「系统类型 + 系统版本」，
 * 数据库后面该跟「数据库类型 + 版本」，只有网络/安全/应用设备才是「厂商 + 型号」。
 * 分支由资产标识库的父级定（服务器/终端/数据库 三类），库里没有的名字按关键字兜底。
 */

// 常见版本清单。现场版本经常比清单新，所以下拉只是候选，输入框照旧可以手填。
const OS_VERSIONS = {
  Ubuntu: ['16.04 LTS', '18.04 LTS', '20.04 LTS', '22.04 LTS', '24.04 LTS'],
  Debian: ['9', '10', '11', '12'],
  CentOS: ['6.10', '7.9', '8.5', 'Stream 9'],
  'Red Hat Enterprise Linux': ['7.9', '8.9', '9.4'],
  'Rocky Linux': ['8.9', '9.4'],
  'AlmaLinux': ['8.9', '9.4'],
  Fedora: ['38', '39', '40'],
  openEuler: ['20.03 LTS', '22.03 LTS', '24.03 LTS'],
  银河麒麟: ['V10', 'V10 SP1', 'V10 SP2', 'V10 SP3'],
  中标麒麟: ['V7'],
  '统信 UOS': ['20', '1050'],
  '深度 Deepin': ['20.9', '23'],
  'OpenCloudOS': ['8.8', '9.2'],
  'Anolis OS': ['8.8', '23'],
  'Alibaba Cloud Linux': ['2', '3'],
  'TencentOS Server': ['2.4', '3.1'],
  'SUSE Linux Enterprise': ['12 SP5', '15 SP4', '15 SP5'],
  openSUSE: ['15.5', 'Tumbleweed'],
  'Alpine Linux': ['3.18', '3.19', '3.20'],
  Arch: ['滚动更新'],
  'AIX': ['7.1', '7.2', '7.3'],
  Solaris: ['10', '11'],
  'HP-UX': ['11.31'],
  FreeBSD: ['12.4', '13.2', '14.0'],
  macOS: ['13 Ventura', '14 Sonoma', '15 Sequoia'],
  'Windows Server 2008 R2': ['SP1'],
  'Windows Server 2012 R2': ['SP1'],
  'Windows Server 2016': ['1607', '1803'],
  'Windows Server 2019': ['1809'],
  'Windows Server 2022': ['21H2'],
  'Windows Server 2025': ['24H2'],
  'Windows 10': ['21H2', '22H2'],
  'Windows 11': ['22H2', '23H2', '24H2']
}

const DB_VERSIONS = {
  MySQL: ['5.7', '8.0', '8.4'],
  MariaDB: ['10.6', '10.11', '11.4'],
  PostgreSQL: ['12', '13', '14', '15', '16', '17'],
  'Oracle Database': ['11g', '12c', '19c', '21c', '23ai'],
  'Microsoft SQL Server': ['2012', '2016', '2017', '2019', '2022'],
  Redis: ['5', '6', '7'],
  MongoDB: ['4.4', '5.0', '6.0', '7.0'],
  ClickHouse: ['22.x', '23.x', '24.x'],
  Elasticsearch: ['7.x', '8.x'],
  '达梦 DM': ['DM7', 'DM8'],
  '人大金仓 KingbaseES': ['V8R3', 'V8R6', 'V9'],
  'OceanBase': ['3.x', '4.x'],
  TiDB: ['6.x', '7.x', '8.x']
}

const OS_KIND_LABEL = { linux: 'Linux 发行版', windows: 'Windows', unix: 'Unix / macOS' }

// 老规则里设备名是一长串描述（「Ubuntu 20.04 / Debian 11（auth.log）」），
// 聚焦时全选，用户直接打字就能替换，不用先删一遍。
const selectOnFocus = (e) => { try { e.target.select() } catch { /* 忽略 */ } }

// 设备名 → 系统大类。标识库里「Linux 服务器系统 / WinSer 服务器系统 / Unix 服务器」
// 已经写明大类，库里自定义的名字按关键字猜，猜不到就把三类都列出来。
function osKindOf(name) {
  const s = String(name || '')
  if (/windows|winser|win\s*server|windows\s*server/i.test(s)) return 'windows'
  if (/unix|aix|solaris|hp-?ux|freebsd|mac\s*os|macos/i.test(s)) return 'unix'
  if (/linux|ubuntu|centos|red\s*hat|rhel|suse|debian|kylin|麒麟|统信|uos|deepin|euler|anolis|alpine|fedora|rocky|alma/i.test(s)) return 'linux'
  return ''
}

// 标识库索引：类型 → 子项、系统、数据库。全量很小，直接内存里建索引。
function identityIndex(items) {
  const list = items || []
  const types = list.filter((i) => i.kind === 'device_type')
  const nodes = list.filter((i) => i.kind === 'device_node')
  const osList = list.filter((i) => i.kind === 'os')
  const dbList = list.filter((i) => i.kind === 'database')
  const typeById = new Map(types.map((t) => [t.id, t]))
  const nodeByName = new Map(nodes.map((n) => [String(n.name).toLowerCase(), n]))
  const dbByName = new Map(dbList.map((d) => [String(d.name).toLowerCase(), d]))
  // 设备类型里挂的数据库子项常写简称（人大金仓），标识库里的产品却是全称
  // （人大金仓 KingbaseES）。先精确匹配，再按别名/前缀兜一层，选简称也能认出产品。
  const findDB = (raw) => {
    const k = String(raw || '').trim().toLowerCase()
    if (!k) return null
    const exact = dbByName.get(k)
    if (exact) return exact
    return dbList.find((d) => {
      const n = String(d.name || '').toLowerCase()
      const a = String(d.alias || '').toLowerCase()
      return n.startsWith(k) || a === k || (a && a.startsWith(k))
    }) || null
  }
  const groups = types
    .map((t) => ({
      label: t.name,
      options: nodes.filter((n) => n.parent_id === t.id).map((n) => ({ value: n.name, label: n.name }))
    }))
    .filter((g) => g.options.length)
  const dbTypeName = (types.find((t) => /数据库/.test(t.name)) || {}).name || '数据库'
  return { types, nodes, osList, dbList, typeById, nodeByName, dbByName, findDB, groups, dbTypeName }
}

// 这条规则属于哪一路：os（系统类型 + 版本）/ db（数据库类型 + 版本）/ dev（厂商 + 型号）。
function resolveIdentity(device, idx) {
  const name = String(device || '').trim()
  if (!name) return { branch: 'dev' }
  const db = idx.findDB(name)
  if (db) return { branch: 'db', db }
  const node = idx.nodeByName.get(name.toLowerCase())
  const type = node ? idx.typeById.get(node.parent_id) : idx.types.find((t) => t.name === name)
  if (type) {
    if (/数据库/.test(type.name)) return { branch: 'db' }
    // 服务器/终端里只有真的带系统名的才走「系统类型 + 版本」：
    // 虚拟化平台、打印机、移动终端这些没有操作系统可选，仍按厂商 + 型号填。
    if (/服务器|终端|主机/.test(type.name)) {
      const kind = osKindOf(name)
      return kind ? { branch: 'os', osKind: kind } : { branch: 'dev' }
    }
    return { branch: 'dev' }
  }
  // 老规则里可能直接写了库名/系统名，库里还没有对应条目。
  if (/mysql|oracle|postgres|redis|mongo|sql\s*server|kingbase|人大金仓|达梦|dm8|edb|oceanbase|tidb|gbase|highgo/i.test(name)) return { branch: 'db' }
  if (osKindOf(name)) return { branch: 'os', osKind: osKindOf(name) }
  return { branch: 'dev' }
}

function DeviceIdentityFields({ form, catalog, devices, vendors, models }) {
  const curDevice = Form.useWatch('device', form)
  const curOS = Form.useWatch('os_name', form)
  const idx = useMemo(() => identityIndex(catalog), [catalog])
  const id = useMemo(() => resolveIdentity(curDevice, idx), [curDevice, idx])
  const branch = id.branch

  // 设备类型：先按标识库的父级分组，库里没有但规则里出现过的名字单列一组，照样能选。
  const deviceOptions = useMemo(() => {
    const known = new Set(idx.nodes.map((n) => n.name))
    const groups = idx.groups.map((g) => ({ label: g.label, options: g.options }))
    const extra = [...new Set((devices || []).filter((d) => d && !known.has(d)))]
    if (extra.length) groups.push({ label: '规则库里已有', options: extra.map((d) => ({ value: d, label: d })) })
    return groups
  }, [idx, devices])

  // 系统类型：把这条设备对应的大类排在最前，其余大类也留着（换系统不用重选设备）。
  const osOptions = useMemo(() => {
    const buckets = { linux: [], windows: [], unix: [] }
    idx.osList.forEach((o) => {
      const k = buckets[o.os_type] ? o.os_type : 'unix'
      buckets[k].push({ value: o.name, label: o.name })
    })
    const order = id.osKind
      ? [id.osKind, ...['linux', 'windows', 'unix'].filter((k) => k !== id.osKind)]
      : ['linux', 'windows', 'unix']
    return order
      .filter((k) => buckets[k].length)
      .map((k) => ({ label: OS_KIND_LABEL[k], options: buckets[k] }))
  }, [idx, id.osKind])

  const dbOptions = useMemo(() => {
    const items = idx.dbList.map((d) => ({
      value: d.name,
      label: d.vendor ? `${d.name} · ${d.vendor}` : d.name
    }))
    return items.length ? [{ label: '数据库产品', options: items }] : []
  }, [idx])

  // 版本候选：系统取常见版本清单，数据库取标识库默认版本 + 常见清单；都能手填。
  const versionOptions = useMemo(() => {
    let vs = []
    if (branch === 'os') vs = OS_VERSIONS[curOS] || []
    else if (branch === 'db') {
      const hit = idx.findDB(curOS)
      vs = [...new Set([...(hit?.version ? [hit.version] : []), ...(DB_VERSIONS[curOS] || [])])]
    }
    return vs.map((v) => ({ value: v, label: v }))
  }, [branch, curOS, idx])

  // 分组本身不是候选项：对它返回 false，让 rc-select 按子项过滤；
  // 之前对分组返回 true 会被当成「整组都命中」，输什么都列出全部，等于没过滤。
  const filterOpt = (input, opt) => {
    if (opt?.options) return false
    return String(opt?.value || opt?.label || '').toLowerCase().includes(String(input || '').toLowerCase())
  }

  // 设备类型换掉时，把另一路的字段清空：不然「Linux 服务器系统」会挂着上一个防火墙的型号。
  // 注意这里只做分支切换与清场，不重写输入内容 —— 用户正在一个字一个字敲
  // 「MySQL」，敲到最后一个字母就匹配上数据库产品，如果把值改成「数据库」，
  // 光标下的内容会被抢掉，输入体验直接毁掉。折算统一放到选中/失焦时做。
  const onDeviceChange = (v) => {
    const r = resolveIdentity(v, idx)
    if (r.branch === branch) return
    if (r.branch === 'dev') form.setFieldsValue({ os_name: '', os_version: '' })
    else form.setFieldsValue({ model: '', os_name: '', os_version: '' })
  }

  // 选中（或失焦确认）了某个数据库产品，就折成「数据库 + 数据库类型」：
  // 和库里已有的规则保持同一种写法，用户不用自己再选一次。
  const foldDBProduct = (raw) => {
    const hit = idx.findDB(raw)
    if (!hit) return
    form.setFieldsValue({
      device: idx.dbTypeName,
      os_name: hit.name,
      os_version: hit.version || form.getFieldValue('os_version') || '',
      vendor: hit.vendor || '',
      model: ''
    })
  }

  // 选了系统类型/数据库类型，厂商跟着定（Ubuntu→Canonical、人大金仓→人大金仓），版本给默认。
  const onSystemSelect = (v) => {
    const item = idx.osList.find((o) => o.name === v)
    if (item?.vendor) form.setFieldsValue({ vendor: item.vendor })
    if (v !== curOS) form.setFieldsValue({ os_version: '' })
  }
  const onDBSelect = (v) => {
    const item = idx.findDB(v)
    if (item?.vendor) form.setFieldsValue({ vendor: item.vendor })
    if (item?.version) form.setFieldsValue({ os_version: item.version })
    else if (v !== curOS) form.setFieldsValue({ os_version: '' })
  }

  // 老规则把数据库产品名直接写在「设备类型」里（人大金仓 / MySQL）：进来就折成
  // 「设备类型=数据库 + 数据库类型=产品」，用户不用自己重选一遍。
  useEffect(() => {
    const name = String(form.getFieldValue('device') || '').trim()
    if (!name || !idx.dbList.length) return
    const hit = idx.findDB(name)
    if (!hit) return
    form.setFieldsValue({
      device: idx.dbTypeName,
      os_name: hit.name,
      os_version: form.getFieldValue('os_version') || hit.version || '',
      vendor: form.getFieldValue('vendor') || hit.vendor || ''
    })
  }, [idx])

  return (
    <Row gutter={12}>
      <Col span={8}>
        <Form.Item name="device" label="设备类型" tooltip="服务器/终端后面跟系统类型与版本，数据库后面跟数据库类型与版本，其余跟厂商与型号">
          <AutoComplete allowClear placeholder="选择或新增设备类型" options={deviceOptions}
            filterOption={filterOpt} onChange={onDeviceChange} onFocus={selectOnFocus}
            onSelect={(v) => foldDBProduct(v)}
            onBlur={() => foldDBProduct(form.getFieldValue('device'))} />
        </Form.Item>
      </Col>
      {branch === 'os' && (
        <>
          <Col span={8}>
            <Form.Item name="os_name" label="系统类型" tooltip="这台设备跑的系统/发行版；库里没有的可以直接输入">
              <AutoComplete allowClear placeholder="如 Ubuntu / CentOS / 麒麟"
                options={osOptions} filterOption={filterOpt} onSelect={onSystemSelect} onFocus={selectOnFocus} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="os_version" label="系统版本" tooltip="常见版本可选，也可以直接填写现场的实际版本">
              <AutoComplete allowClear placeholder="如 22.04 LTS / 7.9" options={versionOptions} filterOption={filterOpt} onFocus={selectOnFocus} />
            </Form.Item>
          </Col>
        </>
      )}
      {branch === 'db' && (
        <>
          <Col span={8}>
            <Form.Item name="os_name" label="数据库类型" tooltip="数据库产品；库里没有的可以直接输入">
              <AutoComplete allowClear placeholder="如 MySQL / 人大金仓 KingbaseES"
                options={dbOptions} filterOption={filterOpt} onSelect={onDBSelect} onFocus={selectOnFocus} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="os_version" label="数据库版本" tooltip="选中产品后带出默认版本，可改成现场实际版本">
              <AutoComplete allowClear placeholder="如 8.0 / V8R6" options={versionOptions} filterOption={filterOpt} onFocus={selectOnFocus} />
            </Form.Item>
          </Col>
        </>
      )}
      {branch === 'dev' && (
        <>
          <Col span={8}>
            <Form.Item name="vendor" label="厂商" tooltip="点开可选库里已有厂商，也可直接输入新的">
              <AutoComplete allowClear placeholder="选择或新增厂商"
                options={(vendors || []).map((v) => ({ value: v, label: v }))} filterOption={filterOpt} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="model" label="型号" tooltip="可选库里已有型号，也可输入新建">
              <AutoComplete allowClear placeholder="选择或新增型号"
                options={(models || []).map((v) => ({ value: v, label: v }))} filterOption={filterOpt} />
            </Form.Item>
          </Col>
        </>
      )}
      {/* 非「厂商 + 型号」分支时厂商仍要留在表单里：系统/数据库选中后自动带出的厂商
          要在保存时一起提交，所以用不占位的 hidden 字段挂着，不重复注册同名字段。 */}
      {branch !== 'dev' && (
        <>
          <Form.Item name="vendor" hidden><Input /></Form.Item>
          <Form.Item name="model" hidden><Input /></Form.Item>
        </>
      )}
    </Row>
  )
}

// 字段直接显示成 ts（时间）：字段名在前，中文名放括号里。
const STD_FIELD_OPTS = Object.entries(FIELD_LABELS)
  .map(([value, label]) => ({ value, label: `${value}（${label}）` }))
  .sort((a, b) => a.value.localeCompare(b.value))

const STEPS = [
  { title: '作用范围', icon: <BranchesOutlined /> },
  { title: '匹配与抽取', icon: <CodeOutlined /> },
  { title: '判定结果', icon: <SafetyCertificateOutlined /> },
  { title: '输出摘要', icon: <FileTextOutlined /> },
  { title: '验证生效', icon: <ThunderboltOutlined /> }
]

// Go 的 (?P<name>...) 与 JS 的 (?<name>...) 只差一个 P，预览时统一折成 JS 写法。
const toJsPattern = (p) => String(p || '').replace(/\(\?P</g, '(?<')

function namedGroups(pattern) {
  const names = []
  const re = /\(\?(?:P<|<)([A-Za-z_][A-Za-z0-9_]*)>/g
  let m
  while ((m = re.exec(String(pattern || ''))) !== null) {
    if (!names.includes(m[1])) names.push(m[1])
  }
  return names
}

const ALIAS_HINT = {
  srcip: 'src_ip', source_ip: 'src_ip', sip: 'src_ip', from_ip: 'src_ip',
  dstip: 'dst_ip', dest_ip: 'dst_ip', dip: 'dst_ip', to_ip: 'dst_ip',
  srcport: 'src_port', sport: 'src_port', dstport: 'dst_port', dport: 'dst_port',
  username: 'user', usr: 'user', account: 'user', uid: 'user',
  process: 'proc', process_name: 'proc', program: 'proc', exe: 'proc',
  pid: 'pid', protocol: 'proto', service: 'service', action: 'action',
  status: 'status', result: 'result', reason: 'reason', url: 'url',
  path: 'path', method: 'method', mac: 'mac', session: 'session',
  // systemd 是 syslog 程序名（app），comm 是被执行的命令，不能都归一到 app，
  // 否则后写的会覆盖前写的，字段直接丢一个。
  systemd: 'app', unit: 'service', comm: 'comm', name: 'name', label: 'tag',
  msg: 'message', log: 'message', hostname: 'hostname', host: 'hostname',
  severity: 'level', level: 'level', loglevel: 'level', date: 'date', time: 'time'
}

function suggestTarget(name) {
  const k = String(name || '').trim().toLowerCase()
  if (ALIAS_HINT[k]) return ALIAS_HINT[k]
  if (FIELD_LABELS[k]) return k
  return k
}

function compilePattern(pattern, sample) {
  const pat = toJsPattern(pattern)
  if (!pat) return { ok: false, empty: true }
  try {
    const re = new RegExp(pat)
    const m = re.exec(String(sample || ''))
    return {
      ok: true,
      hit: !!m,
      index: m ? m.index : -1,
      length: m ? m[0].length : 0,
      matched: m ? m[0] : '',
      groups: (m && m.groups) ? m.groups : {},
      err: ''
    }
  } catch (e) {
    return { ok: false, err: e.message }
  }
}

function renderSummary(tpl, fields) {
  const text = String(tpl || '').trim()
  if (!text) return ''
  return text.split('，').map((seg) => {
    let miss = false
    const out = seg.replace(/\{([A-Za-z_][A-Za-z0-9_.]*)\}/g, (_, k) => {
      const v = fields[k]
      if (v === undefined || v === null || v === '') { miss = true; return '' }
      return String(v)
    })
    return miss ? '' : out.trim()
  }).filter(Boolean).join('，')
}

function Highlighted({ text, start, length }) {
  if (!text) return null
  if (start < 0 || length <= 0) return <span>{text}</span>
  return (
    <span>
      {text.slice(0, start)}
      <mark className="ll-rw-mark">{text.slice(start, start + length)}</mark>
      {text.slice(start + length)}
    </span>
  )
}

// 关闭前的「未保存」确认。所有关闭入口（右上角 X / 取消按钮 / 点遮罩 / ESC）
// 都会走到 onClose，统一在这里拦截，避免只挡住其中一两个入口。
function confirmUnsaved(modal, onClose) {
  modal.confirm({
    title: '该规则还未保存',
    content: '当前修改尚未保存，关闭后会丢失。确定要关闭吗？',
    okText: '仍要关闭',
    okButtonProps: { danger: true },
    cancelText: '继续编辑',
    onOk: () => onClose()
  })
}

// 工作台骨架：步骤条 + 主区 + 右侧“这一条规则现在长什么样”速览。
function WorkbenchShell({ open, mode, title, subtitle, tags, step, setStep, form, onClose, footer, children, rail }) {
  return (
    <Modal
      open={open} width={1180} style={{ top: 24 }} onCancel={onClose} destroyOnClose
      title={
        <div className="ll-rw-title">
          <div className="ll-rw-title-main">{title}</div>
          <div className="ll-rw-title-sub">{subtitle}</div>
        </div>
      }
      footer={footer}
    >
      <div className="ll-rw">
        <Steps current={step} size="small" items={STEPS} className="ll-rw-steps" onChange={setStep} />
        {tags?.length > 0 && (
          <div className="ll-rw-tags">{tags.map((t, i) => <Tag key={i} color={t.color || 'default'}>{t.label}</Tag>)}</div>
        )}
        <div className="ll-rw-body">
          <div className="ll-rw-main">{children}</div>
        </div>
      </div>
    </Modal>
  )
}

function SectionHead({ index, title, hint }) {
  return (
    <div className="ll-rw-sec-hd">
      <span className="n">{index}</span>
      <span className="t">{title}</span>
      <span className="hint">{hint}</span>
    </div>
  )
}

// 正则编辑器：语法状态、样例高亮、捕获组一览都贴着输入框，改一个字符就能看见结果。
function PatternEditor({ pattern, sample, onSampleChange, onPatternChange, onGenerate, aiBusy, hint, extra, sampleReadOnly, matchSample }) {
  // 试算文本：默认就是样例本身；override 里回填规则正则时可按需换成正文，避免误报「没命中」
  const probeText = matchSample === undefined ? sample : matchSample
  const c = useMemo(() => compilePattern(pattern, probeText), [pattern, probeText])
  const groups = useMemo(() => namedGroups(pattern), [pattern])
  return (
    <div className="ll-rw-pattern">
      <SectionHead index="2.1" title="匹配正则" hint="样例贴进来就自动识别；识别得不对可以直接改正则" />
      <div className="ll-rw-sample">
        <div className="ll-rw-label">设备原始样例</div>
        <TextArea rows={4} className="ll-mono" value={sample || ''} readOnly={!!sampleReadOnly}
          onChange={(e) => onSampleChange(e.target.value)}
          placeholder="把一台设备真实发来的 syslog / 文件日志整行粘进来" />
        {onGenerate && (
          <div className="ll-rw-btnline">
            <Button size="small" type="text" icon={<ExperimentOutlined />} loading={aiBusy} onClick={onGenerate}>
              重新识别
            </Button>
            <Text type="secondary" style={{ fontSize: 11.5 }}>样例变化会自动识别一次，也可以在这里手动重跑</Text>
          </div>
        )}
        {sampleReadOnly && <div className="ll-rw-note">这一条日志的原文，来自当前详情，不能在这里改。</div>}
      </div>
      <div className="ll-rw-label" style={{ marginTop: 10 }}>正则</div>
      <TextArea rows={4} className="ll-mono" value={pattern || ''} onChange={(e) => onPatternChange(e.target.value)}
        placeholder="(?P<user>\S+) from (?P<src_ip>[0-9.]+)" />
      <div className={`ll-rw-re-status ${c.ok ? (c.hit ? 'hit' : 'miss') : 'bad'}`}>
        {!c.ok && !c.empty && <><CloseCircleFilled /> 正则无法编译：{c.err}</>}
        {c.empty && <>还没写正则</>}
        {c.ok && c.hit && <><CheckCircleFilled /> 命中样例，抓到 {Object.keys(c.groups || {}).length} 个命名组</>}
        {c.ok && !c.hit && <>这条样例没被命中，检查空格 / 标点 / 字段名</>}
      </div>
      {hint && <div className="ll-rw-hint">{hint}</div>}
      {extra}
      {c.ok && c.hit && (
        <div className="ll-rw-hitbox">
          <span className="k">命中原文</span>
          <code><Highlighted text={String(probeText || '')} start={c.index} length={c.length} /></code>
        </div>
      )}
      <div className="ll-rw-groups">
        <div className="ll-rw-label">命名捕获组 <span className="dim">（组名就是字段名，可以在下一步归一到标准字段）</span></div>
        {groups.length === 0
          ? <Text type="secondary" style={{ fontSize: 12 }}>正则里还没有 (?P&lt;字段名&gt;...)，抓不到结构化字段</Text>
          : (
            <Space size={6} wrap>
              {groups.map((g) => {
                const v = c.groups?.[g]
                return <Tag key={g} className="ll-mono" color={v === undefined || v === '' ? 'default' : 'blue'}>
                  {g}{v !== undefined && v !== '' ? ` = ${v}` : ' = 未取到'}
                </Tag>
              })}
            </Space>
          )}
      </div>
    </div>
  )
}

/* ---------------- 2.2 字段归一：一条字段一行 ----------------
 * 一行 = 原始字段 → 解析字段 → 字段值 → 解析结果。
 * 每个控件都占满自己那一列，不再把「中文名 + 输入框」挤在半格宽里，
 * 样例值和解析结果都允许换行，长 IP / 长 ISO 时间也能完整看到。
 */

// 时间字段的「解析结果」要和后端 applyFieldFormats 完全一致：后端 time.Parse 之后
// 按布局 Format，时区保持原样。所以这里直接拿原字符串里的年月日时分秒拼，
// 不经过 Date 的本地时区换算——样例带 +00:00 时前端才不会凭空多出 8 小时。
function dateParts(s) {
  const str = String(s || '').trim()
  const m = str.match(/^(\d{4})[-/](\d{2})[-/](\d{2})[T ](\d{2}):(\d{2}):(\d{2})/)
  if (m) return { Y: m[1], M: m[2], D: m[3], h: m[4], m: m[5], s: m[6] }
  const d = new Date(str)
  if (Number.isNaN(d.getTime())) return null
  const p = (n) => String(n).padStart(2, '0')
  return {
    Y: String(d.getFullYear()), M: p(d.getMonth() + 1), D: p(d.getDate()),
    h: p(d.getHours()), m: p(d.getMinutes()), s: p(d.getSeconds())
  }
}

const GO_LAYOUT_TOKENS = {
  '2006': (p) => p.Y, '06': (p) => p.Y.slice(2), '01': (p) => p.M, '02': (p) => p.D,
  '15': (p) => p.h, '04': (p) => p.m, '05': (p) => p.s
}

function formatFieldValue(raw, layout) {
  const str = String(raw ?? '').trim()
  const fmt = String(layout || '').trim()
  if (!str || !fmt) return ''
  const parts = dateParts(str)
  if (!parts) return ''
  // RFC3339 是下拉里的别名，默认不带时区（用户口径：时间不用带时区）。
  if (/^RFC3339$/i.test(fmt)) {
    return `${parts.Y}-${parts.M}-${parts.D}T${parts.h}:${parts.m}:${parts.s}`
  }
  let out = fmt
  if (out.includes('%')) {
    out = out.replace(/%[YmdHMSf]/g, (t) => ({
      '%Y': parts.Y, '%m': parts.M, '%d': parts.D, '%H': parts.h, '%M': parts.m, '%S': parts.s, '%f': '000'
    }[t] || t))
  }
  // 一次性替换，避免「年份 2001 里的 01 被当成月份」这类连环替换。
  return out.replace(/2006|06|01|02|15|04|05/g, (t) => GO_LAYOUT_TOKENS[t](parts))
}

const FIELD_KIND_RULES = [
  [/^(ts|timestamp|time|date|start_time|end_time|event_time|log_time)$/i, '时间'],
  [/(^|_)(src_ip|dst_ip|device_ip|host_ip|ip|mac)$/i, '地址'],
  [/(^|_)(src_port|dst_port|sport|dport|port)$/i, '端口'],
  [/^(pid|ppid|uid|gid|bytes|duration|count|size)$/i, '数值'],
  [/^(level|log_level|severity|risk|pri|facility)$/i, '等级']
]

function fieldKindOf(target) {
  const t = String(target || '').trim()
  if (!t) return ''
  for (const [re, label] of FIELD_KIND_RULES) if (re.test(t)) return label
  return '文本'
}

function FieldMapEditor({ values, formats, labels, onChange, onFormat, example }) {
  const list = Array.isArray(values)
    ? values
    : Object.entries(values || {}).map(([raw, target]) => ({ raw, target }))
  const rows = list
  const set = (i, key, v) => onChange(rows.map((r, idx) => idx === i ? { ...r, [key]: v } : r))
  const add = () => onChange([...rows, { raw: '', target: '' }])
  const remove = (i) => onChange(rows.filter((_, idx) => idx !== i))
  // 字段下拉：标准字段为主；规则里已有的自定义字段（如 hostname_2）也补进去，
  // 否则下拉里选不到当前值，一改就丢。
  const fieldOpts = useMemo(() => {
    const seen = new Set(STD_FIELD_OPTS.map((o) => o.value))
    const extra = []
    for (const r of rows) {
      for (const k of [r.target, r.raw]) {
        const key = String(k || '').trim()
        if (key && !seen.has(key)) {
          const cn = fieldCn(key, labels)
          seen.add(key)
          extra.push({ value: key, label: cn && cn !== key ? `${key}（${cn}）` : key })
        }
      }
    }
    return [...STD_FIELD_OPTS, ...extra]
  }, [rows, labels])
  return (
    <div className="ll-rw-fieldmap">
      <SectionHead index="2.2" title="字段映射"
        hint="一列是识别解析前的原文，一列选写入日志的字段，一列是解析效果；字段显示成 ts（时间），时间默认不带时区" />
      <div className="ll-rw-fhead">
        <span>识别解析前</span><span>字段（可选）</span><span>解析效果</span><span />
      </div>
      {rows.length === 0 && (
        <div className="ll-rw-empty">上一步的正则里加命名捕获组后，这里会自动出现对应关系</div>
      )}
      {rows.map((r, i) => {
        const suggested = suggestTarget(r.raw)
        const target = String(r.target || '').trim() || suggested
        const cn = fieldCn(r.raw, labels)
        const targetCn = fieldCn(target, labels)
        const kind = fieldKindOf(target)
        const isTime = kind === '时间' || /^(ts|time|timestamp|date)$/i.test(String(r.raw || '').trim())
        const fmt = formats?.[target] || ''
        const rawVal = example?.[r.raw] !== undefined ? String(example[r.raw]) : ''
        const parsedVal = isTime && fmt ? formatFieldValue(rawVal, fmt) : rawVal
        // 匹配内容只展示时间本身，不带 +00:00 / Z 这类时区后缀；解析仍用原文。
        const displayVal = isTime ? String(rawVal || '').replace(/([+-]\d{2}:?\d{2}|Z)$/, '') : rawVal
        return (
          <div className="ll-rw-frow" key={`${r.raw || 'new'}-${i}`}>
            {/* 1. 识别解析前：字段名直接显示成 ts（时间），下面是正则抓到的原文 */}
            <div className="ll-rw-fcell">
              <span className="ll-rw-fname"><code className="ll-mono">{r.raw || '?'}</code>{cn && cn !== r.raw ? `（${cn}）` : ''}</span>
              <div className="ll-rw-fval ll-mono">{displayVal || <span className="dim">未取到</span>}</div>
            </div>
            {/* 2. 字段：下拉可选，选中后直接显示 ts（时间） */}
            <div className="ll-rw-fcell">
              <Select size="small" showSearch className="ll-rw-fsel" value={target || undefined}
                options={fieldOpts}
                optionFilterProp="label"
                placeholder="选择字段"
                onChange={(v) => set(i, 'target', v)} />
            </div>
            {/* 3. 解析效果：字段名（中文名）在前，再写归一后的值；时间不带时区 */}
            <div className="ll-rw-fcell">
              <div className="ll-rw-fres">
                {parsedVal
                  ? <><code className="ll-rw-fkey">{targetCn && targetCn !== target ? `${target}（${targetCn}）` : target}</code><span className="ll-mono">{parsedVal}</span></>
                  : <span className="dim">{isTime && fmt ? '按当前格式解析不出来，保留原文' : '未取到值，不写入'}</span>}
              </div>
              {isTime && (
                <Select size="small" value={fmt} options={TIME_FMT_OPTS} onChange={(v) => onFormat(target, v)}
                  placeholder="时间格式" style={{ width: '100%', marginTop: 4 }} />
              )}
            </div>
            <Button type="text" size="small" danger icon={<DeleteOutlined />} onClick={() => remove(i)} />
          </div>
        )
      })}
      <Button type="dashed" size="small" icon={<PlusOutlined />} onClick={add} style={{ marginTop: 8 }}>
        手动加一条映射
      </Button>
      <div className="ll-rw-note">
        字段统一显示成 ts（时间）；第一列是正则抓到的原文，第二列选择写入日志的字段，第三列是解析效果；时间默认不带时区。
      </div>
    </div>
  )
}

/* ---------------- 2.3 日志等级：固定等级 / 按字段值 / 按原文正则 ----------------
 * 三种口径最终都落到同两处：固定等级写规则上的 log_level，条件判定写成
 * decide_rules 里 kind=level 的分支（引擎按顺序判定，后面的覆盖前面的，
 * 一条都没中就用固定等级兜底）。所以这里改的等级和第三步、列表里看到的是同一份数据。
 */

const LEVEL_MODE_OPTS = [
  { value: 'auto', label: '自动推导' },
  { value: 'fixed', label: '固定等级' },
  { value: 'field', label: '按字段值' },
  { value: 'regex', label: '按原文正则' }
]

const LEVEL_LIST_OPTS = LOG_LEVEL_LABEL.map((n, i) => ({ value: i, label: `L${i} ${n}` }))

function condHit(c, fields, sample) {
  if (!c) return false
  const isRaw = c.field === RAW_MATCH_FIELD
  const val = String((isRaw ? sample : fields?.[c.field]) ?? '')
  const op = c.op || 'eq'
  const want = String(c.value ?? '')
  if (op === 'has') return val.trim() !== ''
  if (!want) return false
  const v = val.toLowerCase()
  const w = want.toLowerCase()
  switch (op) {
    case 'eq': return v === w
    case 'ne': return v !== w
    case 'contains': return v.includes(w)
    case 'prefix': return v.startsWith(w)
    case 'suffix': return v.endsWith(w)
    case 're':
      try {
        // Go 允许在正则开头写 (?i) 打开忽略大小写，JS 不认这个内联开关，
        // 折成 RegExp 的 i 标志，否则同一条件在预览里永远不命中。
        const inlineI = /^\(\?i\)/.test(want)
        const src = inlineI ? want.slice(4) : want
        return new RegExp(toJsPattern(src), inlineI ? 'i' : '').test(val)
      } catch { return false }
    default: return false
  }
}

function LevelRules({ mode, onMode, level, onLevel, rows, onRows, fieldOpts, fields, sample, labels, firstField }) {
  const list = Array.isArray(rows) ? rows : []
  const upd = (i, patch) => onRows(list.map((r, k) => k === i ? { ...r, ...patch } : r))
  const updWhen = (i, patch) => onRows(list.map((r, k) => {
    if (k !== i) return r
    const when = [...(r.when || [])]
    when[0] = { field: RAW_MATCH_FIELD, op: 're', value: '', ...(when[0] || {}), ...patch }
    return { ...r, when }
  }))
  // 预览按引擎口径走：顺序判定，命中就覆盖，都没中落到固定等级（-1 = 自动推导）。
  const hitRows = useMemo(() => (mode === 'field' || mode === 'regex'
    ? list.filter((r) => {
      const c = (r.when || [])[0]
      return c && condHit(c, fields, sample)
    })
    : []), [mode, list, fields, sample])
  const preview = useMemo(() => {
    if (mode === 'auto') return -1
    if (mode === 'fixed') return level
    let hit = level
    hitRows.forEach((r) => { hit = r.set_log_level })
    return hit
  }, [mode, level, hitRows])
  return (
    <div className="ll-rw-levels2">
      <SectionHead index="2.3" title="日志等级" hint="日志分级很重要：固定给一档，或按字段值 / 原文正则判断；三种口径改的是同一份等级数据" />
      <div className="ll-rw-lv-top">
        <Segmented value={mode} onChange={onMode} options={LEVEL_MODE_OPTS} />
        <span className="ll-rw-lv-tip">
          {mode === 'auto' && '按日志内容里的关键字自动判定，不在规则里写死档位'}
          {mode === 'fixed' && '这些日志一律算这一档'}
          {mode === 'field' && '按解析出来的字段值判断，比如 severity=error 就是高风险'}
          {mode === 'regex' && '直接用正则匹配整条原始日志'}
        </span>
      </div>
      {mode === 'fixed' && (
        <div className="ll-rw-lv-fixed">
          <span className="ll-rw-lv-k">这些日志的等级</span>
          <Select value={level} options={LEVEL_LIST_OPTS} onChange={onLevel}
            style={{ width: 240 }} placeholder="选一档" />
        </div>
      )}
      {(mode === 'field' || mode === 'regex') && (
        <>
          {list.length === 0 && (
            <div className="ll-rw-empty">还没有条件，点下面的按钮加一条：命中哪一条就按哪一档</div>
          )}
          {list.map((r, i) => {
            const c = (r.when || [])[0] || {}
            const exists = c.field === RAW_MATCH_FIELD || (fields && Object.prototype.hasOwnProperty.call(fields, c.field))
            return (
              <div className="ll-rw-lvrow" key={i}>
                <span className="ll-rw-lv-no">命中</span>
                {mode === 'field' ? (
                  <>
                    <Select showSearch value={c.field} style={{ width: 220 }}
                      options={fieldOpts} onChange={(v) => updWhen(i, { field: v })}
                      placeholder="判断字段" />
                    <Select value={c.op || 'eq'} style={{ width: 112 }}
                      options={DECIDE_OPS}
                      onChange={(v) => updWhen(i, { op: v })} />
                    <Input className="ll-mono" value={c.value || ''}
                      placeholder={c.op === 'has' ? '无需填值'
                        : c.op === 're' ? '字段值的正则，如 ^ERR|denied'
                          : `值，如 ${fieldCn(c.field, labels) === '程序名' ? 'sshd' : 'error'}`}
                      onChange={(e) => updWhen(i, { value: e.target.value })} />
                  </>
                ) : (
                  <Input className="ll-mono" value={c.value || ''}
                    placeholder="匹配整行原文的正则，如 (?i)error|failed"
                    onChange={(e) => updWhen(i, { op: 're', value: e.target.value })} />
                )}
                <span className="ll-rw-lv-arrow">→</span>
                <Select value={r.set_log_level ?? 5} style={{ width: 160 }}
                  options={LEVEL_LIST_OPTS}
                  onChange={(v) => upd(i, { set_log_level: v })} />
                <Button type="text" danger icon={<DeleteOutlined />}
                  onClick={() => onRows(list.filter((_, k) => k !== i))} />
                <span className={`ll-rw-lv-hit ${c && condHit(c, fields, sample) ? 'on' : ''}`}>
                  {c && condHit(c, fields, sample) ? '样例命中' : (exists ? '' : '样例无此字段')}
                </span>
              </div>
            )
          })}
          <div className="ll-rw-lv-actions">
            <Button type="dashed" icon={<PlusOutlined />}
              onClick={() => onRows([...list, {
                kind: 'level',
                when: [{ field: mode === 'regex' ? RAW_MATCH_FIELD : (firstField || 'message'),
                  op: mode === 'regex' ? 're' : 'eq', value: '' }],
                set_log_level: 5, set_event: '', set_category: ''
              }])}>
              {mode === 'regex' ? '加一条原文正则' : '加一条字段条件'}
            </Button>
            <span className="ll-rw-lv-fallback">
              都没命中时
              <Select value={level} style={{ width: 168 }}
                options={[{ value: -1, label: '自动推导' }, ...LEVEL_LIST_OPTS]} onChange={onLevel} />
            </span>
          </div>
        </>
      )}
      <div className="ll-rw-lv-out">
        <span className="k">样例这条</span>
        <b>{preview >= 0 ? `L${preview} ${LOG_LEVEL_LABEL[preview] || ''}` : '自动推导（按内容关键字）'}</b>
        <span className="dim">
          {(mode === 'field' || mode === 'regex') && (hitRows.length
            ? `命中 ${hitRows.length} 条条件`
            : '样例没命中任何条件，走下面的兜底')}
          {(mode === 'auto' || mode === 'fixed') && '解析后按这一档写入日志等级，列表、详情、订阅都用它'}
        </span>
      </div>
    </div>
  )
}

// 默认摘要：用中文字段名 + 占位符拼一句人话，而不是把原始字段一列到底。
// 按「谁最能说明这条日志」排序，结构性字段（如 systemd/name/label）默认不进摘要。
const SUMMARY_PRIORITY = [
  'ts', 'timestamp', 'time', 'user', 'username', 'src_ip', 'dst_ip', 'src_port', 'dst_port',
  'action', 'status', 'result', 'reason', 'proto', 'method', 'path', 'comm', 'app',
  'hostname', 'message', 'pid', 'uid'
]
// 这些字段是解析/传输结构，不是日志说了什么，默认摘要不带。
const SUMMARY_SKIP = ['pri', 'facility', 'severity', 'tag', 'label', 'unit', 'name', 'service', 'systemd']

function buildDefaultSummary(fields, labels) {
  const keys = Object.keys(fields || {}).filter((k) =>
    fields[k] !== undefined && fields[k] !== '' && !SUMMARY_SKIP.includes(k))
  if (!keys.length) return ''
  const rank = (k) => {
    const i = SUMMARY_PRIORITY.indexOf(k)
    return i >= 0 ? i : SUMMARY_PRIORITY.length + keys.indexOf(k)
  }
  const picked = [...keys].sort((a, b) => rank(a) - rank(b)).slice(0, 6)
  return picked.map((k) => `${fieldCn(k, labels)} {${k}}`).join('，')
}

// 摘要构建器：字段 chip 一点就插入占位，右边同时显示真实渲染结果。
function SummaryBuilder({ value, onChange, fields, labels, onAuto }) {
  const insert = (k) => {
    const seg = `${fieldCn(k, labels)} {${k}}`
    onChange(`${String(value || '').trim()}${value ? '，' : ''}${seg}`)
  }
  const keys = Object.keys(fields || {}).filter((k) => fields[k] !== undefined && fields[k] !== '')
  return (
    <div className="ll-rw-summary">
      <SectionHead index="4.1" title="摘要模板" hint="一句话说清这条日志发生了什么，取不到值的段自动丢掉" />
      <Input className="ll-mono" value={value || ''} maxLength={300} allowClear
        placeholder="时间 {ts}，用户 {user}，动作 {action}，正文 {message}"
        onChange={(e) => onChange(e.target.value)} />
      <div className="ll-rw-btnline" style={{ marginTop: 6 }}>
        <Button size="small" type="text" icon={<ExperimentOutlined />} disabled={!keys.length} onClick={onAuto}>
          按抽取字段生成默认摘要
        </Button>
        <Text type="secondary" style={{ fontSize: 11.5 }}>字段前面会带中文名，生成后仍可自己改</Text>
      </div>
      <div className="ll-rw-label" style={{ marginTop: 8 }}>可用字段 <span className="dim">（点一下插入，带中文名）</span></div>
      <Space size={6} wrap>
        {keys.length === 0
          ? <Text type="secondary" style={{ fontSize: 12 }}>先在「匹配与抽取」里抓到字段</Text>
          : keys.map((k) => <Button key={k} size="small" onClick={() => insert(k)}>{`${fieldCn(k, labels)} {${k}}`}</Button>)}
      </Space>
      <div className="ll-rw-summary-out">
        <span className="k">渲染结果</span>
        <span className="v">{value ? (renderSummary(value, fields) || <Text type="secondary">占位都没取到值</Text>) : <Text type="secondary">留空则沿用系统默认摘要</Text>}</span>
      </div>
    </div>
  )
}

// 判定条件编辑器：每条 = 若干字段条件 + 命中的输出（事件/类型/等级）。
function DecideEditor({ value, onChange, fields }) {
  const list = Array.isArray(value) ? value : []
  const set = (next) => onChange(next)
  const fieldOpts = [
    { value: RAW_MATCH_FIELD, label: '原始日志整行 · 直接正则匹配' },
    ...[...new Set(['message', 'app', 'hostname', 'src_ip', 'dst_ip', 'user', 'action', 'status', 'proto', 'method', 'path',
      ...Object.keys(fields || {})])].map((k) => ({ value: k, label: `${fieldCn(k)} · ${k}` }))
  ]
  const upd = (i, patch) => set(list.map((r, idx) => idx === i ? { ...r, ...patch } : r))
  const updWhen = (i, j, patch) => set(list.map((r, idx) => {
    if (idx !== i) return r
    const when = (r.when || []).map((c, k) => k === j ? { ...c, ...patch } : c)
    return { ...r, when }
  }))
  return (
    <div className="ll-rw-decide">
      <SectionHead index="3.2" title="判定条件（可选）" hint="日志类型/等级/事件归类既能固定，也能按字段或原始日志正则判断" />
      <div className="ll-rw-note" style={{ marginBottom: 8 }}>
        留空 = 用上面的固定结论。要按内容判断就加分支：对象选「原始日志整行」可直接正则匹配原文，选某个字段则按字段内容判断；后面的分支覆盖前面的。
      </div>
      {list.map((r, i) => (
        <div className="ll-rw-decide-card" key={i}>
          <div className="ll-rw-decide-hd">
            <span className="n">分支 {i + 1}</span>
            <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => set(list.filter((_, k) => k !== i))}>删除</Button>
          </div>
          <div className="ll-rw-label">满足条件（全部满足才算命中）</div>
          {(r.when || []).map((c, j) => (
            <Space.Compact key={j} style={{ width: '100%', marginBottom: 6 }}>
              <Select size="small" showSearch value={c.field} style={{ width: 210 }}
                options={fieldOpts} onChange={(v) => updWhen(i, j, { field: v })}
                placeholder="判断对象" />
              <Select size="small" value={c.op || 'eq'} style={{ width: 120 }}
                options={DECIDE_OPS} onChange={(v) => updWhen(i, j, { op: v })} />
              <Input size="small" className="ll-mono" value={c.value || ''}
                placeholder={c.op === 'has' ? '无需填值' : c.op === 're' ? '正则，如 ^ERR' : '值'}
                onChange={(e) => updWhen(i, j, { value: e.target.value })} />
              <Button type="text" size="small" danger icon={<DeleteOutlined />}
                onClick={() => upd(i, { when: (r.when || []).filter((_, k) => k !== j) })} />
            </Space.Compact>
          ))}
          <Button type="dashed" size="small" icon={<PlusOutlined />} style={{ marginBottom: 8 }}
            onClick={() => upd(i, { when: [...(r.when || []), { field: 'message', op: 'contains', value: '' }] })}>
            加条件
          </Button>
          <div className="ll-rw-label">命中后写入（留空表示不改）</div>
          <Row gutter={8}>
            <Col span={8}>
              <Input size="small" className="ll-mono" value={r.set_event || ''} placeholder="事件归类"
                onChange={(e) => upd(i, { set_event: e.target.value })} />
            </Col>
            <Col span={7}>
              <Select size="small" allowClear value={r.set_category} style={{ width: '100%' }}
                options={CATEGORY_OPTS} placeholder="日志类型"
                onChange={(v) => upd(i, { set_category: v || '' })} />
            </Col>
            <Col span={7}>
              <Select size="small" value={r.set_log_level ?? -1} style={{ width: '100%' }}
                options={[{ value: -1, label: '不改等级' }, ...LOG_LEVEL_LABEL.map((n, k) => ({ value: k, label: `L${k} ${n}` }))]}
                onChange={(v) => upd(i, { set_log_level: v })} />
            </Col>
            <Col span={2}>
              <Tooltip title="安全判定开关">
                <Switch size="small" checked={r.sec_enabled !== false}
                  onChange={(v) => upd(i, { sec_enabled: v })} />
              </Tooltip>
            </Col>
          </Row>
        </div>
      ))}
      <Space size={8} wrap>
        <Button type="dashed" icon={<PlusOutlined />} onClick={() => set([...list, { when: [], set_event: '', set_category: '', set_log_level: -1 }])}>
          加判定分支
        </Button>
        <Button size="small" onClick={() => set([...list, {
          when: [{ field: RAW_MATCH_FIELD, op: 're', value: '' }], set_event: '', set_category: '', set_log_level: -1
        }])}>
          按原文正则建分支
        </Button>
        <Button size="small" onClick={() => set([...list, {
          when: [{ field: 'message', op: 'contains', value: '' }], set_event: '', set_category: '', set_log_level: -1
        }])}>
          按字段建分支
        </Button>
      </Space>
    </div>
  )
}

function RailCard({ title, children }) {
  return (
    <div className="ll-rw-rail-card">
      <div className="ll-rw-rail-ct">{title}</div>
      <div className="ll-rw-rail-cb">{children}</div>
    </div>
  )
}

function RuleRail({ values, fields, compile }) {
  const lv = values?.log_level ?? -1
  const mode = values?.level_mode || 'auto'
  const levelText = mode === 'field' || mode === 'regex'
    ? `按${mode === 'regex' ? '原文正则' : '字段值'}判 ${values?.level_rules || 0} 条`
    : (lv >= 0 ? `L${lv} ${LOG_LEVEL_LABEL[lv] || ''}` : '自动推导')
  return (
    <>
      <RailCard title="这条规则会做什么">
        <div className="ll-rw-rail-line"><span>事件归类</span><b className="ll-mono">{values?.event || '未填'}</b></div>
        <div className="ll-rw-rail-line"><span>日志类型</span><b>{CATEGORY_LABEL[values?.category] || values?.category || '未选'}</b></div>
        <div className="ll-rw-rail-line"><span>日志等级</span><b>{levelText}</b></div>
        <div className="ll-rw-rail-line"><span>命中字段</span><b>{Object.keys(fields || {}).length} 个</b></div>
        <div className="ll-rw-rail-line"><span>正则状态</span><b style={{ color: compile?.hit ? '#16a34a' : '#d97706' }}>{compile?.hit ? '命中样例' : '未命中'}</b></div>
      </RailCard>
    </>
  )
}

function OverrideRail({ values, fields, preview }) {
  return (
    <>
      <RailCard title="这条覆盖会做什么">
        <div className="ll-rw-rail-line"><span>作用范围</span><b>{values?.scope === 'host' ? (values?.host_ip || '全部资产') : `${values?.match_key || '未填'} 这类日志`}</b></div>
        <div className="ll-rw-rail-line"><span>改类型</span><b>{values?.set_category ? (CATEGORY_LABEL[values.set_category] || values.set_category) : '不变'}</b></div>
        <div className="ll-rw-rail-line"><span>改归类</span><b className="ll-mono">{values?.set_event || '不变'}</b></div>
        <div className="ll-rw-rail-line"><span>改等级</span><b>{values?.set_risk >= 0 ? `L${values.set_risk}` : '不变'}</b></div>
        <div className="ll-rw-rail-line"><span>字段变化</span><b>{(preview?.extracted?.length || 0) + (preview?.touched?.length || 0)} 个</b></div>
      </RailCard>
      <RailCard title="覆盖优先级">
        <div className="ll-rw-rail-txt">同一条日志命中多条时：<b>这条规则</b> &gt; 这类日志 &gt; 整台资产。窄的覆盖宽的。</div>
      </RailCard>
      <RailCard title="不改原文">
        <div className="ll-rw-rail-txt">只在查询时改判定结果，原始日志、程序内置解析器都不动；历史日志和后续日志一起生效。</div>
      </RailCard>
    </>
  )
}

/* ---------------- 规则库里的解析规则 ---------------- */

export function RuleWorkbenchModal({ rule, busy, vendors, devices, models, sources, hosts, title, patternHint, onClose, onOk }) {
  const [form] = Form.useForm()
  const [step, setStep] = useState(0)
  const [sample, setSample] = useState('')
  const [aiBusy, setAiBusy] = useState(false)
  const [aiExplain, setAiExplain] = useState('')
  const { message, modal } = AntApp.useApp()
  const secTouched = useRef(false)
  const baselineRef = useRef('')
  const isNew = !rule?.id

  const curCategory = Form.useWatch('category', form)
  const curLog = Form.useWatch('log_level', form)
  const curSecOn = Form.useWatch('sec_enabled', form)
  const curPattern = Form.useWatch('pattern', form)
  const curFieldMap = Form.useWatch('field_map', form)
  const curSummary = Form.useWatch('summary_override', form)
  const curEvent = Form.useWatch('event', form)
  const curName = Form.useWatch('name', form)
  const curVendor = Form.useWatch('vendor', form)
  const curDevice = Form.useWatch('device', form)
  const curModel = Form.useWatch('model', form)
  const curDecide = Form.useWatch('decide_rules', form)
  const [fieldFormats, setFieldFormats] = useState({})
  const [fieldLabels, setFieldLabels] = useState({})
  // 日志等级识别方式。三种条件口径都存进 decide_rules（kind=level），
  // 这里只记当前展示哪一种，以及切换时补/清条件。
  const [levelMode, setLevelMode] = useState('auto')
  // 设备身份三级联动要读资产标识库（设备类型 / 系统 / 数据库）；接口失败就退回
  // 调用方传进来的已有名字，工作台其余功能照常。
  const [catalog, setCatalog] = useState([])
  const [testResult, setTestResult] = useState(null)
  const [verifyFields, setVerifyFields] = useState({})
  const [fieldView, setFieldView] = useState('parsed')
  const sampleTimer = useRef(null)
  const autoSeq = useRef(0)
  const manualPattern = useRef(false)
  const summaryTouched = useRef(false)

  useEffect(() => {
    api('/catalog').then((d) => setCatalog(d.items || [])).catch(() => {})
  }, [])

  useEffect(() => {
    const fmts = rule?.field_formats || {}
    form.setFieldsValue({
      ...rule,
      pattern: rule?.pattern_override || rule?.pattern || '',
      summary_override: rule?.summary_override || '',
      risk: rule?.risk ?? -1,
      log_level: rule?.log_level ?? -1,
      sec_enabled: rule?.sec_enabled === undefined ? rule?.category === 'security' : !!rule?.sec_enabled,
      priority: rule?.priority || 200,
      // 默认显示成「全部（默认）」已选项，用户一眼看得出这里已经选了范围；保存时再还原成空。
      source_ids: (rule?.source_ids || []).length ? rule.source_ids : [ALL_SCOPE],
      host_ids: (rule?.host_ids || []).length ? rule.host_ids : [ALL_SCOPE],
      enabled: rule?.enabled !== false,
      sample: rule?.sample || '',
      decide_rules: rule?.decide_rules || [],
      field_map: Object.entries(rule?.field_map || {}).map(([raw, target]) => ({ raw, target }))
    })
    setFieldFormats(fmts)
    setFieldLabels(rule?.field_labels || {})
    // 已有规则反推识别方式：有条件分支就是按条件，否则看固定等级。
    const lvRows = (rule?.decide_rules || []).filter((r) => r?.kind === 'level')
    const initLevelMode = lvRows.length
      ? (lvRows.some((r) => (r.when || [])[0]?.field === RAW_MATCH_FIELD) ? 'regex' : 'field')
      : ((rule?.log_level ?? -1) >= 0 ? 'fixed' : 'auto')
    setLevelMode(initLevelMode)
    setTestResult(null)
    setSample(rule?.sample || '')
    setAiExplain('')
    secTouched.current = false
    manualPattern.current = false
    // 已有摘要是用户/历史口径，不碰；新建或空摘要交给自动识别补中文摘要。
    summaryTouched.current = !!rule?.summary_override
    setStep(0)
    // 记录初始快照：关闭时用「当前值 ≠ 快照」判断是否有未保存修改。
    // 延后一拍，等安全等级联动等初始化 effect 都跑完再取，避免误判成已改动。
    baselineRef.current = ''
    const timer = setTimeout(() => {
      baselineRef.current = JSON.stringify({
        form: form.getFieldsValue(true),
        fmts,
        labels: rule?.field_labels || {},
        levelMode: initLevelMode,
        sample: rule?.sample || ''
      })
    }, 350)
    return () => clearTimeout(timer)
  }, [rule])

  useEffect(() => {
    if (curCategory === 'security' && !secTouched.current && !curSecOn) {
      form.setFieldsValue({ sec_enabled: true })
    }
  }, [curCategory])

  const compile = useMemo(() => compilePattern(curPattern, sample), [curPattern, sample])
  const groups = useMemo(() => namedGroups(curPattern), [curPattern])

  // 正则里的命名组变化时，保留用户已改过的映射，只把新增组补进来。
  useEffect(() => {
    if (!groups.length) return
    const current = Array.isArray(curFieldMap) ? curFieldMap : []
    const next = groups.map((g) => {
      const hit = current.find((r) => String(r?.raw || '').trim() === g)
      return { raw: g, target: hit?.target || '' }
    })
    current.forEach((r) => {
      const raw = String(r?.raw || '').trim()
      if (raw && !groups.includes(raw)) next.push(r)
    })
    if (JSON.stringify(next) !== JSON.stringify(current)) form.setFieldsValue({ field_map: next })
  }, [curPattern, curFieldMap])

  useEffect(() => () => {
    if (sampleTimer.current) clearTimeout(sampleTimer.current)
  }, [])

  const fieldMapObj = useMemo(() => Object.fromEntries(
    (curFieldMap || []).filter((r) => r?.raw).map((r) => [String(r.raw).trim(), String(r.target || r.raw).trim()])
  ), [curFieldMap])
  const example = useMemo(() => Object.fromEntries(
    Object.entries(compile.groups || {}).map(([k, v]) => [fieldMapObj[k] || k, v])
  ), [compile.groups, fieldMapObj])
  const fields = useMemo(() => Object.fromEntries(
    Object.entries(example).filter(([, v]) => v !== undefined && v !== '')
  ), [example])
  // 中文名同样要按 field_map 翻到归一后的字段名，供摘要/验证表单用。
  const targetLabels = useMemo(() => Object.fromEntries(
    (curFieldMap || []).filter((r) => r?.raw && r?.target && fieldLabels[r.raw])
      .map((r) => [String(r.target).trim(), fieldLabels[r.raw]])
  ), [curFieldMap, fieldLabels])

  // 等级条件单独摘出来编辑，其余的判定分支原样留在第三步。
  const levelRows = useMemo(
    () => (curDecide || []).filter((r) => r?.kind === 'level'), [curDecide])
  const levelFieldOpts = useMemo(() => {
    // 抽到的字段排在最前面：按字段值判等级时，99% 用的是这条规则真的抓出来的字段。
    const extracted = Object.keys(fields || {})
    const base = ['message', 'app', 'hostname', 'src_ip', 'dst_ip', 'user', 'action', 'status', 'proto', 'method', 'path']
    return [RAW_MATCH_FIELD, ...new Set([...extracted, ...base])].map((k) => ({
      value: k,
      label: k === RAW_MATCH_FIELD ? '原始日志整行 · 直接正则匹配' : `${fieldCn(k, targetLabels)} · ${k}`
    }))
  }, [fields, targetLabels])

  const setLevelRows = (next) => {
    const others = (curDecide || []).filter((r) => r?.kind !== 'level')
    form.setFieldsValue({ decide_rules: [...others, ...next] })
  }

  // 新加条件时默认挑这条日志真抓到的第一个字段，比默认 message 更容易命中。
  const firstLevelField = Object.keys(fields || {})[0] || 'message'

  // 切换识别方式时把不匹配的条件转过去，不静默丢掉用户写的内容。
  const switchLevelMode = (m) => {
    setLevelMode(m)
    if (m === 'auto') {
      form.setFieldsValue({ log_level: -1 })
      setLevelRows([])
      return
    }
    if (m === 'fixed') {
      if (!(form.getFieldValue('log_level') >= 0)) form.setFieldsValue({ log_level: 5 })
      setLevelRows([])
      return
    }
    if (m === 'field') {
      const next = levelRows.map((r) => {
        const c = (r.when || [])[0] || {}
        return c.field === RAW_MATCH_FIELD
          ? { ...r, when: [{ field: firstLevelField, op: c.op || 'contains', value: c.value || '' }] }
          : r
      })
      setLevelRows(next.length ? next : [{
        kind: 'level', when: [{ field: firstLevelField, op: 'contains', value: '' }],
        set_log_level: 5, set_event: '', set_category: ''
      }])
      return
    }
    const next = levelRows.map((r) => {
      const c = (r.when || [])[0] || {}
      return c.field === RAW_MATCH_FIELD ? r : { ...r, when: [{ field: RAW_MATCH_FIELD, op: 're', value: c.value || '' }] }
    })
    setLevelRows(next.length ? next : [{
      kind: 'level', when: [{ field: RAW_MATCH_FIELD, op: 're', value: '' }],
      set_log_level: 5, set_event: '', set_category: ''
    }])
  }

  // 验证区字段表单以实际抽出的值为初值，允许就地改成想确认的值。
  useEffect(() => setVerifyFields(fields), [fields])

  const setFieldMapRows = (rows) => {
    form.setFieldsValue({ field_map: rows })
  }

  const runTest = (patternOverride, mapOverride, silent = false, text = sample) => {
    const pat = patternOverride !== undefined ? patternOverride : curPattern
    const res = compilePattern(pat, text)
    if (!res.ok) {
      setTestResult({ err: res.err })
      if (!silent) message.error('正则无法编译：' + res.err)
      return
    }
    if (!res.hit) {
      setTestResult({ err: '这条样例没有被正则命中' })
      if (!silent) message.warning('这条样例没有被正则命中')
      return
    }
    const fm = mapOverride || fieldMapObj
    const mapped = {}
    Object.entries(res.groups || {}).forEach(([k, v]) => {
      if (v === undefined || v === '') return
      const target = fm[k] || suggestTarget(k)
      mapped[target] = v
    })
    setTestResult({ groups: res.groups || {}, mapped })
    if (!silent) message.success(`识别到 ${Object.keys(mapped).length} 个字段`)
  }

  // 样例一变就自动识别一次；手动改过正则后不再覆盖，除非重新点「重新识别」。
  const aiGenerate = async ({ silent = false, sampleText = sample } = {}) => {
    const text = String(sampleText || '').trim()
    if (!text) {
      if (!silent) message.warning('先粘贴一条设备实际发来的原始日志')
      return
    }
    if (sampleTimer.current) clearTimeout(sampleTimer.current)
    manualPattern.current = false
    const seq = ++autoSeq.current
    setAiBusy(true)
    try {
      const r = await api('/parsers/ai-generate', { method: 'POST', body: { message: text } })
      if (seq !== autoSeq.current) return
      const keep = new Map((curFieldMap || []).map((row) => [String(row?.raw || '').trim(), row?.target]))
      const rows = Object.keys(r.fields || {}).map((k) => ({ raw: k, target: keep.get(k) || suggestTarget(k) }))
      form.setFieldsValue({
        pattern: r.pattern,
        // 推断不出事件就留空：不再用 app 名联想 custom.xxx
        event: r.event || '',
        category: r.category || 'app',
        risk: r.risk ?? -1,
        log_level: r.risk >= 0 ? riskToLog(r.risk) : -1,
        sec_enabled: r.category === 'security' ? true : form.getFieldValue('sec_enabled'),
        field_map: rows
      })
      setFieldLabels(r.fields || {})
      if (r.time_format) setFieldFormats((f) => ({ ...f, ts: r.time_format }))
      const who = r.source === 'llm' ? 'AI' : '本地规则'
      setAiExplain(`${silent ? '已按样例自动识别' : who + '已重新识别'}：${r.explain || ''}`)
      const mapObj = Object.fromEntries(rows.map((row) => [row.raw, row.target]))
      // AI 的中文名是按「捕获组名」给的，摘要模板里用的是归一后的字段名，
      // 这里先按映射翻一遍，否则 docker 的 comm → app 之类会丢掉中文名。
      const targetLabels = Object.fromEntries(rows
        .filter((row) => r.fields?.[row.raw])
        .map((row) => [row.target, r.fields[row.raw]]))
      // 摘要默认带中文名；用户手改过摘要就不再覆盖。
      if (!summaryTouched.current) {
        const parsed = compilePattern(r.pattern, text)
        const extracted = {}
        Object.entries(parsed.groups || {}).forEach(([k, v]) => {
          if (v === undefined || v === '') return
          extracted[mapObj[k] || suggestTarget(k)] = v
        })
        form.setFieldsValue({ summary_override: buildDefaultSummary(extracted, targetLabels) })
      }
      runTest(r.pattern, mapObj, silent, text)
      if (!silent) message.success('已按样例重新识别，结果见下方')
    } catch (e) {
      if (silent) setAiExplain(`自动识别未成功：${e.message}；正则可以直接手动输入`)
      else message.error(e.message)
    } finally {
      if (seq === autoSeq.current) setAiBusy(false)
    }
  }

  useEffect(() => {
    const initial = String(rule?.sample || '').trim()
    if (!initial) return
    // 已有正则的库内条目不覆盖；新建（包括从日志详情带原文过来）直接自动识别。
    if (manualPattern.current) return
    if (!isNew && String(rule?.pattern || '').trim()) return
    const t = setTimeout(() => aiGenerate({ silent: true, sampleText: initial }), 120)
    return () => clearTimeout(t)
  }, [rule?.id, rule?.sample, rule?.pattern])

  const onSampleChange = (v) => {
    setSample(v)
    form.setFieldsValue({ sample: v })
    manualPattern.current = false
    if (sampleTimer.current) clearTimeout(sampleTimer.current)
    if (String(v).trim().length >= 8) {
      sampleTimer.current = setTimeout(() => aiGenerate({ silent: true, sampleText: v }), 500)
    }
  }

  const extractGroups = () => {
    if (!groups.length) return message.warning('正则里没有找到 (?P<字段名>...) 命名捕获组')
    const old = new Map((curFieldMap || []).filter((r) => r?.raw).map((r) => [r.raw, r.target]))
    setFieldMapRows(groups.map((g) => ({ raw: g, target: old.get(g) || suggestTarget(g) })))
    message.success(`已带出 ${groups.length} 个捕获组`)
  }

  const validateStep = async () => {
    // 日志类型/事件归类/等级/安全开关已经回到第三步「判定结果」，
    // 第一步只校验规则身份，不要因为还没走到第三步就拦住「下一步」。
    const names = step === 0 ? ['name'] : step === 1 ? ['pattern'] : step === 2 ? ['category'] : []
    if (!names.length) return true
    try { await form.validateFields(names); return true } catch { return false }
  }

  const next = async () => {
    if (!(await validateStep())) return
    setStep((s) => Math.min(4, s + 1))
  }

  const save = async () => {
    let v
    try { v = await form.validateFields() } catch { return }
    v.field_map = Object.fromEntries(
      (v.field_map || []).filter((r) => r?.raw && r?.target)
        .map((r) => [String(r.raw).trim(), String(r.target).trim()])
    )
    v.sample = String(sample || '').trim()
    const typed = String(v.pattern || '').trim()
    const def = String(rule?.pattern || '').trim()
    if (rule?.code_driven) {
      v.pattern_override = typed === def ? '' : typed
      v.restore_pattern = typed === def
      v.pattern = def
    } else {
      v.pattern_override = ''
      v.restore_pattern = false
    }
    v.host_ids = cleanScope(v.host_ids)
    v.source_ids = cleanScope(v.source_ids)
    v.summary_override = String(v.summary_override || '').trim()
    v.restore_summary = !v.summary_override
    v.field_formats = fieldFormats
    v.field_labels = fieldLabels
    // 等级条件里没填值的（除了「字段有值」）不落库，否则会变成一条永远不命中的规则。
    v.decide_rules = (v.decide_rules || []).filter((r) => {
      if (r?.kind === 'level') {
        const c = (r.when || [])[0] || {}
        const ok = c.op === 'has' || String(c.value || '').trim() !== ''
        return ok && r.set_log_level >= 0
      }
      return (r.when || []).length || r.set_event || r.set_category || r.set_log_level >= 0
    })
    await onOk(v)
  }

  // 当前是否在编辑中：表单值 / 时间格式 / 字段中文名 / 等级方式 / 样例任一变化都算未保存。
  const isDirty = () => {
    if (!baselineRef.current) return false
    const cur = JSON.stringify({
      form: form.getFieldsValue(true),
      fmts: fieldFormats,
      labels: fieldLabels,
      levelMode,
      sample
    })
    return cur !== baselineRef.current
  }
  const requestClose = () => {
    if (isDirty()) confirmUnsaved(modal, onClose)
    else onClose()
  }

  const tags = [
    ...(rule?.code_driven ? [{ label: '程序配套规则 · 可改写匹配', color: 'blue' }] : []),
    ...(rule?.pattern_override ? [{ label: '正则已改写', color: 'gold' }] : []),
    ...(rule?.edited ? [{ label: '已调整', color: 'cyan' }] : []),
    { label: isNew ? '新建' : '已入库', color: isNew ? 'orange' : 'green' }
  ]

  const footer = (
    <div className="ll-rw-foot">
      <div className="ll-rw-foot-tip">
        {step === 4
          ? '保存后立即进入解析引擎；改坏的可用「恢复默认」回到内置口径'
          : `第 ${step + 1} / 5 步 · ${STEPS[step].title}`}
      </div>
      <Space size={8}>
        <Button onClick={requestClose}>取消</Button>
        {step > 0 && <Button icon={<ArrowLeftOutlined />} onClick={() => setStep((s) => s - 1)}>上一步</Button>}
        {step < 4
          ? <Button type="primary" icon={<ArrowRightOutlined />} onClick={next}>下一步</Button>
          : <Button type="primary" loading={busy} icon={<CheckCircleFilled />} onClick={save}>保存并生效</Button>}
      </Space>
    </div>
  )

  return (
    <WorkbenchShell open mode="rule" title={title || (isNew ? '新建解析规则' : '编辑解析规则')}
      subtitle="一条规则 = 作用范围 → 匹配与抽取 → 判定结果 → 输出摘要 → 验证生效"
      tags={tags} step={step} setStep={setStep} onClose={requestClose} footer={footer}
      rail={<RuleRail values={{ event: curEvent, category: curCategory, log_level: curLog, level_mode: levelMode, level_rules: levelRows.length, name: curName, vendor: curVendor, device: curDevice, model: curModel }} fields={fields} compile={compile} />}>
      <Form form={form} layout="vertical" className="ll-form ll-rw-form">
        {/* 1 作用范围 */}
        <div className={step === 0 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <SectionHead index="1.1" title="规则身份" hint="先选设备类型：服务器/终端接着选系统与版本，数据库接着选数据库类型与版本" />
          <Row gutter={12}>
            <Col span={12}>
              <Form.Item name="name" label="规则名称" rules={[{ required: true, message: '请填写规则名称' }]}>
                <Input placeholder="华为 USG · 会话建立" maxLength={60} />
              </Form.Item>
            </Col>
            <Col span={12}>
              <Form.Item name="priority" label="优先级" tooltip="数字越小越先匹配；默认 200">
                <InputNumber min={1} max={9999} style={{ width: '100%' }} placeholder="200" />
              </Form.Item>
            </Col>
          </Row>
          <DeviceIdentityFields form={form} catalog={catalog} devices={devices} vendors={vendors} models={models} />
          {/* 设备身份只填「这条规则认哪种设备」：系统/数据库会带出厂商（Ubuntu→Canonical、
              人大金仓→人大金仓），网络/安全设备才需要手工填厂商与型号。 */}
          {/* 判定结论（日志类型/事件归类/等级/安全开关）回到第三步「判定结果」，
              第一步只管这条规则是什么、作用于哪些资产和日志源。 */}
          <SectionHead index="1.2" title="在哪台 / 哪类日志上生效" hint="默认全部生效；要限定就多选，留空 = 全部" />
          <Form.Item name="host_ids" label="生效资产" tooltip="默认全部资产；选一台或多台 = 只对这些资产生效">
            <Select mode="multiple" allowClear showSearch optionFilterProp="label"
              options={withAllOption((hosts || []).map((h) => ({ value: h.id, label: `${h.hostname || h.ip || h.id}${h.ip ? ` · ${h.ip}` : ''}` })), '全部资产（默认）')}
              onChange={(v) => {
                const picked = cleanScope(v)
                form.setFieldsValue({ host_ids: picked.length ? picked : [ALL_SCOPE] })
              }} />
          </Form.Item>
          <Form.Item name="source_ids" label="生效日志源" tooltip="默认全部日志源；可与生效资产叠加">
            <Select mode="multiple" allowClear showSearch optionFilterProp="label"
              options={withAllOption(sources.map((s) => ({ value: s.id, label: `${s.name}${s.match_ip ? ` · ${s.match_ip}` : ''}` })), '全部日志源（默认）')}
              onChange={(v) => {
                const picked = cleanScope(v)
                form.setFieldsValue({ source_ids: picked.length ? picked : [ALL_SCOPE] })
              }} />
          </Form.Item>
          <Form.Item name="enabled" label="启用" valuePropName="checked"><Switch /></Form.Item>
        </div>

        {/* 2 匹配与抽取 */}
        <div className={step === 1 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <Form.Item name="pattern" noStyle rules={[{ validator: (_, v) => {
            if (!v) return Promise.reject(new Error('正则不能为空'))
            try { toJsPattern(v); new RegExp(toJsPattern(v)); return Promise.resolve() }
            catch (e) { return Promise.reject(new Error('正则无法编译：' + e.message)) }
          } }]}>
            <Input type="hidden" />
          </Form.Item>
          <PatternEditor pattern={curPattern} sample={sample}
            onSampleChange={onSampleChange}
            onPatternChange={(v) => {
              if (sampleTimer.current) clearTimeout(sampleTimer.current)
              manualPattern.current = true
              form.setFieldsValue({ pattern: v })
            }}
            onGenerate={() => aiGenerate()} aiBusy={aiBusy} hint={patternHint}
            extra={rule?.code_driven && (
              <div className="ll-rw-default">
                <span>内置默认：<code>{rule.pattern}</code></span>
                <Button size="small" onClick={() => form.setFieldsValue({ pattern: rule.pattern || '' })}>恢复默认</Button>
              </div>
            )} />
          <Form.Item name="sample" hidden><Input /></Form.Item>
          {aiExplain && <Paragraph type="secondary" style={{ fontSize: 11.5 }}>{aiExplain}</Paragraph>}
          <div className="ll-rw-btnline" style={{ marginTop: 8 }}>
            <Button type="primary" icon={<ExperimentOutlined />} onClick={() => runTest()}>按正则识别字段</Button>
            <Text type="secondary" style={{ fontSize: 11.5 }}>按当前正则和样例试跑，把识别结果填到下面的映射表</Text>
          </div>
          {testResult && (
            <div className={`ll-rw-testbox ${testResult.err ? 'bad' : 'ok'}`}>
              {testResult.err
                ? <><CloseCircleFilled /> {testResult.err}</>
                : (
                  <>
                    <div><CheckCircleFilled /> 识别到 {Object.keys(testResult.mapped).length} 个字段</div>
                    <Space size={6} wrap style={{ marginTop: 6 }}>
                      {Object.entries(testResult.mapped).map(([k, v]) => <Tag key={k} color="blue" className="ll-mono">{fieldCn(k)}({k})={v}</Tag>)}
                    </Space>
                  </>
                )}
            </div>
          )}
          <div className="ll-rw-divider" />
          <Form.Item name="field_map" hidden><Input /></Form.Item>
          <FieldMapEditor values={curFieldMap || []} labels={fieldLabels} formats={fieldFormats}
            onChange={setFieldMapRows}
            onFormat={(field, fmt) => setFieldFormats((f) => {
              const next = { ...f }
              if (fmt) next[field] = fmt; else delete next[field]
              return next
            })}
            example={compile.groups || {}} />
          <Button type="link" size="small" onClick={extractGroups}>按捕获组重排映射</Button>
          <div className="ll-rw-divider" />
          <LevelRules mode={levelMode} onMode={switchLevelMode}
            level={curLog ?? -1} onLevel={(v) => form.setFieldsValue({ log_level: v })}
            rows={levelRows} onRows={setLevelRows}
            fieldOpts={levelFieldOpts} fields={fields} sample={sample} labels={targetLabels}
            firstField={firstLevelField} />
        </div>

        {/* 3 判定结果 */}
        <div className={step === 2 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <SectionHead index="3.1" title="固定结论" hint="正则命中后默认写这组值；下面可按字段或原文条件覆盖" />
          <Row gutter={12}>
            <Col span={10}>
              <Form.Item name="category" label="日志类型" rules={[{ required: true, message: '请选择日志类型' }]}>
                <Select options={CATEGORY_OPTS} placeholder="应用日志" />
              </Form.Item>
            </Col>
            <Col span={14}>
              <Form.Item name="event" label="事件归类" tooltip="推断不出来就留空，不用联想">
                <Input className="ll-mono" placeholder="如 fw.session（可留空）" maxLength={60} />
              </Form.Item>
            </Col>
          </Row>
          <Row gutter={12}>
            <Col span={11}>
              <Form.Item name="log_level" label="日志等级" tooltip="这里是不命中时的兜底档位；按字段值 / 原文正则判断等级在「匹配与抽取 → 日志等级」里配">
                <Select options={[{ value: -1, label: '自动推导' }, ...LOG_LEVEL_LABEL.map((n, i) => ({ value: i, label: `L${i} ${n}` }))]} />
              </Form.Item>
            </Col>
            <Col span={13}>
              <Form.Item name="sec_enabled" label="安全日志" valuePropName="checked">
                <Switch checkedChildren="开" unCheckedChildren="关" />
              </Form.Item>
            </Col>
          </Row>
          <div className="ll-rw-divider" />
          <Form.Item name="decide_rules" hidden><Input /></Form.Item>
          <DecideEditor value={(curDecide || []).filter((r) => r?.kind !== 'level')}
            onChange={(v) => form.setFieldsValue({
              // 等级条件在「匹配与抽取」里编辑，这里保存时原样带上，不能丢。
              decide_rules: [...v, ...(curDecide || []).filter((r) => r?.kind === 'level')]
            })} fields={fields} />
          <Form.Item name="note" label="说明"><Input placeholder="这条规则解决什么问题" maxLength={200} /></Form.Item>
        </div>

        {/* 4 输出摘要 */}
        <div className={step === 3 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <SummaryBuilder value={curSummary} labels={targetLabels} fields={fields}
            onChange={(v) => { summaryTouched.current = true; form.setFieldsValue({ summary_override: v }) }}
            onAuto={() => { summaryTouched.current = false; form.setFieldsValue({ summary_override: buildDefaultSummary(fields, targetLabels) }) }} />
          <Form.Item name="summary_override" hidden><Input /></Form.Item>
          <div className="ll-rw-note">摘要写进日志的 summary，事件中心、告警中心、通知内容都从这里取。</div>
        </div>

        {/* 5 验证生效 */}
        <div className={step === 4 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <SectionHead index="5.1" title="保存前验证" hint="命中、字段、摘要三件事都在这里看" />
          {compile.ok && compile.hit && (
            <div className="ll-rw-verify ok">
              <CheckCircleFilled /> 正则命中样例；已抽出 {Object.keys(fields).length} 个字段
            </div>
          )}
          {(!compile.ok || !compile.hit) && (
            <div className="ll-rw-verify bad">
              <CloseCircleFilled /> {compile.err || '这条样例没有被正则命中，保存后它可能不会触发'}
            </div>
          )}
          <div className="ll-rw-label" style={{ marginTop: 12 }}>原始日志</div>
          <div className="ll-rw-verify-raw"><Highlighted text={String(sample || '')} start={compile.index} length={compile.length} /></div>
          <div className="ll-rw-label" style={{ marginTop: 10 }}>解析日志结果</div>
          <div className="ll-rw-verify-result">
            <div className="ll-rw-verify-res-line">
              <span className="k">摘要</span>
              <span className="v">{curSummary ? (renderSummary(curSummary, verifyFields) || '（占位都没取到）') : '沿用系统默认摘要'}</span>
            </div>
            <div className="ll-rw-verify-res-meta">
              <Tag>事件归类 {curEvent || '（空）'}</Tag>
              <Tag>{CATEGORY_LABEL[curCategory] || '（空）'}</Tag>
              <Tag>{levelMode === 'field' || levelMode === 'regex'
                ? `等级按${levelMode === 'regex' ? '原文正则' : '字段值'}判 ${levelRows.length} 条`
                : (curLog >= 0 ? `L${curLog} ${LOG_LEVEL_LABEL[curLog] || ''}` : '等级自动推导')}</Tag>
              <Tag color={curSecOn ? 'red' : 'default'}>{curSecOn ? '安全日志' : '非安全日志'}</Tag>
            </div>
          </div>
          <div className="ll-rw-verify-fieldhead">
            <div className="ll-rw-label" style={{ margin: 0 }}>解析的字段 <span className="dim">（可直接在值里改，摘要会跟着变）</span></div>
            <Segmented size="small" value={fieldView} onChange={setFieldView}
              options={[{ label: '字段表单', value: 'parsed' }, { label: '原始抽取', value: 'raw' }]} />
          </div>
          {fieldView === 'parsed'
            ? (Object.keys(verifyFields).length
              ? <div className="ll-rw-verify-table">
                <div className="hd"><span>中文字段名</span><span>字段名</span><span>解析结果</span></div>
                {Object.entries(verifyFields).map(([k, v]) => (
                  <div className="row" key={k}>
                    <span className="cn">{fieldCn(k, targetLabels)}</span>
                    <code>{k}</code>
                    <Input size="small" className="ll-mono" value={String(v ?? '')}
                      onChange={(e) => setVerifyFields((f) => ({ ...f, [k]: e.target.value }))} />
                  </div>
                ))}
              </div>
              : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有解析出字段" />)
            : (Object.keys(fields).length
              ? <Space size={6} wrap>{Object.entries(fields).map(([k, v]) => <Tag key={k} color="blue" className="ll-mono">{k}={v}</Tag>)}</Space>
              : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有字段" />)}
          <div className="ll-rw-json">
            <div className="ll-rw-json-h"><CodeOutlined /> 标准规则包字段（保存时写入这些键）</div>
            <pre>{JSON.stringify({
              key: rule?.key || '（新建时生成）',
              name: curName,
              vendor: curVendor,
              device: curDevice,
              model: curModel,
              event: curEvent,
              category: curCategory,
              log_level: curLog,
              sec_enabled: curSecOn,
              host_ids: Form.useWatch('host_ids', form) || [],
              source_ids: Form.useWatch('source_ids', form) || [],
              pattern: curPattern,
              field_map: fieldMapObj,
              field_formats: fieldFormats,
              field_labels: fieldLabels,
              decide_rules: curDecide || [],
              summary: curSummary,
              sample
            }, null, 2)}</pre>
          </div>
        </div>
      </Form>
    </WorkbenchShell>
  )
}

/* ---------------- 日志详情里的「编辑解析」覆盖 ---------------- */

function goReToJs(p) { return toJsPattern(p) }

function buildOverridePreview(rawText, baseFields, extract, setFields, summary, plainText) {
  const fields = { ...(baseFields || {}) }
  const extracted = []
  const skipped = []
  let err = ''
  const pat = goReToJs(String(extract || '').trim())
  if (pat) {
    try {
      const re = new RegExp(pat)
      // 规则自带正则通常按正文（去掉 syslog 头）写，用户新写的可能按整行原文写：
      // 先试原文，不中再试正文，跟后端 applyOneClassify 的兜底口径一致。
      const candidates = [String(rawText || ''), String(plainText || '')]
        .filter((t, i, arr) => t && arr.indexOf(t) === i)
      let m = null
      for (const t of candidates) {
        m = re.exec(t)
        if (m) break
      }
      if (!m) err = (rawText || plainText) ? '这条原文没有匹配到抽取正则' : '这条日志没有原文，无法试抽'
      else if (!m.groups) err = '正则里没有命名捕获组，抽不到字段'
      else Object.entries(m.groups).forEach(([k, v]) => {
        if (v === undefined || v === null || String(v).trim() === '') return
        const cur = fields[k]
        if (cur === undefined || cur === null || String(cur).trim() === '') {
          fields[k] = v; extracted.push([k, v])
        } else skipped.push(k)
      })
    } catch (e) { err = '正则无法编译：' + e.message }
  }
  const touched = []
  ;(setFields || []).forEach((it) => {
    const k = String(it?.k || '').trim()
    if (!k) return
    const v = String(it?.v ?? '').trim()
    if (v === '') { delete fields[k]; touched.push([k, '（删除）']) }
    else { fields[k] = v; touched.push([k, v]) }
  })
  return { fields, extracted, skipped, touched, summary: renderSummary(summary, fields), err }
}

export function OverrideWorkbenchModal({ open, hostIp, eventKey, category, entry, rulePattern, onClose, onSaved }) {
  const [form] = Form.useForm()
  const [step, setStep] = useState(0)
  const [busy, setBusy] = useState(false)
  const [vals, setVals] = useState({})
  const [byField, setByField] = useState(false)
  const { message, modal } = AntApp.useApp()
  const baselineRef = useRef('')
  const isAdmin = getUser()?.role === 'admin' || getUser()?.role === 'operator'

  const rawText = entry?.raw || entry?.message || ''
  // 解析器的正则匹配的是去掉 syslog 头后的正文，样例展示仍用整行原文
  const plainText = entry?.message || ''
  const baseFields = entry?.fields || {}

  useEffect(() => {
    if (!open) return
    const init = {
      scope: hostIp ? 'host' : 'event',
      host_ip: hostIp || '',
      match_key: eventKey || '',
      set_category: undefined,
      set_event: '',
      set_risk: -1,
      // 带出这条日志命中规则当前生效的正则，作为编辑起点
      extract_pattern: rulePattern || '',
      set_fields: [],
      set_summary: '',
      note: ''
    }
    form.setFieldsValue(init)
    setVals(init)
    setByField(false)
    setStep(0)
    baselineRef.current = JSON.stringify({ form: form.getFieldsValue(true), byField: false })
  }, [open, hostIp, eventKey, category])

  const wExtract = Form.useWatch('extract_pattern', form)
  const wSetFields = Form.useWatch('set_fields', form)
  const wSummary = Form.useWatch('set_summary', form)
  const wScope = Form.useWatch('scope', form)
  const wCategory = Form.useWatch('set_category', form)
  const wEvent = Form.useWatch('set_event', form)
  const wRisk = Form.useWatch('set_risk', form)
  const wHostIp = Form.useWatch('host_ip', form)
  const wMatchKey = Form.useWatch('match_key', form)
  const wMatchField = Form.useWatch('match_field', form)
  const wMatchOp = Form.useWatch('match_op', form)
  const wMatchValue = Form.useWatch('match_value', form)

  const preview = useMemo(
    () => buildOverridePreview(rawText, baseFields, wExtract, wSetFields, wSummary, plainText),
    [rawText, baseFields, wExtract, wSetFields, wSummary, plainText]
  )
  // 规则自带正则按正文写，样例是整行原文：试算时先试原文，不中回退正文
  const patternMatchSample = useMemo(() => {
    if (!wExtract) return rawText
    const a = compilePattern(wExtract, rawText)
    if (a.ok && a.hit) return rawText
    if (plainText && plainText !== rawText) {
      const b = compilePattern(wExtract, plainText)
      if (b.ok && b.hit) return plainText
    }
    return rawText
  }, [wExtract, rawText, plainText])
  const groups = useMemo(() => namedGroups(wExtract), [wExtract])
  const patternCompiled = useMemo(() => compilePattern(wExtract, rawText), [wExtract, rawText])

  const validateStep = async () => {
    let names = []
    if (step === 0) names = wScope === 'host' ? ['scope', 'host_ip'] : ['scope', 'match_key']
    if (step === 1 && byField) names = ['match_field', 'match_value']
    if (!names.length) return true
    try { await form.validateFields(names); return true } catch { return false }
  }

  const next = async () => {
    if (!(await validateStep())) return
    setStep((s) => Math.min(4, s + 1))
  }

  const save = async () => {
    let v
    try { v = await form.validateFields() } catch { return }
    const setFields = {}
    ;(v.set_fields || []).forEach((it) => {
      const k = String(it?.k || '').trim()
      if (k) setFields[k] = String(it?.v ?? '').trim()
    })
    const changed = !!(v.set_category || String(v.set_event || '').trim()
      || (v.set_risk !== undefined && v.set_risk !== null && v.set_risk >= 0)
      || String(v.extract_pattern || '').trim() || String(v.set_summary || '').trim()
      || Object.keys(setFields).length)
    if (!changed) return message.warning('至少要改一项：补字段 / 类型 / 事件归类 / 等级 / 摘要')
    setBusy(true)
    try {
      await api('/asset-rule-adjusts', {
        method: 'POST',
        body: {
          kind: 'classify',
          host_ip: (v.host_ip || '').trim(),
          scope: v.scope,
          match_key: v.scope === 'host' ? '' : (v.match_key || '').trim(),
          match_op: byField ? (v.match_op || 'eq') : 'all',
          match_field: byField ? (v.match_field || '').trim() : '',
          match_value: byField ? (v.match_value || '').trim() : '',
          set_category: v.set_category || '',
          set_event: (v.set_event || '').trim(),
          set_risk: v.set_risk === undefined || v.set_risk === null || v.set_risk < 0 ? -1 : logToRisk(v.set_risk),
          extract_pattern: String(v.extract_pattern || '').trim(),
          set_fields: setFields,
          set_summary: String(v.set_summary || '').trim(),
          note: (v.note || '').trim(),
          enabled: true
        }
      })
      message.success('编辑已生效：历史与后续日志一起按新口径展示')
      onSaved()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const isDirty = () => {
    if (!baselineRef.current) return false
    return JSON.stringify({ form: form.getFieldsValue(true), byField }) !== baselineRef.current
  }
  const requestClose = () => {
    if (isDirty()) confirmUnsaved(modal, onClose)
    else onClose()
  }

  const scopeText = wScope === 'host'
    ? (wHostIp ? `${wHostIp} 上的全部日志` : '全部资产的日志')
    : `${wMatchKey || '（未填）'} 这类日志`

  const tags = [
    { label: '查询时覆盖', color: 'blue' },
    { label: '不动原文', color: 'default' },
    { label: '历史 + 后续一起生效', color: 'green' }
  ]

  const footer = (
    <div className="ll-rw-foot">
      <div className="ll-rw-foot-tip">
        {step === 4 ? `作用：${scopeText} → 保存后立即生效` : `第 ${step + 1} / 5 步 · ${STEPS[step].title}`}
      </div>
      <Space size={8}>
        <Button onClick={requestClose}>取消</Button>
        {step > 0 && <Button icon={<ArrowLeftOutlined />} onClick={() => setStep((s) => s - 1)}>上一步</Button>}
        {step < 4
          ? <Button type="primary" icon={<ArrowRightOutlined />} onClick={next}>下一步</Button>
          : <Button type="primary" loading={busy} disabled={!isAdmin} icon={<CheckCircleFilled />} onClick={save}>保存并生效</Button>}
      </Space>
    </div>
  )

  return (
    <WorkbenchShell open={open} mode="override" title="编辑解析 · 这条日志以后怎么被认出来"
      subtitle="作用范围 → 匹配与抽取 → 判定结果 → 输出摘要 → 验证生效"
      tags={tags} step={step} setStep={setStep} onClose={requestClose} footer={footer}
      rail={<OverrideRail values={vals} fields={preview.fields} preview={preview} />}>
      <Form form={form} layout="vertical" className="ll-form ll-rw-form" onValuesChange={(_, all) => setVals(all)}>
        <div className={step === 0 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <SectionHead index="1.1" title="作用范围" hint="先说清影响哪些日志，再谈怎么改" />
          <Form.Item name="scope" rules={[{ required: true }]}>
            <Segmented options={[
              { value: 'host', label: '这台资产' },
              { value: 'event', label: '这类日志' },
              { value: 'parser', label: '这条规则' }
            ]} />
          </Form.Item>
          {wScope === 'host' ? (
            <Form.Item name="host_ip" label="资产 IP" tooltip="留空 = 全部资产">
              <Input className="ll-mono" placeholder={hostIp || '留空 = 全部资产'} maxLength={64} />
            </Form.Item>
          ) : (
            <Form.Item name="match_key" label={wScope === 'parser' ? '规则 Key' : '事件归类'} rules={[{ required: true, message: '请填写事件名或规则 Key' }]}>
              <Input className="ll-mono" placeholder="如 ssh.login_failed" />
            </Form.Item>
          )}
          <SectionHead index="1.2" title="额外的触发条件（可选）" hint="默认范围内全部日志都生效；需要再筛一层才打开" />
          <div className="ll-rw-inline-switch">
            <Switch size="small" checked={byField} onChange={(v) => { setByField(v); if (!v) form.setFieldsValue({ match_field: '', match_value: '' }) }} />
            <Text style={{ fontSize: 12 }}>按原始字段取值再过滤一层</Text>
          </div>
          {byField && (
            <Space.Compact style={{ width: '100%' }}>
              <Form.Item name="match_field" noStyle rules={[{ required: true, message: '填写字段名' }]}>
                <Input className="ll-mono" placeholder="字段名，如 msg" style={{ width: 200 }} />
              </Form.Item>
              <Form.Item name="match_op" noStyle initialValue="contains">
                <Select style={{ width: 110 }} options={[
                  { value: 'eq', label: '等于' }, { value: 'contains', label: '包含' },
                  { value: 'prefix', label: '开头是' }, { value: 'regex', label: '正则' }
                ]} />
              </Form.Item>
              <Form.Item name="match_value" noStyle rules={[{ required: true, message: '填写匹配值' }]}>
                <Input className="ll-mono" placeholder="匹配值" style={{ flex: 1 }} />
              </Form.Item>
            </Space.Compact>
          )}
          <div className="ll-rw-note">优先级：这条规则 &gt; 这类日志 &gt; 整台资产。同一条命中多条时，窄的覆盖宽的。</div>
        </div>

        <div className={step === 1 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <PatternEditor pattern={wExtract} sample={rawText} onSampleChange={() => {}}
            matchSample={patternMatchSample}
            onPatternChange={(v) => form.setFieldsValue({ extract_pattern: v })}
            sampleReadOnly
            hint="这里只补日志本来没识别出来的空字段，不覆盖已有值" />
          <Form.Item name="extract_pattern" hidden><Input /></Form.Item>
          <div className="ll-rw-divider" />
          <SectionHead index="2.2" title="强制写字段" hint="要覆盖已有值、或删掉某个字段，在这里写" />
          <Form.List name="set_fields">
            {(fields, { add, remove }) => (
              <>
                {fields.map((f) => (
                  <div className="ll-rw-maprow" key={f.key}>
                    <Form.Item name={[f.name, 'k']} noStyle rules={[{ required: true, message: '字段名' }]}>
                      <Input className="ll-mono" size="small" placeholder="字段名，如 src_ip" />
                    </Form.Item>
                    <Form.Item name={[f.name, 'v']} noStyle>
                      <Input className="ll-mono" size="small" placeholder="值；留空 = 删掉该字段" />
                    </Form.Item>
                    <span />
                    <Button type="text" size="small" danger icon={<DeleteOutlined />} onClick={() => remove(f.name)} />
                  </div>
                ))}
                <Button type="dashed" size="small" icon={<PlusOutlined />} onClick={() => add({ k: '', v: '' })}>加一个字段</Button>
              </>
            )}
          </Form.List>
          {groups.length > 0 && (
            <div className="ll-rw-note">抽取正则里的命名组：{groups.map((g) => <code key={g}>{g}</code>)}</div>
          )}
        </div>

        <div className={step === 2 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <SectionHead index="3.1" title="改判定结果" hint="留空表示不改，沿用原日志的值" />
          <Form.Item name="set_category" label="日志类型">
            <Select allowClear options={CATEGORY_OPTS}
              placeholder={category ? `不改（当前：${CATEGORY_LABEL[category] || category}）` : '不改'} />
          </Form.Item>
          <Form.Item name="set_event" label="事件归类">
            <Input className="ll-mono" placeholder={eventKey ? `不改（当前：${eventKey}）` : '不改（留空）'} />
          </Form.Item>
          <Form.Item name="set_risk" label="日志等级">
            <Select options={[{ value: -1, label: '不改等级' }, ...LOG_LEVEL_LABEL.map((n, i) => ({ value: i, label: `L${i} ${n}` }))]} />
          </Form.Item>
          <Form.Item name="note" label="备注"><Input placeholder="为什么这么改" maxLength={200} /></Form.Item>
        </div>

        <div className={step === 3 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <SummaryBuilder value={wSummary} onChange={(v) => form.setFieldsValue({ set_summary: v })} fields={preview.fields}
            onAuto={() => form.setFieldsValue({ set_summary: buildDefaultSummary(preview.fields) })} />
          <Form.Item name="set_summary" hidden><Input /></Form.Item>
          <div className="ll-rw-note">摘要会写进 summary，事件详情与通知内容都从这里取。</div>
        </div>

        <div className={step === 4 ? 'll-rw-pane' : 'll-rw-pane hidden'}>
          <SectionHead index="5.1" title="保存前预览" hint="按当前输入在本地试算这条日志会变成什么" />
          {preview.err && <Alert type="warning" showIcon message={preview.err} style={{ marginBottom: 10 }} />}
          <div className="ll-rw-verify-grid">
            <div><span>类型</span><b>{wCategory ? (CATEGORY_LABEL[wCategory] || wCategory) : '不变'}</b></div>
            <div><span>事件归类</span><b className="ll-mono">{wEvent || '不变'}</b></div>
            <div><span>等级</span><b>{wRisk >= 0 ? `L${wRisk}` : '不变'}</b></div>
            <div><span>作用</span><b>{scopeText}</b></div>
          </div>
          <div className="ll-rw-label" style={{ marginTop: 10 }}>抽到 / 改写的字段</div>
          <Space size={6} wrap>
            {preview.extracted.map(([k, v]) => <Tag key={k} color="blue" className="ll-mono">{k}={v}</Tag>)}
            {preview.touched.map(([k, v]) => <Tag key={`x-${k}`} color="gold" className="ll-mono">{k}={v}</Tag>)}
            {!preview.extracted.length && !preview.touched.length && <Text type="secondary">没有字段变化</Text>}
          </Space>
          {preview.skipped.length > 0 && (
            <div className="ll-rw-note">已有值不覆盖：{preview.skipped.map((k) => <code key={k}>{k}</code>)}</div>
          )}
          <div className="ll-rw-summary-out">
            <span className="k">摘要</span>
            <span className="v">{wSummary ? (preview.summary || '（占位都没取到）') : '不改，保持原摘要'}</span>
          </div>
          <div className="ll-rw-json">
            <div className="ll-rw-json-h"><CodeOutlined /> 这条覆盖写了哪些键</div>
            <pre>{JSON.stringify({
              kind: 'classify', scope: wScope, host_ip: wHostIp, match_key: wMatchKey,
              match_op: byField ? (wMatchOp || 'contains') : 'all', match_field: wMatchField, match_value: wMatchValue,
              set_category: wCategory || '', set_event: wEvent || '', set_risk: wRisk,
              extract_pattern: wExtract || '', set_fields: wSetFields || [], set_summary: wSummary || ''
            }, null, 2)}</pre>
          </div>
        </div>
      </Form>
    </WorkbenchShell>
  )
}

export default RuleWorkbenchModal

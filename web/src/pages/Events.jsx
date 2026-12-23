import React, { useEffect, useRef, useState } from 'react'
import {
  Card, Table, Tag, Space, Button, Tabs, Select, Input, InputNumber,
  Popconfirm, App as AntApp, Typography, Empty, Badge, Tooltip, Switch,
  Segmented, Form, Modal
} from 'antd'
import {
  ReloadOutlined, PlusOutlined, DeleteOutlined, EditOutlined
} from '@ant-design/icons'
import {
  api, getUser, fmtTime, fmtAgo, copyText, severityLabel, SEVERITY_COLOR,
  CATEGORY_LABEL, eventLabel, riskToLog, logLevelLabel
} from '../api'
import RuleEditorModal from '../components/RuleEditorModal'
import NotifyCenter from '../components/NotifyCenter'
import HelpTip from '../components/HelpTip'
import { AlertList } from './Alerts'
import { useNavigate } from 'react-router-dom'

const { Text } = Typography

const KIND_LABEL = {
  log: '日志', host_online: '主机上线', host_offline: '主机离线',
  asset_found: '资产发现', agent_task: 'Agent 任务', ops: '运维指标'
}
const KIND_COLOR = {
  log: 'blue', host_online: 'green', host_offline: 'orange',
  asset_found: 'purple', agent_task: 'cyan', ops: 'geekblue'
}

// 运维信号（kind=ops）的中文名。内置订阅按 signal 区分，
// 用户在「订阅规则」里只调阈值，不直接改信号名。
const SIGNAL_LABEL = {
  cpu: 'CPU 使用率', mem: '内存使用率', disk: '磁盘分区使用率',
  monitor: '监控失效', iface_down: '网卡异常关闭', host_status: '主机状态异常'
}
// 只有这三类信号带阈值（百分比），其余是「发生即命中」。
const SIGNAL_PCT = { cpu: true, mem: true, disk: true }
const STATUS_LABEL = { new: '未读', read: '已读', acked: '已处置' }
const STATUS_COLOR = { new: 'red', read: 'default', acked: 'green' }
const SEV_OPTS = ['emergency', 'alert', 'critical', 'error', 'warning', 'notice', 'info', 'debug']
  .map((v) => ({ value: v, label: severityLabel(v) }))
const CAT_OPTS = ['security', 'system', 'app', 'network', 'database', 'metric', 'audit', 'unknown']
  .map((v) => ({ value: v, label: CATEGORY_LABEL[v] || v }))

// 事件级别：Event-Level 0-7（与日志等级同口径），历史数据没写级别时退回设备原始级别。
const SEV_TO_LEVEL = { emergency: 7, emerg: 7, alert: 6, critical: 5, crit: 5,
  error: 4, err: 4, warning: 3, warn: 3, notice: 2, info: 1, debug: 0 }
function EventLevel({ row }) {
  const raw = Number(row?.event_level)
  const explicit = Number.isFinite(raw) && raw >= 0 && raw <= 7
  const lv = explicit ? raw : (SEV_TO_LEVEL[String(row?.severity || '').toLowerCase()] ?? 1)
  return (
    <Tooltip title={explicit
      ? `Event-Level ${lv} ${logLevelLabel(lv)}；设备原始级别 ${severityLabel(row.severity)}`
      : `历史数据未记录 Event-Level，按原始级别「${severityLabel(row.severity)}」推导为 L${lv}`}>
      <Tag color={SEVERITY_COLOR[row.severity] || 'blue'} style={{ marginInlineEnd: 0 }}>
        Event-Level {lv}
      </Tag>
    </Tooltip>
  )
}


export default function Events() {
  const isAdmin = getUser()?.role === 'admin'
  const canEdit = isAdmin || getUser()?.role === 'operator'
  const [tab, setTab] = useState('stream')
  const { message } = AntApp.useApp()

  return (
    <Tabs
      className="ll-tabs" activeKey={tab} onChange={setTab}
      items={[
        { key: 'stream', label: '事件流', children: <EventStream canEdit={canEdit} message={message} /> },
        // 主机离线、系统日志、指标、端口等运维类告警归事件中心，与订阅事件同处呈现
        { key: 'ops', label: '运维告警', children: <AlertList status="all" category="ops" emptyText="没有运维告警" /> },
        { key: 'rules', label: '订阅规则', children: <Subscriptions canEdit={canEdit} message={message} /> },
        { key: 'notify', label: '通知外送', children: <NotifyCenter /> }
      ]}
    />
  )
}

// ---------------- 事件流 ----------------

function EventStream({ canEdit, message }) {
  // 表格内部滚动高度按视口取整到整行（事件中心顶部筛选区比日志页高，预留更多），
  // 让滚动条留在表格内、分页固定在下方常驻，不随整页跑到浏览器最外层。
  const EVT_ROW_H = 32
  const evtCardRef = useRef(null)
  // 按表格卡片实测位置算高度：表头约 38 + 分页约 34 + 底部统一 24px。
  // 与日志页、主机页、安全页、资产页保持一致的卡片下沿。
  const calcEvtBodyY = () => {
    const h = window.innerHeight || 900
    const top = evtCardRef.current?.getBoundingClientRect().top ?? 190
    return Math.max(240, Math.floor((h - top - 100) / EVT_ROW_H) * EVT_ROW_H)
  }
  const [evtBodyY, setEvtBodyY] = useState(240)
  useEffect(() => {
    const measure = () => setEvtBodyY(calcEvtBodyY())
    measure()
    window.addEventListener('resize', measure)
    return () => window.removeEventListener('resize', measure)
  }, [])

  const [rows, setRows] = useState([])
  const [counts, setCounts] = useState({ new: 0, read: 0, acked: 0 })
  const [status, setStatus] = useState('all')
  const [kind, setKind] = useState('all')
  const [kw, setKw] = useState('')
  const [loading, setLoading] = useState(false)
  const [selectedKeys, setSelectedKeys] = useState([])
  const navigate = useNavigate()

  const load = async (silent) => {
    if (!silent) setLoading(true)
    try {
      const d = await api('/events', {
        params: { status, kind: kind === 'all' ? '' : kind, hostname: kw, limit: 200 }
      })
      setRows(d.items || [])
      setCounts(d.counts || {})
    } catch (e) { message.error(e.message) } finally { setLoading(false) }
  }
  useEffect(() => {
    load()
    const t = setInterval(() => load(true), 15000)
    return () => clearInterval(t)
  }, [status, kind, kw])

  const act = async (id, action) => {
    try {
      await api(`/events/${id}/${action}`, { method: 'POST' })
      message.success(action === 'ack' ? '已处置' : '已标为已读')
      load(true)
    } catch (e) { message.error(e.message) }
  }
  const removeEvent = async (id) => {
    try {
      await api(`/events/${id}`, { method: 'DELETE' })
      message.success('已删除事件')
      load(true)
    } catch (e) { message.error(e.message) }
  }
  const readAll = async () => {
    try {
      const r = await api('/events/read-all', { method: 'POST' })
      message.success(`已标记 ${r.affected} 条为已读`)
      load(true)
    } catch (e) { message.error(e.message) }
  }
  // 勾选删除 / 清空全部
  const deleteSelected = async () => {
    try {
      const r = await api('/events/delete', { method: 'POST', body: { ids: selectedKeys.map(Number) } })
      message.success(`已删除 ${r.affected} 条事件`)
      setSelectedKeys([])
      load(true)
    } catch (e) { message.error(e.message) }
  }
  const deleteAll = async () => {
    try {
      const r = await api('/events/delete', { method: 'POST', body: { all: true } })
      message.success(`已清空 ${r.affected} 条事件`)
      setSelectedKeys([])
      load(true)
    } catch (e) { message.error(e.message) }
  }

  // 事件的正文：优先用后端单独返回的 summary；老数据没有该字段时，
  // 从「订阅名 · 摘要」的标题里剥掉前缀，避免「事件」列又变回一长串。
  const contentOf = (r) => {
    if (r.summary) return r.summary
    const d = r.detail || {}
    // 非日志类事件（上线/离线/资产发现）没有摘要，用动作或目标补一句
    const alt = d['摘要'] || d['消息'] || d['动作']
    if (alt) return String(alt)
    const t = r.title || ''
    const prefix = (r.sub_name || '') + ' · '
    return t.startsWith(prefix) ? t.slice(prefix.length) : t
  }

  // 事件号可点击复制，工单和群里引用都用它
  const copyCode = async (code) => {
    if (await copyText(code)) message.success(`已复制 ${code}`)
    else message.error('复制失败，请手动选择')
  }

  const columns = [
    {
      // 时间放第一列：值班同事先看「什么时候」，再看「发生了什么」
      title: '发生时间', dataIndex: 'created_at', width: 160,
      render: (v) => (
        <div className="ll-mono" style={{ fontSize: 12 }}>{fmtTime(v)}</div>
      )
    },
    {
      title: '事件名称', dataIndex: 'sub_name', width: 180,
      render: (v, r) => (
        <span style={{ display: 'block', fontWeight: 500, cursor: 'pointer', color: '#2563eb',
          overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={v || r.title || ''}
          onClick={() => navigate(`/events/${r.id}`)}>{v || r.title || '—'}</span>
      )
    },
    { title: '级别', dataIndex: 'event_level', width: 120, render: (_, r) => <EventLevel row={r} /> },
    { title: '资产', dataIndex: 'hostname', width: 200, ellipsis: true, render: (v) => <span style={{ fontSize: 12.5 }} title={v || ''}>{v || '—'}</span> },
    { title: '类型', dataIndex: 'kind', width: 100, render: (v) => <Tag color={KIND_COLOR[v] || 'default'}>{KIND_LABEL[v] || v}</Tag> },
    {
      title: '内容', dataIndex: 'summary',
      render: (_, r) => {
        const txt = contentOf(r) || '—'
        return <div title={txt} style={{ fontSize: 12.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{txt}</div>
      }
    },
    { title: '状态', dataIndex: 'status', width: 84,
      render: (v) => <Badge status={v === 'new' ? 'processing' : v === 'acked' ? 'success' : 'default'} text={<span style={{ fontSize: 12 }}>{STATUS_LABEL[v] || v}</span>} /> },
    { title: '事件号', dataIndex: 'event_id', width: 180, ellipsis: true,
      render: (v) => v ? <Tooltip title="点击复制事件号"><span className="ll-code-cell" style={{ cursor: 'copy', fontSize: 11.5 }} onClick={() => copyCode(v)}>{v}</span></Tooltip> : <Text type="secondary">-</Text> },
    {
      title: '操作', key: 'op', width: 150,
      render: (_, r) => (
        <Space size={2}>
          <Button type="link" size="small" onClick={() => navigate(`/events/${r.id}`)}>详情</Button>
          {r.status === 'new' && <Button type="link" size="small" disabled={!canEdit} onClick={() => act(r.id, 'read')}>已读</Button>}
          <Popconfirm title="删除这条事件记录？" onConfirm={() => removeEvent(r.id)}>
            <Button type="link" size="small" danger icon={<DeleteOutlined />} disabled={!canEdit} />
          </Popconfirm>
        </Space>
      )
    }
  ]

  return (
    <>
      <Card className="ll-card" size="small" style={{ marginBottom: 12 }}>
        <Space wrap size={10}>
          <Segmented
            value={status} onChange={setStatus}
            options={[
              { label: `未读 (${counts.new || 0})`, value: 'new' },
              { label: '已读', value: 'read' },
              { label: '已处置', value: 'acked' },
              { label: '全部', value: 'all' }
            ]}
          />
          <Select style={{ width: 140 }} value={kind} onChange={setKind}
            options={[{ value: 'all', label: '全部类型' },
              ...Object.entries(KIND_LABEL).map(([v, label]) => ({ value: v, label }))]} />
          <Input allowClear style={{ width: 200 }} placeholder="搜主机名" value={kw}
            onChange={(e) => setKw(e.target.value)} />
          <Button type="text" icon={<ReloadOutlined />} onClick={() => load()} loading={loading} />
          <Button disabled={!canEdit || !counts.new} onClick={readAll}>全部标为已读</Button>
          <Popconfirm title={`删除选中的 ${selectedKeys.length} 条事件？`} disabled={!selectedKeys.length}
            onConfirm={deleteSelected} okText="删除" cancelText="取消">
            <Button danger icon={<DeleteOutlined />} disabled={!canEdit || !selectedKeys.length}>
              删除选中{selectedKeys.length ? ` (${selectedKeys.length})` : ''}
            </Button>
          </Popconfirm>
          <Popconfirm title="清空全部事件？此操作不可恢复" onConfirm={deleteAll} okText="清空" cancelText="取消">
            <Button danger disabled={!canEdit}>清空事件</Button>
          </Popconfirm>
          <Text type="secondary" style={{ fontSize: 12 }}>
            订阅规则命中后，事件会实时出现在这里
          </Text>
        </Space>
      </Card>
      <Card ref={evtCardRef} className="ll-card" size="small" styles={{ body: { padding: 0 } }}>
        <Table
          className="ll-evt-table"
          style={{ '--ll-evt-body-y': `${evtBodyY}px` }}
          size="small" rowKey="id" columns={columns} dataSource={rows} loading={loading}
          rowSelection={{ selectedRowKeys: selectedKeys, onChange: setSelectedKeys }}
          tableLayout="fixed"
          scroll={{ x: 1370, y: evtBodyY }}
          pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (n) => `共 ${n} 条` }}
          locale={{ emptyText: <Empty description="没有匹配的事件；可在「订阅规则」调整内置订阅的条件" /> }}
        />
      </Card>

    </>
  )
}

// ---------------- 订阅规则 ----------------

function Subscriptions({ canEdit, message }) {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [edit, setEdit] = useState(null)
  const [opsEdit, setOpsEdit] = useState(null)
  const [busy, setBusy] = useState(false)
  const isAdmin = getUser()?.role === 'admin'
  // 社区版只允许自定义内置订阅，新增订阅是商业版能力（后端同样拦截）
  const noAdd = getUser()?.edition === 'community'

  const load = () => {
    setLoading(true)
    api('/event/subscriptions')
      .then((d) => setRows(d.items || []))
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
  }
  useEffect(() => { load() }, [])

  const save = async (body) => {
    setBusy(true)
    try {
      if (edit?.id) await api(`/event/subscriptions/${edit.id}`, { method: 'PUT', body })
      else await api('/event/subscriptions', { method: 'POST', body })
      message.success(edit?.id ? '已保存' : '订阅已创建')
      setEdit(null)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const toggle = async (r, on) => {
    try {
      await api(`/event/subscriptions/${r.id}`, {
        method: 'PUT', body: { ...r, enabled: on }
      })
      load()
    } catch (e) { message.error(e.message) }
  }

  const remove = async (r) => {
    try {
      await api(`/event/subscriptions/${r.id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  const columns = [
    {
      title: '订阅名称', dataIndex: 'name',
      render: (v, r) => (
        <div>
          <Space size={6}>
            <span style={{ fontWeight: 500 }}>{v}</span>
            {r.builtin && <Tag bordered={false} style={{ fontSize: 11, margin: 0 }}>内置</Tag>}
          </Space>
          <div style={{ color: '#94a3b8', fontSize: 11.5, marginTop: 2 }}>{conditionText(r)}</div>
        </div>
      )
    },
    {
      title: '触发类型', dataIndex: 'kind', width: 116,
      render: (v) => <Tag color={KIND_COLOR[v] || 'default'}>{KIND_LABEL[v] || v}</Tag>
    },
    {
      title: '级别', dataIndex: 'severity', width: 92,
      render: (v) => <Tag color={SEVERITY_COLOR[v] || 'default'} style={{ marginInlineEnd: 0 }}>{severityLabel(v)}</Tag>
    },
    {
      title: '命中', dataIndex: 'hits', width: 82,
      render: (v, r) => <span style={{ fontSize: 12 }}>{v || 0} 次{r.last_hit && <div style={{ color: '#94a3b8', fontSize: 11 }}>{fmtAgo(r.last_hit)}</div>}</span>
    },
    {
      title: '冷却', dataIndex: 'cooldown_s', width: 82,
      render: (v) => <span style={{ fontSize: 12, color: '#64748b' }}>{v}s</span>
    },
    {
      title: '推送', dataIndex: 'notify', width: 70,
      render: (v) => v ? <Tag color="blue">开</Tag> : <Text type="secondary" style={{ fontSize: 12 }}>关</Text>
    },
    {
      title: '启用', dataIndex: 'enabled', width: 70,
      render: (v, r) => <Switch size="small" checked={v} disabled={!canEdit} onChange={(c) => toggle(r, c)} />
    },
    {
      title: '操作', key: 'op', width: 120,
      render: (_, r) => (
        <Space size={2}>
          <Button type="link" size="small" icon={<EditOutlined />} disabled={!canEdit}
            onClick={() => (r.kind === 'ops' ? setOpsEdit({ ...r }) : setEdit({ ...r }))}>编辑</Button>
          <Popconfirm title={r.builtin ? '删除内置订阅？删除后不再产生这类事件，历史事件仍保留。' : '删除这条订阅？'}
            onConfirm={() => remove(r)}>
            <Button type="link" size="small" danger icon={<DeleteOutlined />} disabled={!canEdit} />
          </Popconfirm>
        </Space>
      )
    }
  ]

  return (
    <>
      <Card className="ll-card" size="small" style={{ marginBottom: 12 }}>
        <Space wrap size={10}>
          <Tooltip title={noAdd ? '社区版不支持新增订阅，可编辑下方内置订阅' : ''}>
            <span>
              <Button type="primary" icon={<PlusOutlined />} disabled={!canEdit || noAdd}
                onClick={() => setEdit({ kind: 'log', enabled: true, severity: 'info', cooldown_s: 300, conditions: {} })}>
                新建事件规则
              </Button>
            </span>
          </Tooltip>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {noAdd
              ? '社区版固定内置订阅：可调整条件、级别与推送；新增订阅请导入试用或商业授权'
              : '订阅"关心什么"：日志命中关键词/级别/事件等条件，或发生主机上下线、资产发现、Agent 任务时，自动记一条事件'}
          </Text>
          <HelpTip title="事件中心与安全中心的区别">
            安全中心面向安全事件（暴力破解、异常登录、提权等）并带处置闭环；事件中心由你主动订阅，记录任意你关心的日志或行为，并集中呈现主机离线、系统日志等运维告警。两者独立，互不干扰。
          </HelpTip>
        </Space>
      </Card>
      <Card className="ll-card" size="small" styles={{ body: { padding: 0 } }}>
        <Table size="small" rowKey="id" columns={columns} dataSource={rows} loading={loading}
          pagination={false}
          locale={{ emptyText: <Empty description="还没有订阅规则，点「新增订阅」创建一条" /> }} />
      </Card>

      <RuleEditorModal open={!!edit} mode="event" initial={edit}
        disabled={noAdd} onClose={() => setEdit(null)} onOk={save} busy={busy} />

      {/* 运维订阅（kind=ops）条件里是信号名与百分比阈值，走日志编辑器会被清空，
          所以单独给一个只改阈值/级别/冷却的小弹窗。 */}
      <OpsSubModal row={opsEdit} onClose={() => setOpsEdit(null)}
        onSaved={() => { setOpsEdit(null); load() }} />
    </>
  )
}

function OpsSubModal({ row, onClose, onSaved }) {
  const { message } = AntApp.useApp()
  const [form] = Form.useForm()
  const [busy, setBusy] = useState(false)
  const signal = asList(row?.conditions?.signal)[0]
  const withPct = !!SIGNAL_PCT[signal]

  useEffect(() => {
    if (!row) return
    form.setFieldsValue({
      name: row.name, threshold: row.conditions?.threshold ?? 90,
      severity: row.severity, cooldown_s: row.cooldown_s ?? 1800, notify: !!row.notify
    })
  }, [row, form])

  const save = async () => {
    const v = await form.validateFields()
    setBusy(true)
    try {
      const conditions = { ...(row.conditions || {}) }
      if (withPct) conditions.threshold = Number(v.threshold) || 0
      await api(`/event/subscriptions/${row.id}`, {
        method: 'PUT',
        body: { ...row, name: v.name, severity: v.severity, cooldown_s: Number(v.cooldown_s), notify: !!v.notify, conditions }
      })
      message.success('已保存')
      onSaved()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  return (
    <Modal title="编辑运维订阅" open={!!row} onCancel={onClose} onOk={save}
      confirmLoading={busy} okText="保存" destroyOnClose width={460}>
      <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
        <Form.Item label="监测项">
          <Input value={SIGNAL_LABEL[signal] || signal || '全部运维信号'} disabled />
        </Form.Item>
        <Form.Item name="name" label="订阅名称" rules={[{ required: true, message: '请输入名称' }]}>
          <Input />
        </Form.Item>
        {withPct && (
          <Form.Item name="threshold" label="触发阈值（%）"
            extra="达到或超过该使用率时记一条事件；同一主机在冷却时间内只记一次">
            <InputNumber min={1} max={100} step={1} style={{ width: 140 }} addonAfter="%" />
          </Form.Item>
        )}
        <Space size={16} wrap>
          <Form.Item name="severity" label="事件级别">
            <Select style={{ width: 150 }} options={SEV_OPTS} />
          </Form.Item>
          <Form.Item name="cooldown_s" label="冷却（秒）">
            <InputNumber min={60} max={86400} step={60} style={{ width: 150 }} />
          </Form.Item>
          <Form.Item name="notify" label="推送通知" valuePropName="checked">
            <Switch />
          </Form.Item>
        </Space>
      </Form>
    </Modal>
  )
}

function asList(v) {
  if (Array.isArray(v)) return v
  if (typeof v === 'string') return v ? [v] : []
  return []
}
function conditionText(r) {
  const c = r.conditions || {}
  const bits = []
  if (r.kind === 'ops') {
    const names = asList(c.signal).map((s) => SIGNAL_LABEL[s] || s)
    const label = names.length ? names.join('/') : '全部运维信号'
    if (SIGNAL_PCT[asList(c.signal)[0]] && c.threshold) bits.push(`${label} ≥ ${c.threshold}%`)
    else bits.push(label)
    if (c.hostname) bits.push('资产 ' + c.hostname)
    return bits.join(' · ')
  }
  if (asList(c.keyword).length) bits.push('关键词 ' + asList(c.keyword).join('/'))
  if (asList(c.severity).length) bits.push('级别 ' + asList(c.severity).join('/'))
  if (asList(c.category).length) bits.push('日志类型 ' + asList(c.category).map((x) => CATEGORY_LABEL[x] || x).join('/'))
  if (asList(c.event).length) bits.push('事件 ' + asList(c.event).map(eventLabel).join('/'))
  if (c.host_ip) bits.push('IP ' + c.host_ip)
  if (c.hostname) bits.push('资产 ' + c.hostname)
  if (c.src_ip) bits.push('源IP ' + c.src_ip)
  if (c.risk_min !== undefined || c.risk_max !== undefined) {
    const lo = riskToLog(c.risk_min ?? 0)
    const hi = riskToLog(c.risk_max ?? 7)
    bits.push(`等级 Log-Level ${lo} ${logLevelLabel(lo)} - Log-Level ${hi} ${logLevelLabel(hi)}`)
  }
  if (c.window_s) bits.push(`近 ${c.window_s}s`)
  if (c.source) bits.push('来源 ' + c.source)
  if (c.fields?.length) bits.push(...c.fields.map((f) => `字段 ${f.key} ${f.op || 'eq'} ${f.value ?? ''}`))
  if (c.field?.key) bits.push(`字段 ${c.field.key}=${c.field.value}`)
  if (c.ip_prefix) bits.push('网段 ' + c.ip_prefix)
  if (c.task_type) bits.push('任务 ' + c.task_type)
  return bits.length ? bits.join(' · ') : '全部'
}

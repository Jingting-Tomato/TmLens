import React, { useEffect, useState } from 'react'
import {
  Card, Table, Tag, Space, Button, Tabs,
  Switch, Popconfirm, App as AntApp, Typography, Empty, Badge, Tooltip
} from 'antd'
import { PlusOutlined, CheckOutlined, ReloadOutlined, DeleteOutlined, EditOutlined } from '@ant-design/icons'
import { api, fmtTime, fmtAgo, copyText, SEVERITY_COLOR, getUser, LOG_LEVEL_LABEL, severityLabel } from '../api'
import RuleEditorModal from '../components/RuleEditorModal'
import NotifyCenter from '../components/NotifyCenter'
import { useNavigate } from 'react-router-dom'

const { Text } = Typography

// 认领已按需求去掉：只保留「待处置 / 已处置」两态。历史 acked 数据归到「已处置」里看。
const STATUS_LABEL = { open: '待处置', acked: '已处置', resolved: '已处置' }
const KIND_LABEL = { log: '安全日志规则', metric: '旧指标规则', offline: '离线检测', new_port: '新增端口' }
// 安全中心只露出安全类规则：日志类且限定 category=security；运维类规则不在本页出现。
const isSecurityRule = (r) => {
  if (r.kind !== 'log') return false
  const c = r.target?.category
  if (Array.isArray(c)) return c.some((x) => String(x).toLowerCase() === 'security')
  return String(c || '').split(',').map((x) => x.trim().toLowerCase()).includes('security')
}

// 告警级别 Alert-level 0-7，历史数据退回设备原始级别文本。
const SEV_TO_LEVEL = { emergency: 7, emerg: 7, alert: 6, critical: 5, crit: 5,
  error: 4, err: 4, warning: 3, warn: 3, notice: 2, info: 1, debug: 0 }
function AlertLevel({ row }) {
  const raw = Number(row?.alert_level)
  const explicit = Number.isFinite(raw) && raw >= 0 && raw <= 7
  const lv = explicit ? raw : (SEV_TO_LEVEL[String(row?.severity || '').toLowerCase()] ?? 4)
  return <Tooltip title={explicit
    ? `Alert-level ${lv} ${LOG_LEVEL_LABEL[lv]}；原始级别 ${severityLabel(row.severity)}`
    : `历史数据未记录 Alert-level，按原始级别「${severityLabel(row.severity)}」推导为 L${lv}`}>
    <Tag color={SEVERITY_COLOR[row.severity] || 'orange'} style={{ marginInlineEnd: 0 }}>
      Alert-level {lv}
    </Tag>
  </Tooltip>
}

// 规则列表的级别列：优先显示规则上设置的 Alert-level（L0-L7 中文名），
// 没设置的旧规则才退回设备原始级别。之前这里直接打印 severity，才会出现 critical/notice 这种英文。
function RuleLevel({ row }) {
  const raw = Number(row?.alert_level)
  const explicit = Number.isFinite(raw) && raw >= 0 && raw <= 7
  const lv = explicit ? raw : (SEV_TO_LEVEL[String(row?.severity || '').toLowerCase()] ?? 3)
  return <Tooltip title={explicit
    ? `Alert-level ${lv} ${LOG_LEVEL_LABEL[lv]}`
    : `未设置 Alert-level，按设备原始级别「${severityLabel(row.severity)}」推导为 L${lv}`}>
    <Tag color={SEVERITY_COLOR[row.severity] || 'orange'} style={{ marginInlineEnd: 0 }}>
      L{lv} {LOG_LEVEL_LABEL[lv]}
    </Tag>
  </Tooltip>
}

export default function Alerts() {
  const [tab, setTab] = useState('open')
  const { message } = AntApp.useApp()
  const isAdmin = getUser()?.role === 'admin'

  return (
    <Tabs
      className="ll-tabs"
      activeKey={tab}
      onChange={setTab}
      items={[
          { key: 'open', label: '待处置', children: <AlertList status="open" /> },
          { key: 'resolved', label: '已处置', children: <AlertList status="resolved" /> },
          { key: 'all', label: '全部安全事件', children: <AlertList status="all" /> },
          { key: 'rules', label: '安全规则', children: <Rules isAdmin={isAdmin} message={message} /> },
          { key: 'notify', label: '通知外送', children: <NotifyCenter /> }
      ]}
    />
  )
}

// 复用同一份告警列表：安全中心传 category=security（默认），事件中心传 ops 展示运维类告警。
export function AlertList({ status, category = 'security', emptyText = '没有安全事件' }) {
  const [rows, setRows] = useState([])
  const [counts, setCounts] = useState({})
  const [loading, setLoading] = useState(true)
  const [selectedKeys, setSelectedKeys] = useState([])
  const { message } = AntApp.useApp()
  const canEdit = getUser()?.role === 'admin' || getUser()?.role === 'operator'

  const load = async (silent) => {
    if (!silent) setLoading(true)
    try {
      // 安全中心只看安全类告警（暴力破解/异常登录/提权）；离线、系统日志、指标、端口归事件中心
      const data = await api('/alerts', { params: { status, category, limit: 200 } })
      setRows(data.items || [])
      setCounts(data.counts || {})
    } catch (e) { message.error(e.message) } finally { setLoading(false) }
  }
  useEffect(() => {
    load()
    const t = setInterval(() => load(true), 20000)
    return () => clearInterval(t)
  }, [status])

  // 告警号可点击复制，方便在工单里引用
  const copyCode = async (code) => {
    if (await copyText(code)) message.success(`已复制 ${code}`)
    else message.error('复制失败，请手动选择')
  }


  const act = async (id, action) => {
    try {
      await api(`/alerts/${id}/${action}`, { method: 'POST' })
      message.success('已处置')
      load()
    } catch (e) { message.error(e.message) }
  }
  // 单条 / 勾选 / 清空删除
  const removeAlert = async (id) => {
    try {
      await api(`/alerts/${id}`, { method: 'DELETE' })
      message.success('已删除告警')
      load()
    } catch (e) { message.error(e.message) }
  }
  const deleteSelected = async () => {
    try {
      const r = await api('/alerts/delete', { method: 'POST', body: { ids: selectedKeys.map(Number) } })
      message.success(`已删除 ${r.affected} 条告警`)
      setSelectedKeys([])
      load()
    } catch (e) { message.error(e.message) }
  }
  const deleteAll = async () => {
    try {
      const r = await api('/alerts/delete', { method: 'POST', body: { all: true, category } })
      message.success(`已清空 ${r.affected} 条告警`)
      setSelectedKeys([])
      load()
    } catch (e) { message.error(e.message) }
  }

  const navigate = useNavigate()
  return (
    <Card className="ll-card" size="small" styles={{ body: { padding: '12px 14px' } }}>
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Space wrap>
        <Badge color="red" text={`待处置 ${counts.open || 0}`} />
        <Badge color="green" text={`已处置 ${(counts.resolved || 0) + (counts.acked || 0)}`} />
        <Button size="small" icon={<ReloadOutlined />} onClick={() => load()}>刷新</Button>
        <Popconfirm title={`删除选中的 ${selectedKeys.length} 条告警？`} disabled={!selectedKeys.length}
          onConfirm={deleteSelected} okText="删除" cancelText="取消">
          <Button size="small" danger icon={<DeleteOutlined />} disabled={!canEdit || !selectedKeys.length}>
            删除选中{selectedKeys.length ? ` (${selectedKeys.length})` : ''}
          </Button>
        </Popconfirm>
        <Popconfirm title="清空全部安全告警？此操作不可恢复" onConfirm={deleteAll} okText="清空" cancelText="取消">
          <Button size="small" danger disabled={!canEdit}>清空告警</Button>
        </Popconfirm>
      </Space>
      <Table
        size="small" rowKey="id" loading={loading} dataSource={rows}
        rowSelection={{ selectedRowKeys: selectedKeys, onChange: setSelectedKeys }}
        pagination={{ pageSize: 20, hideOnSinglePage: true }}
        locale={{ emptyText: <Empty description={emptyText} /> }}
        columns={[
          { title: '时间', dataIndex: 'last_seen', width: 160,
            sorter: (a, b) => new Date(a.last_seen) - new Date(b.last_seen), defaultSortOrder: 'descend',
            render: (v) => <div><div className="ll-mono" style={{ fontSize: 12 }}>{fmtTime(v)}</div>
              <div style={{ fontSize: 11, color: '#94a3b8' }}>{fmtAgo(v)}</div></div> },
          { title: '告警名称', dataIndex: 'title',
            render: (v, r) => <div><div style={{ fontWeight: 500, cursor: 'pointer', color: '#2563eb' }}
              onClick={() => navigate(`/alerts/${r.id}`)}>{v}</div>
              <div style={{ color: '#94a3b8', fontSize: 12 }}>{r.rule_name} · {KIND_LABEL[r.kind] || r.kind} · 命中 {r.hit_count} 次</div></div> },
          { title: '级别', dataIndex: 'alert_level', width: 130, render: (_, r) => <AlertLevel row={r} /> },
          { title: '资产', dataIndex: 'hostname', width: 170, ellipsis: true, render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v || '-'}</span> },
          { title: '首次', dataIndex: 'first_seen', width: 150, render: (v) => <span style={{ fontSize: 12 }}>{fmtTime(v)}</span> },
          { title: '状态', dataIndex: 'status', width: 90, render: (v) => <Tag color={v === 'open' ? 'red' : 'green'}>{STATUS_LABEL[v] || v}</Tag> },
          { title: '告警号', dataIndex: 'alert_id', width: 180, ellipsis: true,
            render: (v) => v ? <Tooltip title="点击复制告警号"><span className="ll-code-cell" style={{ cursor: 'copy' }} onClick={() => copyCode(v)}>{v}</span></Tooltip> : <Text type="secondary">-</Text> },
          { title: '操作', width: 150, align: 'right', render: (_, r) => (
            <Space size={4}>
              <Button size="small" onClick={() => navigate(`/alerts/${r.id}`)}>详情</Button>
              {r.status === 'open' && <Button size="small" type="primary" ghost icon={<CheckOutlined />} onClick={() => act(r.id, 'resolve')}>处置</Button>}
              <Popconfirm title="删除这条告警？" onConfirm={() => removeAlert(r.id)} okText="删除" cancelText="取消">
                <Button size="small" danger icon={<DeleteOutlined />} disabled={!canEdit} />
              </Popconfirm>
            </Space>
          ) }
        ]}
      />
    </Space>
    </Card>
  )
}

function Rules({ isAdmin, message }) {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [editing, setEditing] = useState(null)
  const [busy, setBusy] = useState(false)
  // 社区版规则集固定：内置规则可自定义阈值/冷却，但不能新增；后端同样会拦
  const noAdd = getUser()?.edition === 'community'

  const load = async () => {
    setLoading(true)
    try {
      const d = await api('/rules')
      // 安全中心只看安全类规则；主机离线 / 系统日志 / 指标 / 端口规则归事件中心维护
      setRows((d.items || []).filter(isSecurityRule))
    } catch (e) { message.error(e.message) } finally { setLoading(false) }
  }
  useEffect(() => { load() }, [])

  const save = async (body) => {
    setBusy(true)
    try {
      if (editing?.id) await api(`/rules/${editing.id}`, { method: 'PUT', body })
      else await api('/rules', { method: 'POST', body })
      message.success('已保存')
      setEditing(null)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const toggle = async (r, enabled) => {
    try {
      await api(`/rules/${r.id}`, { method: 'PUT', body: { ...r, enabled } })
      load()
    } catch (e) { message.error(e.message) }
  }

  const remove = async (id) => {
    try {
      await api(`/rules/${id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  return (
    <Card className="ll-card" size="small" styles={{ body: { padding: '12px 14px' } }}>
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Space wrap>
        <Tooltip title={noAdd ? '社区版不支持新增安全规则，可编辑下方内置规则' : ''}>
          <span>
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setEditing({ kind: 'log', severity: 'warning', target: { category: ['security'] } })}
              disabled={!isAdmin || noAdd}>新建安全规则</Button>
          </span>
        </Tooltip>
        <Button icon={<ReloadOutlined />} onClick={load}>刷新</Button>
        <Text type="secondary" style={{ fontSize: 12 }}>
          {noAdd
            ? '社区版固定安全规则集：可调整内置规则的阈值、级别与冷却；新增安全订阅请导入试用或商业授权。'
            : '安全规则按事件/关键词/字段在滑动窗口内计数触发；主机离线、系统日志、指标与端口类事件在「事件中心」维护。'}
        </Text>
      </Space>
      <Table
        size="small" rowKey="id" loading={loading} dataSource={rows} pagination={false}
        columns={[
          {
            title: '规则', dataIndex: 'name',
            render: (v, r) => (
              <div>
                <Space size={6}>
                  <span style={{ fontWeight: 500 }}>{v}</span>
                  {r.builtin && <Tag bordered={false} style={{ fontSize: 11 }}>内置</Tag>}
                </Space>
                <div className="ll-mono" style={{ color: '#94a3b8', fontSize: 11, marginTop: 2 }}>
                  {conditionBrief(r)}
                </div>
              </div>
            )
          },
          { title: '类型', dataIndex: 'kind', width: 100, render: (v) => <Tag bordered={false}>{KIND_LABEL[v] || v}</Tag> },
          { title: '级别', dataIndex: 'alert_level', width: 130, render: (_, r) => <RuleLevel row={r} /> },
          {
            title: '触发条件', width: 190,
            render: (_, r) => (
              <span style={{ fontSize: 12, color: '#475569' }}>
                {r.kind === 'log' && `${r.window_s}s 内 ≥ ${r.threshold} 次`}
                {r.kind === 'metric' && `持续 ${r.window_s}s 超阈值`}
                {r.kind === 'offline' && `心跳超时 ${r.threshold}s`}
                {r.kind === 'new_port' && '每次扫描比对'}
              </span>
            )
          },
          {
            title: '合并窗口', width: 96,
            render: (_, r) => <span style={{ fontSize: 12, color: '#64748b' }}>{r.target?.merge_window_s ?? 1800}s</span>
          },
          { title: '冷却', dataIndex: 'cooldown_s', width: 90, render: (v) => <span style={{ fontSize: 12 }}>{v}s</span> },
          {
            title: '启用', dataIndex: 'enabled', width: 74,
            render: (v, r) => <Switch size="small" checked={v} disabled={!isAdmin} onChange={(c) => toggle(r, c)} />
          },
          {
            title: '操作', width: 100, align: 'right',
            render: (_, r) => (
              <Space size={2}>
                <Button size="small" type="text" icon={<EditOutlined />} disabled={!isAdmin} onClick={() => setEditing(r)} />
                <Popconfirm title={r.builtin ? '删除内置规则？删除后不再产生该告警，可重新导入规则包恢复。' : '确定删除该规则？'}
                  onConfirm={() => remove(r.id)}>
                  <Button size="small" type="text" danger icon={<DeleteOutlined />} disabled={!isAdmin} />
                </Popconfirm>
              </Space>
            )
          }
        ]}
      />
      <RuleEditorModal open={!!editing} mode="alert" initial={editing}
        disabled={noAdd} onClose={() => setEditing(null)} onOk={save} busy={busy} />
    </Space>
    </Card>
  )
}

function list(v) {
  if (Array.isArray(v)) return v
  if (typeof v === 'string') return v ? [v] : []
  return []
}
function conditionBrief(r) {
  const t = r.target || {}
  const bits = []
  if (list(t.event).length) bits.push('事件 ' + list(t.event).join('/'))
  if (list(t.category).length) bits.push('分类 ' + list(t.category).join('/'))
  if (list(t.keyword).length) bits.push('关键词 ' + list(t.keyword).join('/'))
  if (t.src_ip) bits.push('源IP ' + t.src_ip)
  if (t.fields?.length) bits.push(...t.fields.map((f) => `${f.key} ${f.op || 'eq'} ${f.value ?? ''}`))
  if (t.extract?.length) bits.push(`正则 ${t.extract.length} 条`)
  if (t.metric) bits.push(`${t.metric} ${t.op || 'gte'} ${t.value}`)
  if (t.advice) bits.push('含处置建议')
  return bits.length ? bits.join(' · ') : '全部日志'
}

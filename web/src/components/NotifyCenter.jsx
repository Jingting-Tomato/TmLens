import React, { useEffect, useState } from 'react'
import {
  Card, Table, Tag, Space, Button, Modal, Form, Input, InputNumber,
  Select, Switch, Popconfirm, App as AntApp, Typography, Empty
} from 'antd'
import {
  PlusOutlined, EditOutlined, DeleteOutlined, ReloadOutlined
} from '@ant-design/icons'
import { api, getUser, LOG_LEVEL_LABEL } from '../api'
import LogConditionEditor from './LogConditionEditor'
import { CH } from './NotifyChannels'
import HelpTip from './HelpTip'

const { Text } = Typography

// 通知外送策略：从事件/告警里按级别 + 字段条件挑一批，按「协议 → 该协议下已配好的服务器」送去。
// 服务器（邮件 / 短信 / 机器人 / Webhook）在「平台管理 → 外发配置」里统一维护。
export default function NotifyCenter() {
  const { message } = AntApp.useApp()
  const canEdit = ['admin', 'operator'].includes(getUser()?.role)
  return <Policies canEdit={canEdit} message={message} />
}

function Policies({ canEdit, message }) {
  const [rows, setRows] = useState([])
  const [channels, setChannels] = useState([])
  const [edit, setEdit] = useState(null)
  const [busy, setBusy] = useState(false)
  const [loading, setLoading] = useState(false)

  const load = async () => {
    setLoading(true)
    try {
      const [p, c] = await Promise.all([api('/notify/policies'), api('/notify/channels')])
      setRows(p.items || [])
      setChannels(c.items || [])
    } catch (e) { message.error(e.message) } finally { setLoading(false) }
  }
  useEffect(() => { load() }, [])

  const save = async (v) => {
    const body = {
      name: v.name, source: v.source || 'both', enabled: v.enabled !== false,
      min_level: Number(v.min_level ?? 0),
      conditions: v.cond || {}, channel_ids: (v.channel_ids || []).map(Number),
      template: v.template || '', templates: v.templates || {}, cooldown_s: Number(v.cooldown_s || 300)
    }
    setBusy(true)
    try {
      if (edit?.id) await api(`/notify/policies/${edit.id}`, { method: 'PUT', body })
      else await api('/notify/policies', { method: 'POST', body })
      message.success('已保存，外送立即生效')
      setEdit(null); load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const toggle = async (r, on) => {
    try { await api(`/notify/policies/${r.id}`, { method: 'PUT', body: { ...r, enabled: on } }); load() }
    catch (e) { message.error(e.message) }
  }

  const columns = [
    { title: '策略名称', dataIndex: 'name', render: (v, r) => (
      <div><span style={{ fontWeight: 500 }}>{v}</span>
        <div style={{ fontSize: 11.5, color: '#94a3b8', marginTop: 2 }}>{condText(r.conditions)}</div></div>
    ) },
    { title: '作用范围', dataIndex: 'source', width: 100, render: (v) => (
      <Tag color={v === 'event' ? 'blue' : v === 'alert' ? 'orange' : 'geekblue'}>
        {{ event: '事件中心', alert: '安全中心', both: '两者' }[v] || v}</Tag>
    ) },
    { title: '最低级别', dataIndex: 'min_level', width: 130, render: (v) => v < 0 ? <Text type="secondary">不限</Text> : (
      <Tag>L{v} {LOG_LEVEL_LABEL[v] || ''}</Tag>) },
    { title: '外发服务器', dataIndex: 'channel_ids', width: 240, render: (ids) => (
      <Space size={4} wrap>{(ids || []).map((cid) => {
        const c = channels.find((x) => x.id === cid)
        return <Tag key={cid} color={CH[c?.type]?.color || 'default'}>{c?.name || `#${cid}`}</Tag>
      })}</Space>
    ) },
    { title: '消息模板', dataIndex: 'templates', width: 130, render: (v, r) => {
      const keys = Object.keys(v || {})
      return keys.length ? <Space size={2} wrap>{keys.map((k) =>
        <Tag key={k} color="blue">{CH[k]?.label || k}</Tag>)}</Space>
        : (r.template ? <Tag>旧版通用</Tag> : <Text type="secondary">协议默认</Text>)
    } },
    { title: '冷却', dataIndex: 'cooldown_s', width: 80, render: (v) => `${v}s` },
    { title: '启用', dataIndex: 'enabled', width: 70, render: (v, r) => <Switch size="small" checked={v} disabled={!canEdit} onChange={(c) => toggle(r, c)} /> },
    { title: '操作', key: 'op', width: 120, render: (_, r) => (
      <Space size={2}>
        <Button type="link" size="small" disabled={!canEdit} icon={<EditOutlined />} onClick={() => setEdit({ ...r })}>编辑</Button>
        <Popconfirm title="删除这条策略？" onConfirm={async () => { await api(`/notify/policies/${r.id}`, { method: 'DELETE' }); load() }}>
          <Button type="link" size="small" danger disabled={!canEdit} icon={<DeleteOutlined />} />
        </Popconfirm>
      </Space>
    ) }
  ]

  return (
    <>
      <div className="ll-inline-tip" style={{ marginBottom: 12 }}>
        策略按「级别 + 日志 JSON 字段条件」挑事件/告警，选好协议后送到该协议下已配置的外发服务器
        <HelpTip title="外送策略说明">
          条件是事件/告警命中时的 JSON 字段（src_ip、user、event 等），和订阅规则、告警规则同一套写法。
          服务器与按协议的默认模板在「平台管理 → 外发配置」里配置；策略里可以给当前协议单独写模板，留空就用协议默认模板。每条策略对每个事件/告警只送一次，冷却时间内不重复。
        </HelpTip>
      </div>
      <Card className="ll-card" size="small" style={{ marginBottom: 12 }}>
        <Space>
          <Button type="primary" icon={<PlusOutlined />} disabled={!canEdit || !channels.length}
            onClick={() => setEdit({ source: 'both', enabled: true, min_level: 0, cooldown_s: 300, cond: {}, channel_ids: [], templates: {} })}>
            新增策略
          </Button>
          {!channels.length && <Text type="secondary" style={{ fontSize: 12 }}>
            先在「平台管理 → 外发配置」里添加一台服务器
          </Text>}
          <Button type="text" icon={<ReloadOutlined />} onClick={load} />
        </Space>
      </Card>
      <Card className="ll-card" size="small" styles={{ body: { padding: 0 } }}>
        <Table size="small" rowKey="id" columns={columns} dataSource={rows} loading={loading} pagination={false}
          locale={{ emptyText: <Empty description="还没有外送策略" /> }} />
      </Card>
      <PolicyModal state={edit} channels={channels} busy={busy} onClose={() => setEdit(null)} onOk={save} />
    </>
  )
}

function condText(c) {
  c = c || {}
  const bits = []
  if (c.event?.length) bits.push('事件 ' + c.event.join('/'))
  if (c.category?.length) bits.push('日志类型 ' + c.category.join('/'))
  if (c.keyword?.length) bits.push('关键词 ' + c.keyword.join('/'))
  if (c.host_ip) bits.push('资产IP ' + c.host_ip)
  if (c.src_ip) bits.push('源IP ' + c.src_ip)
  if (c.fields?.length) bits.push(...c.fields.map((f) => `字段 ${f.key} ${f.op || 'eq'} ${f.value ?? ''}`))
  return bits.length ? bits.join(' · ') : '不限字段（只按级别筛）'
}

function PolicyModal({ state, channels, busy, onClose, onOk }) {
  const [form] = Form.useForm()
  const [protocol, setProtocol] = useState('email')
  const [templates, setTemplates] = useState({})
  const [tplText, setTplText] = useState('')

  useEffect(() => {
    if (!state) return
    const c = state.conditions || {}
    const ids = state.channel_ids || []
    // 编辑时从已选服务器推断协议；保留原有选择（含跨协议的历史策略）。
    const first = channels.find((x) => ids.includes(x.id))
    const initialProtocol = first?.type || 'email'
    const tpls = { ...(state.templates || {}) }
    setTemplates(tpls)
    setTplText(tpls[initialProtocol] ?? state.template ?? '')
    setProtocol(initialProtocol)
    form.setFieldsValue({
      name: state.name || '', source: state.source || 'both', enabled: state.enabled !== false,
      min_level: state.min_level ?? 0, cooldown_s: state.cooldown_s ?? 300,
      channel_ids: ids, protocol: initialProtocol,
      cond: { event: c.event || [], category: c.category || [], keyword: c.keyword || [],
        host_ip: c.host_ip || '', src_ip: c.src_ip || '', fields: c.fields || [] }
    })
  }, [state])

  // 按协议过滤出已配置好的服务器
  const servers = channels.filter((c) => c.type === protocol)

  // 切协议时把刚写的模板存回对应协议，再切到新协议的内容；留空表示用协议默认模板。
  const changeProtocol = (v) => {
    const next = { ...templates }
    if (tplText.trim()) next[protocol] = tplText
    else delete next[protocol]
    setTemplates(next)
    setTplText(next[v] || '')
    setProtocol(v)
    form.setFieldsValue({ channel_ids: [] })
  }

  const submit = async () => {
    const vals = await form.validateFields()
    const next = { ...templates }
    if (tplText.trim()) next[protocol] = tplText
    else delete next[protocol]
    // 旧版通用模板原样保留，作为没有单独配置的协议的兜底。
    onOk({ ...vals, templates: next, template: state?.template || '' })
  }

  return (
    <Modal open={!!state} title={state?.id ? `编辑策略 · ${state.name}` : '新增外送策略'}
      width={720} onCancel={onClose} destroyOnClose
      onOk={submit} okButtonProps={{ loading: busy }}>
      <Form form={form} layout="vertical" requiredMark="optional">
        <div className="ll-form-sect">基本信息</div>
        <Form.Item name="name" label="策略名称" rules={[{ required: true, message: '给策略起个名字' }]}>
          <Input placeholder="例如：高级别事件通知值班群" maxLength={64} />
        </Form.Item>
        <div style={{ display: 'flex', gap: 12 }}>
          <Form.Item name="source" label="作用范围" style={{ flex: 1 }}>
            <Select options={[
              { value: 'event', label: '仅事件中心' }, { value: 'alert', label: '仅安全中心' }, { value: 'both', label: '事件 + 安全' }
            ]} />
          </Form.Item>
          <Form.Item name="min_level" label="最低级别" style={{ flex: 1 }} extra="低于此级别不外送，-1 表示不限">
            <Select options={[{ value: -1, label: '不限' },
              ...LOG_LEVEL_LABEL.map((n, i) => ({ value: i, label: `L${i} ${n}` }))]} />
          </Form.Item>
        </div>

        <div className="ll-form-sect">字段条件（留空表示只按级别筛）</div>
        <Form.Item name="cond" noStyle><LogConditionEditor /></Form.Item>

        <div className="ll-form-sect">送到哪里</div>
        <Form.Item name="protocol" label="外发协议">
          <Select onChange={changeProtocol} options={Object.entries(CH).map(([value, o]) => ({
            value, label: o.label
          }))} />
        </Form.Item>
        <Form.Item name="channel_ids" label="外发服务器" extra="选上面协议下已配置好的服务器；没有可选项时先去「平台管理 → 外发配置」添加"
          rules={[{ required: true, type: 'array', min: 1, message: '至少选一台服务器' }]}>
          <Select mode="multiple" placeholder="选择该协议下的服务器"
            options={servers.map((c) => ({ value: c.id, label: c.name }))}
            notFoundContent={<Empty description="该协议还没有配置服务器" image={Empty.PRESENTED_IMAGE_SIMPLE} />} />
        </Form.Item>
        <div className="ll-form-sect">消息模板</div>
        <Text type="secondary" style={{ fontSize: 12 }}>
          按「{CH[protocol]?.label || protocol}」协议单独配置；留空则使用平台管理 → 外发配置里该协议的默认模板。
        </Text>
        <Input.TextArea rows={3} style={{ marginTop: 8 }} value={tplText}
          placeholder={`留空使用${CH[protocol]?.label || protocol}默认模板；可用占位符：{title} {level} {severity} {host} {content} {source} {time} {url}`}
          onChange={(e) => setTplText(e.target.value)} />
        <div style={{ display: 'flex', gap: 12 }}>
          <Form.Item name="cooldown_s" label="冷却秒数" style={{ flex: 1 }}>
            <InputNumber min={0} max={86400} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="enabled" label="启用" valuePropName="checked" style={{ flex: 1 }}>
            <Switch />
          </Form.Item>
        </div>
      </Form>
    </Modal>
  )
}

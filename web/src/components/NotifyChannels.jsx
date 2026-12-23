import React, { useEffect, useState } from 'react'
import {
  Card, Table, Tag, Space, Button, Modal, Form, Input, Switch, Select,
  Popconfirm, App as AntApp, Typography, Empty
} from 'antd'
import {
  PlusOutlined, EditOutlined, DeleteOutlined, MailOutlined,
  MessageOutlined, WechatOutlined, NotificationOutlined, LinkOutlined
} from '@ant-design/icons'
import { api, getUser } from '../api'

const { Text } = Typography

// 外发服务器（通知渠道）：按协议配置好邮件 / 短信 / 机器人 / Webhook。
// 这里只负责「怎么送」；什么情况送、送给谁由告警/事件中心的外送策略决定。
export const CH = {
  email: { label: '邮件', icon: <MailOutlined />, color: 'blue' },
  sms: { label: '短信', icon: <MessageOutlined />, color: 'green' },
  wecom: { label: '企业微信机器人', icon: <WechatOutlined />, color: 'gold' },
  dingtalk: { label: '钉钉机器人', icon: <NotificationOutlined />, color: 'cyan' },
  webhook: { label: 'Webhook', icon: <LinkOutlined />, color: 'purple' }
}

export default function NotifyChannels() {
  const { message } = AntApp.useApp()
  const canEdit = ['admin', 'operator'].includes(getUser()?.role)
  const [rows, setRows] = useState([])
  const [edit, setEdit] = useState(null)
  const [busy, setBusy] = useState(false)
  const [loading, setLoading] = useState(false)

  const load = async () => {
    setLoading(true)
    try { const d = await api('/notify/channels'); setRows(d.items || []) }
    catch (e) { message.error(e.message) } finally { setLoading(false) }
  }
  useEffect(() => { load() }, [])

  const save = async (v) => {
    setBusy(true)
    try {
      const body = { name: v.name, type: v.type, enabled: v.enabled !== false, config: v.config || {} }
      if (edit?.id) await api(`/notify/channels/${edit.id}`, { method: 'PUT', body })
      else await api('/notify/channels', { method: 'POST', body })
      message.success('已保存，外送策略可立即选用')
      setEdit(null); load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  return (
    <>
      <Card className="ll-card" size="small" style={{ marginBottom: 12 }}>
        <Space wrap style={{ justifyContent: 'space-between', width: '100%' }}>
          <Text type="secondary" style={{ fontSize: 12 }}>
            按协议配置外发服务器（SMTP / 短信网关 / 机器人 / Webhook），供告警与事件的外送策略选用；密码与密钥只保存不回显，编辑时留着掩码就是不改。
          </Text>
          <Button type="primary" icon={<PlusOutlined />} disabled={!canEdit}
            onClick={() => setEdit({ type: 'email', enabled: true, config: {} })}>新增服务器</Button>
        </Space>
      </Card>
      <ProtocolTemplates canEdit={canEdit} />
      <Card className="ll-card" size="small" styles={{ body: { padding: 0 } }}>
        <Table size="small" rowKey="id" loading={loading} dataSource={rows}
          pagination={{ pageSize: 20, hideOnSinglePage: true }}
          locale={{ emptyText: <Empty description="还没有外发服务器，点「新增服务器」配置邮件或短信" /> }}
          columns={[
            { title: '服务器名称', dataIndex: 'name', render: (v, r) => (
              <Space><span style={{ fontWeight: 500 }}>{v}</span><Tag color={CH[r.type]?.color}>{CH[r.type]?.label || r.type}</Tag></Space>
            ) },
            { title: '配置', dataIndex: 'config', render: (v, r) => (
              <Text style={{ fontSize: 11.5 }} type="secondary">{configText(r.type, v)}</Text>
            ) },
            { title: '状态', dataIndex: 'enabled', width: 80, render: (v) => <Tag color={v ? 'green' : 'default'}>{v ? '启用' : '停用'}</Tag> },
            { title: '操作', key: 'op', width: 120, render: (_, r) => (
              <Space size={2}>
                <Button type="link" size="small" disabled={!canEdit} icon={<EditOutlined />} onClick={() => setEdit({ ...r })}>编辑</Button>
                <Popconfirm title="删除服务器？引用它的外送策略会失去这个渠道" onConfirm={async () => { await api(`/notify/channels/${r.id}`, { method: 'DELETE' }); load() }}>
                  <Button type="link" size="small" danger disabled={!canEdit} icon={<DeleteOutlined />} />
                </Popconfirm>
              </Space>
            ) }
          ]} />
      </Card>
      <ChannelModal state={edit} busy={busy} onClose={() => setEdit(null)} onOk={save} />
    </>
  )
}

function configText(type, c) {
  c = c || {}
  switch (type) {
    case 'email': return `SMTP ${c.smtp_host || '—'}:${c.smtp_port || 25} → ${Array.isArray(c.to) ? c.to.join(',') : (c.to || '—')}`
    case 'sms': return `${c.endpoint || '—'} · ${Array.isArray(c.phones) ? c.phones.join(',') : (c.phones || '—')}`
    case 'wecom': case 'dingtalk': case 'webhook': return c.webhook_url || '—'
    default: return JSON.stringify(c)
  }
}

const TPL_HINT = '可用占位符：{title} {level} {severity} {host} {content} {source} {time} {url}'

// 按协议维护默认模板：策略里没写该协议的模板时，外送引擎取这里的文案。
function ProtocolTemplates({ canEdit }) {
  const { message } = AntApp.useApp()
  const [rows, setRows] = useState([])
  const [protocol, setProtocol] = useState('email')
  const [saving, setSaving] = useState(false)

  const load = async () => {
    try { const d = await api('/notify/templates'); setRows(d.items || []) }
    catch (e) { message.error(e.message) }
  }
  useEffect(() => { load() }, [])

  const cur = rows.find((t) => t.protocol === protocol) || {}
  const customized = !!cur.saved && (
    (cur.template || '') !== (cur.default_template || '') ||
    (cur.subject || '') !== (cur.default_subject || '')
  )
  const patch = (field, value) => setRows((prev) => prev.map((t) =>
    t.protocol === protocol ? { ...t, [field]: value } : t))

  const save = async () => {
    setSaving(true)
    try {
      await api('/notify/templates', {
        method: 'POST', body: { protocol, template: cur.template || '', subject: cur.subject || '' }
      })
      message.success(`${CH[protocol]?.label || protocol} 模板已保存，立即生效`)
      load()
    } catch (e) { message.error(e.message) } finally { setSaving(false) }
  }

  const reset = () => {
    patch('template', cur.default_template || '')
    if (protocol === 'email') patch('subject', cur.default_subject || '')
  }

  return (
    <Card className="ll-card" size="small" style={{ marginBottom: 12 }} title="协议消息模板"
      extra={<Space size={8}>
        <Tag color={customized ? 'blue' : 'default'}>{customized ? '已自定义' : '内置默认'}</Tag>
        <Button size="small" type="primary" loading={saving} disabled={!canEdit} onClick={save}>保存模板</Button>
      </Space>}>
      <div style={{ display: 'flex', gap: 16, alignItems: 'flex-start' }}>
        <div style={{ width: 170, flexShrink: 0 }}>
          <Select style={{ width: '100%' }} value={protocol} onChange={setProtocol}
            options={Object.entries(CH).map(([value, o]) => ({ value, label: o.label }))} />
          <div style={{ fontSize: 11.5, color: '#94a3b8', marginTop: 8, lineHeight: 1.6 }}>
            每种协议单独配置。事件/告警的外送策略里留空时，就用这里对应的默认模板。
          </div>
        </div>
        <div style={{ flex: 1, minWidth: 0 }}>
          {protocol === 'email' && (
            <div style={{ marginBottom: 8 }}>
              <Text type="secondary" style={{ fontSize: 12 }}>邮件主题（同样支持占位符）</Text>
              <Input style={{ marginTop: 4 }} value={cur.subject || ''} disabled={!canEdit}
                placeholder={cur.default_subject || '[TmLens][{level}] {title}'}
                onChange={(e) => patch('subject', e.target.value)} />
            </div>
          )}
          <Input.TextArea rows={4} value={cur.template || ''} disabled={!canEdit}
            placeholder={cur.default_template || ''} onChange={(e) => patch('template', e.target.value)} />
          <div style={{ marginTop: 8, display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'center' }}>
            <Text type="secondary" style={{ fontSize: 11.5 }}>{TPL_HINT}</Text>
            <Button type="link" size="small" disabled={!canEdit} onClick={reset}>恢复默认</Button>
          </div>
        </div>
      </div>
    </Card>
  )
}

function ChannelModal({ state, busy, onClose, onOk }) {
  const [form] = Form.useForm()
  const typ = Form.useWatch('type', form) || state?.type || 'email'
  useEffect(() => {
    if (!state) return
    form.setFieldsValue({ name: state.name || '', type: state.type || 'email', enabled: state.enabled !== false, config: state.config || {} })
  }, [state])
  return (
    <Modal open={!!state} title={state?.id ? `编辑服务器 · ${state.name}` : '新增外发服务器'} width={640}
      onCancel={onClose} destroyOnClose onOk={async () => onOk(await form.validateFields())} okButtonProps={{ loading: busy }}>
      <Form form={form} layout="vertical" requiredMark="optional">
        <div style={{ display: 'flex', gap: 12 }}>
          <Form.Item name="name" label="服务器名称" style={{ flex: 1 }} rules={[{ required: true }]}>
            <Input placeholder="例如：值班邮箱 / 短信网关" maxLength={48} />
          </Form.Item>
          <Form.Item name="type" label="外发协议" style={{ flex: 1 }}>
            <Select options={Object.entries(CH).map(([value, o]) => ({ value, label: o.label }))} />
          </Form.Item>
        </div>
        <Form.Item name="config" noStyle>
          <div>
            {(typ === 'wecom' || typ === 'dingtalk' || typ === 'webhook') && (
              <>
                <Form.Item name={['config', 'webhook_url']} label="Webhook 地址" rules={[{ required: true, message: '填机器人 Webhook 地址' }]}>
                  <Input placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..." />
                </Form.Item>
                {(typ === 'wecom' || typ === 'dingtalk') && (
                  <Form.Item name={['config', 'secret']} label="签名密钥（可选）" extra="机器人开启签名校验时填写">
                    <Input.Password placeholder="留空表示不校验签名" />
                  </Form.Item>
                )}
              </>
            )}
            {typ === 'email' && (
              <>
                <div style={{ display: 'flex', gap: 12 }}>
                  <Form.Item name={['config', 'smtp_host']} label="SMTP 主机" style={{ flex: 2 }} rules={[{ required: true }]}><Input placeholder="smtp.example.com" /></Form.Item>
                  <Form.Item name={['config', 'smtp_port']} label="端口" style={{ flex: 1 }}><Input placeholder="25 / 465 / 587" /></Form.Item>
                </div>
                <div style={{ display: 'flex', gap: 12 }}>
                  <Form.Item name={['config', 'smtp_user']} label="账号" style={{ flex: 1 }}><Input /></Form.Item>
                  <Form.Item name={['config', 'smtp_pass']} label="密码" style={{ flex: 1 }}><Input.Password /></Form.Item>
                </div>
                <Form.Item name={['config', 'from']} label="发件人"><Input placeholder="告警平台 <alert@example.com>" /></Form.Item>
                <Form.Item name={['config', 'to']} label="收件人" extra="多个用逗号分隔"><Input placeholder="ops@example.com, admin@example.com" /></Form.Item>
              </>
            )}
            {typ === 'sms' && (
              <>
                <Form.Item name={['config', 'endpoint']} label="短信网关地址" rules={[{ required: true }]}>
                  <Input placeholder="https://sms-gateway.example.com/send" />
                </Form.Item>
                <Form.Item name={['config', 'phones']} label="接收号码" extra="多个用逗号分隔"><Input placeholder="13800000000" /></Form.Item>
                <div style={{ display: 'flex', gap: 12 }}>
                  <Form.Item name={['config', 'sign']} label="签名" style={{ flex: 1 }}><Input /></Form.Item>
                  <Form.Item name={['config', 'template_code']} label="模板编号" style={{ flex: 1 }}><Input /></Form.Item>
                </div>
                <div style={{ display: 'flex', gap: 12 }}>
                  <Form.Item name={['config', 'access_key']} label="Access Key" style={{ flex: 1 }}><Input.Password /></Form.Item>
                  <Form.Item name={['config', 'secret']} label="Secret" style={{ flex: 1 }}><Input.Password /></Form.Item>
                </div>
              </>
            )}
          </div>
        </Form.Item>
        <Form.Item name="enabled" label="启用服务器" valuePropName="checked"><Switch /></Form.Item>
      </Form>
    </Modal>
  )
}

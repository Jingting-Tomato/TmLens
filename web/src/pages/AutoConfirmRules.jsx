import React, { useEffect, useState } from 'react'
import {
  Card, Table, Tag, Button, Space, Modal, Form, Input, Select, Switch,
  Typography, Popconfirm, InputNumber, Row, Col, App as AntApp, Upload
} from 'antd'
import {
  PlusOutlined, ReloadOutlined, EditOutlined, DeleteOutlined,
  ImportOutlined, DownloadOutlined, ThunderboltOutlined
} from '@ant-design/icons'
import { api, getUser, CATEGORY_LABEL } from '../api'
import HelpTip from '../components/HelpTip'

const { Text, Paragraph } = Typography

const MATCH_TYPES = [
  { value: 'ip', label: 'IP / 网段' },
  { value: 'hostname', label: '主机名（支持 * 通配）' }
]
const KINDS = [
  { value: 'server', label: '服务器' }, { value: 'firewall', label: '防火墙' },
  { value: 'switch', label: '交换机' }, { value: 'router', label: '路由器' },
  { value: 'storage', label: '存储' }, { value: 'wireless', label: '无线控制器' },
  { value: 'loadbalancer', label: '负载均衡' }, { value: 'other', label: '其他' }
]
const CATEGORY_OPTS = [
  { value: 'security', label: '安全日志' },
  { value: 'system', label: '系统日志' },
  { value: 'metric', label: '性能监控' },
  { value: 'app', label: '应用日志' },
  { value: 'database', label: '数据库日志' },
  { value: 'network', label: '网络设备日志' },
  { value: 'audit', label: '审计日志' }
]
const TEMPLATE = 'seq,match_type,pattern,action,set_name,set_kind,set_vendor,set_category,note\n10,ip,10.0.0.0/24,confirm,核心交换机,switch,H3C,network,自动确认该网段\n20,hostname,fw-*,ignore,,,忽略防火墙探测噪音'

function downloadText(text, filename) {
  const blob = new Blob([text], { type: 'text/csv;charset=utf-8' })
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob)
  a.download = filename
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 2000)
}

// 只认中英文表头，按列序号兜底；逐条走后端保存接口，复用同一套校验。
function parseRules(text) {
  const lines = text.split(/\r?\n/).map((x) => x.trim()).filter(Boolean)
  if (!lines.length) return []
  const sep = lines[0].includes('\t') ? '\t' : ','
  const head = lines[0].split(sep).map((x) => x.trim().toLowerCase())
  const known = ['seq', 'match_type', 'pattern', 'action', 'set_name', 'set_kind', 'set_vendor', 'set_category', 'note']
  const hasHeader = head[0] === 'seq' || head[0] === '顺序'
  const idx = known.map((k, i) => {
    if (!hasHeader) return i
    const viaName = head.findIndex((h) => h === k || ({ seq: '顺序', match_type: '匹配方式', pattern: '匹配内容', action: '动作', note: '备注' })[k] === h)
    return viaName >= 0 ? viaName : i
  })
  const body = hasHeader ? lines.slice(1) : lines
  return body.map((line) => {
    const cells = line.split(sep).map((x) => x.trim().replace(/^"|"$/g, ''))
    const out = {}
    known.forEach((k, i) => { out[k] = cells[idx[i]] || '' })
    out.seq = Number(out.seq) || 100
    return out
  })
}

export default function AutoConfirmRules({ onApplied }) {
  const { message } = AntApp.useApp()
  const canEdit = ['admin', 'operator'].includes(getUser()?.role)
  const [rules, setRules] = useState([])
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState(false)
  const [edit, setEdit] = useState(null)
  const [importOpen, setImportOpen] = useState(false)
  const [importText, setImportText] = useState('')

  const load = () => {
    setLoading(true)
    api('/assets/confirm-rules')
      .then((d) => setRules(d.rules || []))
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
  }
  useEffect(() => { load() }, [])

  const save = async (v) => {
    setBusy(true)
    try {
      if (edit?.id) await api(`/assets/confirm-rules/${edit.id}`, { method: 'PUT', body: v })
      else await api('/assets/confirm-rules', { method: 'POST', body: v })
      message.success('规则已保存')
      setEdit(null)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const remove = async (r) => {
    try {
      await api(`/assets/confirm-rules/${r.id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  const toggle = async (r, checked) => {
    try {
      await api(`/assets/confirm-rules/${r.id}`, { method: 'PUT', body: { ...r, enabled: checked } })
      load()
    } catch (e) { message.error(e.message) }
  }

  const apply = async () => {
    setBusy(true)
    try {
      const r = await api('/assets/auto-confirm', { method: 'POST', body: {} })
      message.success(`已应用规则：自动确认 ${r.confirmed} 台，自动忽略 ${r.ignored} 台`)
      onApplied?.()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const doImport = async () => {
    const items = parseRules(importText)
    if (!items.length) { message.warning('没有可导入的规则'); return }
    setBusy(true)
    let n = 0
    try {
      for (const item of items) {
        await api('/assets/confirm-rules', { method: 'POST', body: item })
        n++
      }
      message.success(`导入 ${n} 条规则`)
      setImportOpen(false)
      setImportText('')
      load()
    } catch (e) { message.error(`导入在第 ${n + 1} 行失败：${e.message}`) } finally { setBusy(false) }
  }

  const cols = [
    { title: '顺序', dataIndex: 'seq', width: 70, render: (v) => <span className="ll-mono">{v}</span> },
    {
      title: '匹配方式', dataIndex: 'match_type', width: 150,
      render: (v) => <Tag bordered={false}>{MATCH_TYPES.find((m) => m.value === v)?.label || v}</Tag>
    },
    { title: '匹配内容', dataIndex: 'pattern', width: 220,
      render: (v) => <span className="ll-mono" style={{ fontSize: 12, wordBreak: 'break-all' }}>{v}</span> },
    {
      title: '动作', dataIndex: 'action', width: 100,
      render: (v) => (v === 'ignore' ? <Tag color="orange">自动忽略</Tag> : <Tag color="green">自动确认</Tag>)
    },
    {
      title: '确认后写入台账', key: 'set',
      render: (_, r) => {
        const bits = []
        if (r.set_name) bits.push(`名=${r.set_name}`)
        if (r.set_kind) bits.push(`类=${KINDS.find((k) => k.value === r.set_kind)?.label || r.set_kind}`)
        if (r.set_vendor) bits.push(`厂=${r.set_vendor}`)
        if (r.set_category) bits.push(`分=${CATEGORY_LABEL[r.set_category] || r.set_category}`)
        return bits.length
          ? <span style={{ fontSize: 12, color: '#475467' }}>{bits.join(' · ')}</span>
          : <Text type="secondary" style={{ fontSize: 12 }}>使用探测值</Text>
      }
    },
    {
      title: '启用', dataIndex: 'enabled', width: 72,
      render: (v, r) => <Switch size="small" checked={v} onChange={(c) => toggle(r, c)} />
    },
    { title: '备注', dataIndex: 'note', ellipsis: true,
      render: (v) => <Text type="secondary" style={{ fontSize: 12 }}>{v || '-'}</Text> },
    {
      title: '操作', key: 'op', width: 100,
      render: (_, r) => (
        <Space size={2}>
          <Button type="text" size="small" icon={<EditOutlined />} disabled={!canEdit} onClick={() => setEdit({ ...r })} />
          <Popconfirm title="删除这条规则？" onConfirm={() => remove(r)}>
            <Button type="text" size="small" danger icon={<DeleteOutlined />} disabled={!canEdit} />
          </Popconfirm>
        </Space>
      )
    }
  ]

  return (
    <>
      <div className="ll-inline-tip" style={{ marginBottom: 12 }}>
        按探测结果自动确认资产，或自动忽略噪音主机
        <HelpTip title="自动确认规则说明">
          按「顺序」升序求值，首条命中生效；只在「资产确认」里应用，不影响日志接收。确认后会写入资产台账，可再到台账补全位置与负责人。
        </HelpTip>
      </div>
      <Space style={{ marginBottom: 12 }} wrap>
        <Button type="primary" icon={<PlusOutlined />} disabled={!canEdit}
          onClick={() => setEdit({ seq: 100, match_type: 'ip', action: 'confirm', enabled: true })}>
          新增规则
        </Button>
        <Button icon={<ImportOutlined />} disabled={!canEdit} onClick={() => { setImportText(''); setImportOpen(true) }}>导入规则</Button>
        <Button icon={<DownloadOutlined />} onClick={() => downloadText(TEMPLATE, 'asset-confirm-rules-template.csv')}>下载模板</Button>
        <Button icon={<ThunderboltOutlined />} loading={busy} disabled={!canEdit || !rules.length} onClick={apply}>应用规则</Button>
        <Button type="text" icon={<ReloadOutlined />} onClick={load} />
      </Space>
      <Card className="ll-card" size="small" styles={{ body: { padding: 0 } }}>
        <Table size="small" rowKey="id" columns={cols} dataSource={rules} loading={loading}
          pagination={{ pageSize: 12, size: 'small', showSizeChanger: false }}
          locale={{ emptyText: '还没有自动确认规则；可在「资产确认」里手动确认或忽略' }} />
      </Card>

      {edit && <RuleModal state={edit} busy={busy} onClose={() => setEdit(null)} onOk={save} />}

      <Modal title="导入自动确认规则" open={importOpen} onCancel={() => setImportOpen(false)} onOk={doImport}
        okText="开始导入" confirmLoading={busy} width={640} destroyOnClose>
        <Paragraph type="secondary" style={{ fontSize: 12 }}>
          支持 CSV 或直接从 Excel 粘贴（制表符分隔）。表头可用：
          seq / 顺序、match_type / 匹配方式、pattern / 匹配内容、action / 动作、set_name / 重命名、set_kind / 设备类型、set_vendor / 厂商、set_category / 分类、note / 备注。
        </Paragraph>
        <Upload.Dragger height={110} showUploadList={false} beforeUpload={(file) => {
          const r = new FileReader()
          r.onload = () => setImportText(String(r.result || ''))
          r.readAsText(file, 'utf-8')
          return false
        }} style={{ marginBottom: 10 }}>
          <p style={{ margin: 0, fontSize: 12, color: '#667085' }}>把文件拖到这里，或点击选择（也可以直接粘贴到下面）</p>
        </Upload.Dragger>
        <Input.TextArea rows={8} value={importText} onChange={(e) => setImportText(e.target.value)}
          placeholder={TEMPLATE}
          style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 12 }} />
      </Modal>
    </>
  )
}

function RuleModal({ state, busy, onClose, onOk }) {
  const [form] = Form.useForm()
  const matchType = Form.useWatch('match_type', form)
  const action = Form.useWatch('action', form)
  useEffect(() => {
    if (!state) return
    form.setFieldsValue({
      seq: state.seq || 100, match_type: state.match_type || 'ip', pattern: state.pattern || '',
      action: state.action || 'confirm', set_name: state.set_name || '', set_kind: state.set_kind || '',
      set_vendor: state.set_vendor || '', set_category: state.set_category || '',
      note: state.note || '', enabled: state.enabled !== false
    })
  }, [state])

  return (
    <Modal title={state?.id ? '编辑自动确认规则' : '新增自动确认规则'} open onCancel={onClose}
      onOk={async () => onOk(await form.validateFields())} confirmLoading={busy} width={640} destroyOnClose>
      <Form form={form} layout="vertical" className="ll-form" style={{ marginTop: 8 }}>
        <Row gutter={12}>
          <Col span={8}>
            <Form.Item name="seq" label="顺序" extra="数字小的先匹配">
              <InputNumber min={1} max={9999} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="match_type" label="匹配方式"><Select options={MATCH_TYPES} /></Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="action" label="动作">
              <Select options={[{ value: 'confirm', label: '自动确认' }, { value: 'ignore', label: '自动忽略' }]} />
            </Form.Item>
          </Col>
          <Col span={24}>
            <Form.Item name="pattern" label="匹配内容" rules={[{ required: true, message: '必填' }]}
              extra={matchType === 'hostname' ? '支持 * 通配，多个用逗号或换行分隔' : 'IP 或 CIDR 网段，多个用逗号或换行分隔'}>
              <Input.TextArea rows={2}
                placeholder={matchType === 'hostname' ? 'fw-* 或 core-sw-01' : '10.0.0.0/24 或 10.0.0.1'}
                style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 12 }} />
            </Form.Item>
          </Col>
          <Col span={24}><div className="ll-form-sect">{action === 'ignore' ? '忽略动作无需填写以下字段' : '确认后写入台账（留空则沿用探测值）'}</div></Col>
          <Col span={12}><Form.Item name="set_name" label="资产名称"><Input placeholder="core-sw-01" /></Form.Item></Col>
          <Col span={12}>
            <Form.Item name="set_kind" label="设备类型">
              <Select allowClear placeholder="不指定" options={KINDS} />
            </Form.Item>
          </Col>
          <Col span={12}><Form.Item name="set_vendor" label="厂商"><Input placeholder="H3C" /></Form.Item></Col>
          <Col span={12}>
            <Form.Item name="set_category" label="分类">
              <Select allowClear placeholder="不指定" options={CATEGORY_OPTS} />
            </Form.Item>
          </Col>
          <Col span={12}><Form.Item name="enabled" label="启用" valuePropName="checked"><Switch /></Form.Item></Col>
          <Col span={24}><Form.Item name="note" label="备注" style={{ marginBottom: 0 }}><Input placeholder="例：忽略测试网段" /></Form.Item></Col>
        </Row>
      </Form>
    </Modal>
  )
}

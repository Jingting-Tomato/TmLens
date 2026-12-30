import React, { useEffect, useMemo, useState } from 'react'
import {
  Card, Table, Tag, Button, Space, Modal, Form, Input, InputNumber, Select, Switch,
  Alert, Typography, Tooltip, Popconfirm, App as AntApp, Row, Col, Upload
} from 'antd'
import {
  PlusOutlined, ReloadOutlined, EditOutlined, DeleteOutlined,
  SendOutlined, ApiOutlined, ThunderboltOutlined, CopyOutlined
} from '@ant-design/icons'
import { api, BASE, fmtAgo, CATEGORY_LABEL, CATEGORY_TAG } from '../api'
import HelpTip from '../components/HelpTip'
import { useMeta, usePublicBase } from '../brand'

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

const SEV_OPTS = ['emergency', 'alert', 'critical', 'error', 'warning', 'notice', 'info', 'debug']
  .map((v) => ({ value: v, label: v }))

const SEV_COLOR = {
  emergency: 'magenta', alert: 'red', critical: 'red', error: 'volcano',
  warning: 'orange', notice: 'blue', info: 'default', debug: 'default'
}


// ---------------------------------------------------------------- 日志转发

export function ForwardTab({ isAdmin }) {
  const { message } = AntApp.useApp()
  const [data, setData] = useState({ items: [], runtime: {} })
  const [loading, setLoading] = useState(false)
  const [edit, setEdit] = useState(null)
  const [busy, setBusy] = useState(false)

  const load = () => {
    setLoading(true)
    api('/forward/targets').then(setData).catch((e) => message.error(e.message)).finally(() => setLoading(false))
  }
  useEffect(() => { load() }, [])

  const save = async (v) => {
    setBusy(true)
    const body = { ...v, filter_category: (v.filter_category || []).join(',') }
    try {
      if (edit?.id) await api(`/forward/targets/${edit.id}`, { method: 'PUT', body })
      else await api('/forward/targets', { method: 'POST', body })
      message.success('已保存')
      setEdit(null)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const remove = async (r) => {
    try {
      await api(`/forward/targets/${r.id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  const test = async (r) => {
    const hide = message.loading('正在发送测试日志…', 0)
    try {
      const res = await api(`/forward/targets/${r.id}/test`, { method: 'POST' })
      hide()
      message.success(res.detail || '发送成功')
    } catch (e) { hide(); message.error(e.message) }
  }

  const cols = [
    { title: '名称', dataIndex: 'name', width: 170, render: (v) => <span style={{ fontWeight: 500 }}>{v}</span> },
    {
      title: '类型', dataIndex: 'kind', width: 110,
      render: (v, r) => v === 'kafka'
        ? <Tag color="purple" icon={<ThunderboltOutlined />}>Kafka</Tag>
        : <Tag color="blue" icon={<SendOutlined />}>{String(r.protocol || 'udp').toUpperCase()}</Tag>
    },
    {
      title: '目标', dataIndex: 'addr', width: 220,
      render: (v, r) => (
        <div style={{ lineHeight: 1.4 }}>
          <div className="ll-mono" style={{ fontSize: 12 }}>{v}</div>
          {r.kind === 'kafka' && <div style={{ color: '#94a3b8', fontSize: 11.5 }}>topic: {r.topic}</div>}
        </div>
      )
    },
    { title: '格式', dataIndex: 'format', width: 90, render: (v) => <span style={{ fontSize: 12 }}>{v}</span> },
    {
      title: '过滤', key: 'filter', width: 150,
      render: (_, r) => {
        const cats = (r.filter_category || '').split(',').filter(Boolean)
        const parts = [
          cats.length ? cats.map((c) => CATEGORY_LABEL[c] || c).join('/') : '全部分类',
          r.filter_min_sev ? `${r.filter_min_sev} 及以上` : ''
        ].filter(Boolean)
        return <span style={{ fontSize: 12, color: '#64748b' }}>{parts.join(' · ')}</span>
      }
    },
    {
      title: '发送', key: 'sent', width: 150,
      render: (_, r) => {
        const rt = (data.runtime || {})[r.id] || {}
        const sent = (r.sent || 0) + (rt.sent || 0)
        const failed = (r.failed || 0) + (rt.failed || 0)
        return (
          <div style={{ fontSize: 12, lineHeight: 1.5 }}>
            <div>{Number(sent).toLocaleString()} 条</div>
            {failed > 0 && <div style={{ color: '#dc2626' }}>失败 {Number(failed).toLocaleString()}</div>}
            {r.last_sent && <div style={{ color: '#94a3b8', fontSize: 11 }}>{fmtAgo(r.last_sent)}</div>}
          </div>
        )
      }
    },
    {
      title: '状态', key: 'st', width: 150,
      render: (_, r) => {
        const err = (data.runtime || {})[r.id]?.error || r.last_error
        return (
          <Tooltip title={err || ''}>
            <span>
              <i className="ll-dot" style={{ background: !r.enabled ? '#cbd5e1' : err ? '#dc2626' : '#16a34a', marginRight: 6 }} />
              <span style={{ fontSize: 12, color: !r.enabled ? '#94a3b8' : err ? '#dc2626' : '#16a34a' }}>
                {!r.enabled ? '已停用' : err ? '异常' : '正常'}
              </span>
            </span>
          </Tooltip>
        )
      }
    },
    {
      title: '操作', key: 'op', width: 130,
      render: (_, r) => (
        <Space size={2}>
          <Tooltip title="发送一条测试日志">
            <Button type="text" size="small" icon={<SendOutlined />} onClick={() => test(r)} />
          </Tooltip>
          <Button type="text" size="small" icon={<EditOutlined />} disabled={!isAdmin} onClick={() => setEdit({
            ...r, filter_category: (r.filter_category || '').split(',').filter(Boolean)
          })} />
          <Popconfirm title="删除这个转发目标？" onConfirm={() => remove(r)}>
            <Button type="text" size="small" danger icon={<DeleteOutlined />} disabled={!isAdmin} />
          </Popconfirm>
        </Space>
      )
    }
  ]

  return (
    <>
      <Space style={{ marginBottom: 12 }} wrap>
        <Button type="primary" icon={<PlusOutlined />} disabled={!isAdmin}
          onClick={() => setEdit({ kind: 'syslog', protocol: 'udp', format: 'json', filter_category: [], enabled: true })}>
          新增转发目标
        </Button>
        <Button type="text" icon={<ReloadOutlined />} onClick={load} />
        <Text type="secondary" style={{ fontSize: 12 }}>
          日志入库后旁路转发，不影响存储；一个目标阻塞不会拖慢其他目标。
        </Text>
      </Space>

      <Table
        size="small" rowKey="id" columns={cols} dataSource={data.items} loading={loading}
        pagination={false}
        locale={{ emptyText: '还没有转发目标' }}
      />

      {edit && <ForwardModal target={edit} busy={busy} onClose={() => setEdit(null)} onOk={save} />}
    </>
  )
}

function ForwardModal({ target, busy, onClose, onOk }) {
  const [form] = Form.useForm()
  const isNew = !target.id
  const kind = Form.useWatch('kind', form) || target.kind
  useEffect(() => { form.setFieldsValue(target) }, [target])

  return (
    <Modal
      open title={isNew ? '新增转发目标' : `编辑转发目标 · ${target.name}`} width={640}
      onCancel={onClose} confirmLoading={busy} destroyOnClose
      onOk={async () => onOk(await form.validateFields())}
    >
      <Form form={form} layout="vertical" className="ll-form">
        <Row gutter={12}>
          <Col span={12}>
            <Form.Item name="name" label="名称" rules={[{ required: true, message: '请填写名称' }]}>
              <Input placeholder="SIEM 主链路 / 数据湖 topic" maxLength={40} />
            </Form.Item>
          </Col>
          <Col span={6}>
            <Form.Item name="kind" label="类型" rules={[{ required: true }]}>
              <Select options={[{ value: 'syslog', label: 'Syslog' }, { value: 'kafka', label: 'Kafka' }]} />
            </Form.Item>
          </Col>
          <Col span={6}>
            <Form.Item name="enabled" label="启用" valuePropName="checked">
              <Switch />
            </Form.Item>
          </Col>
        </Row>

        {kind === 'kafka' ? (
          <>
            <Form.Item name="addr" label="Broker 地址" rules={[{ required: true, message: '请填写 broker' }]}
              extra="多个用逗号分隔，例如 10.0.0.5:9092,10.0.0.6:9092">
              <Input className="ll-mono" placeholder="10.0.0.5:9092" />
            </Form.Item>
            <Form.Item name="topic" label="Topic" rules={[{ required: true, message: '请填写 topic' }]}>
              <Input className="ll-mono" placeholder="tmlens-logs" />
            </Form.Item>
          </>
        ) : (
          <Row gutter={12}>
            <Col span={16}>
              <Form.Item name="addr" label="目标地址" rules={[{ required: true, message: '请填写地址' }]}
                extra="host:port，例如 10.0.0.9:514">
                <Input className="ll-mono" placeholder="10.0.0.9:514" />
              </Form.Item>
            </Col>
            <Col span={8}>
              <Form.Item name="protocol" label="协议">
                <Select options={[{ value: 'udp', label: 'UDP' }, { value: 'tcp', label: 'TCP' }]} />
              </Form.Item>
            </Col>
          </Row>
        )}

        <Row gutter={12}>
          <Col span={8}>
            <Form.Item name="format" label="报文格式"
              tooltip="json：结构化，字段与平台一致；rfc5424：标准 syslog；raw：原始报文">
              <Select options={[
                { value: 'json', label: 'JSON' },
                { value: 'rfc5424', label: 'RFC5424' },
                { value: 'raw', label: '原始报文' }
              ]} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="filter_category" label="只转发这些分类" extra="留空=全部">
              <Select mode="multiple" allowClear placeholder="全部分类" options={CATEGORY_OPTS} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="filter_min_sev" label="最低级别" extra="留空=不限制">
              <Select allowClear placeholder="不限制"
                options={SEV_OPTS.filter((s) => s.value !== 'debug')} />
            </Form.Item>
          </Col>
        </Row>
      </Form>
    </Modal>
  )
}

// ---------------------------------------------------------------- Kafka 采集

// 采集管理：syslog 监听接口与 Kafka 采集源在同一页维护。
export function CollectTab({ isAdmin }) {
  const { message } = AntApp.useApp()
  const pubBase = usePublicBase()
  const [data, setData] = useState({ items: [], kafka: [], kafka_running: {}, charsets: [] })
  const [loading, setLoading] = useState(false)
  const [editIface, setEditIface] = useState(null)
  const [editAPI, setEditAPI] = useState(null)
  const [editKafka, setEditKafka] = useState(null)
  const [busy, setBusy] = useState(false)

  const load = () => {
    setLoading(true)
    api('/collect/interfaces').then(setData).catch((e) => message.error(e.message)).finally(() => setLoading(false))
  }
  useEffect(() => { load() }, [])

  const saveIface = async (v) => {
    setBusy(true)
    try {
      if (editIface?.id) await api(`/collect/interfaces/${editIface.id}`, { method: 'PUT', body: v })
      else await api('/collect/interfaces', { method: 'POST', body: v })
      message.success('已保存')
      setEditIface(null)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const removeIface = async (r) => {
    try {
      await api(`/collect/interfaces/${r.id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  const toggleIface = async (r) => {
    try {
      await api(`/collect/interfaces/${r.id}/toggle`, { method: 'POST', body: { enabled: !r.enabled } })
      message.success(r.enabled ? '已停用' : '已启用')
      load()
    } catch (e) { message.error(e.message) }
  }

  const saveAPI = async (v) => {
    setBusy(true)
    try {
      const body = { ...v, kind: 'api' }
      if (editAPI?.id) await api(`/collect/interfaces/${editAPI.id}`, { method: 'PUT', body })
      else await api('/collect/interfaces', { method: 'POST', body })
      message.success('已保存')
      setEditAPI(null)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const regenToken = async (r) => {
    try {
      const res = await api(`/collect/interfaces/${r.id}/token`, { method: 'POST' })
      message.success('Token 已重置，旧地址立即失效')
      setEditAPI({ ...r, token: res.token })
      load()
    } catch (e) { message.error(e.message) }
  }

  const saveKafka = async (v) => {
    setBusy(true)
    try {
      if (editKafka?.id) await api(`/kafka/sources/${editKafka.id}`, { method: 'PUT', body: v })
      else await api('/kafka/sources', { method: 'POST', body: v })
      message.success('已保存')
      setEditKafka(null)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const removeKafka = async (r) => {
    try {
      await api(`/kafka/sources/${r.id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  const test = async (r) => {
    const hide = message.loading('正在连接 broker…', 0)
    try {
      const res = await api('/kafka/test', { method: 'POST', body: { brokers: r.brokers, topic: r.topic } })
      hide()
      message.success(`连接成功，topic 有 ${res.partitions} 个分区`)
    } catch (e) { hide(); message.error(e.message) }
  }

  const ifaceCols = [
    { title: '接口名称', dataIndex: 'name', render: (v) => <span style={{ fontWeight: 500 }}>{v}</span> },
    {
      title: '协议', dataIndex: 'protocol', width: 80,
      render: (v) => <Tag color={v === 'tcp' ? 'blue' : 'green'}>{String(v || '').toUpperCase()}</Tag>
    },
    {
      title: '监听地址', key: 'listen', width: 180,
      render: (_, r) => r.host_listen ? (
        <div style={{ lineHeight: 1.35 }}>
          <span className="ll-mono" style={{ fontSize: 12 }}>{r.host_listen}</span>
          <div style={{ fontSize: 11, color: '#94a3b8' }}>容器内监听 {r.listen}</div>
        </div>
      ) : <span className="ll-mono" style={{ fontSize: 12 }}>{r.listen}</span>
    },
    {
      title: '状态', key: 'st', width: 120,
      render: (_, r) => (
        <Tooltip title={r.last_error || ''}>
          <span>
            <i className="ll-dot" style={{ background: !r.enabled ? '#cbd5e1' : r.running ? '#16a34a' : '#f59e0b', marginRight: 6 }} />
            <span style={{ fontSize: 12, color: !r.enabled ? '#94a3b8' : r.running ? '#16a34a' : '#b45309' }}>
              {!r.enabled ? '已停用' : r.running ? '监听中' : '未启动'}
            </span>
          </span>
        </Tooltip>
      )
    },
    {
      title: '已接收', dataIndex: 'received', width: 110,
      render: (v) => <span style={{ fontSize: 12 }}>{Number(v || 0).toLocaleString()}</span>
    },
    {
      title: '操作', key: 'op', width: 160, align: 'right',
      render: (_, r) => (
        <Space size={2}>
          <Button type="text" size="small" onClick={() => toggleIface(r)}>
            {r.enabled ? '停用' : '启用'}
          </Button>
          <Tooltip title="编辑接口"><Button type="text" size="small" icon={<EditOutlined />} disabled={!isAdmin} onClick={() => setEditIface(r)} /></Tooltip>
          <Popconfirm title="删除这个采集接口？" onConfirm={() => removeIface(r)}>
            <Button type="text" size="small" danger icon={<DeleteOutlined />} disabled={!isAdmin} />
          </Popconfirm>
        </Space>
      )
    }
  ]

  const apiCols = [
    { title: '接口名称', dataIndex: 'name', width: 160, render: (v) => <span style={{ fontWeight: 500 }}>{v}</span> },
    {
      title: '方式', dataIndex: 'api_mode', width: 110,
      render: (v) => <Tag color={v === 'pull' ? 'purple' : 'cyan'}>{v === 'pull' ? '主动拉取' : '接收推送'}</Tag>
    },
    {
      title: '地址 / 端点', key: 'endpoint', width: 320,
      render: (_, r) => {
        const value = r.api_mode === 'pull'
          ? r.url
          : `${pubBase}${r.endpoint || ''}`
        return (
          <Space size={4}>
            <Text className="ll-mono" style={{ fontSize: 11.5 }} copyable={{ text: value }} ellipsis>
              {value}
            </Text>
          </Space>
        )
      }
    },
    {
      title: '状态', key: 'st', width: 110,
      render: (_, r) => (
        <Tooltip title={r.last_error || ''}>
          <span>
            <i className="ll-dot" style={{ background: !r.enabled ? '#cbd5e1' : r.running ? '#16a34a' : '#f59e0b', marginRight: 6 }} />
            <span style={{ fontSize: 12, color: !r.enabled ? '#94a3b8' : r.running ? '#16a34a' : '#b45309' }}>
              {!r.enabled ? '已停用' : r.running ? (r.api_mode === 'pull' ? '拉取中' : '接收中') : '未启动'}
            </span>
          </span>
        </Tooltip>
      )
    },
    {
      title: '已接收', dataIndex: 'received', width: 110,
      render: (v, r) => (
        <div style={{ fontSize: 12, lineHeight: 1.4 }}>
          <div>{Number(v || 0).toLocaleString()}</div>
          {r.last_at && <div style={{ color: '#94a3b8', fontSize: 11 }}>{fmtAgo(r.last_at)}</div>}
        </div>
      )
    },
    {
      title: '操作', key: 'op', width: 180, align: 'right',
      render: (_, r) => (
        <Space size={2}>
          <Button type="text" size="small" onClick={() => toggleIface(r)}>
            {r.enabled ? '停用' : '启用'}
          </Button>
          {r.api_mode !== 'pull' && (
            <Tooltip title="重置推送 Token">
              <Button type="text" size="small" icon={<ReloadOutlined />} disabled={!isAdmin} onClick={() => regenToken(r)} />
            </Tooltip>
          )}
          <Tooltip title="编辑接口"><Button type="text" size="small" icon={<EditOutlined />} disabled={!isAdmin} onClick={() => setEditAPI(r)} /></Tooltip>
          <Popconfirm title="删除这个 API 采集接口？" onConfirm={() => removeIface(r)}>
            <Button type="text" size="small" danger icon={<DeleteOutlined />} disabled={!isAdmin} />
          </Popconfirm>
        </Space>
      )
    }
  ]

  const kafkaCols = [
    { title: '名称', dataIndex: 'name', width: 150, render: (v) => <span style={{ fontWeight: 500 }}>{v}</span> },
    {
      title: 'Broker / Topic', dataIndex: 'brokers', width: 300,
      render: (v, r) => (
        <div style={{ lineHeight: 1.4 }}>
          <div className="ll-mono" style={{ fontSize: 12 }}>{r.topic}</div>
          <div style={{ color: '#94a3b8', fontSize: 11.5 }}>{v}</div>
        </div>
      )
    },
    { title: '消费组', dataIndex: 'group_id', width: 120, render: (v) => <span className="ll-mono" style={{ fontSize: 11.5 }}>{v}</span> },
    {
      title: '格式', dataIndex: 'format', width: 90,
      render: (v) => <Tag>{v === 'auto' ? '自动识别' : v}</Tag>
    },
    {
      title: '已消费', dataIndex: 'consumed', width: 120,
      render: (v, r) => (
        <div style={{ fontSize: 12, lineHeight: 1.5 }}>
          <div>{Number(v || 0).toLocaleString()}</div>
          {r.failed > 0 && <div style={{ color: '#dc2626' }}>失败 {Number(r.failed).toLocaleString()}</div>}
          {r.last_message && <div style={{ color: '#94a3b8', fontSize: 11 }}>{fmtAgo(r.last_message)}</div>}
        </div>
      )
    },
    {
      title: '状态', key: 'st', width: 150,
      render: (_, r) => {
        const running = (data.kafka_running || {})[r.id]
        return (
          <Tooltip title={r.last_error || ''}>
            <span>
              <i className="ll-dot" style={{ background: !r.enabled ? '#cbd5e1' : running ? '#16a34a' : '#f59e0b', marginRight: 6 }} />
              <span style={{ fontSize: 12, color: !r.enabled ? '#94a3b8' : running ? '#16a34a' : '#b45309' }}>
                {!r.enabled ? '已停用' : running ? '消费中' : '未启动'}
              </span>
            </span>
          </Tooltip>
        )
      }
    },
    {
      title: '操作', key: 'op', width: 140,
      render: (_, r) => (
        <Space size={2}>
          <Tooltip title="测试连通性"><Button type="text" size="small" icon={<ApiOutlined />} onClick={() => test(r)} /></Tooltip>
          <Button type="text" size="small" icon={<EditOutlined />} disabled={!isAdmin} onClick={() => setEditKafka(r)} />
          <Popconfirm title="删除这个采集源？" onConfirm={() => removeKafka(r)}>
            <Button type="text" size="small" danger icon={<DeleteOutlined />} disabled={!isAdmin} />
          </Popconfirm>
        </Space>
      )
    }
  ]

  const sysItems = (data.items || []).filter((x) => x.kind !== 'api')
  const apiItems = (data.items || []).filter((x) => x.kind === 'api')
  // Docker / 飞牛应用包会把宿主机端口映射到容器 514（飞牛版为 5514），提示文案按对外端口展示。
  const hostSyslogPort = data.syslog_host_port || 0
  const syslogHintPort = hostSyslogPort || 514

  return (
    <>
      <Space style={{ marginBottom: 12 }} wrap>
        <Button type="primary" icon={<PlusOutlined />} disabled={!isAdmin}
          onClick={() => setEditIface({ protocol: 'udp', listen_host: '0.0.0.0', port: 514, enabled: true })}>
          新增采集接口
        </Button>
        <Button icon={<ApiOutlined />} disabled={!isAdmin}
          onClick={() => setEditAPI({ api_mode: 'push', format: 'auto', interval_sec: 60, encoding: 'utf-8', enabled: true })}>
          新增 API 采集
        </Button>
        <Button icon={<ThunderboltOutlined />} disabled={!isAdmin}
          onClick={() => setEditKafka({ format: 'auto', group_id: 'tmlens', enabled: true })}>
          新增 Kafka 源
        </Button>
        <Button type="text" icon={<ReloadOutlined />} onClick={load} />
        <Text type="secondary" style={{ fontSize: 12 }}>
          采集接口决定平台从哪些入口取日志：默认 UDP {syslogHintPort} 收 syslog；API 可由外部推送或平台主动拉取。
        </Text>
      </Space>

      <Card className="ll-card" size="small" title={<Space size={6}>
        Syslog 采集接口
        <HelpTip title="syslog 采集说明" width={420}>
          <div>设备无需安装程序，把 syslog 发到本机监听地址（默认 UDP / TCP {syslogHintPort}）即可，运行时新增接口无需重启。</div>
          {hostSyslogPort > 0 && hostSyslogPort !== 514 && <div>当前为容器部署：宿主机端口 {hostSyslogPort} 映射到容器内 514，设备请填写 {hostSyslogPort}。</div>}
          <div>报文里的 hostname 会成为设备名；解析时走统一规则库与告警规则。</div>
        </HelpTip>
      </Space>}
        extra={<Text type="secondary" style={{ fontSize: 11.5, fontWeight: 400 }}>运行时生效 · 无需重启</Text>}
        styles={{ body: { padding: 0 } }}>
        <Table
          size="small" rowKey="id" columns={ifaceCols} dataSource={sysItems} loading={loading}
          pagination={false}
          locale={{ emptyText: '还没有 syslog 采集接口，点「新增采集接口」添加一个' }}
        />
      </Card>

      <div style={{ height: 12 }} />

      <Card className="ll-card" size="small" title={<Space size={6}>
        API 采集接口
        <HelpTip title="通过 API 送日志" width={560}>
          <div>选「接收推送」时，平台生成专属地址，业务系统直接 POST 日志即可：</div>
          <div className="ll-mono" style={{ fontSize: 11, margin: '6px 0', padding: '6px 8px', borderRadius: 6, background: 'var(--ll-soft, #f8fbff)', wordBreak: 'break-all' }}>
            {`curl -X POST ${pubBase}/api/collect/ingest/<token> -H 'Content-Type: application/json' -d '{"hostname":"app-01","message":"hello","level":"info"}'`}
          </div>
          <div>支持单条 JSON、JSON 数组、{"{\"logs\":[...]}"} 包装、JSONL 以及 syslog / 纯文本；选「主动拉取」则由平台按间隔 GET 目标地址。</div>
        </HelpTip>
      </Space>}
        extra={<Text type="secondary" style={{ fontSize: 11.5, fontWeight: 400 }}>外部推送 / 平台拉取 · 无需重启</Text>}
        styles={{ body: { padding: 0 } }}>
        <Table
          size="small" rowKey="id" columns={apiCols} dataSource={apiItems} loading={loading}
          pagination={false}
          locale={{ emptyText: '还没有 API 采集接口，点「新增 API 采集」添加一个' }}
        />
      </Card>

      <div style={{ height: 12 }} />

      <Card className="ll-card" size="small" title={<Space size={6}>
        Kafka 采集源
        <HelpTip title="Kafka 消息格式" width={480}>
          <div>「自动识别」按 JSON → syslog → 纯文本的顺序尝试：JSON 会归一常见字段名（ts/time/@timestamp、hostname/host、message/msg、level/severity），syslog 走完整解析链（含厂商规则库），纯文本整条作为 message 入库。</div>
          <div>时间戳优先用消息自带的时间。</div>
        </HelpTip>
      </Space>}
        extra={<Text type="secondary" style={{ fontSize: 11.5, fontWeight: 400 }}>平台作为 consumer 拉取业务日志</Text>}
        styles={{ body: { padding: 0 } }}>
        <Table
          size="small" rowKey="id" columns={kafkaCols} dataSource={data.kafka || []} loading={loading}
          pagination={false}
          locale={{ emptyText: '还没有 Kafka 采集源' }}
        />
      </Card>

      {editIface && (
        <IfaceModal source={editIface} busy={busy} hostSyslogPort={hostSyslogPort} onClose={() => setEditIface(null)} onOk={saveIface} />
      )}
      {editAPI && (
        <APIModal source={editAPI} busy={busy} onClose={() => setEditAPI(null)} onOk={saveAPI} />
      )}
      {editKafka && (
        <KafkaModal source={editKafka} busy={busy} onClose={() => setEditKafka(null)} onOk={saveKafka}
          charsets={data.charsets || []} />
      )}
    </>
  )
}

// syslog 采集接口编辑弹窗
function IfaceModal({ source, busy, hostSyslogPort = 0, onClose, onOk }) {
  const [form] = Form.useForm()
  const isNew = !source.id
  useEffect(() => { form.setFieldsValue(source) }, [source])

  return (
    <Modal
      open title={isNew ? '新增采集接口' : `编辑接口 · ${source.name}`} width={560}
      onCancel={onClose} confirmLoading={busy} destroyOnClose
      onOk={async () => onOk(await form.validateFields())}
    >
      <Form form={form} layout="vertical" className="ll-form" style={{ marginTop: 12 }}>
        <Form.Item name="name" label="接口名称" rules={[{ required: true, message: '请填写接口名称' }]}>
          <Input placeholder="例如：防火墙 syslog 接收" maxLength={40} />
        </Form.Item>
        <Row gutter={12}>
          <Col span={8}>
            <Form.Item name="protocol" label="协议" rules={[{ required: true, message: '请选择协议' }]}>
              <Select options={[{ value: 'udp', label: 'UDP' }, { value: 'tcp', label: 'TCP' }]} />
            </Form.Item>
          </Col>
          <Col span={10}>
            <Form.Item name="listen_host" label="监听地址" extra="0.0.0.0 表示监听所有网卡">
              <Input className="ll-mono" placeholder="0.0.0.0" />
            </Form.Item>
          </Col>
          <Col span={6}>
            <Form.Item name="port" label="端口" rules={[{ required: true, message: '请填写端口' }]}
              extra={hostSyslogPort > 0 && hostSyslogPort !== 514 ? `容器内端口，宿主机对外 ${hostSyslogPort}` : undefined}>
              <InputNumber min={1} max={65535} style={{ width: '100%' }} placeholder="514" />
            </Form.Item>
          </Col>
        </Row>
        <Form.Item name="enabled" label="启用接口" valuePropName="checked"><Switch /></Form.Item>
        <Form.Item name="note" label="备注">
          <TextArea rows={2} placeholder="可选，说明这个接口接哪些设备的日志" />
        </Form.Item>
      </Form>
    </Modal>
  )
}

// API 采集接口编辑弹窗：接收推送 / 主动拉取两种模式
function APIModal({ source, busy, onClose, onOk }) {
  const [form] = Form.useForm()
  const { message } = AntApp.useApp()
  const pubBase = usePublicBase()
  const isNew = !source.id
  const mode = Form.useWatch('api_mode', form) || source.api_mode || 'push'
  useEffect(() => {
    form.setFieldsValue({
      ...source,
      api_mode: source.api_mode || 'push',
      format: source.format || 'auto',
      interval_sec: source.interval_sec || 60,
      encoding: source.encoding || 'utf-8'
    })
  }, [source])

  const endpoint = source.token ? `${pubBase}/api/collect/ingest/${source.token}` : ''

  return (
    <Modal
      open title={isNew ? '新增 API 采集' : `编辑 API 采集 · ${source.name}`} width={640}
      onCancel={onClose} confirmLoading={busy} destroyOnClose
      onOk={async () => onOk(await form.validateFields())}
    >
      <Form form={form} layout="vertical" className="ll-form" style={{ marginTop: 12 }}>
        <Row gutter={12}>
          <Col span={14}>
            <Form.Item name="name" label="接口名称" rules={[{ required: true, message: '请填写接口名称' }]}>
              <Input placeholder="例如：业务系统 API 日志" maxLength={40} />
            </Form.Item>
          </Col>
          <Col span={10}>
            <Form.Item name="api_mode" label="采集方式">
              <Select options={[{ value: 'push', label: '接收外部推送' }, { value: 'pull', label: '平台主动拉取' }]} />
            </Form.Item>
          </Col>
        </Row>

        {mode === 'push' ? (
          <Form.Item label="推送地址" extra="保存后自动生成；重置 Token 后旧地址立即失效">
            {endpoint ? (
              <Input
                readOnly className="ll-mono" value={endpoint}
                addonAfter={<Button type="link" size="small" onClick={() => {
                  navigator.clipboard?.writeText(endpoint)
                  message.success('已复制推送地址')
                }}>复制</Button>}
              />
            ) : <Text type="secondary">保存后生成专属地址</Text>}
          </Form.Item>
        ) : (
          <>
            <Form.Item name="url" label="拉取地址" rules={[{ required: true, message: '请填写拉取地址' }]}
              extra="支持用 {token} 占位符带入接口 Token">
              <Input className="ll-mono" placeholder="https://api.example.com/logs?token={token}" />
            </Form.Item>
            <Row gutter={12}>
              <Col span={8}>
                <Form.Item name="interval_sec" label="轮询间隔（秒）" extra="5 - 86400">
                  <InputNumber min={5} max={86400} style={{ width: '100%' }} />
                </Form.Item>
              </Col>
              <Col span={16}>
                <Form.Item name="headers" label="请求头"
                  extra={'JSON 对象或每行 "Key: value"，例如 Authorization: Bearer xxx'}>
                  <Input.TextArea rows={2} placeholder={'Authorization: Bearer xxx'} />
                </Form.Item>
              </Col>
            </Row>
          </>
        )}

        <Row gutter={12}>
          <Col span={8}>
            <Form.Item name="format" label="数据格式">
              <Select options={[
                { value: 'auto', label: '自动识别' },
                { value: 'json', label: 'JSON' },
                { value: 'syslog', label: 'Syslog' },
                { value: 'text', label: '纯文本' }
              ]} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="default_host" label="默认主机名" extra="报文中取不到时使用">
              <Input placeholder="app-cluster" maxLength={60} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="category" label="强制分类" extra="留空按解析结果">
              <Select allowClear placeholder="按解析结果" options={CATEGORY_OPTS} />
            </Form.Item>
          </Col>
        </Row>
        <Row gutter={12}>
          <Col span={12}>
            <Form.Item name="encoding" label="报文编码">
              <Select options={[
                { value: 'utf-8', label: 'UTF-8' },
                { value: 'gbk', label: 'GBK' },
                { value: 'gb18030', label: 'GB18030' }
              ]} />
            </Form.Item>
          </Col>
          <Col span={12}>
            <Form.Item name="enabled" label="启用接口" valuePropName="checked"><Switch /></Form.Item>
          </Col>
        </Row>
        <Form.Item name="note" label="备注"><TextArea rows={2} placeholder="可选，说明这个接口接哪些系统的日志" /></Form.Item>
      </Form>
    </Modal>
  )
}

function KafkaModal({ source, busy, onClose, onOk, charsets }) {
  const [form] = Form.useForm()
  const isNew = !source.id
  useEffect(() => { form.setFieldsValue(source) }, [source])

  return (
    <Modal
      open title={isNew ? '新增 Kafka 采集源' : `编辑采集源 · ${source.name}`} width={640}
      onCancel={onClose} confirmLoading={busy} destroyOnClose
      onOk={async () => onOk(await form.validateFields())}
    >
      <Form form={form} layout="vertical" className="ll-form">
        <Row gutter={12}>
          <Col span={12}>
            <Form.Item name="name" label="名称" rules={[{ required: true, message: '请填写名称' }]}>
              <Input placeholder="业务应用日志" maxLength={40} />
            </Form.Item>
          </Col>
          <Col span={6}>
            <Form.Item name="format" label="消息格式">
              <Select options={[
                { value: 'auto', label: '自动识别' },
                { value: 'json', label: 'JSON' },
                { value: 'syslog', label: 'Syslog' },
                { value: 'text', label: '纯文本' }
              ]} />
            </Form.Item>
          </Col>
          <Col span={6}>
            <Form.Item name="enabled" label="启用" valuePropName="checked">
              <Switch />
            </Form.Item>
          </Col>
        </Row>
        <Form.Item name="brokers" label="Broker 地址" rules={[{ required: true, message: '请填写 broker' }]}
          extra="多个用逗号分隔，例如 10.0.0.5:9092,10.0.0.6:9092">
          <Input className="ll-mono" placeholder="10.0.0.5:9092" />
        </Form.Item>
        <Row gutter={12}>
          <Col span={12}>
            <Form.Item name="topic" label="Topic" rules={[{ required: true, message: '请填写 topic' }]}>
              <Input className="ll-mono" placeholder="app-logs" />
            </Form.Item>
          </Col>
          <Col span={12}>
            <Form.Item name="group_id" label="消费组" extra="同一 group 的实例分摊分区；留空默认 tmlens">
              <Input className="ll-mono" placeholder="tmlens" />
            </Form.Item>
          </Col>
        </Row>
        <Row gutter={12}>
          <Col span={9}>
            <Form.Item name="default_host" label="默认主机名" extra="消息里取不到主机名时用它">
              <Input placeholder="app-cluster" maxLength={60} />
            </Form.Item>
          </Col>
          <Col span={7}>
            <Form.Item name="category" label="强制分类" extra="留空按解析结果">
              <Select allowClear placeholder="按解析结果" options={CATEGORY_OPTS} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="encoding" label="消息编码" extra="业务侧写 GBK 时必须改">
              <Select options={(charsets.length ? charsets : [{ key: 'utf-8', label: 'UTF-8' }])
                .map((c) => ({ value: c.key, label: c.label }))} />
            </Form.Item>
          </Col>
        </Row>
      </Form>
    </Modal>
  )
}

// ---------------------------------------------------------------- 接入指南
// 平台管理的接入指南已合并到这里：Agent 安装、syslog、直推、厂商配置统一从收发配置进入。
export function GuideTab({ port = '514' }) {
  const [copied, setCopied] = useState('')
  const [token, setToken] = useState('')
  const [st, setSt] = useState(null)
  const meta = useMeta()
  useEffect(() => {
    api('/settings').then((s) => setToken(s.enroll_token)).catch(() => {})
    const load = () => api('/syslog/status').then(setSt).catch(() => {})
    load()
    const t = setInterval(load, 15000)
    return () => clearInterval(t)
  }, [])

  const copy = (id, text) => { navigator.clipboard.writeText(text); setCopied(id); setTimeout(() => setCopied(''), 1500) }
  const s = (st && st.syslog) || {}
  // 容器 / 飞牛版：命令行与设备配置必须使用宿主机直连地址与对外映射端口，
  // 不能使用当前浏览器地址（飞牛桌面图标是统一网关子路径，curl 会被平台拦截）。
  const base = (meta && meta.public_base) || (window.location.origin + BASE)
  let hostName = window.location.hostname
  try { hostName = new URL(base).hostname || hostName } catch { /* 保留当前主机名 */ }
  const hostPort = (meta && meta.syslog_port) || 0
  const syslogPort = hostPort || (s.udp_addr || `0.0.0.0:${port}`).split(':').pop()
  const mappedPort = hostPort > 0 && String(hostPort) !== String((s.udp_addr || '').split(':').pop() || '')
  const running = !!s.enabled

  const installBlocks = [
    { id: 'linux', title: 'Linux（systemd）一键安装',
      code: `curl -fsSLk ${base}/install-agent.sh | sudo bash`,
      tip: '自动识别 x86_64 / arm64，安装到 /opt/loglens 并注册开机自启；-k 用于跳过自签证书校验。' },
    { id: 'win', title: 'Windows Server（管理员 PowerShell）',
      code: `powershell -NoProfile -ExecutionPolicy Bypass -Command "[Net.ServicePointManager]::ServerCertificateValidationCallback={$true}; iex (iwr '${base}/install-agent.ps1' -UseBasicParsing).Content"`,
      tip: '安装为计划任务并以 SYSTEM 运行，采集 Security / System / Application 事件日志；请在管理员 PowerShell 执行。' },
    { id: 'manual', title: 'macOS / 手动安装',
      code: `curl -fsSLk ${base}/download/loglens-agent-linux-amd64 -o loglens-agent\nchmod +x loglens-agent\nsudo ./loglens-agent -server ${base} -enroll-token ${token}`,
      tip: 'macOS 请换成 loglens-agent-darwin-arm64（Apple Silicon）或 darwin-amd64。' },
    { id: 'push', title: '日志直推（curl 示例）',
      code: `curl -X POST ${base}/api/agent/logs \\\n  -H "X-Agent-Token: <主机 Agent Token>" \\\n  -H "Content-Type: application/json" \\\n  -d '{"lines":[{"source":"myapp","line":"2026-12-03T10:00:00Z myhost myapp[1]: hello"}]}'`,
      tip: '适合容器与自研应用，无需安装 Agent。' }
  ]
  const vendorBlocks = [
    { id: 'hw', title: '华为 USG / S 系列交换机', code: `system-view\ninfo-center enable\ninfo-center loghost ${hostName}        # 默认 UDP ${syslogPort}\ninfo-center source default channel loghost log level informational` },
    { id: 'h3c', title: 'H3C / 新华三', code: `system-view\ninfo-center enable\ninfo-center loghost ${hostName}\ninfo-center source default loghost level informational` },
    { id: 'cisco', title: 'Cisco IOS / ASA', code: `logging host inside ${hostName}\nlogging trap informational\nlogging source-interface GigabitEthernet0/1\nlogging on` },
    { id: 'sangfor', title: '深信服 AF / AC', code: `# Web 控制台 → 系统 → 日志配置 → 外发日志（syslog）\n服务器地址：${hostName}    端口：${syslogPort}    协议：UDP\n日志类型：全部（安全日志 + 系统日志 + 流量日志）` },
    { id: 'forti', title: 'FortiGate', code: `config log syslogd setting\n    set status enable\n    set server "${hostName}"\n    set port ${syslogPort}\n    set facility local7\nend` },
    { id: 'ruijie', title: '锐捷 / 神州数码', code: `configure terminal\nlogging on\nlogging server ${hostName} ${syslogPort}\nlogging level informational` },
    { id: 'rsyslog', title: 'Linux 服务器（rsyslog 转发）', code: `# /etc/rsyslog.d/50-tmlens.conf\n*.* @@${hostName}:${syslogPort}\n# 重载\nsystemctl restart rsyslog` }
  ]
  const blockCard = (b) => (
    <Col xs={24} xl={12} key={b.id}>
      <Card size="small" className="ll-card" title={b.title}
        extra={<Button size="small" type="text" icon={<CopyOutlined />} onClick={() => copy(b.id, b.code)}>
          {copied === b.id ? '已复制' : ''}
        </Button>}>
        <pre className="ll-code" style={{ margin: 0 }}>{b.code}</pre>
        {b.tip && <Text type="secondary" style={{ fontSize: 12 }}>{b.tip}</Text>}
      </Card>
    </Col>
  )

  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <div className="ll-inline-tip">
        四种采集方式，按需选择
        <HelpTip title="四种采集方式">
          <div style={{ lineHeight: 1.9 }}>
            <b>1. Agent（推荐）</b>：单文件二进制，支持 Linux / Windows Server / macOS，采集 CPU、内存、磁盘、网卡接口、进程，并实时尾随系统日志。<br />
            <b>2. syslog 接收</b>：开放 {syslogPort}/UDP + {syslogPort}/TCP，交换机、防火墙、路由器、数据库、安全设备零安装直接推过来，走同一套解析链与告警规则。<br />
            <b>3. 日志直推</b>：任何系统可用 <code>curl -X POST /api/agent/logs</code> 携带 Agent Token 直接推送。<br />
            <b>4. 无 Agent（nmap）</b>：仅需网络可达，做存活探测、端口与服务指纹、MAC 厂商识别，适合资产盘点；在「资产管理 → 资产探测」里使用。
          </div>
        </HelpTip>
      </div>
      <Row gutter={[12, 12]}>{installBlocks.map(blockCard)}</Row>

      <Card size="small" className="ll-card"
        title={<Space size={10}>
          <span>syslog 接收（交换机 / 防火墙 / 数据库）</span>
          <span style={{ fontSize: 12, color: running ? '#16a34a' : '#94a3b8' }}>
            {running ? '运行中' : '未启用'}
          </span>
        </Space>}>
        <Space wrap size={16} style={{ fontSize: 12, color: '#64748b', marginBottom: 8 }}>
          <span>UDP 对外 {hostName}:{s.udp_addr ? syslogPort : '关闭'}</span>
          <span>TCP 对外 {hostName}:{s.tcp_addr ? syslogPort : '关闭'}</span>
          {mappedPort && <Tag color="orange" style={{ marginInlineEnd: 0 }}>宿主机 {syslogPort} → 容器内 {(s.udp_addr || '0.0.0.0:514').split(':').pop()}</Tag>}
          <span>接收 / 入库 {(s.received || 0).toLocaleString()} / {(s.inserted || 0).toLocaleString()}</span>
          <span>丢弃 {(s.dropped || 0).toLocaleString()}</span>
          <span>最后来源 {s.last_source_ip || '-'}</span>
        </Space>
        {!running && <Alert type="warning" showIcon style={{ marginBottom: 10 }}
          message="syslog 未启用"
          description="服务端启动参数加 -syslog-udp 0.0.0.0:514 -syslog-tcp 0.0.0.0:514，并确保 systemd 授予 CAP_NET_BIND_SERVICE。" />}
        <Text type="secondary" style={{ fontSize: 12 }}>
          设备无需安装任何程序，把日志推到本机 {hostName} 的 {syslogPort} 端口（UDP / TCP）即可；设备名取自报文里的 hostname。
        </Text>
        <Row gutter={[12, 12]} style={{ marginTop: 8 }}>
          {[
            { id: 'syslog-linux', title: 'Linux / 服务器（rsyslog 转发）', code: `echo '*.* @@${hostName}:${syslogPort}' | sudo tee /etc/rsyslog.d/99-tmlens.conf\nsudo systemctl restart rsyslog` },
            { id: 'syslog-test', title: '本机自测（RFC5424）', code: `logger -n ${hostName} -P ${syslogPort} -d "<134>1 - fw-test tmtest - - - 测试 syslog 接入"` }
          ].map(blockCard)}
        </Row>
      </Card>

      <div className="ll-inline-tip">
        多品牌混接时，先按厂商建台账，再用规则压噪音
        <HelpTip title="多品牌混接建议">
          同一网段里既有防火墙又有交换机时，用「源地址 / 网段」把设备分到不同登记名下；会话建立/拆除、配置读取这类高频低价值日志用正则规则丢弃，能省下大量存储。
        </HelpTip>
      </div>
      <Row gutter={[12, 12]}>{vendorBlocks.map(blockCard)}</Row>
    </Space>
  )
}

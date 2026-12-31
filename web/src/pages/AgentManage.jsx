import React, { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import {
  Card, Row, Col, Tabs, Form, Input, InputNumber, Button, Space, Tag,
  Table, Select, Switch, Typography, App as AntApp, Alert,
  Popconfirm, Tooltip, Checkbox
} from 'antd'
import {
  ReloadOutlined, SlidersOutlined, ThunderboltOutlined, SendOutlined,
  DeleteOutlined, HddOutlined, UpOutlined, StopOutlined
} from '@ant-design/icons'
import { api, fmtAgo } from '../api'
import HelpTip from '../components/HelpTip'
import AgentClient from './AgentClient'

const { Text, Paragraph } = Typography

// Agent 管理：在线主机批量运维（升级 / 重启 / 停止采集 / 卸载）+ 默认配置 + 客户端下载与远程安装。
// 从「平台管理 → Agent 配置」整体迁移到「收发配置 → Agent 管理」，能力与原页一致，
// 新增的主机列表直接复用 /api/hosts（只取 mode=agent），批量动作走 /api/agent/batch。
export default function AgentManage({ isAdmin }) {
  const [searchParams, setSearchParams] = useSearchParams()
  const raw = searchParams.get('sub')
  const sub = ['hosts', 'config', 'client'].includes(raw) ? raw : 'hosts'
  const setSub = (v) => {
    const next = new URLSearchParams(searchParams)
    next.set('sub', v)
    setSearchParams(next, { replace: true })
  }
  return (
    <Tabs className="ll-sub-tabs ll-agent-manage" size="small" type="card" style={{ marginTop: 4 }}
      activeKey={sub} onChange={setSub}
      items={[
        { key: 'hosts', label: '在线主机', children: <AgentHostList isAdmin={isAdmin} /> },
        { key: 'config', label: '默认配置', children: <AgentDefaults isAdmin={isAdmin} /> },
        { key: 'client', label: '客户端下载', children: <AgentClient /> }
      ]} />
  )
}

// ---------- 在线主机列表 + 批量运维 ----------
function AgentHostList({ isAdmin }) {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [selected, setSelected] = useState([])
  const [onlyOnline, setOnlyOnline] = useState(true)
  const [keyword, setKeyword] = useState('')
  const [batchBusy, setBatchBusy] = useState('')
  const { message } = AntApp.useApp()

  const load = async () => {
    setLoading(true)
    try {
      const d = await api('/hosts')
      const agents = (d.items || []).filter((h) => h.mode === 'agent')
      setRows(agents)
      // 选中的主机若已不在列表（被删除等），清掉避免批量时命中无效 id
      setSelected((prev) => prev.filter((id) => agents.some((h) => h.id === id)))
    } catch (e) { message.error(e.message) } finally { setLoading(false) }
  }
  useEffect(() => { load() }, [])

  const visible = rows.filter((h) => {
    if (onlyOnline && h.status !== 'online') return false
    if (!keyword.trim()) return true
    const k = keyword.trim().toLowerCase()
    return [h.asset_code, h.hostname, h.ip, h.os_name, h.agent_version]
      .some((v) => String(v || '').toLowerCase().includes(k))
  })

  const runBatch = async (action) => {
    if (!selected.length) return message.warning('先勾选要操作的主机')
    setBatchBusy(action)
    try {
      const r = await api('/agent/batch', { method: 'POST', body: { host_ids: selected, action } })
      message.success(r.message || '指令已下发')
      setSelected([])
      load()
    } catch (e) { message.error(e.message) } finally { setBatchBusy('') }
  }

  const columns = [
    {
      title: '资产名称', dataIndex: 'hostname', key: 'hostname', width: 180,
      render: (v, h) => (
        <div>
          <div style={{ fontWeight: 600 }}>{v || h.ip}</div>
          {h.asset_code && <Text type="secondary" style={{ fontSize: 11 }}>{h.asset_code}</Text>}
        </div>
      )
    },
    { title: 'IP 地址', dataIndex: 'ip', key: 'ip', width: 140, render: (v) => <span className="ll-mono">{v || '-'}</span> },
    {
      title: '状态', dataIndex: 'status', key: 'status', width: 96,
      render: (v, h) => v === 'online'
        ? <Tag color="green">在线</Tag>
        : <Tooltip title={h.last_seen ? `最后心跳 ${fmtAgo(h.last_seen)}` : '离线'}><Tag>离线</Tag></Tooltip>
    },
    {
      title: 'Agent 版本', dataIndex: 'agent_version', key: 'agent_version', width: 110,
      render: (v) => v ? <Text className="ll-mono" style={{ fontSize: 12 }}>v{v}</Text> : <Text type="secondary">未知</Text>
    },
    {
      title: '采集', dataIndex: 'agent_enabled', key: 'agent_enabled', width: 84,
      render: (v) => v === false ? <Tag color="default">已停止</Tag> : <Tag color="blue">运行中</Tag>
    },
    { title: '操作系统', dataIndex: 'os_name', key: 'os_name', width: 150, render: (v, h) => v || h.os || '-' },
    { title: 'CPU', dataIndex: 'cpu_pct', key: 'cpu_pct', width: 90, render: (v) => typeof v === 'number' ? `${Math.round(v)}%` : '-' },
    { title: '内存', dataIndex: 'mem_pct', key: 'mem_pct', width: 90, render: (v) => typeof v === 'number' ? `${Math.round(v)}%` : '-' },
    {
      title: '最后心跳', dataIndex: 'last_seen', key: 'last_seen', width: 130,
      render: (v) => v ? fmtAgo(v) : '-'
    }
  ]

  const onlineCount = rows.filter((h) => h.status === 'online').length

  return (
    <Card className="ll-card" size="small"
      title={<Space size={8}><HddOutlined /><span>在线主机</span>
        <HelpTip title="批量运维说明" width={420}>
          <div>勾选主机后可批量下发升级、重启、停止采集或卸载。升级 / 重启 / 卸载是指令，Agent 下次心跳拉取执行；离线主机会排队，上线后自动执行。</div>
          <div>「停止采集」立即生效：服务端不再接收该主机的日志与指标，Agent 进程仍在，可随时从主机详情恢复。</div>
          <div>只处理 Agent 接入的主机；平台未备好对应系统 Agent 包时，该主机自动跳过。</div>
        </HelpTip>
      </Space>}
      extra={<Space size={8}>
        <Text type="secondary" style={{ fontSize: 12 }}>Agent 主机 {rows.length} 台 · 在线 {onlineCount} 台</Text>
        <Button size="small" icon={<ReloadOutlined />} onClick={load} loading={loading}>刷新</Button>
      </Space>}>
      <Space wrap size={8} style={{ marginBottom: 12 }}>
        <Checkbox checked={onlyOnline} onChange={(e) => setOnlyOnline(e.target.checked)}>只看在线</Checkbox>
        <Input.Search allowClear placeholder="按名称 / 资产编号 / IP / 系统 / 版本筛选"
          value={keyword} onChange={(e) => setKeyword(e.target.value)} style={{ width: 320 }} />
        <Text type="secondary" style={{ fontSize: 12 }}>已选 {selected.length} 台</Text>
      </Space>
      <Space wrap size={8} style={{ marginBottom: 12 }}>
        <Tooltip title="批量下发升级指令，Agent 心跳拉取后自动升级到平台当前版本">
          <Button type="primary" icon={<UpOutlined />} loading={batchBusy === 'upgrade'}
            disabled={!isAdmin || !selected.length} onClick={() => runBatch('upgrade')}>批量升级</Button>
        </Tooltip>
        <Button icon={<ReloadOutlined />} loading={batchBusy === 'restart'}
          disabled={!isAdmin || !selected.length} onClick={() => runBatch('restart')}>批量重启</Button>
        <Popconfirm title="停止所选主机的采集？" description="服务端将不再接收这些主机的日志与指标，可在主机详情随时恢复。"
          onConfirm={() => runBatch('stop')} okButtonProps={{ disabled: !isAdmin }}>
          <Button icon={<StopOutlined />} loading={batchBusy === 'stop'}
            disabled={!isAdmin || !selected.length}>停止采集</Button>
        </Popconfirm>
        <Popconfirm title="卸载所选主机的 Agent？" description="指令下发后由 Agent 心跳执行，卸载后停止上报，历史数据保留。"
          onConfirm={() => runBatch('uninstall')} okText="卸载"
          okButtonProps={{ danger: true, disabled: !isAdmin }}>
          <Button danger icon={<DeleteOutlined />} loading={batchBusy === 'uninstall'}
            disabled={!isAdmin || !selected.length}>批量卸载</Button>
        </Popconfirm>
        {!isAdmin && <Text type="secondary" style={{ fontSize: 12 }}>仅管理员可批量操作</Text>}
      </Space>
      <Table className="ll-table" size="small" rowKey="id" loading={loading}
        dataSource={visible} columns={columns} scroll={{ x: 1080 }}
        pagination={{ pageSize: 10, showSizeChanger: false, size: 'small', showTotal: (t) => `共 ${t} 台` }}
        rowSelection={{
          selectedRowKeys: selected,
          onChange: (keys) => setSelected(keys.map(String)),
          getCheckboxProps: (h) => ({ disabled: h.status !== 'online' })
        }}
        locale={{ emptyText: onlyOnline ? '当前没有在线的 Agent 主机' : '还没有 Agent 主机接入' }} />
    </Card>
  )
}

// ---------- 默认配置 / 熔断 / 下发 / 平台策略（原 Agent 配置） ----------
function AgentDefaults({ isAdmin }) {
  const [form] = Form.useForm()
  const [policyForm] = Form.useForm()
  const breakerOn = Form.useWatch('breaker_enabled', form)
  const [data, setData] = useState(null)
  const [busy, setBusy] = useState('')
  const { message } = AntApp.useApp()

  const fill = (s) => {
    const cfg = s.agent_defaults || {}
    const b = cfg.breaker || {}
    form.setFieldsValue({
      interval_sec: cfg.interval_sec ?? 10,
      heartbeat_sec: cfg.heartbeat_sec ?? 30,
      log_paths: (cfg.log_paths || []).join('\n'),
      journal_enabled: !!cfg.journal?.enabled,
      journal_units: cfg.journal?.units || [],
      windows_events: cfg.windows_events || [],
      breaker_enabled: b.enabled ?? true,
      cpu_pct: b.cpu_pct ?? 90,
      mem_pct: b.mem_pct ?? 90,
      net_pct: b.net_pct ?? 80,
      net_ref_mbps: b.net_ref_mbps ?? 1000,
      hold_sec: b.hold_sec ?? 120,
      slow_sec: b.slow_sec ?? 30
    })
    policyForm.setFieldsValue({
      offline_after: s.offline_after ?? 120,
      webhook_url: s.webhook_url || ''
    })
  }

  const load = async () => {
    const s = await api('/settings')
    setData(s)
    fill(s)
  }
  useEffect(() => { load().catch((e) => message.error(e.message)) }, [])

  const collect = () => {
    const v = form.getFieldsValue()
    return {
      interval_sec: v.interval_sec,
      heartbeat_sec: v.heartbeat_sec,
      log_paths: (v.log_paths || '').split('\n').map((x) => x.trim()).filter(Boolean),
      journal: { enabled: !!v.journal_enabled, units: v.journal_units || [] },
      windows_events: v.windows_events || [],
      breaker: {
        enabled: !!v.breaker_enabled,
        cpu_pct: v.cpu_pct, mem_pct: v.mem_pct, net_pct: v.net_pct,
        net_ref_mbps: v.net_ref_mbps, hold_sec: v.hold_sec, slow_sec: v.slow_sec
      }
    }
  }

  const save = async (apply) => {
    await form.validateFields()
    setBusy(apply ? 'apply' : 'save')
    try {
      await api('/settings', { method: 'PUT', body: { agent_defaults: collect() } })
      if (apply) {
        const r = await api('/agent/defaults/apply', { method: 'POST', body: {} })
        message.success(`已保存并下发到 ${r.queued} 台 Agent${r.offline ? `（${r.offline} 台离线，上线后自动应用）` : ''}`)
      } else {
        message.success('默认配置已保存，新安装的 Agent 会直接沿用')
      }
      load()
    } catch (e) { message.error(e.message) } finally { setBusy('') }
  }

  const savePolicy = async () => {
    await policyForm.validateFields()
    setBusy('policy')
    try {
      await api('/settings', { method: 'PUT', body: policyForm.getFieldsValue() })
      message.success('平台策略已保存')
    } catch (e) { message.error(e.message) } finally { setBusy('') }
  }

  if (!data) return null
  const hosts = data.agent_hosts || {}

  return (
    <Space direction="vertical" size={14} style={{ width: '100%', marginTop: 8 }}>
      <Form form={form} layout="vertical" disabled={!isAdmin}>
        <Row gutter={[16, 16]}>
          <Col xs={24} xl={13}>
            <Card className="ll-card" size="small"
              title={<Space size={8}><SlidersOutlined />默认采集配置</Space>}
              extra={<Tag bordered={false}>新装 Agent 自动沿用</Tag>}>
              <Row gutter={12}>
                <Col span={12}>
                  <Form.Item name="interval_sec" label="指标采集间隔">
                    <InputNumber min={2} max={3600} style={{ width: '100%' }} addonAfter="秒" />
                  </Form.Item>
                </Col>
                <Col span={12}>
                  <Form.Item name="heartbeat_sec" label="心跳间隔">
                    <InputNumber min={10} max={3600} style={{ width: '100%' }} addonAfter="秒" />
                  </Form.Item>
                </Col>
              </Row>
              <Form.Item name="log_paths" label="日志文件路径"
                extra="每行一个绝对路径；留空时由 Agent 按操作系统采集默认系统日志">
                <Input.TextArea rows={3}
                  placeholder={'/var/log/syslog\n/var/log/auth.log\n/var/log/nginx/access.log'}
                  style={{ fontFamily: 'ui-monospace, Menlo, monospace', fontSize: 12 }} />
              </Form.Item>
              <Row gutter={12}>
                <Col span={10}>
                  <Form.Item name="journal_enabled" label="systemd journal" valuePropName="checked"
                    extra="Linux 主机可读 journal">
                    <Switch checkedChildren="开启" unCheckedChildren="关闭" />
                  </Form.Item>
                </Col>
                <Col span={14}>
                  <Form.Item name="journal_units" label="journal 单元"
                    extra="留空表示全部；如 sshd、nginx">
                    <Select mode="tags" placeholder="sshd, nginx" tokenSeparators={[',', ' ']}
                      open={false} suffixIcon={null} />
                  </Form.Item>
                </Col>
              </Row>
              <Form.Item name="windows_events" label="Windows 事件日志"
                extra="仅 Windows 主机生效，默认采集安全 / 系统 / 应用三类">
                <Select mode="tags" placeholder="Security, System, Application"
                  options={['Security', 'System', 'Application'].map((v) => ({ value: v, label: v }))} />
              </Form.Item>
            </Card>
          </Col>

          <Col xs={24} xl={11}>
            <Card className="ll-card" size="small"
              title={<Space size={8}><ThunderboltOutlined />熔断保护
                <HelpTip title="熔断保护说明">
                  超过任一阈值即熔断，避免采集把主机压垮。熔断期间 Agent 暂停日志上报、指标采集降频，心跳继续；负载回落并保持设定时长后自动恢复。丢弃的条数会随心跳上报，可在主机详情查看。
                </HelpTip>
              </Space>}
              extra={<Tag bordered={false} color={breakerOn === false ? 'default' : 'green'}>{breakerOn === false ? '已关闭' : '已启用'}</Tag>}>
              <Form.Item name="breaker_enabled" label="启用熔断保护" valuePropName="checked"
                extra="关闭后 Agent 不再自我保护，只按固定间隔采集">
                <Switch checkedChildren="启用" unCheckedChildren="关闭" />
              </Form.Item>
              <div className="ll-brk-grid">
                {[
                  { k: 'cpu_pct', label: 'CPU 使用率' },
                  { k: 'mem_pct', label: '内存使用率' },
                  { k: 'net_pct', label: '网络使用率' }
                ].map((it) => (
                  <div className="ll-brk-cell" key={it.k}>
                    <div className="ll-brk-label">{it.label}</div>
                    <Form.Item name={it.k} noStyle>
                      <InputNumber min={1} max={100} addonAfter="%" className="ll-brk-input"
                        disabled={!isAdmin || !breakerOn} />
                    </Form.Item>
                  </div>
                ))}
              </div>
              <Form.Item name="net_ref_mbps" label="网络参考带宽"
                extra="把网卡收发速率折算成百分比的分母，按主机网卡实际带宽填写">
                <InputNumber min={1} max={100000} style={{ width: 180 }} addonAfter="Mbps"
                  disabled={!isAdmin || !breakerOn} />
              </Form.Item>
              <Row gutter={12}>
                <Col span={12}>
                  <Form.Item name="hold_sec" label="熔断保持时长"
                    extra="触发后至少保持这么久再评估，防止抖动">
                    <InputNumber min={10} max={3600} style={{ width: '100%' }} addonAfter="秒"
                      disabled={!isAdmin || !breakerOn} />
                  </Form.Item>
                </Col>
                <Col span={12}>
                  <Form.Item name="slow_sec" label="熔断期采集间隔"
                    extra="熔断期间指标降频到该间隔">
                    <InputNumber min={5} max={3600} style={{ width: '100%' }} addonAfter="秒"
                      disabled={!isAdmin || !breakerOn} />
                  </Form.Item>
                </Col>
              </Row>
            </Card>
          </Col>
        </Row>
      </Form>

      <Card className="ll-card" size="small"
        title={<Space size={8}><SendOutlined />下发与生效</Space>}
        extra={<Text type="secondary" style={{ fontSize: 12 }}>
          Agent 主机 {hosts.total || 0} 台 · 在线 {hosts.online || 0} 台
          {hosts.breaker_open ? ` · 熔断中 ${hosts.breaker_open} 台` : ''}
        </Text>}>
        <Alert type="warning" showIcon style={{ marginBottom: 12 }}
          message="默认配置只对新安装的 Agent 自动生效"
          description={
            <span style={{ fontSize: 12.5 }}>
              已经在跑的主机需要点「下发到全部」才会更新：指令随心跳拉取，Agent 会重写本地配置并重启（采集中断数秒）。
              旧版 Agent 只应用采集间隔与日志路径，
              {hosts.legacy ? `当前有 ${hosts.legacy} 台低于 1.0.2，熔断参数不会生效，建议先升级。` : '当前全部 Agent 均支持熔断参数。'}
            </span>
          } />
        <Space wrap size={8}>
          <Button type="primary" icon={<SendOutlined />} loading={busy === 'apply'}
            disabled={!isAdmin || !hosts.total} onClick={() => save(true)}>
            保存并下发到全部 Agent
          </Button>
          <Button loading={busy === 'save'} disabled={!isAdmin} onClick={() => save(false)}>
            仅保存默认值
          </Button>
          <Button icon={<ReloadOutlined />} onClick={() => load()} disabled={!!busy}>重新读取</Button>
          {!isAdmin && <Text type="secondary" style={{ fontSize: 12 }}>仅管理员可修改或下发</Text>}
        </Space>
      </Card>

      <Card className="ll-card" size="small" title="离线判定与告警推送"
        extra={<Text type="secondary" style={{ fontSize: 12 }}>平台侧策略，与 Agent 无关</Text>}>
        <Form form={policyForm} layout="vertical" disabled={!isAdmin}>
          <Row gutter={16}>
            <Col xs={24} md={8}>
              <Form.Item name="offline_after" label="主机离线判定"
                extra="心跳超过该时间未上报即判定离线并触发告警">
                <InputNumber min={30} max={3600} style={{ width: 160 }} addonAfter="秒" />
              </Form.Item>
            </Col>
            <Col xs={24} md={16}>
              <Form.Item name="webhook_url" label="告警 Webhook"
                extra="支持企业微信 / 钉钉 / 飞书机器人地址，或任意接收 JSON 的 HTTP 端点">
                <Input placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..." />
              </Form.Item>
            </Col>
          </Row>
          <Button type="primary" onClick={savePolicy} loading={busy === 'policy'} disabled={!isAdmin}>
            保存平台策略
          </Button>
        </Form>
      </Card>
    </Space>
  )
}

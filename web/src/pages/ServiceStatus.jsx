import React, { useEffect, useState } from 'react'
import {
  Card, Row, Col, Progress, Table, Tag, Space, Typography, Button, Modal, Input,
  App as AntApp, Alert, Tooltip
} from 'antd'
import {
  ReloadOutlined, DashboardOutlined, CloudServerOutlined, GlobalOutlined,
  HddOutlined, CheckCircleOutlined, CloseCircleOutlined,
  SafetyCertificateOutlined, PoweroffOutlined, RedoOutlined, HeartOutlined,
  SyncOutlined, ExclamationCircleOutlined
} from '@ant-design/icons'
import { api, fmtBytes, fmtTime } from '../api'

const { Text } = Typography

// 资源占用仪表盘：颜色随水位变化，和总览页的告警口径一致。
function GaugeCard({ title, value, detail, icon }) {
  const pct = Math.max(0, Math.min(100, Number(value || 0)))
  const tone = pct >= 90 ? '#dc2626' : pct >= 75 ? '#f59e0b' : '#2563eb'
  const shown = pct > 0 && pct < 1 ? 1 : pct
  return (
    <Card className="ll-card" size="small"
      title={<Space size={8}>{icon}<span>{title}</span></Space>}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', gap: 24, minHeight: 148 }}>
        <Progress
          type="dashboard" percent={shown} size={132} strokeColor={tone}
          format={() => (
            <div style={{ textAlign: 'center' }}>
              <div style={{ fontSize: 22, fontWeight: 600, color: tone }}>
                {pct > 0 && pct < 1 ? '<1%' : `${Math.round(pct)}%`}
              </div>
              <div style={{ fontSize: 10, color: '#98a2b3' }}>{title}</div>
            </div>
          )}
        />
        <div style={{ fontSize: 12, color: '#475569', lineHeight: 2.1 }}>{detail}</div>
      </div>
    </Card>
  )
}

export default function ServiceStatus() {
  const { message, modal } = AntApp.useApp()
  const [data, setData] = useState(null)
  const [loading, setLoading] = useState(false)
  const [last, setLast] = useState(null)
  const [failed, setFailed] = useState(false)
  const [busy, setBusy] = useState('')
  const [inspect, setInspect] = useState(null)
  const [powerOpen, setPowerOpen] = useState('') // shutdown | reboot
  const [sudoPwd, setSudoPwd] = useState('')

  const load = () => {
    setLoading(true)
    api('/system/health')
      .then((d) => { setData(d); setLast(new Date()); setFailed(false) })
      .catch(() => setFailed(true))
      .finally(() => setLoading(false))
  }
  useEffect(() => {
    load()
    const timer = setInterval(load, 5000)
    return () => clearInterval(timer)
  }, [])

  const r = data?.resources || {}
  // 磁盘用量很小时 hoststat 的 1 位小数会取整成 0，这里按字节重算真实占比
  const diskPct = r.disk_total
    ? (Number(r.disk_used || 0) / Number(r.disk_total)) * 100
    : Number(r.disk_pct || 0)
  const services = data?.services || []
  const abnormal = services.filter((x) => x.status !== '正常').length

  // 重载单个组件
  const reloadComponent = async (name) => {
    setBusy(name)
    try {
      const res = await api('/system/component/reload', { method: 'POST', body: { name } })
      message.success(res.detail || `${name} 已重载`)
      load()
    } catch (e) {
      message.error(e.message)
    } finally {
      setBusy('')
    }
  }

  // 一键巡检：弹出结果面板
  const runInspect = async () => {
    setBusy('inspect')
    try {
      const res = await api('/system/inspect', { method: 'POST' })
      setInspect(res)
    } catch (e) {
      message.error(e.message)
    } finally {
      setBusy('')
    }
  }

  // 服务重启：二次确认后执行
  const restartService = () => {
    modal.confirm({
      title: '重启平台服务？',
      icon: <ExclamationCircleOutlined />,
      content: '服务将在 3 秒后重启，页面会短暂中断（约十秒），正在接收的日志可能受影响。确认继续？',
      okText: '确认重启', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try {
          const res = await api('/system/service/restart', { method: 'POST' })
          message.success(res.message)
          // 等服务起来后自动刷新
          setTimeout(() => { load(); message.info('服务已重启，如仍无法访问请稍候刷新') }, 12000)
        } catch (e) {
          message.error(e.message)
        }
      }
    })
  }

  // 关机 / 主机重启：必须输入系统管理员密码
  const openPower = (action) => { setPowerOpen(action); setSudoPwd('') }
  const execPower = async () => {
    if (!sudoPwd) { message.warning('请输入系统管理员密码'); return }
    setBusy('power')
    try {
      const res = await api('/system/host/power', {
        method: 'POST', body: { action: powerOpen, password: sudoPwd }
      })
      message.success(res.message)
      setPowerOpen('')
      setSudoPwd('')
    } catch (e) {
      message.error(e.message)
      setSudoPwd('')
    } finally {
      setBusy('')
    }
  }

  const cols = [
    {
      title: '组件 / 服务', dataIndex: 'name', width: 210,
      render: (v, row) => (
        <Space size={8}>
          <span style={{
            display: 'inline-block', width: 8, height: 8, borderRadius: '50%',
            background: row.status === '正常' ? '#16a34a' : '#dc2626'
          }} />
          <span style={{ fontWeight: 500 }}>{v}</span>
        </Space>
      )
    },
    {
      title: '运行状态', dataIndex: 'status', width: 110,
      render: (v) => (
        <Tag color={v === '正常' ? 'green' : 'red'} icon={v === '正常' ? <CheckCircleOutlined /> : <CloseCircleOutlined />}>
          {v}
        </Tag>
      )
    },
    {
      title: '说明', dataIndex: 'detail',
      render: (v) => <Text type="secondary" style={{ fontSize: 12 }}>{v || '-'}</Text>
    },
    {
      title: '操作', key: 'action', width: 96, align: 'center',
      render: (_, row) => (
        <Tooltip title="重新加载该组件配置，不中断其它服务">
          <Button size="small" type="link" icon={<SyncOutlined />}
            loading={busy === row.name}
            onClick={() => reloadComponent(row.name)}>
            重载
          </Button>
        </Tooltip>
      )
    }
  ]

  return (
    <div className="ll-status-page">
      {/* 顶部运维操作区 */}
      <Card className="ll-card" size="small" style={{ marginBottom: 14 }}
        title={<Space size={8}><SafetyCertificateOutlined /><span>运维操作</span></Space>}>
        <Space wrap size={10}>
          <Button icon={<HeartOutlined />} loading={busy === 'inspect'} onClick={runInspect}>
            一键巡检
          </Button>
          <Button icon={<RedoOutlined />} loading={busy === 'restart'} onClick={restartService}>
            重启服务
          </Button>
          <Button danger icon={<ReloadOutlined />} onClick={() => openPower('reboot')}>
            主机重启
          </Button>
          <Button danger icon={<PoweroffOutlined />} onClick={() => openPower('shutdown')}>
            关机
          </Button>
          <Text type="secondary" style={{ fontSize: 11, marginLeft: 6 }}>
            主机重启 / 关机会中断整个平台，需输入系统管理员密码确认
          </Text>
        </Space>
      </Card>

      <Row gutter={[14, 14]}>
        <Col xs={24} sm={12} xl={6}>
          <GaugeCard
            title="CPU 使用率" value={r.cpu_pct} icon={<DashboardOutlined />}
            detail={<>
              <div>核心数：{r.cores ?? '-'}</div>
              <div>主机：{r.hostname || '-'}</div>
              <div>运行时长：{r.uptime_s != null ? `${Math.floor(r.uptime_s / 3600)} 时 ${Math.floor((r.uptime_s % 3600) / 60)} 分` : '-'}</div>
            </>}
          />
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <GaugeCard
            title="内存使用率" value={r.mem_pct} icon={<CloudServerOutlined />}
            detail={<>
              <div>已用：{fmtBytes(r.mem_used)}</div>
              <div>总量：{fmtBytes(r.mem_total)}</div>
              <div>剩余：{fmtBytes(Math.max(0, (r.mem_total || 0) - (r.mem_used || 0)))}</div>
            </>}
          />
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <GaugeCard
            title="磁盘使用率" value={diskPct} icon={<HddOutlined />}
            detail={<>
              <div>挂载点：{r.disk_mount || '-'}</div>
              <div>已用：{fmtBytes(r.disk_used)}</div>
              <div>总量：{fmtBytes(r.disk_total)}</div>
              <div>剩余：{fmtBytes(Math.max(0, (r.disk_total || 0) - (r.disk_used || 0)))}</div>
              <div style={{ borderTop: '1px dashed var(--ll-border)', marginTop: 4, paddingTop: 4 }}>
                读 {fmtBytes(r.disk_read_bps)}/s · 写 {fmtBytes(r.disk_write_bps)}/s
              </div>
            </>}
          />
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <GaugeCard
            title="网络使用率" value={r.net_pct} icon={<GlobalOutlined />}
            detail={<>
              <div>下行：{fmtBytes(r.net_rx_bps)}/s</div>
              <div>上行：{fmtBytes(r.net_tx_bps)}/s</div>
              <div>统计口径：物理网卡合计</div>
            </>}
          />
        </Col>
      </Row>

      <Card
        className="ll-card" size="small" style={{ marginTop: 14 }}
        title={<Space size={10}>
          <CloudServerOutlined />
          <span>组件与服务状态</span>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {services.length ? `共 ${services.length} 项${abnormal ? ` · ${abnormal} 项异常` : ' · 全部正常'}` : ''}
          </Text>
        </Space>}
        extra={
          <Space size={10}>
            <Text type="secondary" style={{ fontSize: 12 }}>
              {failed ? '获取状态失败' : last ? `更新于 ${fmtTime(last)}` : '正在获取…'}
            </Text>
            <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={load}>刷新</Button>
          </Space>
        }
        styles={{ body: { padding: 0 } }}
      >
        <Table
          size="small" rowKey="name" columns={cols} dataSource={services}
          loading={loading} pagination={false}
        />
      </Card>

      <Text type="secondary" style={{ fontSize: 11, display: 'block', marginTop: 10 }}>
        资源与服务状态每 5 秒自动刷新；磁盘读写为实测速率，网络使用率按网卡标称速率估算，非实测上限。
      </Text>

      {/* 一键巡检结果 */}
      <Modal
        open={!!inspect} onCancel={() => setInspect(null)} width={560}
        title={<Space size={8}><HeartOutlined />一键巡检结果</Space>}
        footer={<Button type="primary" onClick={() => setInspect(null)}>关闭</Button>}
        destroyOnClose
      >
        {inspect && (
          <>
            <Alert
              type={inspect.all_ok ? 'success' : 'warning'}
              showIcon
              message={inspect.all_ok ? '全部正常' : `发现 ${inspect.total - inspect.pass} 项异常`}
              description={`共检查 ${inspect.total} 项，通过 ${inspect.pass} 项 · ${fmtTime(inspect.finished_at)}`}
              style={{ marginBottom: 14 }}
            />
            <div className="ll-inspect-list">
              {(inspect.checks || []).map((c) => (
                <div key={c.name} className="ll-inspect-row">
                  {c.ok ? <CheckCircleOutlined style={{ color: '#16a34a' }} />
                    : <CloseCircleOutlined style={{ color: '#dc2626' }} />}
                  <b>{c.name}</b>
                  <span>{c.detail}</span>
                </div>
              ))}
            </div>
          </>
        )}
      </Modal>

      {/* 关机 / 主机重启：系统管理员密码确认 */}
      <Modal
        open={!!powerOpen} onCancel={() => { setPowerOpen(''); setSudoPwd('') }}
        title={
          <Space size={8} style={{ color: '#dc2626' }}>
            <ExclamationCircleOutlined />
            {powerOpen === 'shutdown' ? '关闭主机' : '重启主机'}
          </Space>
        }
        okText={powerOpen === 'shutdown' ? '确认关机' : '确认重启'}
        okButtonProps={{ danger: true, loading: busy === 'power' }}
        cancelText="取消"
        onOk={execPower}
        destroyOnClose
      >
        <Alert
          type="error" showIcon style={{ marginBottom: 14 }}
          message="此操作会中断整个平台"
          description="执行后 TmLens 服务及这台主机上的所有服务都会停止/重启，所有正在接收的日志将中断。请确认已通知相关用户。"
        />
        <div style={{ marginBottom: 6, fontSize: 13 }}>
          请输入<b>系统管理员密码</b>（sudo 密码）以确认执行：
        </div>
        <Input.Password
          value={sudoPwd} onChange={(e) => setSudoPwd(e.target.value)}
          placeholder="系统管理员密码" autoFocus
          onPressEnter={execPower}
        />
        <Text type="secondary" style={{ fontSize: 11, display: 'block', marginTop: 8 }}>
          密码仅用于向系统验证你的管理员身份，不会保存或记录。
        </Text>
      </Modal>
    </div>
  )
}

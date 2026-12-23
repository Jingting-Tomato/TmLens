import React, { useEffect, useMemo, useState } from 'react'
import {
  Card, Row, Col, Form, Input, Button, Table, Tag, Space, Alert, App as AntApp,
  Typography, Empty, Tooltip, Badge, Switch, Popconfirm
} from 'antd'
import { RadarChartOutlined, ReloadOutlined, CheckOutlined } from '@ant-design/icons'
import { api, fmtTime, fmtAgo } from '../api'

const { Text } = Typography

const SAMPLE = '10.0.0.0/24'
const DEFAULT_PORTS = '22,80,443,445,3306,3389,5432,6379,8080,8443,27017'

export default function Assets() {
  const [form] = Form.useForm()
  const [jobs, setJobs] = useState([])
  const [assets, setAssets] = useState([])
  const [sources, setSources] = useState([])      // 台账，用于判断探测结果是否已确认
  const [loading, setLoading] = useState(false)
  const [scanning, setScanning] = useState(false)
  const [nmapInfo, setNmapInfo] = useState({ nmap: true, nmap_version: '' })
  const [onlyPending, setOnlyPending] = useState(false)
  const [busyIp, setBusyIp] = useState('')
  const { message } = AntApp.useApp()

  const load = async () => {
    setLoading(true)
    try {
      const [j, a, s] = await Promise.all([api('/scans'), api('/assets'), api('/syslog/sources')])
      setJobs(j.items || [])
      setNmapInfo({ nmap: j.nmap, nmap_version: j.nmap_version })
      setAssets(a.items || [])
      setSources(s.sources || [])
    } catch (e) { message.error(e.message) } finally { setLoading(false) }
  }

  // 台账里已占用的 IP（含 CIDR 网段），用于标记"已确认"
  const takenIps = useMemo(() => {
    const ips = new Set()
    ;(sources || []).forEach((s) => {
      if (!s.match_ip) return
      String(s.match_ip).split(/[,\n]/).map((x) => x.trim()).filter(Boolean).forEach((x) => ips.add(x))
    })
    return ips
  }, [sources])

  const isConfirmed = (ip) => {
    if (!ip || !takenIps.size) return false
    // 精确匹配或命中台账里的 CIDR 网段
    for (const cidr of takenIps) {
      if (cidr === ip) return true
      if (cidr.includes('/')) {
        const [net, bits] = cidr.split('/')
        const mask = parseInt(bits, 10)
        if (!Number.isNaN(mask)) {
          const toInt = (s) => s.split('.').reduce((n, o) => (n << 8) | (Number(o) & 255), 0) >>> 0
          const ipInt = toInt(ip)
          const netInt = toInt(net)
          const m = mask === 0 ? 0 : (0xffffffff << (32 - mask)) >>> 0
          if ((ipInt & m) === (netInt & m)) return true
        }
      }
    }
    return false
  }

  // 按"只看未确认"过滤
  const shownAssets = useMemo(
    () => (onlyPending ? assets.filter((a) => !isConfirmed(a.ip)) : assets),
    [assets, onlyPending, takenIps]
  )
  const pendingCount = useMemo(() => assets.filter((a) => !isConfirmed(a.ip)).length, [assets, takenIps])

  const confirmAsset = async (r) => {
    setBusyIp(r.ip)
    try {
      await api('/syslog/sources', {
        method: 'POST',
        body: {
          name: r.hostname || r.ip,
          match_ip: r.ip,
          match_host: r.hostname || '',
          source_type: 'other',
          kind: 'server',
          encoding: 'utf-8',
          category: '',
          note: `由资产探测确认（${r.os_guess || '系统未知'}${r.vendor ? ' · ' + r.vendor : ''}）`
        }
      })
      message.success(`已确认 ${r.hostname || r.ip} 为资产`)
      load()
    } catch (e) { message.error(e.message) } finally { setBusyIp('') }
  }

  useEffect(() => {
    load()
    const t = setInterval(() => api('/scans').then((j) => setJobs(j.items || [])).catch(() => {}), 5000)
    return () => clearInterval(t)
  }, [])

  const startScan = async (v) => {
    setScanning(true)
    try {
      await api('/scans', { method: 'POST', body: v })
      message.success('扫描任务已提交，结果会在下方任务列表刷新')
      form.setFieldValue('target', v.target)
      setTimeout(load, 1200)
    } catch (e) { message.error(e.message) } finally { setScanning(false) }
  }

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      {!nmapInfo.nmap && (
        <Alert type="error" showIcon message="服务器未安装 nmap，无 Agent 扫描不可用"
          description="当前离线包缺少 nmap 依赖，请使用完整离线安装包重新执行 install.sh 或 update.sh。" />
      )}

      <Row gutter={[14, 14]}>
        <Col xs={24} xl={9}>
          <Card className="ll-card" size="small" title={<Space><RadarChartOutlined />新建扫描任务</Space>}>
            <Form form={form} layout="vertical" onFinish={startScan}
              initialValues={{ target: SAMPLE, ports: DEFAULT_PORTS, args: '-sV' }}>
              <Form.Item name="target" label="扫描目标" rules={[{ required: true, message: '请输入 IP 或网段' }]}
                extra="支持单个 IP、CIDR（10.0.0.0/24）、逗号分隔列表">
                <Input placeholder={SAMPLE} />
              </Form.Item>
              <Form.Item name="ports" label="端口范围" extra="留空使用常用端口；也可写 1-1024">
                <Input />
              </Form.Item>
              <Form.Item name="args" label="指纹识别参数">
                <Input placeholder="-sV（识别服务版本）/ -O（识别系统）" />
              </Form.Item>
              <Button type="primary" htmlType="submit" loading={scanning} block disabled={!nmapInfo.nmap}>
                开始扫描
              </Button>
              <div style={{ marginTop: 10, fontSize: 12, color: '#94a3b8', lineHeight: 1.7 }}>
                无 Agent 模式基于 nmap，可获取存活主机、开放端口、服务指纹与 MAC 厂商；
                若需 CPU / 内存 / 磁盘等指标，请在该主机安装 Agent。
              </div>
            </Form>
          </Card>
        </Col>
        <Col xs={24} xl={15}>
          <Card className="ll-card" size="small"
            title="扫描任务"
            extra={<Space><Text type="secondary" style={{ fontSize: 12 }}>{nmapInfo.nmap_version}</Text>
              <Button size="small" icon={<ReloadOutlined />} onClick={load} loading={loading}>刷新</Button></Space>}
            styles={{ body: { padding: 0 } }}>
            <Table
              size="small" rowKey="id" dataSource={jobs} pagination={false} scroll={{ y: 300 }}
              locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有扫描记录" /> }}
              columns={[
                { title: '目标', dataIndex: 'target', render: (v) => <span className="ll-mono">{v}</span> },
                {
                  title: '状态', dataIndex: 'status', width: 100,
                  render: (v) => <Badge status={v === 'done' ? 'success' : v === 'failed' ? 'error' : 'processing'}
                    text={v === 'done' ? '完成' : v === 'failed' ? '失败' : '进行中'} />
                },
                {
                  title: '结果', width: 140,
                  render: (_, r) => r.status === 'done'
                    ? <span style={{ fontSize: 12 }}>{r.hosts_found} 主机 / {r.ports_found} 端口</span>
                    : <Tooltip title={r.error}><span style={{ fontSize: 12, color: '#dc2626' }}>{r.error ? '失败' : '-'}</span></Tooltip>
                },
                { title: '发起人', dataIndex: 'created_by', width: 90, render: (v) => <span style={{ fontSize: 12 }}>{v}</span> },
                { title: '时间', dataIndex: 'started_at', width: 100, render: (v) => <span style={{ fontSize: 12, color: '#64748b' }}>{fmtAgo(v)}</span> }
              ]}
            />
          </Card>
        </Col>
      </Row>

      <Card
        className="ll-card" size="small"
        title={<Space size={10}>
          <span>探测结果（{assets.length}）</span>
          {pendingCount > 0 && <Tag color="orange">{pendingCount} 台待确认</Tag>}
          <Text type="secondary" style={{ fontSize: 12 }}>批量确认请到「资产确认」标签页</Text>
        </Space>}
        extra={
          <Space size={8}>
            <Tooltip title="只显示尚未纳入资产台账的主机，可直接行内确认">
              <Space size={6}>
                <Text type="secondary" style={{ fontSize: 12 }}>只看未确认</Text>
                <Switch size="small" checked={onlyPending} onChange={setOnlyPending} />
              </Space>
            </Tooltip>
          </Space>
        }
        styles={{ body: { padding: 0 } }}
      >
        <Table
          size="small" rowKey="ip" dataSource={shownAssets} loading={loading}
          pagination={{ pageSize: 20, hideOnSinglePage: true }}
          locale={{ emptyText: <Empty description={onlyPending ? '没有待确认资产，探测到的主机都已纳入台账' : '暂无资产，先执行一次网段扫描'} /> }}
          expandable={{
            expandedRowRender: (r) => (
              <Space wrap size={6}>
                {(r.ports || []).map((p) => (
                  <Tag key={`${p.port}-${p.proto}`} color="blue" style={{ marginInlineEnd: 0 }}>
                    {p.port}/{p.proto} · {p.service}{p.product ? ` (${p.product}${p.version ? ' ' + p.version : ''})` : ''}
                  </Tag>
                ))}
                {(r.ports || []).length === 0 && <Text type="secondary">无开放端口</Text>}
              </Space>
            )
          }}
          columns={[
            { title: 'IP', dataIndex: 'ip', width: 150, render: (v) => <span className="ll-mono" style={{ fontWeight: 600 }}>{v}</span> },
            { title: '主机名', dataIndex: 'hostname', width: 180, render: (v) => v || <Text type="secondary">-</Text> },
            { title: 'MAC / 厂商', render: (_, r) => <span className="ll-mono" style={{ fontSize: 11, color: '#64748b' }}>{r.mac || '-'} {r.vendor ? `(${r.vendor})` : ''}</span> },
            { title: '系统猜测', dataIndex: 'os_guess', render: (v) => v || <Text type="secondary">-</Text> },
            {
              title: '开放端口', dataIndex: 'open_count', width: 110,
              render: (v) => <Badge color={v > 10 ? 'red' : v > 4 ? 'gold' : 'blue'} text={`${v} 个`} />
            },
            { title: '首次发现', dataIndex: 'first_seen', width: 156, render: (v) => <span style={{ fontSize: 12 }}>{fmtTime(v)}</span> },
            { title: '最近扫描', dataIndex: 'last_seen', width: 96, render: (v) => <span style={{ fontSize: 12, color: '#64748b' }}>{fmtAgo(v)}</span> },
            {
              title: '状态', key: 'confirm', width: 112,
              render: (_, r) => isConfirmed(r.ip)
                ? <Tag color="green">已确认</Tag>
                : (
                  <Popconfirm
                    title={`确认 ${r.hostname || r.ip} 为资产？`}
                    description="将登记为正式资产，之后可到资产管理补全厂商、位置、负责人等信息。"
                    onConfirm={() => confirmAsset(r)}
                  >
                    <Button type="primary" size="small" icon={<CheckOutlined />} loading={busyIp === r.ip}>确认</Button>
                  </Popconfirm>
                )
            }
          ]}
        />
      </Card>
    </Space>
  )
}

import React, { useEffect, useState } from 'react'
import {
  Card, Row, Col, Tabs, Form, Input, InputNumber, Button, Space, Tag, Progress,
  Table, Select, Switch, Typography, App as AntApp, Alert, Divider, Upload,
  Popconfirm, Modal, TimePicker
} from 'antd'
import {
  SafetyCertificateOutlined, CloudUploadOutlined, PlusOutlined, CopyOutlined,
  ReloadOutlined, UploadOutlined, DownloadOutlined,
  DeleteOutlined, DatabaseOutlined, InboxOutlined, HddOutlined, CloudServerOutlined,
  CheckOutlined, AppstoreOutlined, CustomerServiceOutlined, RollbackOutlined, ExclamationCircleOutlined,
  ClockCircleOutlined, HistoryOutlined, LockOutlined
} from '@ant-design/icons'
import dayjs from 'dayjs'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { api, apiDownload, BASE, fmtTime, fmtBytes, getUser, getToken, clearSession, editionLabel, editionShowCustomer } from '../api'
import { resetBrand, loadMeta } from '../brand'
import BrandMark from '../components/BrandMark'
import HelpTip from '../components/HelpTip'
import ServiceStatus from './ServiceStatus'
import TimeSettings, { BrandAppearanceCard } from './TimeSettings'
import NetworkSettings from './NetworkSettings'
import AccessSettings from './AccessSettings'
import NotifyChannels from '../components/NotifyChannels'
import Upgrade from './Upgrade'

const { Text, Paragraph } = Typography
// 许可里的支持等级：授权管「能用多少」，服务支持管「出问题谁管、管到什么时候」
const SUPPORT = {
  standard: '标准支持 · 工作日 5×8',
  premium: '优先支持 · 7×24',
  onsite: '现场支持'
}
// 服务支持涵盖的能力：远程协助、规则库与解析适配；版本升级社区版也可自行使用
const SUPPORT_CAPS = ['远程协助', '规则库与解析适配', '工单 · 邮件 · 电话']
// 功能对照：社区版 50 台资产、在线最多 30 天 / 离线最多 60 天，
// 且不能新增事件订阅和告警订阅；授权版放开订阅、留存与集成能力。
const FEATURE_MATRIX = (maxHosts) => [
  { name: '日志审计', free: true, paid: true },
  { name: '主机指标', free: true, paid: true },
  { name: '安全告警', free: '内置规则，可改阈值', paid: '可新增告警订阅与通知' },
  { name: '事件订阅', free: '仅内置订阅，可改条件', paid: '可新增订阅' },
  { name: '资产发现与扫描', free: true, paid: true },
  { name: '在线数据留存', free: '最多 30 天', paid: '按授权，不受社区版限制' },
  { name: '离线数据留存', free: '最多 60 天', paid: '按授权，不受社区版限制' },
  { name: '远程备份（NFS / FTP / SFTP）', free: false, paid: true },
  { name: '报表导出', free: false, paid: true },
  { name: '单点登录 SSO', free: false, paid: true },
  { name: '开放接口 API', free: false, paid: true },
  { name: '资产额度', free: '50 台', paid: `按许可 ${maxHosts || '--'} 台` },
  { name: '服务支持', free: '不包含', paid: '标准 / 优先 / 现场' }
]

// 飞牛版访问入口：端口、证书、SSH、网络与时间都由飞牛系统统一管理，
// 应用内不再请求宿主机脚本（容器里没有 tmlens-sysops，调用会报错），只展示固定入口。
function FnosEntryCard() {
  const host = window.location.hostname || 'NAS_IP'
  const url = `https://${host}:20443`
  return (
    <Card className="ll-card" size="small"
      title={<Space size={8}><LockOutlined /><span>访问入口</span></Space>}
      extra={<Tag color="blue">HTTPS · 20443</Tag>}>
      <Row gutter={16} align="middle">
        <Col xs={24} md={14}>
          <Space size={8}>
            <span>访问地址</span>
            <Text code copyable style={{ fontSize: 12 }}>{url}</Text>
          </Space>
        </Col>
        <Col xs={24} md={10}>
          <div className="ll-hint">
            飞牛版由飞牛系统统一管理 Web 端口（默认 20443）、HTTPS 证书、SSH、网络与时间，应用内不可修改。
          </div>
        </Col>
      </Row>
    </Card>
  )
}

// 「系统设置」（时间）放第一个，网络设置是同级子功能，紧跟其后。
// 系统级改动都经后端受控脚本落到操作系统，归到平台管理统一管理。
const SETTING_TABS = ['system', 'network', 'status', 'storage', 'config-backup', 'notify', 'upgrade', 'brand', 'license']

// 图片统一在浏览器端压缩后再上传：等比缩放 + 重编码，原图再大也不会被后端限额卡住。
// SVG / GIF 原样上传（矢量本身体积小，GIF 重编码会丢动画）。
function compressImage(file, { maxSide, mime, quality = 0.82 }) {
  return new Promise((resolve, reject) => {
    if (file.type === 'image/svg+xml' || file.type === 'image/gif') {
      const r = new FileReader()
      r.onload = () => resolve(String(r.result))
      r.onerror = () => reject(new Error('读取图片失败'))
      r.readAsDataURL(file)
      return
    }
    const reader = new FileReader()
    reader.onerror = () => reject(new Error('读取图片失败'))
    reader.onload = () => {
      const img = new Image()
      img.onerror = () => reject(new Error('图片解析失败，请换一张'))
      img.onload = () => {
        const scale = Math.min(1, maxSide / Math.max(img.width, img.height))
        const w = Math.max(1, Math.round(img.width * scale))
        const h = Math.max(1, Math.round(img.height * scale))
        const canvas = document.createElement('canvas')
        canvas.width = w; canvas.height = h
        const ctx = canvas.getContext('2d')
        // JPEG 不支持透明，先铺白底，避免透明 logo 变黑块
        if (mime === 'image/jpeg') { ctx.fillStyle = '#fff'; ctx.fillRect(0, 0, w, h) }
        ctx.drawImage(img, 0, 0, w, h)
        resolve(canvas.toDataURL(mime, quality))
      }
      img.src = String(reader.result)
    }
    reader.readAsDataURL(file)
  })
}

// 用压缩后 dataURL 的真实 MIME 命名，避免文件名扩展名和实际编码不一致
const imageName = (prefix, dataUrl) => {
  const mime = dataUrl.slice(5, dataUrl.indexOf(';'))
  const ext = ({ 'image/jpeg': '.jpg', 'image/png': '.png', 'image/webp': '.webp',
    'image/svg+xml': '.svg', 'image/gif': '.gif' })[mime] || '.png'
  return prefix + ext
}

export default function Settings({ onLicenseChange }) {
  const isAdmin = getUser()?.role === 'admin'
  const [searchParams, setSearchParams] = useSearchParams()
  const navigate = useNavigate()
  const asked = searchParams.get('tab')
  // 「品牌外观」页签的可见性：许可含 custom_brand（brand_custom_allowed）**且**系统设置里开关打开。
  // 两者缺一就把页签直接摘掉，不留只读页：用户看不到也就不会去点。
  // null = 还没拿到 /settings，先按「不显示」处理，避免先闪一下再消失。
  const [brandGate, setBrandGate] = useState(null)
  // 飞牛 fnOS 应用包：网络、时间、SSH 由飞牛系统管理，应用内隐藏且不可修改。
  const [fnos, setFnos] = useState(false)
  const loadBrandGate = () => api('/settings')
    .then((s) => setBrandGate(!!s.brand_custom_allowed && !!s.brand_custom_enabled))
    .catch(() => setBrandGate(false))
  useEffect(() => { loadBrandGate() }, [])
  useEffect(() => { loadMeta().then((m) => setFnos(!!m?.fnos)).catch(() => {}) }, [])
  useEffect(() => {
    if (asked === 'users') navigate('/users', { replace: true })
    else if (asked === 'archive') navigate('/settings?tab=storage', { replace: true })
    // HTTPS / SSH 已并入「网络设置」，旧深链自动回落到 network
    else if (asked === 'access') navigate('/settings?tab=network', { replace: true })
    // 原「数据管理」已拆分：清除数据进存储管理、恢复出厂进系统设置，旧深链回落到 system
    else if (asked === 'data') navigate('/settings?tab=system', { replace: true })
    // 原「Agent 配置」已迁到「收发配置 → Agent 管理」，旧深链自动跳转
    else if (asked === 'collect') navigate('/ingest?tab=agent-manage', { replace: true })
    // 品牌外观被关掉或未授权后，旧深链回落到系统设置
    else if (asked === 'brand' && brandGate === false) navigate('/settings', { replace: true })
    // 飞牛版隐藏网络设置，旧深链回落到系统设置
    else if (fnos && (asked === 'network' || asked === 'access')) navigate('/settings?tab=system', { replace: true })
  }, [asked, navigate, brandGate, fnos])
  const known = SETTING_TABS.includes(asked) ? asked : 'status'
  const tab = asked === 'archive' ? 'storage'
    : ((known === 'brand' && brandGate !== true) || (fnos && known === 'network') ? 'system' : known)
  const showBrand = brandGate === true
  return (
    <Tabs
      className="ll-tabs"
      activeKey={tab}
      onChange={(k) => setSearchParams(k === 'status' ? {} : { tab: k }, { replace: true })}
      items={[
        { key: 'system', label: '系统设置', children: <>{fnos ? <FnosEntryCard /> : <><TimeSettings isAdmin={isAdmin} /><AccessSettings isAdmin={isAdmin} /></>}<BrandAppearanceCard isAdmin={isAdmin} onBrandChange={loadBrandGate} /><FactoryResetCard isAdmin={isAdmin} /></> },
        ...(!fnos ? [{ key: 'network', label: '网络设置', children: <NetworkSettings isAdmin={isAdmin} /> }] : []),
        { key: 'status', label: '服务状态', children: <ServiceStatus /> },
        { key: 'storage', label: '存储与归档', children: <StorageArchiveTab isAdmin={isAdmin} /> },
        { key: 'config-backup', label: '配置备份', children: <ConfigBackupTab isAdmin={isAdmin} /> },
        { key: 'notify', label: '外发配置', children: <NotifyChannels /> },
        { key: 'upgrade', label: '版本更新', children: <Upgrade isAdmin={isAdmin} /> },
        ...(showBrand ? [{ key: 'brand', label: '品牌外观', children: <BrandTab isAdmin={isAdmin} /> }] : []),
        { key: 'license', label: '授权与许可', children: <LicenseTab isAdmin={isAdmin} onLicenseChange={onLicenseChange} /> }
      ]}
    />
  )
}

// 存储与归档：清理规则、容量水位、归档文件、远程备份合成一个入口。
// 远程备份为商业版能力，社区版只显示锁定提示，不暴露任何配置入口。
function StorageArchiveTab({ isAdmin }) {
  return (
    <Tabs className="ll-sub-tabs" size="small" type="card" style={{ marginTop: 8 }}
      items={[
        { key: 'clean', label: '数据清理', children: <StorageTab isAdmin={isAdmin}><ClearDataCard isAdmin={isAdmin} /></StorageTab> },
        { key: 'files', label: '归档文件与容量', children: <ArchiveTab isAdmin={isAdmin} /> },
        { key: 'remote', label: '远程备份', children: <RemoteBackupTab isAdmin={isAdmin} /> }
      ]} />
  )
}

// 远程备份：NFS（服务器挂载目录）/ FTP / FTPS / SFTP，上传归档与下载恢复。
// 配置备份：导出/导入除网卡外的全部功能配置（用户、资产、解析规则、告警订阅、通知等），
// 并支持定时自动备份到服务器数据目录、本地快照列表/下载/恢复/删除。

// 清除所有数据：放在「存储与归档 → 数据清理」里，和自动清理规则同处一个入口。
// 只清运行数据，保留账号、规则、授权与网络配置。
export function ClearDataCard({ isAdmin }) {
  const { message } = AntApp.useApp()
  const [busy, setBusy] = useState(false)

  const clearData = () => {
    Modal.confirm({
      title: '确定清除所有运行数据？',
      icon: <ExclamationCircleOutlined />,
      content: (
        <div style={{ fontSize: 13, lineHeight: 1.8 }}>
          将永久清空在线与归档日志、告警、事件、主机指标、资产台账、扫描与 Agent 任务、审计与通知记录、归档文件。
          <br />
          <Text type="danger" strong>此操作不可恢复，账号、规则、授权与网络配置会保留。</Text>
        </div>
      ),
      okText: '确认清空',
      cancelText: '取消',
      okButtonProps: { danger: true },
      onOk: async () => {
        setBusy(true)
        try {
          const r = await api('/data/clear', { method: 'POST' })
          message.success(`${r.message}（在线日志 ${Number(r.online_logs || 0).toLocaleString()} 条）`)
        } catch (e) {
          message.error(e.message)
        } finally {
          setBusy(false)
        }
      }
    })
  }

  return (
    <Card className="ll-card" size="small" title={<Space><DeleteOutlined />清除所有数据</Space>}>
      <Paragraph type="secondary" style={{ fontSize: 12.5, marginBottom: 10 }}>
        清空日志、告警、事件、指标、资产与扫描记录、Agent 任务、审计与通知记录、归档文件。
      </Paragraph>
      <Paragraph type="secondary" style={{ fontSize: 12.5 }}>
        保留：用户与角色、解析/告警/事件规则、通知渠道、接入配置、授权与网络设置。
      </Paragraph>
      <Button danger loading={busy} disabled={!isAdmin} onClick={clearData}>清除所有数据</Button>
      {!isAdmin && <Text type="secondary" style={{ fontSize: 12, marginLeft: 10 }}>仅超级管理员可执行</Text>}
    </Card>
  )
}

// 恢复出厂设置：放到系统设置页最下面，与日常配置分开。
// 在清空数据的基础上重置账号、授权、证书与品牌，保留网络设置确保重置后仍可访问。
export function FactoryResetCard({ isAdmin }) {
  const { message } = AntApp.useApp()
  const [busy, setBusy] = useState(false)
  const [resetOpen, setResetOpen] = useState(false)
  const [resetPhrase, setResetPhrase] = useState('')

  const doReset = async () => {
    if (resetPhrase !== '恢复出厂设置') return
    setBusy(true)
    try {
      const r = await api('/data/factory-reset', { method: 'POST' })
      setResetOpen(false)
      message.success(r.message, 5)
      clearSession()
      setTimeout(() => { window.location.href = BASE + '/login' }, 900)
    } catch (e) {
      message.error(e.message)
      setBusy(false)
    }
  }

  return (
    <>
      <Card className="ll-card" size="small" style={{ marginTop: 14 }}
        title={<Space><RollbackOutlined />恢复出厂设置</Space>}>
        <Paragraph type="secondary" style={{ fontSize: 12.5, marginBottom: 10 }}>
          在「清除所有数据」的基础上，重置全部配置与内置规则：管理员恢复为 admin / Admin@123.（首次登录强制改密），授权回到社区版，自定义证书与品牌资源清除，服务自动重启。
        </Paragraph>
        <Paragraph type="secondary" style={{ fontSize: 12.5 }}>
          保留：设备 IP、网关、HTTPS 端口与 SSH 设置，确保重置后仍可访问设备。
        </Paragraph>
        <Button danger loading={busy} disabled={!isAdmin} onClick={() => setResetOpen(true)}>恢复出厂设置</Button>
        {!isAdmin && <Text type="secondary" style={{ fontSize: 12, marginLeft: 10 }}>仅超级管理员可执行</Text>}
      </Card>
      <Modal
        open={resetOpen}
        title="恢复出厂设置"
        okText="确认恢复出厂"
        cancelText="取消"
        okButtonProps={{ danger: true, disabled: resetPhrase !== '恢复出厂设置' || busy }}
        onCancel={() => { setResetOpen(false); setResetPhrase('') }}
        onOk={doReset}
        destroyOnClose
      >
        <Alert type="error" showIcon style={{ marginBottom: 12 }}
          message="此操作会初始化设备，所有数据与配置将被清除且不可恢复"
          description="管理员密码将恢复为 Admin@123.（首次登录强制改密），授权回到社区版，服务会自动重启。" />
        <Paragraph style={{ fontSize: 13 }}>请输入 <Text strong>恢复出厂设置</Text> 以确认操作：</Paragraph>
        <Input value={resetPhrase} onChange={(e) => setResetPhrase(e.target.value)} placeholder="恢复出厂设置" autoFocus />
      </Modal>
    </>
  )
}

function ConfigBackupTab({ isAdmin }) {
  const { message, modal } = AntApp.useApp()
  const [summary, setSummary] = useState(null)
  const [busy, setBusy] = useState(false)
  const [importOpen, setImportOpen] = useState(false)
  const [fileText, setFileText] = useState('')
  const [fileName, setFileName] = useState('')
  const [auto, setAuto] = useState(null)
  const [autoForm, setAutoForm] = useState(null)
  const [snaps, setSnaps] = useState([])
  const [autoBusy, setAutoBusy] = useState(false)
  const [snapBusy, setSnapBusy] = useState(false)

  const loadSummary = () => {
    api('/config-backup/summary').then(setSummary).catch((e) => message.error(e.message))
  }
  const loadAuto = (resetForm = true) => api('/config-backup/auto').then((r) => {
    setAuto(r)
    if (resetForm) {
      const c = r.config || {}
      setAutoForm({
        enabled: !!c.enabled,
        frequency: c.frequency === 'weekly' ? 'weekly' : 'daily',
        weekday: c.weekday || 1,
        hour: typeof c.hour === 'number' ? c.hour : 2,
        minute: typeof c.minute === 'number' ? c.minute : 0,
        keep: c.keep || 7
      })
    }
  }).catch((e) => message.error(e.message))
  const loadSnaps = () => api('/config-backup/snapshots')
    .then((r) => setSnaps(r.items || []))
    .catch((e) => message.error(e.message))
  useEffect(() => { loadSummary(); loadAuto(); loadSnaps() }, [])

  const doExport = async () => {
    setBusy(true)
    try {
      const data = await api('/config-backup/export')
      const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')
      const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = `tmlens-config-backup-${stamp}.json`
      document.body.appendChild(a)
      a.click()
      document.body.removeChild(a)
      URL.revokeObjectURL(url)
      message.success('配置备份已下载')
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const pickFile = (f) => {
    setFileName(f.name)
    const reader = new FileReader()
    reader.onload = () => setFileText(String(reader.result || ''))
    reader.readAsText(f)
    return false
  }
  const doImport = async () => {
    if (!fileText.trim()) { message.warning('请先选择备份文件'); return }
    setBusy(true)
    try {
      const body = JSON.parse(fileText)
      const r = await api('/config-backup/import', { method: 'POST', body })
      message.success(`已恢复 ${r.rows} 条配置，建议刷新页面`)
      setImportOpen(false)
      setFileText(''); setFileName('')
      loadSummary()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const saveAuto = async () => {
    if (!autoForm) return
    setAutoBusy(true)
    try {
      const r = await api('/config-backup/auto', { method: 'PUT', body: autoForm })
      setAuto(r)
      const c = r.config || {}
      setAutoForm({
        enabled: !!c.enabled,
        frequency: c.frequency === 'weekly' ? 'weekly' : 'daily',
        weekday: c.weekday || 1,
        hour: typeof c.hour === 'number' ? c.hour : 2,
        minute: typeof c.minute === 'number' ? c.minute : 0,
        keep: c.keep || 7
      })
      message.success('自动备份设置已保存')
      loadSnaps()
    } catch (e) { message.error(e.message) } finally { setAutoBusy(false) }
  }

  const runSnapshot = async () => {
    setSnapBusy(true)
    try {
      const r = await api('/config-backup/snapshots', { method: 'POST', body: {} })
      message.success(r.message || '本地配置备份已生成')
      loadSnaps(); loadAuto(false)
    } catch (e) { message.error(e.message) } finally { setSnapBusy(false) }
  }

  const downloadSnap = async (name) => {
    try {
      await apiDownload(`/config-backup/snapshots/${encodeURIComponent(name)}/download`, name)
    } catch (e) { message.error(e.message) }
  }

  const restoreSnap = (row) => {
    modal.confirm({
      title: '从本地备份恢复配置？',
      content: (
        <div style={{ fontSize: 13, lineHeight: 1.8 }}>
          将使用备份 <b>{row.name}</b>（{fmtTime(row.created_at)}）覆盖现有同名配置。
          <br />
          恢复按主键更新，不会删除日志数据；恢复后建议刷新页面让配置生效。
        </div>
      ),
      okText: '确认恢复',
      cancelText: '取消',
      onOk: async () => {
        try {
          const r = await api(`/config-backup/snapshots/${encodeURIComponent(row.name)}/restore`, { method: 'POST', body: {} })
          message.success(r.message || `已恢复 ${r.rows} 条配置`)
          loadSummary()
        } catch (e) { message.error(e.message) }
      }
    })
  }

  const deleteSnap = async (name) => {
    try {
      const r = await api(`/config-backup/snapshots/${encodeURIComponent(name)}`, { method: 'DELETE' })
      message.success(r.message || '本地备份已删除')
      loadSnaps(); loadAuto(false)
    } catch (e) { message.error(e.message) }
  }

  const items = summary?.items || []
  const total = items.reduce((n, it) => n + (it.count || 0), 0)
  const autoState = auto?.state || {}
  const snapColumns = [
    {
      title: '备份文件', dataIndex: 'name', ellipsis: true,
      render: (v) => <span className="ll-mono">{v}</span>
    },
    {
      title: '类型', dataIndex: 'kind', width: 72,
      render: (k) => <Tag color={k === 'auto' ? 'blue' : 'green'} style={{ marginInlineEnd: 0 }}>{k === 'auto' ? '自动' : '手动'}</Tag>
    },
    {
      title: '备份时间', dataIndex: 'created_at', width: 168,
      render: (v) => fmtTime(v)
    },
    {
      title: '大小', dataIndex: 'size', width: 92,
      render: (v) => fmtBytes(v)
    },
    {
      title: '配置内容', width: 128,
      render: (_, r) => <span>{r.tables} 类 / {r.rows} 条</span>
    },
    {
      title: '操作', width: 196,
      render: (_, r) => (
        <Space size={2}>
          <Button size="small" type="link" icon={<DownloadOutlined />} disabled={!isAdmin} onClick={() => downloadSnap(r.name)}>下载</Button>
          <Button size="small" type="link" icon={<RollbackOutlined />} disabled={!isAdmin} onClick={() => restoreSnap(r)}>恢复</Button>
          <Popconfirm title="删除这份本地备份？" okText="删除" cancelText="取消" onConfirm={() => deleteSnap(r.name)}>
            <Button size="small" type="link" danger icon={<DeleteOutlined />} disabled={!isAdmin}>删除</Button>
          </Popconfirm>
        </Space>
      )
    }
  ]
  return (
    <div className="ll-config-backup">
      <Card className="ll-card" size="small" style={{ marginBottom: 14 }} title={
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
          备份配置
          <HelpTip title="配置备份说明" width={420} placement="bottomLeft">
            一键备份平台全部功能配置：包含用户、资产台账、解析规则库、告警与事件订阅、通知渠道/策略/模板、转发目标、系统设置等；按需求不包含网卡与网络设置，也不包含日志、指标、事件告警记录等运行数据。
          </HelpTip>
        </span>
      }>
        <Space wrap>
          <Button type="primary" icon={<DownloadOutlined />} loading={busy} onClick={doExport}>导出配置备份</Button>
          <Button icon={<UploadOutlined />} disabled={!isAdmin} onClick={() => setImportOpen(true)}>从备份恢复</Button>
          <Button type="text" icon={<ReloadOutlined />} onClick={loadSummary}>刷新统计</Button>
          <Tag color="blue">共 {items.length} 类配置 · {total} 条</Tag>
        </Space>
        <div className="ll-cfgb-note">恢复会用备份里的配置覆盖现有同名配置（按主键更新，不会删除日志数据）。恢复后请刷新页面让配置生效。</div>
      </Card>

      <Card className="ll-card" size="small" title={<Space><ClockCircleOutlined />自动备份</Space>} style={{ marginBottom: 14 }}>
        {autoForm ? (
          <>
            <Row gutter={[16, 12]} align="middle">
              <Col>
                <Space size={8}>
                  <Switch checked={autoForm.enabled} disabled={!isAdmin}
                    onChange={(v) => setAutoForm((f) => ({ ...f, enabled: v }))} />
                  <span>启用自动定时备份</span>
                </Space>
              </Col>
              <Col>
                <Space size={8}>
                  <span>周期</span>
                  <Select size="small" style={{ width: 96 }} value={autoForm.frequency} disabled={!isAdmin}
                    options={[{ value: 'daily', label: '每天' }, { value: 'weekly', label: '每周' }]}
                    onChange={(v) => setAutoForm((f) => ({ ...f, frequency: v }))} />
                </Space>
              </Col>
              {autoForm.frequency === 'weekly' && (
                <Col>
                  <Space size={8}>
                    <span>星期</span>
                    <Select size="small" style={{ width: 96 }} value={autoForm.weekday} disabled={!isAdmin}
                      options={[
                        { value: 1, label: '周一' }, { value: 2, label: '周二' }, { value: 3, label: '周三' },
                        { value: 4, label: '周四' }, { value: 5, label: '周五' }, { value: 6, label: '周六' },
                        { value: 7, label: '周日' }
                      ]}
                      onChange={(v) => setAutoForm((f) => ({ ...f, weekday: v }))} />
                  </Space>
                </Col>
              )}
              <Col>
                <Space size={8}>
                  <span>备份时间</span>
                  <TimePicker
                    size="small"
                    format="HH:mm"
                    allowClear={false}
                    disabled={!isAdmin}
                    value={dayjs().hour(autoForm.hour).minute(autoForm.minute).second(0)}
                    onChange={(t) => t && setAutoForm((f) => ({ ...f, hour: t.hour(), minute: t.minute() }))}
                  />
                </Space>
              </Col>
              <Col>
                <Space size={8}>
                  <span>自动备份保留</span>
                  <InputNumber
                    size="small" min={1} max={60} value={autoForm.keep} disabled={!isAdmin}
                    onChange={(v) => setAutoForm((f) => ({ ...f, keep: v || 1 }))}
                    style={{ width: 72 }}
                  />
                  <span>份</span>
                </Space>
              </Col>
            </Row>
            <Space wrap style={{ marginTop: 12 }}>
              <Button type="primary" loading={autoBusy} disabled={!isAdmin} onClick={saveAuto}>保存自动备份设置</Button>
              <Button icon={<PlusOutlined />} loading={snapBusy} disabled={!isAdmin} onClick={runSnapshot}>立即备份一次</Button>
              <Text type="secondary" style={{ fontSize: 12.5 }}>
                上次自动备份：{autoState.last_run ? fmtTime(autoState.last_run) : '暂无'}
              </Text>
              {auto?.config?.enabled && auto?.next_run && (
                <Text type="secondary" style={{ fontSize: 12.5 }}>下次计划：{fmtTime(auto.next_run)}</Text>
              )}
            </Space>
            {autoState.last_error && (
              <Alert type="warning" showIcon style={{ marginTop: 10 }}
                message={`上次自动备份失败：${autoState.last_error}`} />
            )}
            <div className="ll-cfgb-note">
              自动备份按设定时间在服务器本地数据目录（{auto?.dir || '数据目录/config-backups'}）生成一份配置备份，仅保留最近 N 份自动备份（手动备份不受影响）。
              备份文件包含账号密码哈希、密钥等敏感配置，请妥善保管。
            </div>
          </>
        ) : (
          <Text type="secondary">加载中…</Text>
        )}
      </Card>

      <Card className="ll-card" size="small"
        title={<Space><HistoryOutlined />本地备份记录</Space>}
        extra={<Button size="small" type="text" icon={<ReloadOutlined />} onClick={loadSnaps}>刷新</Button>}
        style={{ marginBottom: 14 }}>
        <Table
          size="small"
          rowKey="name"
          dataSource={snaps}
          columns={snapColumns}
          pagination={snaps.length > 8 ? { pageSize: 8, size: 'small', showSizeChanger: false } : false}
          locale={{ emptyText: '暂无本地备份，可点击「立即备份一次」生成' }}
        />
      </Card>

      <Card className="ll-card" size="small" title="备份范围">
        <Row gutter={[10, 10]}>
          {items.map((it) => (
            <Col key={it.table} xs={24} sm={12} md={8} lg={6}>
              <div className="ll-cfgb-item">
                <span>{it.label || it.table}</span><b>{it.count}</b>
              </div>
            </Col>
          ))}
        </Row>
        <Divider style={{ margin: '14px 0 10px' }} />
        <div style={{ fontSize: 12, color: 'var(--ll-text-3)' }}>
          <b>不包含：</b>{(summary?.excluded || []).join('、')}
        </div>
      </Card>

      <Modal open={importOpen} title="从备份恢复配置" onCancel={() => setImportOpen(false)}
        onOk={doImport} okText="开始恢复" cancelText="取消" okButtonProps={{ loading: busy }}>
        <Alert type="warning" showIcon style={{ marginBottom: 12 }}
          message="恢复会覆盖现有配置"
          description="请选择此前从本平台导出的配置备份文件（.json）。恢复按主键更新配置，不删除日志数据。" />
        <Upload accept=".json,application/json" beforeUpload={pickFile} maxCount={1}
          fileList={fileName ? [{ uid: '-1', name: fileName, status: 'done' }] : []}
          onRemove={() => { setFileName(''); setFileText('') }}>
          <Button icon={<UploadOutlined />}>选择备份文件</Button>
        </Upload>
      </Modal>
    </div>
  )
}

function RemoteBackupTab({ isAdmin }) {
  const [data, setData] = useState(null)
  const [files, setFiles] = useState([])
  const [busy, setBusy] = useState(false)
  const [form] = Form.useForm()
  const [, setSearchParams] = useSearchParams()
  const { message, modal } = AntApp.useApp()
  const btype = Form.useWatch('type', form)

  const load = () => api('/backup/config').then((d) => {
    setData(d)
    form.setFieldsValue({ ...d.config, password: d.config.password || '' })
    if (d.allowed) api('/backup/files').then((r) => setFiles(r.items || [])).catch(() => setFiles([]))
  }).catch((e) => message.error(e.message))
  useEffect(() => { load() }, [])

  const save = async () => {
    const v = await form.validateFields()
    setBusy(true)
    try {
      await api('/backup/config', { method: 'PUT', body: v })
      message.success('备份目标已保存')
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const test = async () => {
    const v = form.getFieldsValue()
    setBusy(true)
    try {
      // 先保存当前表单，再用服务端配置测试，避免「测的是旧配置」
      await api('/backup/config', { method: 'PUT', body: v })
      const r = await api('/backup/test', { method: 'POST', body: {} })
      message.success(r.message || '连接成功')
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const uploadAll = async () => {
    setBusy(true)
    try {
      const r = await api('/backup/upload', { method: 'POST', body: { all: true } })
      message.success(`已上传 ${r.uploaded} 个归档文件${r.failed?.length ? `，${r.failed.length} 个失败` : ''}`)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const restore = (name) => {
    modal.confirm({
      title: '从远程恢复到本地归档',
      content: `将 ${name} 下载到本地归档目录，可在「归档文件与容量」中查看和再次上传。`,
      okText: '恢复', cancelText: '取消',
      onOk: async () => {
        try {
          const r = await api('/backup/download', { method: 'POST', body: { name } })
          message.success(r.message || '已恢复到本地归档')
          load()
        } catch (e) { message.error(e.message) }
      }
    })
  }

  const drop = (name) => {
    modal.confirm({
      title: '删除远程备份', content: `确定删除 ${name}？本地归档不受影响。`,
      okText: '删除', cancelText: '取消', okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await api(`/backup/files/${encodeURIComponent(name)}`, { method: 'DELETE' })
          message.success('远程备份已删除')
          load()
        } catch (e) { message.error(e.message) }
      }
    })
  }

  if (!data) return null

  // 社区版：只提示升级，不渲染任何配置表单或文件列表
  if (!data.allowed) {
    return (
      <Alert type="warning" showIcon style={{ marginTop: 4 }}
        message="远程备份需商业授权"
        description={
          <Space direction="vertical" size={6}>
            <span>社区版日志仅保存在本地磁盘与本地归档目录，支持完整的留存、归档与下载； NFS / FTP / SFTP 远程备份与异地恢复需试用或商业授权。</span>
            <Button size="small" type="primary" onClick={() => setSearchParams({ tab: 'license' })}>查看授权与许可</Button>
          </Space>
        } />
    )
  }

  const needHost = btype && btype !== 'nfs'
  const portLabel = btype === 'sftp' ? '22' : btype === 'nfs' ? '' : '21'

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      <Card className="ll-card" size="small" title={<Space><CloudServerOutlined />备份目标
        <HelpTip title="远程备份说明">
          归档仍先落在本地（保证查询与恢复速度），再按需上传到 NFS / FTP / SFTP。远程文件可随时下载恢复到本地归档目录。
        </HelpTip>
      </Space>}
        extra={<Space size={6}>
          <Button size="small" icon={<CheckOutlined />} onClick={test} loading={busy} disabled={!isAdmin}>测试连接</Button>
          <Button size="small" type="primary" onClick={save} loading={busy} disabled={!isAdmin}>保存配置</Button>
        </Space>}>
        <Form form={form} layout="vertical" disabled={!isAdmin} initialValues={{ type: 'nfs', timeout: 15 }}>
          <Row gutter={[16, 4]}>
            <Col xs={24} sm={12} md={8}>
              <Form.Item name="type" label="备份方式">
                <Select options={data.types || []} />
              </Form.Item>
            </Col>
            {needHost && (
              <Col xs={24} sm={12} md={8}>
                <Form.Item name="host" label="主机地址" rules={[{ required: true, message: '请填写主机地址' }]}>
                  <Input placeholder="backup.example.com" />
                </Form.Item>
              </Col>
            )}
            {needHost && (
              <Col xs={12} sm={8} md={4}>
                <Form.Item name="port" label="端口">
                  <InputNumber min={1} max={65535} placeholder={portLabel} style={{ width: '100%' }} />
                </Form.Item>
              </Col>
            )}
            <Col xs={24} sm={12} md={8}>
              <Form.Item name="path" label={btype === 'nfs' ? '挂载目录' : '远程目录'}
                rules={[{ required: true, message: btype === 'nfs' ? '请填写挂载目录' : '请填写远程目录' }]}>
                <Input placeholder={btype === 'nfs' ? '/mnt/nas/loglens' : '/backup/loglens'} />
              </Form.Item>
            </Col>
            {needHost && (
              <>
                <Col xs={12} sm={8} md={4}>
                  <Form.Item name="user" label="用户名">
                    <Input placeholder="用户名" />
                  </Form.Item>
                </Col>
                <Col xs={12} sm={8} md={4}>
                  <Form.Item name="password" label="密码">
                    <Input.Password placeholder="密码" autoComplete="new-password" />
                  </Form.Item>
                </Col>
              </>
            )}
            <Col xs={12} sm={8} md={4}>
              <Form.Item name="timeout" label="超时（秒）">
                <InputNumber min={1} max={300} style={{ width: '100%' }} />
              </Form.Item>
            </Col>
          </Row>
          {btype === 'nfs' && (
            <Text type="secondary" style={{ fontSize: 12 }}>
              NFS 共享需由管理员先在服务器上挂载（mount -t nfs …），此处填写服务器上的挂载路径。
            </Text>
          )}
        </Form>
      </Card>

      <Card className="ll-card" size="small" title={<Space><CloudUploadOutlined />远程备份文件</Space>}
        extra={<Space size={6}>
          <Button size="small" icon={<ReloadOutlined />} onClick={load}>刷新</Button>
          <Button size="small" type="primary" icon={<UploadOutlined />} onClick={uploadAll}
            loading={busy} disabled={!isAdmin}>上传全部本地归档</Button>
        </Space>}>
        <Table size="small" rowKey="name" dataSource={files} pagination={{ pageSize: 12, hideOnSinglePage: true }}
          locale={{ emptyText: '远程还没有备份文件，先把本地归档上传上去' }}
          columns={[
            { title: '文件名', dataIndex: 'name', ellipsis: true },
            { title: '大小', dataIndex: 'size', width: 110, render: (v) => fmtBytes(v) },
            { title: '远程时间', dataIndex: 'time', width: 170, render: (v) => <span style={{ fontSize: 12 }}>{v || '-'}</span> },
            { title: '操作', width: 150, align: 'right', render: (_, r) => (
              <Space size={4}>
                <Button size="small" icon={<DownloadOutlined />} disabled={!isAdmin} onClick={() => restore(r.name)}>恢复</Button>
                <Button size="small" danger type="text" icon={<DeleteOutlined />}
                  disabled={!isAdmin} onClick={() => drop(r.name)} />
              </Space>
            ) }
          ]} />
      </Card>
    </Space>
  )
}

// 存储管理：在线日志与离线归档各有一条保留规则，按天数或磁盘百分比触发清理。
function StorageTab({ isAdmin, children }) {
  const [onlineForm] = Form.useForm()
  const [offlineForm] = Form.useForm()
  const onlineMode = Form.useWatch('mode', onlineForm)
  const offlineMode = Form.useWatch('mode', offlineForm)
  const [data, setData] = useState(null)
  const [busy, setBusy] = useState(false)
  const { message } = AntApp.useApp()

  const load = () => api('/storage/policies').then((d) => {
    setData(d)
    onlineForm.setFieldsValue(d.policies.online)
    offlineForm.setFieldsValue(d.policies.offline)
  }).catch((e) => message.error(e.message))
  useEffect(() => { load() }, [])

  const save = async (scope, form) => {
    const v = await form.validateFields()
    setBusy(true)
    try {
      await api('/storage/policies', { method: 'PUT', body: { [scope]: v } })
      message.success('规则已保存，后台每小时自动执行')
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const apply = async () => {
    setBusy(true)
    try {
      const r = await api('/storage/policies/apply', { method: 'POST', body: {} })
      message.success(`清理完成：在线日志 ${(r.online_rows || 0).toLocaleString()} 条，归档 ${r.offline_files || 0} 个`)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  if (!data) return null
  const u = data.usage || {}
  const pv = data.preview || {}
  const online = u.online || {}
  const offline = u.offline || {}
  const diskPct = u.disk_pct || 0
  // 社区版留存上限由后端按授权给出，0 表示当前授权不限制。
  const onlineMax = data.retention_limits?.online_days || 3650
  const offlineMax = data.retention_limits?.offline_days || 3650
  const modeOptions = [
    { value: 'days', label: '按天数保留' },
    { value: 'percent', label: '按磁盘百分比' }
  ]

  return (
    <Space direction="vertical" size={14} style={{ width: '100%', marginTop: 8 }}>
      <Row gutter={[16, 16]}>
        <Col xs={24} xl={12}>
          <Card className="ll-card" size="small" title={<Space><CloudServerOutlined />在线数据</Space>}
            extra={<Tag bordered={false}>{data.backend === 'clickhouse' ? '日志数据库' : '管理数据库'}</Tag>}>
            <Form form={onlineForm} layout="vertical" disabled={!isAdmin}
              initialValues={{ enabled: true, mode: 'days', days: 7, pct: 80 }}>
              <Form.Item name="enabled" label="启用清理规则" valuePropName="checked"
                extra="开启后由后台每小时检查一次；关闭则在线数据不按本规则清理">
                <Switch checkedChildren="开启" unCheckedChildren="关闭" />
              </Form.Item>
              <Form.Item name="mode" label="清理方式">
                <Select options={modeOptions} />
              </Form.Item>
              {onlineMode === 'percent' ? (
                <Form.Item name="pct" label="磁盘使用率阈值"
                  extra="使用率达到阈值时清理最旧的在线日志，单次最多回退 90 天">
                  <InputNumber min={1} max={99} style={{ width: 180 }} addonAfter="%" />
                </Form.Item>
              ) : (
                <Form.Item name="days" label="保留天数"
                  extra={onlineMax < 3650
                    ? `社区版在线数据最多保留 ${onlineMax} 天；清理早于该天数的日志，开启归档时不会早于归档阈值`
                    : '清理早于该天数的日志；开启归档时不会早于归档阈值，避免删掉未归档数据'}>
                  <InputNumber min={1} max={onlineMax} style={{ width: 180 }} addonAfter="天" />
                </Form.Item>
              )}
              <Button type="primary" onClick={() => save('online', onlineForm)} loading={busy} disabled={!isAdmin}>
                保存规则
              </Button>
            </Form>
          </Card>
        </Col>
        <Col xs={24} xl={12}>
          <Card className="ll-card" size="small" title={<Space><InboxOutlined />离线数据</Space>}
            extra={<Tag bordered={false}>归档文件</Tag>}>
            <Form form={offlineForm} layout="vertical" disabled={!isAdmin}
              initialValues={{ enabled: true, mode: 'days', days: 30, pct: 80 }}>
              <Form.Item name="enabled" label="启用清理规则" valuePropName="checked"
                extra="只清理已完成的归档文件及其记录，始终保留最新一个归档">
                <Switch checkedChildren="开启" unCheckedChildren="关闭" />
              </Form.Item>
              <Form.Item name="mode" label="清理方式">
                <Select options={modeOptions} />
              </Form.Item>
              {offlineMode === 'percent' ? (
                <Form.Item name="pct" label="磁盘使用率阈值"
                  extra="使用率达到阈值时从最旧的归档开始清理，直到低于阈值">
                  <InputNumber min={1} max={99} style={{ width: 180 }} addonAfter="%" />
                </Form.Item>
              ) : (
                <Form.Item name="days" label="保留天数"
                  extra={offlineMax < 3650
                    ? `社区版离线数据最多保留 ${offlineMax} 天；删除日期早于该天数的归档文件，释放数据盘空间`
                    : '删除日期早于该天数的归档文件，释放数据盘空间'}>
                  <InputNumber min={1} max={offlineMax} style={{ width: 180 }} addonAfter="天" />
                </Form.Item>
              )}
              <Button type="primary" onClick={() => save('offline', offlineForm)} loading={busy} disabled={!isAdmin}>
                保存规则
              </Button>
            </Form>
          </Card>
        </Col>
      </Row>

      <Card className="ll-card" size="small" title={<Space><HddOutlined />当前用量与清理预览</Space>}
        extra={<Button size="small" icon={<ReloadOutlined />} onClick={load}>刷新</Button>}>
        <Row gutter={[16, 12]}>
          <Col xs={24} sm={8}>
            <div style={{ fontSize: 12, color: '#64748b', marginBottom: 6 }}>
              数据盘 {u.disk_mount || '-'} 使用率
            </div>
            <Progress percent={Math.round(diskPct)} size="small"
              status={diskPct >= 90 ? 'exception' : 'active'} />
            <Text type="secondary" style={{ fontSize: 11.5 }}>总容量 {fmtBytes(u.disk_total || 0)}</Text>
          </Col>
          <Col xs={24} sm={8}>
            <div style={{ fontSize: 12, color: '#64748b' }}>在线数据</div>
            <div style={{ fontSize: 20, fontWeight: 600, margin: '4px 0' }}>{fmtBytes(online.bytes || 0)}</div>
            <Text type="secondary" style={{ fontSize: 11.5 }}>
              {(online.rows || 0).toLocaleString()} 条 · 最早 {online.oldest || '无数据'}
            </Text>
          </Col>
          <Col xs={24} sm={8}>
            <div style={{ fontSize: 12, color: '#64748b' }}>离线数据</div>
            <div style={{ fontSize: 20, fontWeight: 600, margin: '4px 0' }}>{fmtBytes(offline.bytes || 0)}</div>
            <Text type="secondary" style={{ fontSize: 11.5 }}>
              {offline.files || 0} 个文件 · {(offline.rows || 0).toLocaleString()} 条
            </Text>
          </Col>
        </Row>
        <Alert style={{ marginTop: 12 }} type="info" showIcon
          message={`按当前规则预计清理：在线日志 ${(pv.online_rows || 0).toLocaleString()} 条、归档 ${pv.offline_files || 0} 个（${fmtBytes(pv.offline_bytes || 0)}）`}
          description={(pv.online_rows || 0) + (pv.offline_files || 0) === 0
            ? '当前没有符合规则的数据。阈值规则只有在数据盘使用率达到设定值时才会触发。'
            : '该预览按当前规则计算，实际后台每小时执行一次。'} />
        <div style={{ marginTop: 12 }}>
          <Popconfirm title="确定按当前规则清理吗？" description="符合条件的数据将被删除且不可恢复"
            okText="确认清理" cancelText="取消" okButtonProps={{ danger: true }} onConfirm={apply} disabled={!isAdmin}>
            <Button danger icon={<DeleteOutlined />} loading={busy} disabled={!isAdmin}>
              立即按规则清理
            </Button>
          </Popconfirm>
          {!isAdmin && <Text type="secondary" style={{ fontSize: 12, marginLeft: 10 }}>仅管理员可修改或清理</Text>}
        </div>
      </Card>

      {/* 清除所有数据：与自动清理规则同页，作为手动兜底的最后一个入口 */}
      {children}
    </Space>
  )
}

// 品牌外观：与 TmRay 的「品牌外观」页结构一致，保证同系列产品观感统一
function BrandTab({ isAdmin }) {
  const [form] = Form.useForm()
  const [busy, setBusy] = useState(false)
  const [logo, setLogo] = useState('')
  const [hero, setHero] = useState('')
  const [background, setBackground] = useState('')
  const [preview, setPreview] = useState({ name: '', subtitle: '', tagline: '', logo: '', hero: '', background: '' })
  // 品牌编辑闸门：许可含 custom_brand + 系统设置里开关打开，二者缺一不可。
  const [brandAllowed, setBrandAllowed] = useState(false)
  const [brandEnabled, setBrandEnabled] = useState(false)
  const { message } = AntApp.useApp()
  const canEdit = isAdmin && brandAllowed && brandEnabled

  useEffect(() => {
    api('/settings').then((s) => {
      const v = {
        brand_name: s.brand_name || '',
        brand_subtitle: s.brand_subtitle || '',
        brand_tagline: s.brand_tagline || ''
      }
      form.setFieldsValue(v)
      setBrandAllowed(!!s.brand_custom_allowed)
      setBrandEnabled(!!s.brand_custom_enabled)
    }).catch(() => {})
  }, [])

  useEffect(() => {
    api('/meta').then((d) => {
      const b = d.brand || {}
      setPreview(b)
      setLogo(b.logo || '')
      setHero(b.hero || '')
      setBackground(b.background || '')
    }).catch(() => {})
  }, [])

  const save = async () => {
    const v = await form.validateFields()
    setBusy(true)
    try {
      await api('/settings', { method: 'PUT', body: v })
      resetBrand()
      message.success('品牌信息已保存，正在刷新')
      setTimeout(() => window.location.reload(), 500)
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const restore = async () => {
    setBusy(true)
    try {
      await api('/settings', { method: 'PUT', body: { brand_name: '', brand_subtitle: '', brand_tagline: '' } })
      resetBrand()
      message.success('已恢复默认品牌')
      setTimeout(() => window.location.reload(), 500)
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 图片以 dataURL 上传，服务端落盘到 <数据目录>/brand/logo.<ext>
  // 大图先自动压缩（等比缩放 + 重编码），不再因体积超限报错。
  const uploadLogo = async (file) => {
    if (!/^image\//.test(file.type)) {
      message.error('请选择图片文件（PNG / JPG / SVG / WebP）')
      return false
    }
    setBusy(true)
    try {
      // 透明图保留 PNG，照片类转 JPEG；最长边 512px，宽版 logo（校徽+校名）拉伸也清晰
      const mime = file.type === 'image/png' || file.type === 'image/webp' ? 'image/png' : 'image/jpeg'
      const data = await compressImage(file, { maxSide: 512, mime, quality: 0.85 })
      const r = await api('/settings/logo', {
        method: 'POST', body: { name: imageName('logo', data), data }
      })
      setLogo(r.logo)
      setPreview((p) => ({ ...p, logo: r.logo }))
      resetBrand()
      message.success('标志已更新，已自动压缩，刷新页面后全局生效')
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
    return false
  }

  const resetLogo = async () => {
    setBusy(true)
    try {
      await api('/settings/logo', { method: 'DELETE' })
      setLogo('')
      setPreview((p) => ({ ...p, logo: '' }))
      resetBrand()
      message.success('已恢复默认 TM 方块')
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 登录左侧图：只替换左半屏，右侧仍是白底表单；不带文字时上传照片/插画即可。
  const uploadHero = async (file) => {
    if (!/^image\//.test(file.type)) {
      message.error('请选择图片文件（PNG / JPG / WebP）')
      return false
    }
    setBusy(true)
    try {
      // 左侧图按 1600px 长边压缩并转 JPEG：铺满半个屏幕，纹理细节比 logo 要求高
      const data = await compressImage(file, { maxSide: 1600, mime: 'image/jpeg', quality: 0.84 })
      const r = await api('/settings/hero', {
        method: 'POST', body: { name: imageName('hero', data), data }
      })
      setHero(r.url)
      setPreview((p) => ({ ...p, hero: r.url }))
      resetBrand()
      message.success('左侧图已更新，仅替换登录页左半屏')
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
    return false
  }

  const resetHero = async () => {
    setBusy(true)
    try {
      await api('/settings/hero', { method: 'DELETE' })
      setHero('')
      setPreview((p) => ({ ...p, hero: '' }))
      resetBrand()
      message.success('已恢复默认左侧视觉')
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 整屏背景：上传后登录页整屏（含登录窗口）都换成这张图，大图自动压缩。
  const uploadBackground = async (file) => {
    if (!/^image\//.test(file.type)) {
      message.error('请选择图片文件（PNG / JPG / WebP / GIF）')
      return false
    }
    setBusy(true)
    try {
      // 背景按 1920px 长边压缩并统一转 JPEG：背景不需要透明，JPEG 体积远小于 PNG
      const data = await compressImage(file, { maxSide: 1920, mime: 'image/jpeg', quality: 0.8 })
      const r = await api('/settings/background', {
        method: 'POST', body: { name: imageName('bg', data), data }
      })
      setBackground(r.url)
      setPreview((p) => ({ ...p, background: r.url }))
      resetBrand()
      message.success('背景图已更新，已自动压缩，登录页整屏生效')
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
    return false
  }

  const resetBackground = async () => {
    setBusy(true)
    try {
      await api('/settings/background', { method: 'DELETE' })
      setBackground('')
      setPreview((p) => ({ ...p, background: '' }))
      resetBrand()
      message.success('已恢复默认背景')
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const onValuesChange = () => {
    const v = form.getFieldsValue()
    setPreview((p) => ({
      ...p,
      name: v.brand_name || p.name,
      subtitle: v.brand_subtitle || p.subtitle,
      tagline: v.brand_tagline || p.tagline
    }))
  }

  return (
    <Row gutter={[16, 16]}>
      <Col xs={24} xl={15}>
        <Card className="ll-card" size="small" title="品牌信息">
          {!canEdit && (
            <Alert type="warning" showIcon style={{ marginBottom: 12 }}
              message={!brandAllowed ? '当前许可未包含自定义品牌外观能力' : '品牌外观编辑未开启'}
              description={!brandAllowed
                ? '请联系授权方重新签发许可，并在签发时勾选「自定义品牌外观」。'
                : '请到「系统设置 → 自定义品牌外观」中打开开关，打开后本页才可编辑。'} />
          )}
          <Form form={form} layout="horizontal" labelAlign="left"
            labelCol={{ flex: '96px' }} wrapperCol={{ flex: 1 }}
            className="ll-form ll-form-h" disabled={!canEdit} onValuesChange={onValuesChange}>
            <Form.Item label="标志">
              <div className="ll-logo-up">
                <BrandMark brand={{ logo }} size="lg" />
                <div className="ll-logo-ops">
                  <Space size={6}>
                    <Upload accept="image/png,image/jpeg,image/webp,image/svg+xml,image/gif"
                      showUploadList={false} beforeUpload={uploadLogo} disabled={!canEdit}>
                      <Button size="small" icon={<UploadOutlined />} loading={busy} disabled={!canEdit}>
                        {logo ? '更换图片' : '上传图片'}
                      </Button>
                    </Upload>
                    {logo && (
                      <Button size="small" danger type="text" onClick={resetLogo} disabled={!canEdit}>
                        恢复默认
                      </Button>
                    )}
                  </Space>
                  <div className="ll-hint">
                    PNG / SVG / JPG，方版或横版均可，上传后自动压缩；显示在左上角与登录页，按原图比例展示
                  </div>
                </div>
              </div>
            </Form.Item>
            <Form.Item label="登录左侧图">
              <div className="ll-logo-up">
                <div className="ll-login-thumb ll-hero-thumb">
                  {hero ? <img src={hero} alt="登录左侧图" /> : <span>默认插画</span>}
                </div>
                <div className="ll-logo-ops">
                  <Space size={6}>
                    <Upload accept="image/png,image/jpeg,image/webp"
                      showUploadList={false} beforeUpload={uploadHero} disabled={!canEdit}>
                      <Button size="small" icon={<UploadOutlined />} loading={busy} disabled={!canEdit}>
                        {hero ? '更换图片' : '上传图片'}
                      </Button>
                    </Upload>
                    {hero && (
                      <Button size="small" danger type="text" onClick={resetHero} disabled={!canEdit}>恢复默认</Button>
                    )}
                  </Space>
                  <div className="ll-hint">
                    {'只替换登录页左半屏，右侧登录窗口保持白底，与图片硬切衔接；建议 1200×1600 竖版，上传后按 cover 铺满裁切'}
                  </div>
                </div>
              </div>
            </Form.Item>
            <Form.Item label="整屏背景">
              <div className="ll-logo-up">
                <div className="ll-login-thumb ll-bg-thumb">
                  {background ? <img src={background} alt="背景图" /> : <span>默认渐变背景</span>}
                </div>
                <div className="ll-logo-ops">
                  <Space size={6}>
                    <Upload accept="image/png,image/jpeg,image/webp,image/gif"
                      showUploadList={false} beforeUpload={uploadBackground} disabled={!canEdit}>
                      <Button size="small" icon={<UploadOutlined />} loading={busy} disabled={!canEdit}>
                        {background ? '更换图片' : '上传图片'}
                      </Button>
                    </Upload>
                    {background && (
                      <Button size="small" danger type="text" onClick={resetBackground} disabled={!canEdit}>恢复默认</Button>
                    )}
                  </Space>
                  <div className="ll-hint">上传后登录页整屏（含左右窗口）全部替换，建议 1920×1080 横版，上传后自动压缩</div>
                </div>
              </div>
            </Form.Item>
            <Form.Item label="平台名称" name="brand_name" extra="留空则使用默认名称 TmLens；显示在左上角、登录页与浏览器标题">
              <Input maxLength={24} placeholder="TmLens" />
            </Form.Item>
            <Form.Item label="副标题" name="brand_subtitle" extra="左上角产品名右侧的一行说明">
              <Input maxLength={30} placeholder="日志审计与主机监控平台" />
            </Form.Item>
            <Form.Item label="标语" name="brand_tagline" extra="左上角品牌区第二行，用 · 分隔能力项">
              <Input maxLength={60} placeholder="日志采集 · 主机指标 · 安全告警 · 资产发现" />
            </Form.Item>
            <Form.Item label=" " colon={false}>
              <Space>
                <Button type="primary" onClick={save} loading={busy} disabled={!canEdit}>保存设置</Button>
                <Button onClick={restore} disabled={!canEdit || busy}>恢复默认</Button>
                {!canEdit && (
                  <Text type="secondary" style={{ fontSize: 12 }}>
                    {!brandAllowed ? '当前许可不包含自定义品牌外观能力' : (!brandEnabled ? '请先在系统设置中打开「自定义品牌外观」' : '仅管理员可修改')}
                  </Text>
                )}
              </Space>
            </Form.Item>
          </Form>
        </Card>
      </Col>
      <Col xs={24} xl={9}>
        <Card className="ll-card" size="small" title="效果预览">
          <div className="ll-preview-bar">
            <BrandMark brand={preview} className="ll-preview-wordmark" />
            <div style={{ minWidth: 0 }}>
              <div className="ll-tb-line">
                <span className="ll-tb-sub">{preview.subtitle || '日志审计与主机监控平台'}</span>
              </div>
              <div className="ll-tb-tag">{preview.tagline || '日志采集 · 主机指标 · 安全告警 · 资产发现'}</div>
            </div>
          </div>
          <Text type="secondary" style={{ fontSize: 11.5, display: 'block', marginTop: 10, lineHeight: 1.8 }}>
            修改后立即生效，无需重启服务。未上传标志时显示内置 TmLens 品牌字标，
            其中 Tm 为系列名、Lens 为产品名；上传自定义标志后会立即替换显示。
          </Text>
        </Card>
      </Col>
    </Row>
  )
}

function LicenseTab({ isAdmin, onLicenseChange }) {
  const [data, setData] = useState(null)
  const [busy, setBusy] = useState(false)
  const [featOpen, setFeatOpen] = useState(false)
  const { message } = AntApp.useApp()

  const load = () => api('/license').then(setData).catch((e) => message.error(e.message))
  useEffect(() => { load() }, [])

  const serial = data?.serial_number || ''
  const machineCode = data?.machine_code || ''

  const copyCode = async () => {
    if (!serial) return
    try {
      await navigator.clipboard.writeText(serial)
      message.success('序列号已复制')
    } catch {
      message.warning('复制失败，请手动选中复制')
    }
  }

  // 清除许可：删除本机 license.json，立刻回到社区版（换机、试用到期回退时用）
  const clearLicense = async () => {
    setBusy(true)
    try {
      const r = await api('/license', { method: 'DELETE' })
      message.success(r.message || '许可已清除，已恢复社区版')
      load()
      onLicenseChange && onLicenseChange()
    } catch (e) {
      message.error(e.message)
    } finally { setBusy(false) }
  }

  // 导出申请文件（.relic）：只含机器码与部署信息，不含密钥，可直接发给授权方
  const exportRequest = async () => {
    setBusy(true)
    try {
      const name = await apiDownload('/license/request', 'tmlens-license-request.relic')
      message.success(`申请文件已导出：${name}`)
    } catch (e) {
      message.error(e.message)
    } finally { setBusy(false) }
  }

  // 选中文件即校验并生效，不再需要粘贴内容或二次点「应用」
  const importLicense = async (file) => {
    setBusy(true)
    try {
      let obj
      try { obj = JSON.parse(await file.text()) } catch { throw new Error('文件内容不是有效的许可文件') }
      if (obj && obj.type === 'tmlens-license-request') {
        throw new Error('这是许可申请文件（.relic），请先发给授权方换取 .lic 许可文件')
      }
      const r = await api('/license', { method: 'POST', body: obj })
      message.success(`授权已生效${r.license?.customer ? '：' + r.license.customer : ''}`)
      load()
      onLicenseChange && onLicenseChange()
    } catch (e) {
      message.error(e.message)
    } finally { setBusy(false) }
    return false
  }

  if (!data) return null
  const lic = data.license || {}
  const pct = data.quota_pct || 0
  const sys = data.system || {}
  const today = new Date().toLocaleDateString('sv-SE')
  // 许可到期按自然日算：到期当天仍可用，故当天显示「今日到期」，次日才显示已过期
  const leftDays = (() => {
    if (!lic.expires_at) return null
    const exp = Date.parse(`${lic.expires_at}T00:00:00`)
    const now = Date.parse(`${today}T00:00:00`)
    if (Number.isNaN(exp) || Number.isNaN(now)) return null
    return Math.round((exp - now) / 86400000)
  })()
  const supportLevel = lic.support_level && lic.support_level !== 'none' ? lic.support_level : ''
  const supportExpired = !!lic.support_until && lic.support_until < today
  // 服务支持是否在期内：后端按「有等级 + 未到期」判定，前端只负责展示
  const supportActive = !!data.support_active
  const isPaid = lic.edition !== 'community'
  const arch = sys.arch && sys.arch_go && sys.arch_go !== sys.arch
    ? `${sys.arch}（${sys.arch_go}）` : (sys.arch || '-')

  // 功能对照单元格：有=对勾，无=短横，其他=说明文字
  const renderMatrixCell = (v) => {
    if (v === true) return <CheckOutlined className="ll-lic-yes" />
    if (v === false) return <span className="ll-lic-no">—</span>
    return <span className="ll-lic-matrix-txt">{v}</span>
  }

  return (
    <div className="ll-lic">
      <Card
        size="small"
        className="ll-card"
        title={<Space size={8}><SafetyCertificateOutlined />当前授权</Space>}
        extra={
          <Button size="small" type="text" icon={<AppstoreOutlined />} onClick={() => setFeatOpen(true)}>
            功能对照
          </Button>
        }
      >
        {/* 基本信息：授权对象 / 编号 / 序列号 / 运行环境，一行一件事，方便抄给对方核对 */}
        <div className="ll-lic-id">
          <div className="ll-lic-id-row">
            <span className="k">授权对象</span>
            <span className="v">{lic.customer || '-'}</span>
            <span className="k k-2">授权编号</span>
            <span className="v ll-mono">{lic.license_id || '-'}</span>
          </div>
          <div className="ll-lic-id-row">
            <span className="k">序列号</span>
            <span className="ll-mono ll-serial">{serial || '-'}</span>
            <Button size="small" type="text" icon={<CopyOutlined />} onClick={copyCode} disabled={!serial}>复制</Button>
            <span className="ll-lic-mc">
              机器码 <span className="ll-mono">{machineCode || '-'}</span>
            </span>
          </div>
          <div className="ll-lic-id-row">
            <span className="k">运行环境</span>
            <span className="v ll-lic-env">
              <span>{sys.os_version || '-'}</span>
              <Tag bordered={false} className="ll-mono">{arch}</Tag>
              {sys.cpus ? <span className="ll-lic-dim">{sys.cpus} 核</span> : null}
              {sys.kernel ? <span className="ll-lic-dim">内核 {sys.kernel}</span> : null}
            </span>
          </div>
        </div>

        {/* 两个半透明块：左边「买到多少资产」，右边「出问题谁管、管到什么时候」，互不混读 */}
        <Row gutter={[14, 14]}>
          <Col xs={24} lg={12}>
            <div className="ll-lic-box">
              <div className="ll-lic-box-head"><SafetyCertificateOutlined />使用授权</div>
              <div className="ll-lic-kv">
                <div className="ll-lic-kv-row">
                  <span className="k">授权版本</span>
                  <span className="v">
                    {/* 版本用一枚小铭牌标识；商业授权紧跟客户名称，研发授权不显示公司 */}
                    <span className={`ll-lic-badge ${isPaid ? 'is-paid' : 'is-free'}`}>
                      {editionLabel(lic.edition)}
                    </span>
                    {editionShowCustomer(lic.edition) && lic.customer && lic.customer !== editionLabel(lic.edition) ? (
                      <span className="ll-lic-badge-cust">{lic.customer}</span>
                    ) : null}
                  </span>
                </div>
                <div className="ll-lic-kv-row">
                  <span className="k">主机上限</span>
                  <span className="v"><b className="ll-lic-num">{lic.max_hosts}</b> 台资产</span>
                </div>
                <div className="ll-lic-kv-row">
                  <span className="k">已用资产</span>
                  <div className="v">
                    <div className="ll-quota">
                      <div className="ll-quota-num">
                        <b>{data.used}</b>
                        <span>/ {lic.max_hosts} 台</span>
                        <Text type={pct >= 100 ? 'danger' : 'secondary'} style={{ fontSize: 12 }}>已用 {pct}%</Text>
                      </div>
                      <Progress percent={pct} showInfo={false} strokeWidth={5}
                        status={pct >= 100 ? 'exception' : 'normal'} />
                    </div>
                  </div>
                </div>
                <div className="ll-lic-kv-row">
                  <span className="k">有效期</span>
                  <span className="v">
                    {/* 社区版没有授权到期概念，直接写「永久有效」，不拿空日期糊弄 */}
                    {!lic.expires_at ? (
                      <>永久有效<Text type="secondary" style={{ fontSize: 12, marginLeft: 8 }}>社区版长期可用，不设到期日</Text></>
                    ) : (
                      <>
                        {lic.expires_at}
                        {leftDays !== null && (
                          <Text
                            type={leftDays < 0 ? 'danger' : leftDays <= 30 ? 'warning' : 'secondary'}
                            style={{ fontSize: 12, marginLeft: 8 }}
                          >
                            {leftDays < 0 ? `已过期 ${-leftDays} 天` : leftDays === 0 ? '今日到期' : `剩余 ${leftDays} 天`}
                          </Text>
                        )}
                      </>
                    )}
                  </span>
                </div>
              </div>
            </div>
          </Col>
          <Col xs={24} lg={12}>
            <div className={`ll-lic-box ll-lic-support ${supportActive ? 'is-ok' : 'is-off'}`}>
              <div className="ll-lic-box-head"><CustomerServiceOutlined />服务支持</div>
              {/* 一版本一枚标识：社区 / 研发 / 试用默认不含服务授权，不再铺开等级/期限/能力清单 */}
              <div className="ll-lic-support-body">
                <span className={`ll-lic-badge ${supportActive ? 'is-paid' : 'is-free'}`}>
                  {supportActive
                    ? (SUPPORT[supportLevel] || '服务支持已开通')
                    : supportLevel
                      ? '服务授权已到期'
                      : ['community', 'dev', 'trial'].includes(String(lic.edition || 'community').toLowerCase())
                        ? `${editionLabel(lic.edition)}不包含服务授权`
                        : '未开通服务授权'}
                </span>
                {supportActive
                  ? <span className="ll-lic-support-sub">
                    {lic.support_until ? `支持至 ${lic.support_until}` : '随授权长期有效'} · {SUPPORT_CAPS.slice(0, 3).join(' / ')}
                  </span>
                  : <span className="ll-lic-support-sub">社区版可自行升级版本；服务支持另提供远程协助、规则库与解析适配</span>}
              </div>
            </div>
          </Col>
        </Row>

        {/* 功能对照不常驻，点右上角「功能对照」按钮再弹窗看 */}
        <Modal
          open={featOpen}
          onCancel={() => setFeatOpen(false)}
          title={<Space size={8}><AppstoreOutlined />功能对照</Space>}
          footer={<Button onClick={() => setFeatOpen(false)}>关闭</Button>}
          width={600}
          className="ll-lic-feat-modal"
        >
          <div className="ll-lic-feat-tip" style={{ marginBottom: 8 }}>
            当前版本：{editionLabel(lic.edition)}
          </div>
          <table className="ll-lic-matrix">
            <thead>
              <tr>
                <th>功能</th>
                <th className={!isPaid ? 'is-cur' : ''}>社区版</th>
                <th className={isPaid ? 'is-cur' : ''}>授权版（试用 / 研发 / 企业 / 旗舰）</th>
              </tr>
            </thead>
            <tbody>
              {FEATURE_MATRIX(lic.max_hosts).map((f) => (
                <tr key={f.name}>
                  <td className="ll-lic-matrix-name">{f.name}</td>
                  <td className={!isPaid ? 'is-cur' : ''}>{renderMatrixCell(f.free)}</td>
                  <td className={isPaid ? 'is-cur' : ''}>{renderMatrixCell(f.paid)}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="ll-lic-feat-foot">
            社区版包含日志审计、主机监控、告警与资产扫描，50 台资产授权，在线数据最多 30 天、离线数据最多 60 天，
            不支持新增事件订阅和告警订阅；授权版放开订阅、留存天数、报表、SSO、开放接口与资产额度。
            需要授权或提高额度，请邮件联系 <a href="mailto:wenkee@foxmail.com">wenkee@foxmail.com</a>。
          </div>
        </Modal>


        <div className="ll-lic-note">
          {lic.edition === 'community' ? (
            <>
              当前为社区版：资产上限 {lic.max_hosts || 50} 台，在线数据最多 30 天、离线数据最多 60 天，
              不支持新增订阅，且不包含服务授权。
              需要试用授权或更高版本，请邮件联系 <a href="mailto:wenkee@foxmail.com">wenkee@foxmail.com</a>。
            </>
          ) : (
            <>
              {data.reason}。
              {supportActive
                ? '授权与服务支持均在有效期内。'
                : supportLevel
                  ? '服务支持已到期，远程协助与规则库适配暂不可用；版本升级仍可自行使用。'
                  : '当前授权不包含服务支持，远程协助与规则库适配暂不可用；版本升级仍可自行使用。'}
              开通服务支持或提升额度，请邮件联系 <a href="mailto:wenkee@foxmail.com">wenkee@foxmail.com</a>。
            </>
          )}
        </div>

        <Divider style={{ margin: '16px 0 14px' }} />
        <div style={{ fontSize: 13, fontWeight: 600, marginBottom: 10 }}>
          <Space size={8}><CloudUploadOutlined />许可申请与导入</Space>
        </div>
        <div className="ll-lic-flow" style={{ marginBottom: 14 }}>
          <div><b>1</b>导出申请文件（.relic，含序列号、机器码、系统与架构）</div>
          <div><b>2</b>发给授权方，换取签名后的 .lic 许可文件</div>
          <div><b>3</b>导入 .lic 文件，立即生效、无需重启</div>
        </div>

        <Space wrap size={8}>
          <Button type="primary" icon={<DownloadOutlined />} onClick={exportRequest}
            loading={busy} disabled={!isAdmin}>导出申请文件（.relic）</Button>
          <Upload beforeUpload={importLicense} showUploadList={false} accept=".lic,.json" disabled={!isAdmin}>
            <Button icon={<CloudUploadOutlined />} disabled={!isAdmin || busy}>导入许可文件（.lic）</Button>
          </Upload>
          {lic.edition !== 'community' && (
            <Popconfirm
              title="确认清除本机许可？"
              description="清除后立即回到社区版（50 台资产上限，在线 30 天 / 离线 60 天），需重新导入 .lic 才能恢复。"
              okText="确认清除" cancelText="取消" okButtonProps={{ danger: true }}
              onConfirm={clearLicense} disabled={!isAdmin || busy}
            >
              <Button danger icon={<DeleteOutlined />} disabled={!isAdmin || busy}>清除许可</Button>
            </Popconfirm>
          )}
        </Space>

      </Card>
    </div>
  )
}


// 数据与归档：一条容量概览 + 一条归档策略 + 一张「每日在线数据」表，可直接归档某一天。
function ArchiveTab({ isAdmin }) {
  const [paid, setPaid] = useState(false)
  const [st, setSt] = useState(null)
  const [days, setDays] = useState([])
  const [totals, setTotals] = useState({})
  const [job, setJob] = useState({})
  const [busy, setBusy] = useState(false)
  const [ready, setReady] = useState(false)
  const [form] = Form.useForm()
  const { message } = AntApp.useApp()

  useEffect(() => { api('/backup/config').then((d) => setPaid(!!d.allowed)).catch(() => {}) }, [])

  const load = async () => {
    try {
      const [s, d] = await Promise.all([api('/system/storage'), api('/archives/days')])
      setSt(s)
      setDays(d.items || [])
      setTotals(d)
      setJob(d.job || {})
      if (!ready) {
        form.setFieldsValue({
          archive_enabled: !!s.archive_enabled,
          archive_after_days: s.archive_after_days || 30,
          archive_keep_online: d.keep_online !== false
        })
        setReady(true)
      }
    } catch (e) { message.error(e.message) }
  }
  useEffect(() => { load() }, [])

  // 后台任务运行时每 3 秒刷新一次
  useEffect(() => {
    if (!job.running) return
    const t = setInterval(load, 3000)
    return () => clearInterval(t)
  }, [job.running])

  const savePolicy = async () => {
    const v = await form.validateFields()
    setBusy(true)
    try {
      await api('/settings', { method: 'PUT', body: v })
      message.success(v.archive_enabled ? '已开启自动归档' : '已关闭自动归档')
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const runNow = async () => {
    setBusy(true)
    try {
      const r = await api('/archives/run', { method: 'POST', body: { max_days: 10 } })
      message.success(`已开始归档 ${r.cutoff_days} 天前的数据，进度见下方`)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 直接归档某一天：不阈值、不看保留策略，点哪天处理哪天。
  const runDay = async (day) => {
    setBusy(true)
    try {
      await api('/archives/run', { method: 'POST', body: { day } })
      message.success(`已开始归档 ${day}，进度见下方`)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const ratioText = (raw, bytes) => {
    if (!(raw > 0 && bytes > 0)) return <Text type="secondary" style={{ fontSize: 12 }}>—</Text>
    const x = raw / bytes
    return <span className="ll-mono" style={{ fontSize: 12, color: '#0f766e' }}>
      {x.toFixed(1)} : 1 <Text type="secondary" style={{ fontSize: 11 }}>（省 {Math.round((1 - 1 / x) * 100)}%）</Text>
    </span>
  }

  const restoreArchive = async (a) => {
    setBusy(true)
    try {
      const res = await api(`/archives/${a.id}/restore`, { method: 'POST' })
      message.success(`已恢复 ${res.rows.toLocaleString()} 条日志到 ${res.day}`)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const download = async (a) => {
    try {
      const res = await fetch(`${BASE}/api/archives/${a.id}/download`, {
        headers: { Authorization: `Bearer ${getToken()}` }
      })
      if (!res.ok) throw new Error('下载失败')
      const blob = await res.blob()
      const url = URL.createObjectURL(blob)
      const el = document.createElement('a')
      el.href = url
      el.download = `logs-${a.day}.${a.path?.endsWith('.gz') ? 'csv.gz' : 'csv.zst'}`
      document.body.appendChild(el)
      el.click()
      el.remove()
      URL.revokeObjectURL(url)
    } catch (e) { message.error(e.message) }
  }

  const uploadOne = async (a) => {
    setBusy(true)
    try {
      const res = await api('/backup/upload', { method: 'POST', body: { id: a.id } })
      message.success(`已上传 ${res.uploaded} 个归档${res.failed?.length ? `，${res.failed.length} 个失败` : ''}`)
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const remove = async (a) => {
    try {
      await api(`/archives/${a.id}`, { method: 'DELETE' })
      message.success('归档文件已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  if (!st) return null
  const sv = st.storage || {}
  const host = st.host || {}
  // 在线/离线汇总取后端全表统计，不受列表 limit 影响；老接口没有时用列表求和兜底。
  const onlineRows = totals.online_rows ?? days.reduce((a, d) => a + (d.rows || 0), 0)
  const onlineBytes = totals.online_bytes ?? days.reduce((a, d) => a + (d.rows > 0 ? (d.bytes || 0) : 0), 0)
  const offlineRows = totals.offline_rows ?? (sv.archive_rows || 0)
  const offlineBytes = totals.offline_bytes || 0
  const rawSum = totals.offline_raw_bytes || 0
  const byteSum = offlineBytes
  const diskPct = Math.round(host.disk_pct || 0)

  return (
    <Space direction="vertical" size={12} style={{ width: '100%', marginTop: 8 }}>
      {/* 容量概览：一整条，避免左右卡片高度不一留下大片空白 */}
      <Card size="small" className="ll-card" styles={{ body: { padding: '12px 16px' } }}>
        <div className="ll-archive-stats">
          <div className="ll-archive-stat">
            <div className="t">在线日志</div>
            <div className="v">{onlineRows.toLocaleString()}<span className="u">条</span></div>
          </div>
          <div className="ll-archive-stat">
            <div className="t">在线大小（估算）</div>
            <div className="v">{fmtBytes(onlineBytes)}</div>
          </div>
          <div className="ll-archive-stat">
            <div className="t">离线日志</div>
            <div className="v">{offlineRows.toLocaleString()}<span className="u">条</span></div>
          </div>
          <div className="ll-archive-stat">
            <div className="t">离线大小（压缩后）</div>
            <div className="v">{fmtBytes(byteSum)}</div>
          </div>
          <div className="ll-archive-stat">
            <div className="t">整体压缩比</div>
            <div className="v">{rawSum > 0 && byteSum > 0
              ? `${(rawSum / byteSum).toFixed(1)} : 1`
              : '—'}</div>
          </div>
          <div className="ll-archive-stat">
            <div className="t">数据盘 {host.disk_mount || '/'}</div>
            <div className="v" style={{ fontSize: 14 }}>{fmtBytes(host.disk_used)} / {fmtBytes(host.disk_total)}</div>
            <Progress percent={diskPct} size="small" showInfo={false}
              status={diskPct >= 90 ? 'exception' : 'normal'} style={{ marginTop: 2 }} />
          </div>
        </div>
        <div className="ll-archive-foot">
          在线原始 {fmtBytes(onlineBytes)} · 离线原始 {fmtBytes(rawSum)} · 归档文件 {(sv.archive_files || 0).toLocaleString()} 个
          　|　数据库体积 {fmtBytes(sv.db_size)} · 日志表体积 {fmtBytes(sv.logs_size)} · 最早日志 {sv.oldest_log || '无数据'}
          {st.archive_dir ? ` · 归档目录 ${st.archive_dir}` : ''}
        </div>
      </Card>

      {/* 归档策略：横排一条，开关 / 阈值 / 按钮 / 上次执行在同一行 */}
      <Card size="small" className="ll-card" title={<Space><InboxOutlined />归档策略</Space>}
        styles={{ body: { padding: '10px 16px' } }}>
        <Form form={form} layout="inline" disabled={!isAdmin}>
          <Form.Item name="archive_enabled" label="自动归档" valuePropName="checked" style={{ marginBottom: 0 }}>
            <Switch checkedChildren="开启" unCheckedChildren="关闭" />
          </Form.Item>
          <Form.Item name="archive_after_days" label="归档阈值" style={{ marginBottom: 0 }}>
            <InputNumber min={1} max={3650} style={{ width: 120 }} addonAfter="天前" />
          </Form.Item>
          <Form.Item name="archive_keep_online" label="在线/离线共存" valuePropName="checked" style={{ marginBottom: 0 }}>
            <Switch checkedChildren="保留在线" unCheckedChildren="归档后删除" />
          </Form.Item>
          <Form.Item style={{ marginBottom: 0 }}>
            <Button type="primary" onClick={savePolicy} loading={busy} disabled={!isAdmin}>保存策略</Button>
          </Form.Item>
          <Form.Item style={{ marginBottom: 0 }}>
            <Button icon={<CloudUploadOutlined />} onClick={runNow} loading={busy} disabled={!isAdmin || job.running}>
              {job.running ? `归档中 ${job.elapsed || 0}s` : '立即归档'}
            </Button>
          </Form.Item>
        </Form>
        <div className="ll-archive-foot">
          默认「保留在线」：归档只生成离线副本，在线日志继续可查；改为「归档后删除」则导出后从在线库清理。
          每小时检查一次，压缩格式 zstd；在线保留天数在「数据清理」里设置。
          {!job.running && job.last_at && (
            <span>　上次执行 {fmtTime(job.last_at)}，处理 {(job.last || []).length} 天
              {(job.last || []).length > 0 && ` · 共 ${(job.last || []).reduce((a, b) => a + (b.rows || 0), 0).toLocaleString()} 条`}</span>
          )}
        </div>
        {job.error && <Alert style={{ marginTop: 8 }} type="warning" showIcon message={job.error} />}
      </Card>

      {/* 每日在线数据 + 归档记录，一张表看完，可直接对某天归档 */}
      <Card size="small" className="ll-card" title="每日在线数据"
        extra={<Space size={10}>
          {paid && (
            <Button size="small" icon={<CloudUploadOutlined />} loading={busy} disabled={!isAdmin}
              onClick={async () => {
                setBusy(true)
                try {
                  const r = await api('/backup/upload', { method: 'POST', body: { all: true } })
                  message.success(`已上传 ${r.uploaded} 个归档${r.failed?.length ? `，${r.failed.length} 个失败` : ''}`)
                } catch (e) { message.error(e.message) } finally { setBusy(false) }
              }}>上传全部到远程</Button>
          )}
          <Button size="small" icon={<ReloadOutlined />} onClick={load}>刷新</Button>
          <Text type="secondary" style={{ fontSize: 12 }}>条数与大小为在线库实时统计；归档后点「恢复」可导回</Text>
        </Space>}>
        <Table
          size="small" rowKey="day" dataSource={days}
          scroll={{ x: 1100 }}
          pagination={{ pageSize: 15, hideOnSinglePage: true }}
          locale={{ emptyText: '暂无在线日志与归档记录' }}
          columns={[
            { title: '日期', dataIndex: 'day', width: 116, render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v}</span> },
            {
              title: '在线条数', dataIndex: 'rows', width: 100, align: 'right',
              render: (v) => v > 0 ? <span className="ll-mono" style={{ fontSize: 12 }}>{v.toLocaleString()}</span>
                : <Text type="secondary" style={{ fontSize: 12 }}>—</Text>
            },
            {
              title: '在线大小', dataIndex: 'bytes', width: 100, align: 'right',
              render: (v, r) => r.online ? <span className="ll-mono" style={{ fontSize: 12 }}>{fmtBytes(v)}</span>
                : <Text type="secondary" style={{ fontSize: 12 }}>—</Text>
            },
            {
              title: '离线条数', width: 100, align: 'right',
              render: (_, r) => r.offline
                ? <span className="ll-mono" style={{ fontSize: 12 }}>{(r.archive.rows || 0).toLocaleString()}</span>
                : <Text type="secondary" style={{ fontSize: 12 }}>—</Text>
            },
            {
              title: '离线大小（压缩后）', width: 150, align: 'right',
              render: (_, r) => r.offline
                ? <span className="ll-mono" style={{ fontSize: 12 }}>{fmtBytes(r.archive.bytes)}
                    <Text type="secondary" style={{ fontSize: 11 }}> / 原始 {fmtBytes(r.archive.raw_bytes)}</Text></span>
                : <Text type="secondary" style={{ fontSize: 12 }}>—</Text>
            },
            {
              title: '状态', width: 130,
              render: (_, r) => <Space size={2} wrap={false}>
                {r.online && <Tag color="blue" bordered={false}>在线</Tag>}
                {r.offline && <Tag color="green" bordered={false}>已归档</Tag>}
                {r.status === 'failed' && <Tag color="red" bordered={false}>失败</Tag>}
                {r.status === 'exporting' && <Tag color="blue" bordered={false}>归档中</Tag>}
                {!r.online && !r.offline && <Text type="secondary">—</Text>}
              </Space>
            },
            {
              title: '压缩比', width: 132,
              render: (_, r) => r.offline
                ? ratioText(r.archive.raw_bytes, r.archive.bytes)
                : <Text type="secondary" style={{ fontSize: 12 }}>—</Text>
            },
            {
              title: '操作', width: 300, align: 'right',
              render: (_, r) => {
                const a = r.archive
                // 共存模式下已归档的天仍可重新生成离线副本（在线数据没被删）
                const canArchive = r.online && !job.running
                const keep = totals.keep_online !== false
                return <Space size={4}>
                  {canArchive && (
                    <Popconfirm title={`${r.offline ? '更新' : '归档'} ${r.day} 的离线副本？`}
                      description={keep
                        ? '只生成压缩副本，在线日志继续保留、可查；随后可随时恢复或下载。'
                        : '会导出成压缩 CSV 并从在线库清理，之后可从这里恢复。'}
                      okText={r.offline ? '更新' : '归档'} cancelText="取消" disabled={!isAdmin}
                      onConfirm={() => runDay(r.day)}>
                      <Button size="small" type="primary" loading={busy} disabled={!isAdmin}>
                        {r.offline ? '更新归档' : '归档'}
                      </Button>
                    </Popconfirm>
                  )}
                  {a?.status === 'done' && <>
                    <Popconfirm
                      title="恢复这个归档到在线库？"
                      description="会先清掉该天现有的在线日志，再导入归档内容；重复恢复不会产生重复日志。"
                      okText="恢复" cancelText="取消" disabled={!isAdmin}
                      onConfirm={() => restoreArchive(a)}
                    >
                      <Button size="small" icon={<RollbackOutlined />} loading={busy} disabled={!isAdmin}>恢复</Button>
                    </Popconfirm>
                    <Button size="small" icon={<DownloadOutlined />} onClick={() => download(a)}>下载</Button>
                    {paid && (
                      <Button size="small" icon={<CloudUploadOutlined />} loading={busy}
                        disabled={!isAdmin} onClick={() => uploadOne(a)}>上传备份</Button>
                    )}
                    <Button size="small" danger type="text" icon={<DeleteOutlined />}
                      disabled={!isAdmin} onClick={() => remove(a)} />
                  </>}
                  {a?.status === 'failed' && (
                    <Popconfirm title="重试归档这一天？" okText="重试" cancelText="取消" disabled={!isAdmin}
                      onConfirm={() => runDay(r.day)}>
                      <Button size="small" loading={busy} disabled={!isAdmin}>重试</Button>
                    </Popconfirm>
                  )}
                </Space>
              }
            }
          ]}
        />
      </Card>
    </Space>
  )
}

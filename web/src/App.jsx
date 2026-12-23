import React, { useCallback, useEffect, useMemo, useState } from 'react'
import { Routes, Route, useLocation, useNavigate, Navigate } from 'react-router-dom'
import { Layout, Menu, Avatar, Dropdown, Tag, Space, Modal, Form, Input, Button, App as AntApp, Tooltip, QRCode, Alert, Typography, Spin } from 'antd'
import {
  LogoutOutlined, LockOutlined, SafetyCertificateOutlined, UserOutlined,
  MenuFoldOutlined, MenuUnfoldOutlined, DownOutlined, ReloadOutlined,
  SunOutlined, MoonOutlined, CheckOutlined
} from '@ant-design/icons'
import { api, getToken, saveSession, clearSession, fmtBytes, fmtBps, setFieldLabels, editionLabel, editionShowCustomer } from './api'
import { useBrand, RELEASE_CHANNEL } from './brand'
import { useI18n, useTheme } from './i18n'
import BrandMark from './components/BrandMark'
import NavIcon from './components/NavIcons'
import Login from './pages/Login'
import Overview from './pages/Overview'
import Hosts from './pages/Hosts'
import HostDetail from './pages/HostDetail'
import Logs from './pages/Logs'
import Alerts from './pages/Alerts'
import Events from './pages/Events'
import EventDetail from './components/EventDetail'
import Ingest from './pages/Ingest'
import AssetManage from './pages/AssetManage'
import ParserLibrary from './pages/ParserLibrary'
import Settings from './pages/Settings'
import SystemSettings from './pages/SystemSettings'
import Users from './pages/Users'

const { Header, Sider, Content } = Layout
const { Paragraph, Text } = Typography

// 导航按业务域分组，与 Tm 系列其它平台保持同一套结构。
// 用函数返回，使导航文案随界面语言切换。
const MODULE_FOR_KEY = {
  '/': 'overview', '/hosts': 'hosts', '/logs': 'logs', '/alerts': 'alerts',
  '/events': 'events', '/assets/manage': 'assets', '/ingest': 'ingest',
  '/parsers': 'parsers', '/settings': 'settings', '/system-settings': 'settings', '/users': 'users'
}
const navAllowed = (nav, perms) => {
  if (!perms || perms.includes('*')) return nav
  return nav.map((g) => ({
    ...g,
    children: (g.children || []).filter((item) => {
      const mod = MODULE_FOR_KEY[item.key]
      return !mod || perms.some((p) => p.startsWith(mod + '.'))
    })
  })).filter((g) => (g.children || []).length > 0)
}

const buildNav = (t) => [
  {
    type: 'group', label: t('nav.overview'),
    children: [{ key: '/', icon: <NavIcon name="overview" />, label: t('nav.overview') }]
  },
  {
    type: 'group', label: t('nav.monitor'),
    children: [
      // 日志分析 → 主机监控 → 事件中心 → 安全中心：先看日志与指标，
      // 再看主机/系统类运维事件，最后是安全类事件（暴力破解/异常登录/提权）。
      { key: '/logs', icon: <NavIcon name="logs" />, label: t('nav.logs') },
      { key: '/hosts', icon: <NavIcon name="hosts" />, label: t('nav.hosts') },
      { key: '/events', icon: <NavIcon name="events" />, label: t('nav.events') },
      { key: '/alerts', icon: <NavIcon name="alerts" />, label: t('nav.alerts') }
    ]
  },
  {
    type: 'group', label: t('nav.assets'),
    children: [
      { key: '/assets/manage', icon: <NavIcon name="assets" />, label: t('nav.assets.manage') },
      { key: '/ingest', icon: <NavIcon name="ingest" />, label: t('nav.assets.ingest') }
    ]
  },
  {
    type: 'group', label: t('nav.system'),
    children: [
      { key: '/settings', icon: <NavIcon name="settings" />, label: t('nav.settings') },
      { key: '/users', icon: <NavIcon name="users" />, label: t('nav.users') },
      { key: '/parsers', icon: <NavIcon name="parsers" />, label: t('nav.parsers') }
    ]
  }
]

// 叶子路由列表，用于侧栏高亮。导航分组的 children 即叶子项。
const flatNav = (nav) => nav.flatMap((g) => (g.children || []))

export default function App() {
  const [token, setToken] = useState(getToken())
  const [me, setMe] = useState(null)
  const [perms, setPerms] = useState([])
  const [collapsed, setCollapsed] = useState(false)
  const [pwdOpen, setPwdOpen] = useState(false)
  const [profileOpen, setProfileOpen] = useState(false)
  const [twoFactorOpen, setTwoFactorOpen] = useState(false)
  const location = useLocation()
  const navigate = useNavigate()
  const { message } = AntApp.useApp()
  const brand = useBrand()
  const { t } = useI18n()
  const { isDark } = useTheme()

  const NAV = useMemo(() => navAllowed(buildNav(t), perms), [t, perms])
  const FLAT = useMemo(() => flatNav(NAV), [NAV])

  const loadMe = useCallback(async () => {
    try {
      const data = await api('/auth/me')
      setMe(data)
      setPerms(data.permissions || [])
      // 版本信息随用户一起落到本地会话，规则页据此判断社区版能力，避免每页再请求一次
      saveSession(getToken(), { ...data.user, edition: data.edition, customer: data.customer, max_hosts: data.max_hosts })
      // 字段字典随登录加载，日志详情与规则试跑都用现场自定义显示名
      api('/parser-fields').then((d) => setFieldLabels(d.items)).catch(() => {})
    } catch (e) { /* 401 已跳转 */ }
  }, [])

  useEffect(() => {
    if (token) loadMe()
  }, [token, loadMe])

  // 会话空闲超时：无任何交互超过设定时长自动退出，避免值守终端长期挂着。
  useEffect(() => {
    if (!token || !me?.session_idle_min) return
    let timer
    const reset = () => {
      clearTimeout(timer)
      timer = setTimeout(() => {
        clearSession()
        setToken('')
        setMe(null)
        message.info('会话空闲超时，已自动退出登录')
        navigate('/login', { replace: true })
      }, me.session_idle_min * 60 * 1000)
    }
    const events = ['mousemove', 'keydown', 'click', 'scroll', 'touchstart']
    events.forEach((e) => window.addEventListener(e, reset, { passive: true }))
    reset()
    return () => {
      clearTimeout(timer)
      events.forEach((e) => window.removeEventListener(e, reset))
    }
  }, [token, me?.session_idle_min, message, navigate])

  const onLogin = (tok, user) => {
    saveSession(tok, user)
    setToken(tok)
    navigate('/', { replace: true })
  }

  const onLogout = () => {
    clearSession()
    setToken('')
    setMe(null)
    navigate('/login')
  }

  if (!token) {
    return (
      <Routes>
        <Route path="/login" element={<Login onLogin={onLogin} />} />
        <Route path="/reset-password" element={<ResetPassword />} />
        <Route path="*" element={<Navigate to="/login" replace />} />
      </Routes>
    )
  }

  // 最长前缀匹配，理由同上：子页面必须优先于父路径，不能依赖 NAV 的书写顺序
  const current = FLAT
    .filter((m) => m.key !== '/' && location.pathname.startsWith(m.key))
    .sort((a, b) => b.key.length - a.key.length)[0]?.key || '/'
  // 社区版显示「社区版」；商业授权显示公司名称，但研发授权只显示「研发授权」
  const editionLabelText = editionLabel(me?.edition)
  const editionName = editionShowCustomer(me?.edition) && me?.customer && me.customer !== editionLabelText
    ? me.customer : editionLabelText
  // 顶栏默认显示姓名（display_name），没填过才回退账号；头像有图就显示图片，否则显示姓名首字。
  const userName = me?.user?.display_name || me?.user?.username || 'admin'
  const initial = String(userName).slice(0, 1).toUpperCase()
  const userAvatar = me?.user?.avatar || ''

  return (
    <Layout className="ll-app">
      <Header className="ll-topbar">
        <div className="ll-tb-brand" onClick={() => navigate('/')}>
          <BrandMark brand={brand} className="ll-tb-wordmark" />
          <div className="ll-tb-text">
            <div className="ll-tb-line">
              <span className="ll-tb-sub">{brand.subtitle}</span>
            </div>
            <div className="ll-tb-tag">{brand.tagline}</div>
          </div>
        </div>

        <div className="ll-topbar-right">
          <ThemeSwitch />
          <Tag className="ll-edition">{editionName}</Tag>
          <Dropdown
            placement="bottomRight"
            menu={{
              items: [
                { key: 'who', label: <span style={{ fontSize: 12, color: '#98a2b3' }}>{me?.user?.display_name ? `${me.user.display_name} · ` : ''}{me?.user?.username} · {(me?.user?.role === 'admin' ? '超级管理员' : me?.user?.role === 'operator' ? '运维' : '只读')}</span>, disabled: true },
                { type: 'divider' },
                { key: 'profile', icon: <UserOutlined />, label: '修改个人信息' },
                { key: 'pwd', icon: <LockOutlined />, label: '修改密码' },
                { type: 'divider' },
                { key: 'logout', icon: <LogoutOutlined />, label: '退出登录', danger: true }
              ],
              onClick: ({ key }) => {
                if (key === 'logout') onLogout()
                if (key === 'pwd') setPwdOpen(true)
                if (key === 'profile') setProfileOpen(true)
              }
            }}
          >
            <div className="ll-user">
              <Avatar size={26} src={userAvatar || undefined} style={{ background: userAvatar ? 'transparent' : '#2563eb', fontSize: 12 }}>{userAvatar ? null : initial}</Avatar>
              <span className="ll-user-name">{userName}</span>
              <DownOutlined className="ll-caret" />
            </div>
          </Dropdown>
        </div>
      </Header>

      <Layout>
        <Sider
          className="ll-sider" width={180} collapsedWidth={56} theme={isDark ? 'dark' : 'light'}
          collapsible collapsed={collapsed} trigger={null}
        >
          <Menu
            mode="inline"
            theme={isDark ? 'dark' : 'light'}
            className="ll-nav"
            inlineIndent={10}
            selectedKeys={[current]}
            items={NAV}
            onClick={({ key }) => navigate(key)}
          />
          <TopResources variant="sider" />
          <div className="ll-sider-foot">
            <div className="ll-ver">
              <div className="ll-ver-line">v{me?.version || '1.0.0'}<span className="ll-ver-beta">{RELEASE_CHANNEL}</span></div>
              <div className="ll-ver-line sub">
                {editionLabelText}{me?.expires_at ? ` · 授权至 ${String(me.expires_at).slice(0, 10)}` : ' · 长期有效'}
              </div>
            </div>
            <button className="ll-collapse" onClick={() => setCollapsed((v) => !v)}>
              {collapsed ? <MenuUnfoldOutlined /> : <><MenuFoldOutlined /><span>收起</span></>}
            </button>
          </div>
        </Sider>

        <Content className="ll-main">
          {/* 页面标题与副标题已去掉：左侧菜单已标出当前页面，正文再放一行只会白占空间 */}
          <Routes>
            <Route path="/" element={<Overview />} />
            <Route path="/hosts" element={<Hosts />} />
            <Route path="/hosts/:id" element={<HostDetail />} />
            <Route path="/logs" element={<Logs />} />
            <Route path="/alerts" element={<Alerts />} />
            <Route path="/alerts/:id" element={<EventDetail kind="alert" />} />
            <Route path="/events" element={<Events />} />
            <Route path="/events/:id" element={<EventDetail kind="event" />} />
            <Route path="/ingest" element={<Ingest />} />
            <Route path="/assets/manage" element={<AssetManage />} />
            <Route path="/parsers" element={<ParserLibrary />} />
            <Route path="/settings" element={<Settings onLicenseChange={loadMe} />} />
            <Route path="/system-settings" element={<SystemSettings />} />
            <Route path="/users" element={<Users />} />
            {/* 旧入口：日志拆分撤销后，老的 Agent 子菜单链接回到统一日志页 */}
            <Route path="/logs/agent" element={<Navigate to="/logs" replace />} />
            {/* 旧入口：服务状态已收进平台管理的页签 */}
            <Route path="/service-status" element={<Navigate to="/settings?tab=status" replace />} />
            {/* 旧入口重定向：资产探测并入资产管理，客户端并入收发配置 */}
            <Route path="/assets" element={<Navigate to="/assets/manage?tab=scan" replace />} />
            <Route path="/assets/confirm" element={<Navigate to="/assets/manage?tab=confirm" replace />} />
            <Route path="/assets/agent" element={<Navigate to="/ingest?tab=agent" replace />} />
            <Route path="*" element={<Navigate to="/" replace />} />
          </Routes>
        </Content>
      </Layout>

      <ChangePassword open={pwdOpen} onClose={() => setPwdOpen(false)} message={message} />
      <ProfileModal open={profileOpen} onClose={() => setProfileOpen(false)} user={me?.user} message={message} onSaved={loadMe} />
    </Layout>
  )
}

// 个人资料：姓名 / 邮箱 / 手机号 / 头像。头像前端压缩到 256×256 的 JPEG data URL 再存，
// 避免原图几 MB 直接进数据库；保存后由父组件 loadMe 刷新顶栏与会话。
function ProfileModal({ open, onClose, user, message, onSaved }) {
  const [form] = Form.useForm()
  const [loading, setLoading] = useState(false)
  const [avatar, setAvatar] = useState('')

  useEffect(() => {
    if (open) setAvatar(user?.avatar || '')
  }, [open, user?.avatar])

  const pickAvatar = (e) => {
    const file = e.target.files?.[0]
    if (!file) return
    if (!file.type.startsWith('image/')) { message.error('请选择图片文件'); return }
    const reader = new FileReader()
    reader.onload = () => {
      const img = new window.Image()
      img.onload = () => {
        const size = 256
        const canvas = document.createElement('canvas')
        canvas.width = size; canvas.height = size
        const ctx = canvas.getContext('2d')
        // 居中裁成正方形，避免非方图被拉伸
        const side = Math.min(img.width, img.height)
        const sx = (img.width - side) / 2, sy = (img.height - side) / 2
        ctx.drawImage(img, sx, sy, side, side, 0, 0, size, size)
        setAvatar(canvas.toDataURL('image/jpeg', 0.82))
      }
      img.onerror = () => message.error('图片读取失败')
      img.src = String(reader.result)
    }
    reader.readAsDataURL(file)
  }

  const submit = async () => {
    const v = await form.validateFields()
    setLoading(true)
    try {
      await api('/auth/profile', { method: 'POST', body: {
        display_name: v.display_name || '', email: v.email || '', phone: v.phone || '', avatar
      } })
      message.success('个人资料已更新')
      onSaved()
      onClose()
    } catch (e) {
      message.error(e.message)
    } finally {
      setLoading(false)
    }
  }

  const initial = String(user?.display_name || user?.username || 'A').slice(0, 1).toUpperCase()
  return (
    <Modal title="修改个人信息" open={open} onCancel={onClose} onOk={submit} confirmLoading={loading} destroyOnClose>
      <Form form={form} layout="vertical" style={{ marginTop: 12 }}
        initialValues={{ display_name: user?.display_name || '', email: user?.email || '', phone: user?.phone || '' }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 14, marginBottom: 16 }}>
          <Avatar size={64} src={avatar || undefined} style={{ background: avatar ? 'transparent' : '#2563eb', fontSize: 26 }}>{avatar ? null : initial}</Avatar>
          <Space direction="vertical" size={2}>
            <Space size={8}>
              <label className="ll-avatar-btn">
                更换头像
                <input type="file" accept="image/*" onChange={pickAvatar} style={{ display: 'none' }} />
              </label>
              {avatar && <Button type="link" size="small" onClick={() => setAvatar('')}>移除头像</Button>}
            </Space>
            <Text type="secondary" style={{ fontSize: 12 }}>支持 JPG / PNG，自动裁成正方形并压缩</Text>
          </Space>
        </div>
        <Form.Item name="display_name" label="姓名" tooltip="顶栏默认显示姓名，留空则显示账号">
          <Input placeholder="请输入姓名" maxLength={40} />
        </Form.Item>
        <Form.Item name="email" label="邮箱" rules={[{ type: 'email', message: '邮箱格式不正确' }]}>
          <Input placeholder="用于找回密码" maxLength={160} />
        </Form.Item>
        <Form.Item name="phone" label="手机号">
          <Input placeholder="选填" maxLength={40} />
        </Form.Item>
        <Form.Item label="账号">
          <Input value={user?.username || ''} disabled />
        </Form.Item>
      </Form>
    </Modal>
  )
}

function ChangePassword({ open, onClose, message }) {  const [form] = Form.useForm()
  const [loading, setLoading] = useState(false)
  const submit = async () => {
    const v = await form.validateFields()
    setLoading(true)
    try {
      await api('/auth/password', { method: 'POST', body: v })
      message.success('密码已更新')
      form.resetFields()
      onClose()
    } catch (e) {
      message.error(e.message)
    } finally {
      setLoading(false)
    }
  }
  return (
    <Modal title="修改密码" open={open} onCancel={onClose} onOk={submit} confirmLoading={loading} destroyOnClose>
      <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
        <Form.Item name="old_password" label="原密码" rules={[{ required: true }]}>
          <Input.Password placeholder="当前登录密码" />
        </Form.Item>
        <Form.Item name="new_password" label="新密码" rules={[{ required: true, min: 8, message: '至少 8 位' }]}>
          <Input.Password placeholder="至少 8 位" />
        </Form.Item>
      </Form>
    </Modal>
  )
}

// 顶栏的「本机资源」条：常驻显示平台所在宿主机的 CPU / 内存 / 数据盘占用，
// 5 秒轮询一次——不用进主机详情，抬头就能看出这台机器还扛不扛得住。
const THEME_MODES = [
  { key: 'system', label: '跟随系统' },
  { key: 'light', label: '白天模式' },
  { key: 'dark', label: '黑夜模式' }
]

function ThemeSwitch() {
  const { mode, setMode, isDark } = useTheme()
  const items = THEME_MODES.map((m) => ({
    key: m.key,
    label: <span className="ll-theme-opt">{m.label}{mode === m.key && <CheckOutlined />}</span>
  }))
  return (
    <Dropdown placement="bottomRight" trigger={['click']} menu={{ items, onClick: ({ key }) => setMode(key) }}>
      <button className="ll-theme-btn" title="切换显示模式">
        {isDark ? <MoonOutlined /> : <SunOutlined />}
      </button>
    </Dropdown>
  )
}

// 侧栏窄，网络速率用紧凑写法：↓1.7K ↑3.6K（完整单位放 tooltip）
const shortBps = (v) => {
  const n = Number(v || 0)
  if (n < 1024) return `${Math.round(n)}B`
  if (n < 1024 ** 2) return `${(n / 1024).toFixed(n < 10240 ? 1 : 0)}K`
  return `${(n / 1024 ** 2).toFixed(1)}M`
}

function TopResources({ variant = 'topbar' }) {
  const isSider = variant === 'sider'
  const [st, setSt] = useState(null)
  const [err, setErr] = useState(false)

  useEffect(() => {
    let alive = true
    const load = () => api('/system')
      .then((d) => { if (alive) { setSt(d.host); setErr(false) } })
      .catch(() => { if (alive) setErr(true) })
    load()
    const t = setInterval(load, 5000)
    return () => { alive = false; clearInterval(t) }
  }, [])

  if (!st) {
    return <div className={isSider ? 'll-side-sys' : 'll-tb-sys'}><span className="ll-tb-sys-ph">{err ? '本机指标不可用' : '采集中…'}</span></div>
  }

  const items = [
    { k: 'CPU', pct: st.cpu_pct, tip: `${st.hostname || '本机'} · ${st.cores} 核 · 负载 ${st.load1 ?? 0}` },
    { k: '内存', pct: st.mem_pct, tip: `已用 ${fmtBytes(st.mem_used)} / ${fmtBytes(st.mem_total)}` },
    { k: '磁盘', pct: st.disk_pct, tip: `${st.disk_mount || '/'} 已用 ${fmtBytes(st.disk_used)} / ${fmtBytes(st.disk_total)}` },
    { k: '网络', pct: st.net_pct,
      // 速率不是百分比，直接显示下行/上行；进度条用相对物理带宽的 net_pct。
      text: <><span className="rx">↓{shortBps(st.net_rx_bps)}</span><span className="tx"> ↑{shortBps(st.net_tx_bps)}</span></>,
      tip: `下行 ${fmtBps(st.net_rx_bps)} · 上行 ${fmtBps(st.net_tx_bps)}${st.net_pct > 0 ? ` · 带宽占用 ${Math.round(st.net_pct)}%` : ''}` }
  ]

  return (
    <div className={isSider ? 'll-side-sys' : 'll-tb-sys'}>
      {items.map((it) => {
        const pct = Math.max(0, Math.min(100, Number(it.pct) || 0))
        const cls = pct >= 85 ? 'v bad' : pct >= 70 ? 'v warn' : 'v'
        const tone = pct >= 85 ? '#dc2626' : pct >= 70 ? '#f59e0b' : '#8fb1ef'
        return (
          <Tooltip key={it.k} title={it.tip} placement={isSider ? 'right' : 'bottom'}>
            <span className="ll-tb-sys-i">
              <span className="t">
                <span className="k">{it.k}</span>
                <span className={it.text ? 'v net' : cls}>
                  {it.text || `${pct > 0 && pct < 1 ? '<1' : Math.round(pct)}%`}
                </span>
              </span>
              <span className="track">
                <i style={{ width: pct > 0 ? `${Math.max(3, pct)}%` : 0, background: tone }} />
              </span>
            </span>
          </Tooltip>
        )
      })}
    </div>
  )
}


// 顶栏自己的双因子开关：开启走二维码绑定，关闭需输入当前动态口令。
function TwoFactorModal({ open, onClose, message, enabled, onChanged }) {
  const [data, setData] = useState(null)
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (!open) return
    setCode('')
    if (!enabled) {
      setBusy(true)
      api('/auth/2fa/setup', { method: 'POST' }).then(setData)
        .catch((e) => message.error(e.message)).finally(() => setBusy(false))
    } else setData(null)
  }, [open, enabled, message])

  const submit = async () => {
    setBusy(true)
    try {
      if (enabled) {
        await api('/auth/2fa/disable', { method: 'POST', body: { code } })
        message.success('双因子认证已关闭')
      } else {
        await api('/auth/2fa/enable', { method: 'POST', body: { code } })
        message.success('双因子认证已开启')
      }
      onChanged()
      onClose()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  return (
    <Modal title={enabled ? '关闭双因子认证' : '开启双因子认证'} open={open}
      onCancel={onClose} onOk={submit} confirmLoading={busy} destroyOnClose
      okButtonProps={{ disabled: code.length !== 6 }}>
      {enabled ? (
        <div>
          <Alert type="warning" showIcon message="关闭后账号将只依赖密码登录，请确认是当前本人操作。"
            style={{ marginBottom: 14 }} />
          <Input value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
            placeholder="输入验证器当前 6 位口令" maxLength={6} />
        </div>
      ) : data ? (
        <div>
          <Alert type="info" showIcon message="扫描二维码后输入 6 位验证码确认绑定" style={{ marginBottom: 14 }} />
          <div style={{ textAlign: 'center' }}><QRCode value={data.uri} size={168} /></div>
          <Paragraph copyable style={{ fontSize: 11, wordBreak: 'break-all', margin: '10px 0' }}>{data.secret}</Paragraph>
          <Input value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
            placeholder="输入 6 位验证码" maxLength={6} />
        </div>
      ) : <Spin />}
    </Modal>
  )
}


// 邮箱重置链接落地页：从 URL 取一次性令牌，设置符合策略的新密码。
function ResetPassword() {
  const navigate = useNavigate()
  const [form] = Form.useForm()
  const [busy, setBusy] = useState(false)
  const { message } = AntApp.useApp()
  const token = new URLSearchParams(location.search).get('token') || ''
  const submit = async (v) => {
    setBusy(true)
    try {
      await api('/auth/reset-password', { method: 'POST', body: { token, password: v.password } })
      message.success('密码已重置，请使用新密码登录')
      navigate('/login', { replace: true })
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }
  return (
    <div className="ll-login">
      <div className="ll-login-shell" style={{ gridTemplateColumns: '1fr', maxWidth: 460 }}>
        <div className="ll-login-panel">
          <div className="ll-login-formwrap">
            <h1 className="ll-login-heading">重置密码</h1>
            <p className="ll-login-lead">请设置新密码，设置后使用新密码登录。</p>
            {!token && <Alert type="error" showIcon message="重置链接缺少令牌，请从邮件中的完整链接打开" />}
            <Form form={form} layout="vertical" onFinish={submit}>
              <Form.Item label="新密码" name="password"
                rules={[{ required: true, min: 8, message: '至少 8 位' }]}>
                <Input.Password size="large" />
              </Form.Item>
              <Form.Item label="确认密码" name="confirm"
                dependencies={['password']}
                rules={[{ required: true }, ({ getFieldValue }) => ({
                  validator: (_, v) => (!v || getFieldValue('password') === v ? Promise.resolve() : Promise.reject(new Error('两次输入不一致')))
                })]}>
                <Input.Password size="large" />
              </Form.Item>
              <Button type="primary" htmlType="submit" size="large" block loading={busy}
                disabled={!token}>确认重置</Button>
              <Button type="link" block onClick={() => navigate('/login')}>返回登录</Button>
            </Form>
          </div>
        </div>
      </div>
    </div>
  )
}

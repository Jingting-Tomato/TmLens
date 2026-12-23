import React, { useCallback, useEffect, useState } from 'react'
import {
  Button, Form, Input, Modal, Select, Space, Switch, Table, Tag, Typography,
  App as AntApp, Tabs, Alert, Checkbox, Divider, Popconfirm, QRCode, Spin
} from 'antd'
import {
  UserAddOutlined, SafetyCertificateOutlined, UnlockOutlined, EditOutlined,
  PlusOutlined, DeleteOutlined, ReloadOutlined
} from '@ant-design/icons'
import { api, fmtTime, getUser } from '../api'
import { useBrand } from '../brand'
import HelpTip from '../components/HelpTip'

const { Text, Paragraph } = Typography

const labelOf = (role) => ({ admin: '超级管理员', operator: '运维工程师', viewer: '只读用户' }[role] || role)

export default function Users() {
  const me = getUser() || {}
  const isAdmin = me.role === 'admin'
  const perms = usePermissions()
  const canManage = isAdmin || perms.includes('users.operate')
  const brand = useBrand()
  const { message } = AntApp.useApp()
  const [tab, setTab] = useState('users')
  const [rows, setRows] = useState([])
  const [roles, setRoles] = useState([])
  const [editing, setEditing] = useState(null)
  const [form] = Form.useForm()
  const [totpFor, setTotpFor] = useState(null)
  const [totpData, setTotpData] = useState(null)
  const [totpCode, setTotpCode] = useState('')

  const load = useCallback(async () => {
    try {
      const [u, r] = await Promise.all([api('/users'), api('/roles')])
      setRows(u.items || [])
      setRoles(r.items || [])
    } catch (e) { message.error(e.message) }
  }, [message])
  useEffect(() => { load() }, [load])

  const openEdit = (r) => {
    setEditing(r || {})
    setTimeout(() => form.setFieldsValue({
      username: r?.username, display_name: r?.display_name, role: r?.role || 'viewer',
      email: r?.email || '', phone: r?.phone || '',
      disabled: r?.disabled || false, totp_enabled: !!r?.totp_enabled, password: ''
    }), 0)
  }

  const save = async () => {
    const v = await form.validateFields()
    try {
      if (editing?.id) await api(`/users/${editing.id}`, { method: 'PUT', body: v })
      else await api('/users', { method: 'POST', body: v })
      message.success('已保存')
      setEditing(null)
      load()
    } catch (e) { message.error(e.message) }
  }

  const remove = async (id) => {
    try {
      await api(`/users/${id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  const unlock = async (id) => {
    try {
      await api(`/users/${id}/unlock`, { method: 'POST' })
      message.success('已解锁')
      load()
    } catch (e) { message.error(e.message) }
  }

  const openTOTP = async (u) => {
    setTotpFor(u)
    setTotpData(null)
    setTotpCode('')
    try {
      const d = await api('/auth/2fa/setup', { method: 'POST' })
      setTotpData(d)
    } catch (e) { message.error(e.message) }
  }

  const enableTOTP = async () => {
    try {
      await api('/auth/2fa/enable', { method: 'POST', body: { code: totpCode } })
      message.success('双因子认证已开启')
      setTotpFor(null)
      load()
    } catch (e) { message.error(e.message) }
  }

  const disableTOTP = async (u) => {
    try {
      const code = u.username === me.username ? prompt('请输入当前动态口令以关闭双因子认证：') || '' : ''
      await api('/auth/2fa/disable', { method: 'POST', body: { code } })
      message.success('双因子认证已关闭')
      load()
    } catch (e) { message.error(e.message) }
  }

  const userColumns = [
    { title: '账号', dataIndex: 'username', width: 130, render: (v) => <b>{v}</b> },
    { title: '姓名', dataIndex: 'display_name', width: 120, render: (v) => v || '-' },
    { title: '邮箱', dataIndex: 'email', width: 170, render: (v) => v || <Text type="secondary">未绑定</Text> },
    { title: '手机号', dataIndex: 'phone', width: 120, render: (v) => v || <Text type="secondary">未绑定</Text> },
    { title: '角色', dataIndex: 'role', width: 130, render: (v) => <Tag color={v === 'admin' ? 'blue' : v === 'operator' ? 'cyan' : 'default'}>{labelOf(v)}</Tag> },
    {
      title: '双因子', dataIndex: 'totp_enabled', width: 90,
      render: (v, r) => v
        ? <Tag color="green">已开启</Tag>
        : (r.username === me.username
          ? <Button size="small" type="link" onClick={() => openTOTP(r)} disabled={!canManage}>开启</Button>
          : <Tag>未开启</Tag>)
    },
    {
      title: '状态', width: 100,
      render: (_, r) => r.locked_until && new Date(r.locked_until) > new Date()
        ? <Tag color="red">已锁定</Tag>
        : <Tag color={r.disabled ? 'default' : 'green'}>{r.disabled ? '已禁用' : '正常'}</Tag>
    },
    { title: '最近登录', dataIndex: 'last_login_at', width: 160, render: (v) => <span style={{ fontSize: 12 }}>{fmtTime(v)}</span> },
    {
      title: '操作', width: 180, align: 'right',
      render: (_, r) => (
        <Space size={4}>
          <Button size="small" icon={<EditOutlined />} onClick={() => openEdit(r)} disabled={!canManage}>编辑</Button>
          {r.locked_until && new Date(r.locked_until) > new Date() && (
            <Button size="small" icon={<UnlockOutlined />} onClick={() => unlock(r.id)} disabled={!canManage}>解锁</Button>
          )}
          {r.totp_enabled && r.username !== me.username && (
            <Button size="small" danger onClick={() => disableTOTP(r)} disabled={!canManage}>关闭2FA</Button>
          )}
          <Button size="small" danger onClick={() => remove(r.id)} disabled={!isAdmin || r.username === 'admin'}>删除</Button>
        </Space>
      )
    }
  ]

  return (
    <div>
      <Tabs activeKey={tab} onChange={setTab} items={[
        {
          key: 'users', label: '用户管理', children: (
            <Space direction="vertical" size={12} style={{ width: '100%' }}>
              <Space>
                <Button type="primary" icon={<UserAddOutlined />} onClick={() => openEdit(null)} disabled={!canManage}>新建用户</Button>
                <Button icon={<ReloadOutlined />} onClick={load}>刷新</Button>
                <Text type="secondary" style={{ fontSize: 12 }}>
                  角色决定用户可访问的模块与操作；admin 为内置超级管理员，拥有全部权限。
                </Text>
              </Space>
              <Table size="small" rowKey="id" dataSource={rows} columns={userColumns} pagination={false} scroll={{ x: 1220 }} />
            </Space>
          )
        },
        {
          key: 'roles', label: '角色管理', children: <RolesPanel roles={roles} reload={load} canManage={isAdmin} />,
          disabled: !isAdmin
        },
        {
          key: 'security', label: '登录控制', children: <SecurityPanel />,
          disabled: !isAdmin
        }
      ]} />

      <Modal title={editing?.id ? '编辑用户' : '新建用户'} open={!!editing}
        onCancel={() => setEditing(null)} onOk={save} destroyOnClose width={480}>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item name="username" label="账号" rules={[{ required: !editing?.id, pattern: /^[a-zA-Z0-9_.-]{2,32}$/, message: '2-32 位字母/数字/下划线' }]}>
            <Input disabled={!!editing?.id} />
          </Form.Item>
          <Form.Item name="display_name" label="姓名"><Input /></Form.Item>
          <Form.Item name="email" label="邮箱" extra="用于自助找回密码，需先在安全策略里配置邮件服务">
            <Input type="email" />
          </Form.Item>
          <Form.Item name="phone" label="手机号"><Input placeholder="选填" /></Form.Item>
          <Form.Item name="role" label="角色" rules={[{ required: true }]}>
            <Select options={roles.map((r) => ({ value: r.code, label: `${r.name}（${r.code}）` }))} />
          </Form.Item>
          <Form.Item name="password" label={editing?.id ? '重置密码（留空不改）' : '初始密码'}
            rules={editing?.id ? [] : [{ required: true, min: 8, message: '至少 8 位' }]}>
            <Input.Password />
          </Form.Item>
          {editing?.id && (
            <>
              <Form.Item name="disabled" label="禁用账号" valuePropName="checked"><Switch /></Form.Item>
              {/* 双因子只能由用户本人登录后扫码绑定，管理员不能代开：
                  无密钥却把开关置真，用户下次登录会被要求输入他从未配置过的动态口令（曾被锁死）。 */}
              <Form.Item name="totp_enabled" label="双因子认证" valuePropName="checked"
                extra={editing?.totp_enabled
                  ? '关闭会同时清除已绑定的验证器密钥，用户需重新扫码绑定'
                  : '该账号尚未绑定验证器：用户登录后按提示扫码绑定即自动开启，管理员不能代开'}>
                <Switch disabled={!editing?.totp_enabled} />
              </Form.Item>
            </>
          )}
        </Form>
      </Modal>

      <Modal title="绑定双因子认证" open={!!totpFor} onCancel={() => setTotpFor(null)}
        footer={null} width={420} destroyOnClose>
        {totpFor && (
          <>
            <Alert type="info" showIcon message="用验证器 App 扫描下方二维码，输入 6 位验证码确认绑定"
              description="支持 Google Authenticator、微软验证器、1Password 等兼容 RFC6238 的应用。" style={{ marginBottom: 16 }} />
            {totpData ? (
              <>
                <div style={{ textAlign: 'center' }}>
                  <QRCode value={totpData.uri} size={176} />
                </div>
                <Paragraph copyable style={{ fontSize: 11, wordBreak: 'break-all', margin: '12px 0' }}>
                  {totpData.secret}
                </Paragraph>
                <Input value={totpCode} onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                  placeholder="输入 6 位验证码" maxLength={6} style={{ letterSpacing: 4, textAlign: 'center' }} />
                <Button type="primary" block style={{ marginTop: 12 }} onClick={enableTOTP} disabled={totpCode.length !== 6}>
                  确认开启
                </Button>
              </>
            ) : <div style={{ textAlign: 'center', padding: 30 }}><Spin /></div>}
          </>
        )}
      </Modal>
    </div>
  )
}

function usePermissions() {
  const [perms, setPerms] = useState([])
  useEffect(() => {
    api('/auth/me').then((d) => setPerms(d.permissions || [])).catch(() => {})
  }, [])
  return perms
}

// ---------- 角色管理 ----------

function RolesPanel({ roles, reload, canManage }) {
  const { message } = AntApp.useApp()
  const [editing, setEditing] = useState(null)
  const [modules, setModules] = useState([])
  const [form] = Form.useForm()

  useEffect(() => {
    api('/roles').then((d) => setModules(d.permissions || [])).catch(() => {})
  }, [])

  const openEdit = (r) => {
    setEditing(r || {})
    setTimeout(() => form.setFieldsValue({
      code: r?.code, name: r?.name, description: r?.description,
      permissions: r?.permissions || []
    }), 0)
  }

  const save = async () => {
    const v = await form.validateFields()
    try {
      if (editing?.id) await api(`/roles/${editing.id}`, { method: 'PUT', body: v })
      else await api('/roles', { method: 'POST', body: v })
      message.success('已保存')
      setEditing(null)
      reload()
    } catch (e) { message.error(e.message) }
  }

  const remove = async (id) => {
    try {
      await api(`/roles/${id}`, { method: 'DELETE' })
      message.success('已删除')
      reload()
    } catch (e) { message.error(e.message) }
  }

  const isBuiltin = (r) => !!r.builtin

  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Space>
        <Button type="primary" icon={<PlusOutlined />} onClick={() => openEdit(null)} disabled={!canManage}>新建角色</Button>
        <Text type="secondary" style={{ fontSize: 12 }}>
          按页面模块授权：查看 / 操作两档；勾选「操作」自动包含「查看」。内置角色可改权限但不可删除。
        </Text>
      </Space>
      <Table size="small" rowKey="id" dataSource={roles} pagination={false}
        columns={[
          { title: '角色标识', dataIndex: 'code', width: 140, render: (v) => <Text code>{v}</Text> },
          { title: '名称', dataIndex: 'name', width: 140 },
          { title: '说明', dataIndex: 'description', ellipsis: true },
          {
            title: '权限', dataIndex: 'permissions', width: 120,
            render: (v) => <Tag color={v?.[0] === '*' ? 'blue' : 'default'}>{v?.[0] === '*' ? '全部权限' : `${v?.length || 0} 项`}</Tag>
          },
          {
            title: '操作', width: 130, align: 'right',
            render: (_, r) => (
              <Space size={4}>
                <Button size="small" onClick={() => openEdit(r)} disabled={!canManage || r.code === 'admin'}>编辑</Button>
                <Popconfirm title="确认删除该角色？" onConfirm={() => remove(r.id)} disabled={isBuiltin(r)}>
                  <Button size="small" danger disabled={!canManage || isBuiltin(r)}>删除</Button>
                </Popconfirm>
              </Space>
            )
          }
        ]}
      />
      <Modal title={editing?.id ? '编辑角色' : '新建角色'} open={!!editing} onCancel={() => setEditing(null)}
        onOk={save} destroyOnClose width={560}>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item name="code" label="角色标识" rules={[{ required: !editing?.id, pattern: /^[a-z][a-z0-9_]{1,31}$/, message: '2-32 位小写字母/数字/下划线' }]}>
            <Input disabled={!!editing?.id || editing?.code === 'admin'} placeholder="sec_analyst" />
          </Form.Item>
          <Form.Item name="name" label="角色名称" rules={[{ required: true }]}><Input /></Form.Item>
          <Form.Item name="description" label="说明"><Input /></Form.Item>
          <Form.Item name="permissions" label="模块权限">
            {editing?.code === 'admin' ? (
              <Alert type="info" showIcon message="超级管理员固定拥有全部权限，无需配置" />
            ) : (
              <div className="ll-perm-grid">
                {modules.map((m) => (
                  <div key={m.code} className="ll-perm-row">
                    <b>{m.name}</b>
                    <Checkbox value={m.view}>查看</Checkbox>
                    <Checkbox value={m.operate}>操作</Checkbox>
                  </div>
                ))}
              </div>
            )}
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  )
}

// ---------- 安全策略 ----------

function SecurityPanel() {
  const { message, modal } = AntApp.useApp()
  const [form] = Form.useForm()
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    api('/security/config').then((d) => {
      form.setFieldsValue({ ...d.security, smtp: d.smtp })
      setLoading(false)
    }).catch((e) => { message.error(e.message); setLoading(false) })
  }, [form, message])

  // 开启 OTP 令牌验证不是「勾一下就好」：开启后未绑定的账号下次登录会被要求扫码，
  // 所以要先把后果说清楚，取消时把开关复位（否则表单里已经变成开启状态）。
  const confirmTOTP = () => {
    modal.confirm({
      title: '开启 OTP 令牌验证？',
      content: '开启后，所有尚未绑定验证器的账号（含 admin）下次登录时必须先用验证器 App 扫码绑定，绑定成功才能进入平台；已绑定的账号每次登录需输入 6 位动态口令。',
      okText: '开启', cancelText: '取消', centered: true,
      onOk: () => new Promise((res) => setTimeout(() => { form.setFieldsValue({ require_totp: true }); res() }, 0)),
      onCancel: () => setTimeout(() => form.setFieldsValue({ require_totp: false }), 0)
    })
  }

  const save = async () => {
    const v = await form.validateFields()
    // 后端 /security/config 期望 { security: {...}, smtp: {...} } 两层结构。
    // 表单里 security 字段是平铺的（max_attempts / require_totp / password…），
    // 直接把 v 提交会让后端读不到 security.require_totp——OTP 开关看似开了其实没存。
    const { smtp, ...security } = v
    try {
      await api('/security/config', { method: 'PUT', body: { security, smtp } })
      message.success('安全策略已保存')
    } catch (e) { message.error(e.message) }
  }

  if (loading) return <Spin />

  return (
    <Form form={form} layout="vertical" style={{ maxWidth: 760 }}>
      <div className="ll-card" style={{ padding: 16, marginBottom: 14 }}>
        <h3>登录控制
          <HelpTip title="登录控制说明">
            失败锁定阈值与锁定时长用于限制暴力破解；会话空闲超时后前端自动退出。
            OTP 令牌验证开启后，未绑定的账号（含 admin）下次登录必须先扫码绑定验证器，
            已绑定的账号每次登录需输入 6 位动态口令。
          </HelpTip>
        </h3>
        <Space size={24} wrap>
          <Form.Item label="失败锁定阈值（次）" name="max_attempts">
            <Input type="number" min={1} max={100} style={{ width: 140 }} />
          </Form.Item>
          <Form.Item label="锁定时长（分钟）" name="lock_minutes">
            <Input type="number" min={1} max={1440} style={{ width: 140 }} />
          </Form.Item>
          <Form.Item label="会话空闲超时（分钟）" name="session_idle_min"
            extra="前端超过该时长无操作将自动退出登录">
            <Input type="number" min={1} max={10080} style={{ width: 160 }} />
          </Form.Item>
          <Form.Item name="require_totp" label="OTP 令牌验证" valuePropName="checked"
            extra="开启后未绑定用户下次登录须先扫码绑定">
            <Switch onChange={(checked) => { if (checked) confirmTOTP() }} />
          </Form.Item>
        </Space>
      </div>

      <div className="ll-card" style={{ padding: 16, marginBottom: 14 }}>
        <h3>密码复杂度</h3>
        <Space size={24} wrap>
          <Form.Item label="最小长度" name={['password', 'min_length']}><Input type="number" min={4} style={{ width: 110 }} /></Form.Item>
          <Form.Item name={['password', 'require_upper']} label="需大写字母" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item name={['password', 'require_lower']} label="需小写字母" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item name={['password', 'require_digit']} label="需数字" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item name={['password', 'require_symbol']} label="需特殊字符" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item name={['password', 'reject_username']} label="不可含账号名" valuePropName="checked"><Switch /></Form.Item>
        </Space>
      </div>

      <div className="ll-card" style={{ padding: 16, marginBottom: 14 }}>
        <h3>邮件服务（找回密码）
          <HelpTip title="邮件服务说明">
            不配置邮件服务时，用户需联系管理员重置密码；配置后可使用登录页「忘记密码」自助重置。
          </HelpTip>
        </h3>
        <Form.Item name={['smtp', 'enabled']} label="启用邮件服务" valuePropName="checked"><Switch /></Form.Item>
        <Space size={16} wrap>
          <Form.Item label="SMTP 服务器" name={['smtp', 'host']}><Input placeholder="smtp.example.com" style={{ width: 200 }} /></Form.Item>
          <Form.Item label="端口" name={['smtp', 'port']}><Input type="number" style={{ width: 90 }} /></Form.Item>
          <Form.Item label="账号" name={['smtp', 'user']}><Input style={{ width: 180 }} /></Form.Item>
          <Form.Item label="密码" name={['smtp', 'pass']}><Input.Password style={{ width: 180 }} /></Form.Item>
          <Form.Item label="发件人" name={['smtp', 'from']}><Input placeholder="noreply@example.com" style={{ width: 210 }} /></Form.Item>
          <Form.Item name={['smtp', 'use_tls']} label="使用 TLS" valuePropName="checked"><Switch /></Form.Item>
        </Space>
      </div>

      <Button type="primary" onClick={save}>保存安全策略</Button>
    </Form>
  )
}

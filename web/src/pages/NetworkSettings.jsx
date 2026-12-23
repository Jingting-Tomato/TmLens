import React, { useEffect, useState } from 'react'
import {
  Card, Table, Tag, Button, Space, Typography, App as AntApp, Alert,
  Modal, Form, Input, InputNumber, Select, Radio, Checkbox, Spin, Tooltip, Switch, Segmented
} from 'antd'
import {
  ReloadOutlined, EditOutlined, CheckCircleOutlined, WarningOutlined,
  GlobalOutlined, CloudServerOutlined, SyncOutlined,
  QuestionCircleOutlined, PlusOutlined, DeleteOutlined, ApiOutlined, DownloadOutlined,
  ClusterOutlined
} from '@ant-design/icons'
import { api } from '../api'

const { Text, Paragraph } = Typography

// 子网掩码：既支持 255.255.255.0，也支持直接写 24；统一换算成 CIDR 前缀。
function maskToPrefix(input) {
  const s = String(input || '').trim()
  if (!s) return null
  if (/^\d{1,2}$/.test(s)) {
    const n = Number(s)
    return n >= 0 && n <= 32 ? n : null
  }
  if (!/^(\d{1,3}\.){3}\d{1,3}$/.test(s)) return null
  const bits = s.split('.').map((x) => Number(x))
  if (bits.some((x) => x < 0 || x > 255)) return null
  const val = ((bits[0] << 24) | (bits[1] << 16) | (bits[2] << 8) | bits[3]) >>> 0
  // 必须是连续的 1 后面跟连续的 0
  const inverted = (~val) >>> 0
  if ((inverted & (inverted + 1)) !== 0) return null
  let n = 0
  for (let i = 31; i >= 0; i--) { if (val & (1 << i)) n++; else break }
  return n
}

// 平台管理「网络设置」：展示宿主机网卡、设置管理/业务属性与默认网口、改 IP。
// 系统级改动全部走后端受控脚本（sudoers 白名单），前端只做参数收集与二次确认。
export default function NetworkSettings({ isAdmin }) {
  const { message, modal } = AntApp.useApp()
  const [data, setData] = useState(null)
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [ipOpen, setIpOpen] = useState('') // iface
  const [routeOpen, setRouteOpen] = useState(false)
  const [routeForm] = Form.useForm()
  const [form] = Form.useForm()
  const [enabled, setEnabled] = useState({}) // iface -> bool，默认开启
  const [routes, setRoutes] = useState([]) // 策略路由：目的网段 / 下一跳 / 出接口
  const [probeMode, setProbeMode] = useState('ping')
  const [probeForm] = Form.useForm()
  const [probeResult, setProbeResult] = useState(null)
  const [probing, setProbing] = useState(false)
  const [bondOpen, setBondOpen] = useState(false)
  const [bondForm] = Form.useForm()
  const [bondSaving, setBondSaving] = useState(false)

  const load = () => {
    setLoading(true)
    api('/system/network')
      .then((d) => {
        setData(d)
        setRoles(Object.fromEntries((d.interfaces || []).map((i) => [
          i.name, i.roles || (i.role ? [i.role] : [])
        ])))
        setDefaultIface(d.default || '')
        setEnabled(Object.fromEntries((d.interfaces || []).map((i) => [
          i.name, i.enabled !== false
        ])))
        setRoutes(d.routes || [])
      })
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
  }
  const [roles, setRoles] = useState({})
  const [defaultIface, setDefaultIface] = useState('')
  useEffect(() => { load() }, [])

  // 切换探测方式时重置表单与结果；抓包网卡默认取第一块物理网卡。
  useEffect(() => {
    setProbeResult(null)
    if (probeMode === 'ping') probeForm.setFieldsValue({ host: '', count: 4, timeout: 2 })
    else if (probeMode === 'telnet') probeForm.setFieldsValue({ host: '', port: 22, timeout: 3 })
    else probeForm.setFieldsValue({
      iface: probeForm.getFieldValue('iface') || data?.interfaces?.[0]?.name || '',
      count: 50, seconds: 10, filter: ''
    })
  }, [probeMode])

  useEffect(() => {
    if (probeMode === 'capture' && !probeForm.getFieldValue('iface') && data?.interfaces?.length) {
      probeForm.setFieldsValue({ iface: data.interfaces[0].name })
    }
  }, [data, probeMode])

  const runProbe = async () => {
    const v = await probeForm.validateFields()
    setProbing(true)
    try {
      let body
      if (probeMode === 'ping') {
        body = { mode: 'ping', host: (v.host || '').trim(), count: Number(v.count || 4), timeout: Number(v.timeout || 2) }
      } else if (probeMode === 'telnet') {
        body = { mode: 'telnet', host: (v.host || '').trim(), port: Number(v.port || 22), timeout: Number(v.timeout || 3) }
      } else {
        body = { mode: 'capture', iface: v.iface, count: Number(v.count || 50), seconds: Number(v.seconds || 10), filter: (v.filter || '').trim() }
      }
      const d = await api('/system/network/probe', { method: 'POST', body })
      setProbeResult(d)
    } catch (e) { message.error(e.message) } finally { setProbing(false) }
  }

  const downloadProbe = () => {
    const blob = new Blob([probeResult?.output || ''], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `network-probe-${probeMode}-${Date.now()}.txt`
    a.click()
    URL.revokeObjectURL(url)
  }

  // 取消「管理」属性是个能把人锁在门外的动作：默认网口、或最后一块管理口被取消后，
  // 平台就没法再通过它登录（Web HTTPS 入口 / SSH）。这里在勾选当场弹风险确认，
  // 确认后才真正取消，并把默认网口自动让给其它管理口（没有其它管理口就置空，避免保存被后端 400 挡住）。
  const changeRole = (name, next) => {
    const prev = roles[name] || []
    const dropMgmt = prev.includes('mgmt') && !next.includes('mgmt')
    if (!dropMgmt) {
      setRoles((old) => ({ ...old, [name]: next }))
      return
    }
    const others = (data?.interfaces || [])
      .filter((i) => i.name !== name && (roles[i.name] || []).includes('mgmt'))
    const isDefault = defaultIface === name
    const noMgmtLeft = others.length === 0
    // 非默认口、且取消后仍有其它管理口：不需要打扰用户
    if (!isDefault && !noMgmtLeft) {
      setRoles((old) => ({ ...old, [name]: next }))
      return
    }
    const lines = []
    if (isDefault) {
      lines.push(`「${name}」是当前默认网口，取消「管理」属性后，平台不再通过它提供登录入口（Web HTTPS 端口 / SSH 端口）。`)
    }
    if (noMgmtLeft) {
      lines.push('取消后本机将没有任何管理口，保存并应用配置后很可能直接无法打开 Web 页面，只能到机器控制台（或 IPMI、直接接显示器）恢复。')
    } else if (isDefault) {
      lines.push(`已有其它管理口，默认网口会自动切换到「${others[0].name}」，请确认从该地址仍能访问平台。`)
    }
    lines.push('如果这台机器只有这一块网口，建议先给其它网口勾上「管理」，再来取消这里。')
    modal.confirm({
      title: '取消管理属性后可能无法登录 Web 页面',
      icon: <WarningOutlined style={{ color: '#f59e0b' }} />,
      width: 480,
      content: <div style={{ lineHeight: 1.75 }}>{lines.map((t) => <div key={t}>{t}</div>)}</div>,
      okText: '仍然取消',
      okButtonProps: { danger: true },
      cancelText: '保留管理属性',
      onOk: () => {
        setRoles((old) => ({ ...old, [name]: next }))
        if (isDefault) setDefaultIface(others[0]?.name || '')
      }
    })
  }

  const saveAttrs = async () => {
    setSaving(true)
    try {
      const res = await api('/system/network', {
        method: 'POST',
        body: { action: 'save', roles, default: defaultIface, enabled, routes }
      })
      message.success(res.message || '网口属性已保存')
      load()
    } catch (e) { message.error(e.message) } finally { setSaving(false) }
  }

  const openIp = (iface) => {
    const it = (data?.interfaces || []).find((x) => x.name === iface)
    const first = (it?.ips || '').split(',')[0]
    const [ip, prefix] = first && first !== '-' ? first.split('/') : ['', '']
    form.setFieldsValue({
      iface, ip, mask: prefix || '24', gateway: '', dns: ['114.114.114.114'], mode: 'static'
    })
    setIpOpen(iface)
  }

  const submitIp = async () => {
    const v = await form.validateFields()
    let cidr = ''
    if (v.mode === 'static') {
      const prefix = maskToPrefix(v.mask)
      if (prefix === null) { message.warning('子网掩码应写成 255.255.255.0 或 24'); return }
      cidr = `${v.ip}/${prefix}`
    }
    const doIt = async () => {
      try {
        const body = v.mode === 'dhcp'
          ? { action: 'set-dhcp', iface: v.iface }
          : { action: 'set-ip', iface: v.iface, cidr, gateway: v.gateway || '', dns: v.dns || [] }
        const res = await api('/system/network', { method: 'POST', body })
        message.success(res.message || '配置已写入，记得点「应用配置」生效')
        setIpOpen('')
        load()
      } catch (e) { message.error(e.message) }
    }
    if (v.mode === 'dhcp') {
      modal.confirm({
        title: `将 ${v.iface} 改回 DHCP？`,
        content: '该网卡会重新从上级路由获取地址，当前 IP 可能变化。确认继续？',
        okText: '确认', cancelText: '取消', onOk: doIt
      })
      return
    }
    modal.confirm({
      title: '修改网卡 IP 地址',
      icon: <WarningOutlined style={{ color: '#f59e0b' }} />,
      content: (
        <div style={{ fontSize: 13, lineHeight: 1.8 }}>
          即将把 <b>{v.iface}</b> 设为 <b>{cidr}</b>。修改后需点「应用配置」生效，
          过程中网络会短暂中断；如果新 IP 有误，可能导致无法访问本平台。
          <br />确认继续写入？
        </div>
      ),
      okText: '确认写入', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: doIt
    })
  }

  const applyConfig = () => {
    modal.confirm({
      title: '应用网络配置？',
      icon: <WarningOutlined style={{ color: '#f59e0b' }} />,
      content: '应用时网络会短暂中断，请确认新 IP 与网关正确。配置已自动备份到 /var/backups/tmlens-sysops。',
      okText: '确认应用', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try {
          const res = await api('/system/network', { method: 'POST', body: { action: 'apply' } })
          message.success(res.message || '网络配置已应用')
          load()
        } catch (e) { message.error(e.message) }
      }
    })
  }

  // ---------- 链路聚合（bond） ----------
  const bondModes = data?.bond_modes || {}
  const bonds = data?.bonds || []
  // 可作成员的网口：物理网口，且没被已有 bond 占用（一个成员只能属于一个 bond）
  const usedMembers = new Set(bonds.flatMap((b) => b.members || []))
  const memberOptions = (data?.interfaces || [])
    .filter((i) => i.kind !== 'bond' && !usedMembers.has(i.name))
    .map((i) => ({ value: i.name, label: `${i.name}${i.ips && i.ips !== '-' ? ` · ${i.ips}` : ''}` }))

  const openBond = () => {
    const used = new Set(bonds.map((b) => b.name))
    let n = 0
    while (used.has(`bond${n}`)) n++
    bondForm.resetFields()
    bondForm.setFieldsValue({
      name: `bond${n}`, mode: 'active-backup', members: [],
      addrMode: 'dhcp', mask: '24', dns: ['114.114.114.114']
    })
    setBondOpen(true)
  }

  const submitBond = async () => {
    const v = await bondForm.validateFields()
    let bondAddr = 'dhcp'
    if (v.addrMode === 'static') {
      const prefix = maskToPrefix(v.mask)
      if (prefix === null) { message.warning('子网掩码应写成 255.255.255.0 或 24'); return }
      bondAddr = `${v.ip}/${prefix}`
    }
    setBondSaving(true)
    try {
      const res = await api('/system/network', {
        method: 'POST',
        body: {
          action: 'bond-create', name: v.name, mode: v.mode, members: v.members,
          bond_addr: bondAddr,
          gateway: v.addrMode === 'static' ? (v.gateway || '') : '',
          dns: v.addrMode === 'static' ? (v.dns || []) : []
        }
      })
      message.success(res.message || 'bond 配置已写入，点「应用配置」生效')
      setBondOpen(false)
      load()
    } catch (e) { message.error(e.message) } finally { setBondSaving(false) }
  }

  const removeBond = (b) => {
    modal.confirm({
      title: `删除链路聚合 ${b.name}？`,
      icon: <WarningOutlined style={{ color: '#f59e0b' }} />,
      content: '成员网口会恢复为独立的 DHCP 网口。删除后需点「应用配置」生效，期间网络可能短暂中断。',
      okText: '确认删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try {
          const res = await api('/system/network', {
            method: 'POST', body: { action: 'bond-delete', name: b.name }
          })
          message.success(res.message || '已删除，点「应用配置」生效')
          load()
        } catch (e) { message.error(e.message) }
      }
    })
  }

  const cols = [
    {
      title: '网卡', dataIndex: 'name', width: 150,
      render: (v, r) => (
        <Space size={6}>
          <b className="ll-mono">{v}</b>
          {r.kind === 'bond' && <Tag color="geekblue" style={{ fontSize: 11 }}>bond</Tag>}
        </Space>
      )
    },
    {
      title: 'IP 地址', dataIndex: 'ips', width: 200,
      render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v && v !== '-' ? v : '-'}</span>
    },
    {
      title: '状态', dataIndex: 'state', width: 90,
      render: (v) => <Tag color={v === 'up' ? 'green' : 'default'}>{v === 'up' ? '已连接' : '未连接'}</Tag>
    },
    { title: 'MAC 地址', dataIndex: 'mac', width: 150, render: (v) => <Text type="secondary" className="ll-mono" style={{ fontSize: 11 }}>{v}</Text> },
    {
      title: '速率', dataIndex: 'speed', width: 135,
      render: (v, r) => <span className="ll-mono" style={{ fontSize: 12 }}>
        {v > 0 ? `${v} Mbps${r.duplex && r.duplex !== '-' ? ` · ${r.duplex === 'full' ? '全双工' : '半双工'}` : ''}` : '—'}
      </span>
    },
    {
      title: '接口', key: 'enabled', width: 80, align: 'center',
      render: (_, r) => {
        const locked = defaultIface === r.name || (roles[r.name] || []).includes('mgmt')
        return (
          <Tooltip title={locked ? '管理口与默认网口不能关闭' : (enabled[r.name] === false ? '接口已关闭，点开启用' : '接口已启用')}>
            <Switch size="small" checked={enabled[r.name] !== false}
              disabled={!isAdmin || locked}
              onChange={(v) => setEnabled((old) => ({ ...old, [r.name]: v }))} />
          </Tooltip>
        )
      }
    },
    {
      title: '属性（可多选）', key: 'role', width: 140,
      render: (_, r) => (
        <Checkbox.Group
          className="ll-net-roles"
          value={roles[r.name] || []}
          disabled={!isAdmin}
          options={[{ label: '管理', value: 'mgmt' }, { label: '业务', value: 'biz' }]}
          onChange={(v) => changeRole(r.name, v)}
        />
      )
    },
    {
      title: '默认', key: 'default', width: 80, align: 'center',
      render: (_, r) => (
        <Radio
          checked={defaultIface === r.name}
          disabled={!isAdmin || !(roles[r.name] || []).includes('mgmt')}
          onChange={() => setDefaultIface(r.name)}
        />
      )
    },
    {
      title: '操作', key: 'action', width: 100, align: 'center',
      render: (_, r) => (
        <Button size="small" type="link" icon={<EditOutlined />} disabled={!isAdmin}
          onClick={() => openIp(r.name)}>修改配置</Button>
      )
    }
  ]

  return (
    <div className="ll-network-page">
      <Card
        className="ll-card" size="small"
        title={<Space size={8}><GlobalOutlined /><span>网卡与 IP 配置</span>
          <Tooltip title={
            <div style={{ lineHeight: 1.7 }}>
              <div>一个网口可同时勾选「管理」「业务」：管理口可登录平台与 SSH，业务口承载日志/Agent 上报。</div>
              <div>默认网口必须带管理属性，且至少保留一个管理口，避免把自己锁在外面。</div>
              <div>修改配置会写入 netplan 并自动备份，应用时网络短暂中断。</div>
            </div>
          }><QuestionCircleOutlined style={{ color: 'var(--ll-text-3)', fontSize: 13 }} /></Tooltip>
        </Space>}
        extra={
          <Space>
            <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={load}>刷新</Button>
            {isAdmin && (
              <>
                <Button size="small" type="primary" loading={saving} onClick={saveAttrs}>保存属性</Button>
                <Button size="small" danger icon={<SyncOutlined />} onClick={applyConfig}>应用配置</Button>
              </>
            )}
          </Space>
        }
        styles={{ body: { padding: 0 } }}
      >
        <Spin spinning={loading}>
          <Table
            size="small" rowKey="name" columns={cols} dataSource={data?.interfaces || []}
            pagination={false}
            locale={{ emptyText: '未读取到网卡信息（可能需要检查系统权限）' }}
          />
        </Spin>
      </Card>

      <Card className="ll-card" size="small" style={{ marginTop: 14 }}
        title={<Space size={8}><ClusterOutlined /><span>链路聚合（bond）</span>
          <Tooltip title={
            <div style={{ lineHeight: 1.7 }}>
              <div>把两块以上物理网口绑成一张逻辑网卡：主备模式下一块拔线另一块自动接管。</div>
              <div>802.3ad（LACP）需要交换机侧配置动态聚合，否则成员口一直不 up。</div>
              <div>写入后点右上角「应用配置」生效；bond 的地址与成员网口由独立 netplan 文件维护。</div>
            </div>
          }><QuestionCircleOutlined style={{ color: 'var(--ll-text-3)', fontSize: 13 }} /></Tooltip>
        </Space>}
        extra={isAdmin && (
          <Button size="small" icon={<PlusOutlined />} onClick={openBond}
            disabled={memberOptions.length < 2}>新建 bond</Button>
        )}
      >
        {bonds.length ? (
          <Table size="small" rowKey="name" pagination={false} dataSource={bonds}
            columns={[
              { title: 'bond', dataIndex: 'name', width: 110, render: (v) => <b className="ll-mono">{v}</b> },
              {
                title: '模式', dataIndex: 'mode', width: 240,
                render: (v) => <Space size={6}>
                  <span className="ll-mono" style={{ fontSize: 12 }}>{v}</span>
                  <Text type="secondary" style={{ fontSize: 11.5 }}>{bondModes[v] || ''}</Text>
                </Space>
              },
              {
                title: '成员网口', dataIndex: 'members', width: 180,
                render: (v) => (v || []).map((m) => <Tag key={m} className="ll-mono" style={{ fontSize: 11 }}>{m}</Tag>)
              },
              {
                title: '地址', dataIndex: 'addr', width: 150,
                render: (v, r) => <span className="ll-mono" style={{ fontSize: 12 }}>
                  {v === 'dhcp' ? 'DHCP' : v}{r.ips && r.ips !== '-' ? `（${r.ips}）` : ''}
                </span>
              },
              {
                title: '状态', dataIndex: 'state', width: 90,
                render: (v) => <Tag color={v === 'up' ? 'green' : 'default'}>{v === 'up' ? '已连接' : '未连接'}</Tag>
              },
              {
                title: '操作', width: 80, align: 'right',
                render: (_, r) => (
                  <Button size="small" type="text" danger icon={<DeleteOutlined />}
                    disabled={!isAdmin} onClick={() => removeBond(r)} />
                )
              }
            ]} />
        ) : (
          <Text type="secondary" style={{ fontSize: 12 }}>
            暂无链路聚合配置。新建后成员网口会合并成一张网卡，单块网口故障不影响平台访问。
          </Text>
        )}
      </Card>

      <Card className="ll-card" size="small" style={{ marginTop: 14 }}
        title={<Space size={8}><ApiOutlined /><span>网络探测</span>
          <Tooltip title="Ping 测连通与时延；Telnet 测 TCP 端口；抓包在指定网卡上抓取报文。探测只读，不改动网络配置。">
            <QuestionCircleOutlined style={{ color: 'var(--ll-text-3)', fontSize: 13 }} />
          </Tooltip>
        </Space>}
        extra={<Space size={8}>
          <Segmented size="small" disabled={probing || !isAdmin} value={probeMode}
            onChange={(v) => setProbeMode(v)}
            options={[{ label: 'Ping', value: 'ping' }, { label: 'Telnet', value: 'telnet' }, { label: '抓包', value: 'capture' }]} />
          <Button size="small" type="primary" loading={probing} disabled={!isAdmin} onClick={runProbe}>开始探测</Button>
        </Space>}
      >
        <Form form={probeForm} layout="inline" className="ll-net-probe-form" initialValues={{ count: 4, timeout: 2 }}>
          {probeMode === 'ping' && <>
            <Form.Item name="host" label="目标地址" rules={[{ required: true, message: '请输入目标 IP 或域名' }]}>
              <Input style={{ width: 230 }} placeholder="10.0.0.1 或 example.com" />
            </Form.Item>
            <Form.Item name="count" label="次数"><InputNumber min={1} max={10} style={{ width: 80 }} /></Form.Item>
            <Form.Item name="timeout" label="超时(秒)"><InputNumber min={1} max={10} style={{ width: 90 }} /></Form.Item>
          </>}
          {probeMode === 'telnet' && <>
            <Form.Item name="host" label="目标地址" rules={[{ required: true, message: '请输入目标 IP 或域名' }]}>
              <Input style={{ width: 210 }} placeholder="10.0.0.1" />
            </Form.Item>
            <Form.Item name="port" label="端口" rules={[{ required: true, message: '请输入端口' }]}>
              <InputNumber min={1} max={65535} style={{ width: 100 }} />
            </Form.Item>
            <Form.Item name="timeout" label="超时(秒)"><InputNumber min={1} max={15} style={{ width: 90 }} /></Form.Item>
          </>}
          {probeMode === 'capture' && <>
            <Form.Item name="iface" label="网卡" rules={[{ required: true, message: '请选择网卡' }]}>
              <Select style={{ width: 120 }} options={(data?.interfaces || []).map((i) => ({ value: i.name, label: i.name }))} />
            </Form.Item>
            <Form.Item name="count" label="最多包数"><InputNumber min={1} max={500} style={{ width: 90 }} /></Form.Item>
            <Form.Item name="seconds" label="时长(秒)"><InputNumber min={1} max={60} style={{ width: 90 }} /></Form.Item>
            <Form.Item name="filter" label="过滤表达式" extra="如 tcp port 443 / host 10.0.0.1，留空抓全部">
              <Input style={{ width: 230 }} placeholder="留空抓全部" />
            </Form.Item>
          </>}
        </Form>

        {probeResult && <div className="ll-net-probe-result">
          <div className="ll-net-probe-bar">
            <Space size={8} wrap>
              <Tag color={probeResult.result === 'ok' ? 'green' : 'red'}>
                {probeMode === 'capture' ? (probeResult.result === 'ok' ? '抓包完成' : '抓包失败')
                  : (probeResult.result === 'ok' ? '连通 / 完成' : '不可达')}
              </Tag>
              {probeResult.stats?.loss && <Tag>丢包 {probeResult.stats.loss}</Tag>}
              {probeResult.stats?.avg && <Tag>平均时延 {probeResult.stats.avg}</Tag>}
              {probeResult.stats?.lines && <Tag>{probeResult.stats.lines} 行</Tag>}
              {probeResult.banner && <Tag>横幅：{String(probeResult.banner).slice(0, 60)}</Tag>}
            </Space>
            <Button size="small" type="text" icon={<DownloadOutlined />} onClick={downloadProbe}>下载结果</Button>
          </div>
          <pre className="ll-net-probe-output">{probeResult.output || '（无输出）'}</pre>
        </div>}
      </Card>

      <Card className="ll-card" size="small" style={{ marginTop: 14 }}
        title={<Space size={8}><CloudServerOutlined /><span>策略路由</span>
          <Tooltip title="给指定出接口添加静态路由：目的网段走指定下一跳；保存后点「应用配置」生效">
            <QuestionCircleOutlined style={{ color: 'var(--ll-text-3)', fontSize: 13 }} />
          </Tooltip>
        </Space>}
        extra={isAdmin && <Button size="small" icon={<PlusOutlined />} onClick={() => { routeForm.resetFields(); routeForm.setFieldsValue({ table: 100 }); setRouteOpen(true) }}>新增路由</Button>}
      >
        {routes.length ? (
          <Table size="small" rowKey={(_, i) => i} pagination={false}
            dataSource={routes}
            columns={[
              { title: '出接口', dataIndex: 'iface', width: 110, render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v || '-'}</span> },
              { title: '目的网段', dataIndex: 'to', render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v || 'default'}</span> },
              { title: '下一跳', dataIndex: 'via', render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v || '-'}</span> },
              { title: '操作', width: 70, align: 'right', render: (_, __, i) => (
                <Button size="small" type="text" danger icon={<DeleteOutlined />} disabled={!isAdmin}
                  onClick={() => setRoutes((old) => old.filter((_, idx) => idx !== i))} />
              ) }
            ]}
          />
        ) : <Text type="secondary" style={{ fontSize: 12 }}>暂无策略路由。新增后点「应用配置」生效。</Text>}
      </Card>

      <Modal open={bondOpen} onCancel={() => setBondOpen(false)} title="新建链路聚合（bond）"
        okText="写入配置" cancelText="取消" destroyOnClose confirmLoading={bondSaving}
        onOk={submitBond} width={520}>
        <Form form={bondForm} layout="vertical" style={{ marginTop: 12 }}>
          <Space size={16} style={{ width: '100%' }}>
            <Form.Item name="name" label="bond 名称" rules={[
              { required: true, message: '请输入 bond 名称' },
              { pattern: /^bond[0-9]{1,3}$/, message: '形如 bond0' }
            ]}>
              <Input style={{ width: 140 }} placeholder="bond0" />
            </Form.Item>
            <Form.Item name="mode" label="聚合模式" style={{ flex: 1 }}>
              <Select options={Object.entries(bondModes).map(([value, desc]) => ({
                value, label: `${value} · ${desc}`
              }))} />
            </Form.Item>
          </Space>
          <Form.Item name="members" label="成员网口"
            rules={[{ required: true, type: 'array', min: 2, message: '至少选择两个成员网口' }]}
            extra="成员网口原有的 IP 配置会被移除，改由 bond 承载">
            <Select mode="multiple" options={memberOptions} placeholder="选择至少两块物理网口" />
          </Form.Item>
          <Form.Item name="addrMode" label="地址方式">
            <Radio.Group>
              <Radio.Button value="dhcp">DHCP 自动获取</Radio.Button>
              <Radio.Button value="static">静态 IP</Radio.Button>
            </Radio.Group>
          </Form.Item>
          <Form.Item noStyle shouldUpdate={(p, c) => p.addrMode !== c.addrMode}>
            {({ getFieldValue }) => getFieldValue('addrMode') === 'static' ? (
              <>
                <Space.Compact style={{ width: '100%' }}>
                  <Form.Item name="ip" label="IP 地址"
                    rules={[{ required: true, message: '请输入 IP' },
                      { pattern: /^(\d{1,3}\.){3}\d{1,3}$/, message: '格式应为 X.X.X.X' }]} style={{ flex: 1 }}>
                    <Input placeholder="10.0.0.50" />
                  </Form.Item>
                  <Form.Item name="mask" label="子网掩码" extra="255.255.255.0 或直接写 24" style={{ width: 220 }}>
                    <Input placeholder="255.255.255.0 或 24" />
                  </Form.Item>
                </Space.Compact>
                <Form.Item name="gateway" label="默认网关">
                  <Input placeholder="10.0.0.254（留空表示不改网关）" />
                </Form.Item>
                <Form.Item name="dns" label="DNS 服务器">
                  <Select mode="tags" tokenSeparators={[',', ' ']} placeholder="输入后回车添加" />
                </Form.Item>
              </>
            ) : (
              <Alert type="info" showIcon style={{ marginBottom: 8 }}
                message="bond 通过 DHCP 获取地址；若作为管理口使用，建议改成静态 IP 以免地址漂移。" />
            )}
          </Form.Item>
          <Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 0 }}>
            bond 至少需要两块物理网口；802.3ad 需在交换机上配置 LACP 动态聚合。
            写入配置后需点「应用配置」，应用时网络会短暂中断。
          </Paragraph>
        </Form>
      </Modal>

      <Modal
        open={!!ipOpen} onCancel={() => setIpOpen('')} title={`修改 ${ipOpen} 的 IP`}
        onOk={submitIp} okText="写入配置" cancelText="取消" destroyOnClose
      >
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item name="iface" hidden><Input /></Form.Item>
          <Form.Item name="mode" label="地址方式">
            <Radio.Group>
              <Radio.Button value="static">静态 IP</Radio.Button>
              <Radio.Button value="dhcp">DHCP 自动获取</Radio.Button>
            </Radio.Group>
          </Form.Item>
          <Form.Item noStyle shouldUpdate={(p, c) => p.mode !== c.mode}>
            {({ getFieldValue }) => getFieldValue('mode') === 'static' ? (
              <>
                <Space.Compact style={{ width: '100%' }}>
                  <Form.Item name="ip" label="IP 地址"
                    rules={[{ required: true, message: '请输入 IP，如 10.0.0.28' },
                      { pattern: /^(\d{1,3}\.){3}\d{1,3}$/, message: '格式应为 X.X.X.X' }]} style={{ flex: 1 }}>
                    <Input placeholder="10.0.0.28" />
                  </Form.Item>
                  <Form.Item name="mask" label="子网掩码"
                    extra="255.255.255.0 或直接写 24" style={{ width: 220 }}>
                    <Input placeholder="255.255.255.0 或 24" />
                  </Form.Item>
                </Space.Compact>
                <Form.Item name="gateway" label="默认网关">
                  <Input placeholder="10.0.0.254（留空表示不改网关）" />
                </Form.Item>
                <Form.Item name="dns" label="DNS 服务器">
                  <Select mode="tags" tokenSeparators={[',', ' ']} placeholder="输入后回车添加" />
                </Form.Item>
              </>
            ) : (
              <Alert type="info" showIcon style={{ marginBottom: 16 }}
                message="改回 DHCP 后该网卡地址由上级路由分配，当前连接 IP 可能变化。" />
            )}
          </Form.Item>
        </Form>
      </Modal>

      <Modal open={routeOpen} onCancel={() => setRouteOpen(false)} title="新增策略路由"
        okText="添加" cancelText="取消" destroyOnClose
        onOk={async () => {
          try {
            const v = await routeForm.validateFields()
            setRoutes((old) => [...old, {
              from: (v.from || '').trim(), to: (v.to || '').trim(),
              via: (v.via || '').trim(), iface: (v.iface || '').trim(), table: Number(v.table || 100)
            }])
            setRouteOpen(false)
            message.success('策略路由已加入列表，点「保存属性」后再「应用配置」生效')
          } catch { /* 校验失败由表单提示 */ }
        }}>
        <Form form={routeForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item name="iface" label="出接口" rules={[{ required: true, message: '请选择出接口' }]}>
            <Select placeholder="选择网卡" options={(data?.interfaces || []).map((i) => ({ value: i.name, label: i.name }))} />
          </Form.Item>
          <Form.Item name="to" label="目的网段" extra="留空 = 默认路由；如 10.0.0.0/8">
            <Input placeholder="留空 = default" />
          </Form.Item>
          <Form.Item name="via" label="下一跳" rules={[{ required: true, message: '请输入下一跳网关 IP' }]}>
            <Input placeholder="如 10.0.0.254" />
          </Form.Item>
          <Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 0 }}>
            当前系统的 netplan 版本不支持多路由表，策略路由按「出接口 + 目的网段 + 下一跳」写成静态路由。
          </Paragraph>
        </Form>
      </Modal>

    </div>
  )
}

import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  Card, Table, Tag, Button, Space, Modal, Form, Input, Select, Segmented, Row, Col,
  Typography, Dropdown, Upload, Empty, App as AntApp, Spin, AutoComplete, Tabs, Tooltip
} from 'antd'
import {
  PlusOutlined, EditOutlined, PictureOutlined, MoreOutlined, ApartmentOutlined,
  DatabaseOutlined, UnorderedListOutlined, CloudServerOutlined, UploadOutlined,
  ReloadOutlined, DeleteOutlined, DeploymentUnitOutlined
} from '@ant-design/icons'
import { api } from '../api'

const { Text } = Typography

// 系统类型是固定枚举（与后端一致），只用于分组和筛选，不允许现场新增。
const OS_TYPES = [
  { value: 'linux', label: 'Linux' },
  { value: 'windows', label: 'Windows Server' },
  { value: 'unix', label: 'Unix' },
  { value: 'other', label: '其他' }
]
const OS_NAME = Object.fromEntries(OS_TYPES.map((t) => [t.value, t.label]))
const KIND_NAME = {
  device_type: '设备类型', device_node: '设备子项',
  vendor: '厂商', model: '型号', os: '系统', database: '数据库'
}

// 没上传图标时用名称首字做色块，比一片灰方块好认，也不用内置一堆图片。
function initials(name) {
  const s = String(name || '').trim()
  if (!s) return '?'
  const m = s.match(/[A-Za-z]+/)
  if (m) return m[0].slice(0, 2).toUpperCase()
  return s.replace(/[^一-龥A-Za-z0-9]/g, '').slice(0, 2) || '?'
}

function CatLogo({ item, size = 34 }) {
  const box = {
    width: size, height: size, borderRadius: Math.round(size / 4.4),
    display: 'flex', alignItems: 'center', justifyContent: 'center',
    flex: '0 0 auto', overflow: 'hidden'
  }
  if (item?.logo_url) {
    return (
      <span style={{ ...box, background: 'var(--ll-surface)', border: '1px solid var(--ll-border)' }}>
        <img src={item.logo_url} alt={item.name} style={{ width: '80%', height: '80%', objectFit: 'contain' }} />
      </span>
    )
  }
  return (
    <span style={{
      ...box, background: 'var(--ll-primary-weak)', color: 'var(--ll-primary)',
      fontSize: Math.round(size / 3.1), fontWeight: 600, letterSpacing: 0.4,
      fontFamily: 'ui-monospace, Menlo, Consolas, monospace'
    }}>
      {initials(item?.name)}
    </span>
  )
}

// 资产标识库：这一页管的是「这是什么」，规则库的厂商/型号从这里取。
export default function CatalogPanel({ isAdmin, onChanged }) {
  const { message, modal } = AntApp.useApp()
  const [items, setItems] = useState([])
  const [loading, setLoading] = useState(false)
  const [tab, setTab] = useState('device')
  const [osType, setOsType] = useState('')
  const [kw, setKw] = useState('')
  const [edit, setEdit] = useState(null) // { kind, ...item, logoFile }
  const [busy, setBusy] = useState(false)
  const [picker, setPicker] = useState(null) // 正在挑图标的条目
  const fileRef = useRef(null)
  const [form] = Form.useForm()

  const load = () => {
    setLoading(true)
    api('/catalog')
      .then((d) => setItems(d.items || []))
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
  }
  useEffect(() => { load() }, [])

  const vendors = useMemo(() => items.filter((it) => it.kind === 'vendor'), [items])
  const modelsOf = (id) => items.filter((it) => it.kind === 'model' && it.parent_id === id)
  const osItems = useMemo(() => items.filter((it) => it.kind === 'os'), [items])
  const dbs = useMemo(() => items.filter((it) => it.kind === 'database'), [items])
  // 设备类型：一级分类 + 挂在它下面的子项（子项还能再挂子项，这里按 parent 取直接下级）
  const deviceTypes = useMemo(
    () => items.filter((it) => it.kind === 'device_type')
      .slice().sort((a, b) => (a.sort - b.sort) || a.name.localeCompare(b.name)),
    [items]
  )
  const nodesOf = (id) => items
    .filter((it) => it.kind === 'device_node' && it.parent_id === id)
    .sort((a, b) => (a.sort - b.sort) || a.name.localeCompare(b.name))
  const nameById = (id) => items.find((it) => it.id === id)?.name || ''

  const matched = (it) => {
    const k = kw.trim().toLowerCase()
    if (!k) return true
    return [it.name, it.alias, it.vendor, it.version, OS_NAME[it.os_type], it.note]
      .join(' ').toLowerCase().includes(k)
  }

  const save = async (v) => {
    setBusy(true)
    try {
      const body = { ...v, kind: edit.kind }
      if (edit.kind === 'model') body.parent_id = edit.parent_id
      if (edit.kind === 'device_node') body.parent_id = v.parent_id
      if (edit.sort) body.sort = edit.sort
      const saved = edit.id
        ? await api(`/catalog/${edit.id}`, { method: 'PUT', body })
        : await api('/catalog', { method: 'POST', body })
      // 新增时在弹窗里选的图标，先建条目再挂图
      if (edit.logoFile) {
        await api(`/catalog/${saved.id}/logo`, {
          method: 'POST', body: { name: edit.logoFile.name, data: edit.logoFile.data }
        })
      }
      message.success(edit.id ? '已保存' : '已新增')
      setEdit(null)
      load()
      onChanged && onChanged()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const remove = async (it) => {
    try {
      await api(`/catalog/${it.id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
      onChanged && onChanged()
    } catch (e) { message.error(e.message) }
  }

  // 图标直接挂在条目上，改完只刷新列表拿新的 logo_url
  const uploadLogo = (it, file) => {
    if (!/^image\//.test(file.type)) { message.error('请选择图片文件（PNG / JPG / SVG / WebP）'); return }
    if (file.size > 512 * 1024) { message.error('图片不能超过 512KB，请先压缩'); return }
    const reader = new FileReader()
    reader.onload = async () => {
      try {
        await api(`/catalog/${it.id}/logo`, {
          method: 'POST', body: { name: file.name, data: String(reader.result) }
        })
        message.success('图标已更新')
        load()
      } catch (e) { message.error(e.message) }
    }
    reader.readAsDataURL(file)
  }

  const resetLogo = async (it) => {
    try {
      await api(`/catalog/${it.id}/logo`, { method: 'DELETE' })
      message.success('已恢复默认色块')
      load()
    } catch (e) { message.error(e.message) }
  }

  const openNew = (kind, extra = {}) => {
    const sort = kind === 'device_type' ? 100 + deviceTypes.length * 10 : 100
    setEdit({ kind, os_type: kind === 'os' ? 'linux' : '', sort, ...extra })
  }

  // 子项上的 × 是个小按钮，容易被误点，删之前确认一下
  const confirmRemove = (it) => {
    modal.confirm({
      title: `删除子项「${it.name}」？`,
      content: '删除后不可恢复；已引用该子项的资产需要重新选择设备类型。',
      okText: '删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: () => remove(it)
    })
  }

  // 删设备类型会连带删掉下面的子项，先说清楚再动手
  const removeDeviceType = (it) => {
    const n = nodesOf(it.id).length
    modal.confirm({
      title: `删除设备类型「${it.name}」？`,
      content: n > 0
        ? `它下面的 ${n} 个子项会一起删除，且不可恢复。`
        : '删除后不可恢复。',
      okText: '删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: () => remove(it)
    })
  }

  // 选图：先把目标条目记下来，再触发隐藏 input
  const pickLogoFor = (it) => {
    setPicker(it)
    setTimeout(() => fileRef.current && fileRef.current.click(), 0)
  }
  const onFilePicked = (e) => {
    const f = e.target.files && e.target.files[0]
    e.target.value = ''
    if (f && picker) uploadLogo(picker, f)
    setPicker(null)
  }

  // 行/块上的操作菜单：编辑、换图标、清图标、删除
  const menuFor = (it, extra = []) => ({
    items: [
      { key: 'edit', icon: <EditOutlined />, label: '编辑' },
      { key: 'pick', icon: <PictureOutlined />, label: it.logo_url ? '更换图标' : '上传图标' },
      ...(it.logo_url ? [{ key: 'reset-logo', label: '恢复默认色块' }] : []),
      ...extra,
      { type: 'divider' },
      { key: 'del', icon: <DeleteOutlined />, label: '删除', danger: true }
    ],
    onClick: ({ key, domEvent }) => {
      domEvent.stopPropagation()
      if (key === 'edit') setEdit({ ...it })
      else if (key === 'pick') pickLogoFor(it)
      else if (key === 'reset-logo') resetLogo(it)
      else if (key === 'del') (it.kind === 'device_type' ? removeDeviceType(it) : remove(it))
      else if (key === 'new-model') openNew('model', { parent_id: it.id, vendor: it.name })
      else if (key === 'new-node') {
        // 子项卡片上的「新增同类子项」加到它所属的类型，而不是挂到子项自己下面
        const pid = it.kind === 'device_type' ? it.id : it.parent_id
        const parent = items.find((x) => x.id === pid)
        openNew('device_node', {
          parent_id: pid, parentName: parent?.name, sort: 100 + (nodesOf(pid) || []).length
        })
      }
    }
  })

  const opsBtn = (it, extra) => (
    <Dropdown trigger={['click']} menu={menuFor(it, extra)}>
      <Button size="small" type="text" icon={<MoreOutlined />} disabled={!isAdmin} />
    </Dropdown>
  )

  // ---------- 系统：按固定类型分组的卡片墙 ----------
  const osGroups = useMemo(() => {
    const list = osItems.filter((it) => (!osType || it.os_type === osType) && matched(it))
    return OS_TYPES.map((t) => ({ ...t, items: list.filter((it) => it.os_type === t.value) }))
  }, [osItems, osType, kw])

  // 别名和厂商撞车时只显示一次（Peppermint OS 的别名与厂商都是 Peppermint）
  const metaOf = (it) => {
    const parts = [it.alias && it.alias !== it.name ? it.alias : '', it.vendor].filter(Boolean)
    return [...new Set(parts)].join(' · ')
  }

  // ---------- 设备类型：卡片网格（类型一张卡，子项做成标签铺在里面） ----------
  // 不再用树：只有两层，卡片 + 标签比缩进树更紧凑，横向空间也利用得上。
  const nodeCount = useMemo(() => items.filter((it) => it.kind === 'device_node').length, [items])

  const devGroups = useMemo(() => {
    const k = kw.trim().toLowerCase()
    const hit = (arr) => arr.filter(Boolean).join(' ').toLowerCase().includes(k)
    return deviceTypes.map((t) => {
      const all = nodesOf(t.id)
      const selfHit = !k || hit([t.name, t.alias, t.note])
      const nodes = all.filter((n) => selfHit || hit([n.name, n.alias, n.note]))
      return { type: t, count: all.length, nodes, show: !k || selfHit || nodes.length > 0 }
    }).filter((g) => g.show)
  }, [items, deviceTypes, kw])

  // 每个类型一个固定色（按全量顺序取，搜索时不会跳色）
  const DEV_ACCENT = ['#2563eb', '#0891b2', '#7c3aed', '#d97706', '#059669', '#db2777']
  const accentOf = (id) => {
    const i = deviceTypes.findIndex((t) => t.id === id)
    return DEV_ACCENT[(i < 0 ? 0 : i) % DEV_ACCENT.length]
  }

  const osTile = (it) => (
    <Col xs={24} sm={12} md={8} xl={6} key={it.id}>
      <div className="ll-cat-tile">
        <CatLogo item={it} />
        <div style={{ minWidth: 0, flex: 1 }}>
          <div className="ll-cat-name" title={it.name}>{it.name}</div>
          <div className="ll-cat-meta" title={metaOf(it)}>
            {metaOf(it) || it.version || '—'}
          </div>
        </div>
        <div className="ll-cat-ops">{opsBtn(it)}</div>
      </div>
    </Col>
  )

  // ---------- 厂商：表格 + 展开型号 ----------
  const vendorCols = [
    {
      title: '厂商', dataIndex: 'name',
      render: (v, r) => (
        <Space size={10}>
          <CatLogo item={r} size={30} />
          <div style={{ lineHeight: 1.35 }}>
            <div style={{ fontWeight: 500 }}>{v}</div>
            <div style={{ fontSize: 11.5, color: 'var(--ll-text-3)' }}>{r.alias || '—'}</div>
          </div>
        </Space>
      )
    },
    {
      title: '型号', dataIndex: 'models', width: 140,
      render: (v, r) => (
        <Space size={4}>
          <Text style={{ fontSize: 12.5 }}>{v} 个</Text>
          {isAdmin && (
            <Tooltip title="新增型号">
              <Button size="small" type="text" icon={<PlusOutlined />} style={{ height: 20, width: 20 }}
                onClick={() => openNew('model', { parent_id: r.id, vendor: r.name })} />
            </Tooltip>
          )}
        </Space>
      )
    },
    { title: '来源', dataIndex: 'builtin', width: 90, render: (v) => <Tag bordered={false} color={v ? 'default' : 'blue'}>{v ? '内置' : '自定义'}</Tag> },
    { title: '操作', key: 'op', width: 70, render: (_, r) => opsBtn(r) }
  ]

  // ---------- 数据库 ----------
  const dbCols = [
    {
      title: '数据库', dataIndex: 'name',
      render: (v, r) => (
        <Space size={10}>
          <CatLogo item={r} size={30} />
          <div style={{ lineHeight: 1.35 }}>
            <div style={{ fontWeight: 500 }}>{v}</div>
            <div style={{ fontSize: 11.5, color: 'var(--ll-text-3)' }}>{r.alias || '—'}</div>
          </div>
        </Space>
      )
    },
    { title: '厂商', dataIndex: 'vendor', width: 180, render: (v) => <Text style={{ fontSize: 12.5 }}>{v || '—'}</Text> },
    { title: '版本', dataIndex: 'version', width: 110, render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v || '—'}</span> },
    { title: '来源', dataIndex: 'builtin', width: 90, render: (v) => <Tag bordered={false} color={v ? 'default' : 'blue'}>{v ? '内置' : '自定义'}</Tag> },
    { title: '操作', key: 'op', width: 70, render: (_, r) => opsBtn(r) }
  ]

  // ---------- 全部列表 ----------
  const vendorName = (id) => vendors.find((v) => v.id === id)?.name || ''
  const parentLabel = (r) => {
    if (r.kind === 'model') return vendorName(r.parent_id) || '—'
    if (r.kind === 'device_node') return nameById(r.parent_id) || '—'
    return r.vendor || '—'
  }
  const allCols = [
    {
      title: '类型', dataIndex: 'kind', width: 92,
      render: (v) => <Tag bordered={false} color={v === 'device_type' ? 'purple' : v === 'device_node' ? 'geekblue' : undefined}>{KIND_NAME[v] || v}</Tag>
    },
    {
      title: '名称', dataIndex: 'name',
      render: (v, r) => (
        <Space size={8}>
          <CatLogo item={r} size={22} />
          <span style={{ fontSize: 12.5 }}>{v}</span>
        </Space>
      )
    },
    { title: '系统类型', dataIndex: 'os_type', width: 120, render: (v) => (v ? <Tag bordered={false} color="geekblue">{OS_NAME[v] || v}</Tag> : '—') },
    {
      title: '归属', key: 'parent', width: 190,
      render: (_, r) => <Text type="secondary" style={{ fontSize: 12 }}>{parentLabel(r)}</Text>
    },
    { title: '版本', dataIndex: 'version', width: 100, render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v || '—'}</span> },
    { title: '来源', dataIndex: 'builtin', width: 80, render: (v) => <Text type="secondary" style={{ fontSize: 12 }}>{v ? '内置' : '自定义'}</Text> },
    { title: '操作', key: 'op', width: 70, render: (_, r) => opsBtn(r) }
  ]

  const allRows = useMemo(() => items.filter(matched), [items, kw])
  const vendorRows = useMemo(() => vendors.filter(matched), [vendors, kw])

  return (
    <Card className="ll-card" size="small"
      title={<Space size={10}><ApartmentOutlined /><span>资产标识库</span></Space>}
      extra={<Space wrap size={8}>
        <Input.Search allowClear placeholder="搜名称 / 厂商 / 别名" style={{ width: 210 }}
          value={kw} onChange={(e) => setKw(e.target.value)} />
        {tab === 'device' && (
          <>
            <Button icon={<PlusOutlined />} disabled={!isAdmin}
              onClick={() => openNew('device_node', { sort: 100 })}>新增子项</Button>
            <Button type="primary" icon={<PlusOutlined />} disabled={!isAdmin}
              onClick={() => openNew('device_type')}>新增设备类型</Button>
          </>
        )}
        {tab === 'os' && (
          <Button type="primary" icon={<PlusOutlined />} disabled={!isAdmin}
            onClick={() => openNew('os', { os_type: osType || 'linux' })}>新增系统</Button>
        )}
        {tab === 'vendor' && (
          <Button type="primary" icon={<PlusOutlined />} disabled={!isAdmin} onClick={() => openNew('vendor')}>新增厂商</Button>
        )}
        {tab === 'database' && (
          <Button type="primary" icon={<PlusOutlined />} disabled={!isAdmin} onClick={() => openNew('database')}>新增数据库</Button>
        )}
        <Button type="text" icon={<ReloadOutlined />} onClick={load} />
      </Space>}>
      <Spin spinning={loading}>
        <Tabs
          size="small" activeKey={tab} onChange={setTab}
          items={[
            {
              key: 'device',
              label: <Space size={6}><DeploymentUnitOutlined />设备类型<Text type="secondary" style={{ fontSize: 11.5, marginLeft: 4 }}>{deviceTypes.length}</Text></Space>,
              children: (
                <>
                  <div className="ll-dev-bar">
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      {deviceTypes.length} 个类型 · {nodeCount} 个子项
                      {kw.trim() && devGroups.length !== deviceTypes.length ? ` · 命中 ${devGroups.length} 个类型` : ''}
                    </Text>
                    <Text type="secondary" style={{ fontSize: 11.5 }}>
                      点标签可改名，悬停右侧 × 可删除
                    </Text>
                  </div>
                  {devGroups.length === 0 ? <Empty description="没有匹配的设备，换个关键词或新增一个" /> : (
                    <div className="ll-dev-grid">
                      {devGroups.map(({ type, count, nodes }) => {
                        const accent = accentOf(type.id)
                        const addNode = () => openNew('device_node', {
                          parent_id: type.id, parentName: type.name, sort: 100 + count
                        })
                        return (
                          <div className="ll-dev-card" key={type.id}
                            style={{ '--dev': accent, '--dev-weak': `${accent}1a` }}>
                            <div className="ll-dev-head">
                              <CatLogo item={type} size={30} />
                              <div className="ll-dev-id">
                                <div className="ll-dev-name" title={type.name}>
                                  {type.name}
                                  {type.alias ? <span className="ll-dev-en">{type.alias}</span> : null}
                                </div>
                                {type.note ? (
                                  <div className="ll-dev-note" title={type.note}>{type.note}</div>
                                ) : null}
                              </div>
                              <span className="ll-dev-count">
                                {nodes.length === count ? count : `${nodes.length}/${count}`}
                              </span>
                              <div className="ll-dev-ops" onClick={(e) => e.stopPropagation()}>
                                <Tooltip title="新增子项">
                                  <Button size="small" type="text" icon={<PlusOutlined />}
                                    disabled={!isAdmin} onClick={addNode} />
                                </Tooltip>
                                {opsBtn(type)}
                              </div>
                            </div>
                            <div className="ll-dev-chips">
                              {nodes.map((n) => (
                                <span className="ll-dev-chip" key={n.id} title={n.note || n.name}
                                  onClick={() => isAdmin && setEdit({ ...n })}>
                                  <span className="nm">{n.name}</span>
                                  {n.alias ? <span className="en">{n.alias}</span> : null}
                                  {isAdmin && (
                                    <span className="x" title="删除"
                                      onClick={(e) => { e.stopPropagation(); confirmRemove(n) }}>×</span>
                                  )}
                                </span>
                              ))}
                              {isAdmin && (
                                <span className="ll-dev-chip is-add" onClick={addNode}>
                                  <PlusOutlined style={{ fontSize: 10 }} /> 新增子项
                                </span>
                              )}
                              {nodes.length === 0 && !isAdmin && <span className="ll-dev-empty">还没有子项</span>}
                            </div>
                          </div>
                        )
                      })}
                    </div>
                  )}
                </>
              )
            },
            {
              key: 'os', label: <Space size={6}><CloudServerOutlined />系统<Text type="secondary" style={{ fontSize: 11.5, marginLeft: 4 }}>{osItems.length}</Text></Space>,
              children: (
                <>
                  <Segmented
                    size="small" style={{ marginBottom: 14 }}
                    value={osType || 'all'}
                    onChange={(v) => setOsType(v === 'all' ? '' : v)}
                    options={[
                      { value: 'all', label: `全部 ${osItems.length}` },
                      ...OS_TYPES.map((t) => ({ value: t.value, label: `${t.label} ${osItems.filter((it) => it.os_type === t.value).length}` }))
                    ]}
                  />
                  {osGroups.map((g) => (g.items.length === 0 ? null : (
                    <div key={g.value} style={{ marginBottom: 18 }}>
                      <div className="ll-cat-group">
                        <span>{g.label}</span>
                        <Text type="secondary" style={{ fontSize: 11.5, fontWeight: 400 }}>{g.items.length} 个</Text>
                      </div>
                      <Row gutter={[10, 10]}>{g.items.map(osTile)}</Row>
                    </div>
                  )))}
                  {osGroups.every((g) => g.items.length === 0) && <Empty description="没有匹配的系统，换个关键词或新增一个" />}
                </>
              )
            },
            {
              key: 'vendor', label: <Space size={6}><ApartmentOutlined />厂商与型号<Text type="secondary" style={{ fontSize: 11.5, marginLeft: 4 }}>{vendors.length}</Text></Space>,
              children: (
                <Table size="small" rowKey="id" columns={vendorCols} dataSource={vendorRows}
                  pagination={false}
                  expandable={{
                    expandedRowRender: (r) => {
                      const ms = modelsOf(r.id)
                      return (
                        <Space size={[6, 8]} wrap style={{ padding: '2px 0 2px 42px' }}>
                          {ms.length === 0 && <Text type="secondary" style={{ fontSize: 12 }}>还没有型号</Text>}
                          {ms.map((m) => (
                            <Tag key={m.id} bordered={false} className="ll-cat-model"
                              closable={isAdmin}
                              onClose={(e) => { e.preventDefault(); remove(m) }}
                              onClick={() => isAdmin && setEdit({ ...m })}>
                              {m.name}
                            </Tag>
                          ))}
                          {isAdmin && (
                            <Button size="small" type="link" icon={<PlusOutlined />} style={{ padding: 0, height: 22 }}
                              onClick={() => openNew('model', { parent_id: r.id, vendor: r.name })}>新增型号</Button>
                          )}
                        </Space>
                      )
                    }
                  }}
                  locale={{ emptyText: '没有匹配的厂商' }} />
              )
            },
            {
              key: 'database', label: <Space size={6}><DatabaseOutlined />数据库<Text type="secondary" style={{ fontSize: 11.5, marginLeft: 4 }}>{dbs.length}</Text></Space>,
              children: (
                <Table size="small" rowKey="id" columns={dbCols} dataSource={dbs.filter(matched)}
                  pagination={false} locale={{ emptyText: '没有匹配的数据库' }} />
              )
            },
            {
              key: 'all', label: <Space size={6}><UnorderedListOutlined />全部列表<Text type="secondary" style={{ fontSize: 11.5, marginLeft: 4 }}>{items.length}</Text></Space>,
              children: (
                <Table size="small" rowKey="id" columns={allCols} dataSource={allRows}
                  pagination={{ pageSize: 20, size: 'small', showSizeChanger: true, showTotal: (n) => `共 ${n} 条` }}
                  locale={{ emptyText: '没有匹配的条目' }} />
              )
            }
          ]}
        />
      </Spin>

      {/* 隐藏的文件选择器：给「上传图标」菜单用 */}
      <input ref={fileRef} type="file" accept="image/png,image/jpeg,image/webp,image/svg+xml,image/gif"
        style={{ display: 'none' }} onChange={onFilePicked} />

      {edit && (
        <CatalogEditModal
          key={`${edit.kind}-${edit.id || 'new'}`}
          value={edit} form={form} busy={busy} vendors={vendors} deviceTypes={deviceTypes}
          onClose={() => setEdit(null)} onOk={save}
        />
      )}
    </Card>
  )
}

function CatalogEditModal({ value, form, busy, vendors, deviceTypes = [], onClose, onOk }) {
  const [logoFile, setLogoFile] = useState(null)
  const [preview, setPreview] = useState('')
  const isNew = !value.id
  const kind = value.kind

  useEffect(() => {
    form.setFieldsValue({
      name: value.name || '', alias: value.alias || '', vendor: value.vendor || '',
      version: value.version || '', os_type: value.os_type || 'linux',
      parent_id: value.parent_id || undefined,
      note: value.note || '', sort: value.sort || 100
    })
    setPreview(value.logo_url || '')
  }, [value])

  const pickLogo = (file) => {
    if (!/^image\//.test(file.type)) return false
    if (file.size > 512 * 1024) return false
    const reader = new FileReader()
    reader.onload = () => {
      setPreview(String(reader.result))
      setLogoFile({ name: file.name, data: String(reader.result) })
    }
    reader.readAsDataURL(file)
    return false
  }

  const isDevType = kind === 'device_type'
  const isDevNode = kind === 'device_node'
  const parentTitle = value.parentName
    || deviceTypes.find((t) => String(t.id) === String(value.parent_id))?.name
  const title = `${isNew ? '新增' : '编辑'}${KIND_NAME[kind] || ''}${
    kind === 'model' && value.vendor ? ` · ${value.vendor}` : ''
  }${isDevNode && parentTitle ? ` · ${parentTitle}` : ''}`
  const nameLabel = isDevType ? '类型名称' : isDevNode ? '子项名称' : kind === 'model' ? '型号名称' : '名称'
  const namePh = isDevType ? '安全设备 / 网络设备' : isDevNode ? 'Web应用防火墙 / 路由器' : kind === 'model' ? 'USG6000E / FortiGate 100F' : 'Ubuntu / 达梦 DM8'

  return (
    <Modal open title={title} width={560} onCancel={onClose} destroyOnClose confirmLoading={busy}
      onOk={async () => {
        const v = await form.validateFields()
        onOk({ ...v, logoFile: logoFile || undefined })
      }}>
      <Form form={form} layout="vertical" className="ll-form">
        <Row gutter={12}>
          <Col span={14}>
            <Form.Item name="name" label={nameLabel}
              rules={[{ required: true, message: '请填写名称' }]}>
              <Input placeholder={namePh} maxLength={60} />
            </Form.Item>
          </Col>
          <Col span={10}>
            <Form.Item name="alias" label={isDevType || isDevNode ? '英文名 / 简称' : '别名 / 英文名'}
              tooltip="常见叫法，方便搜索，可留空">
              <Input placeholder={isDevType ? 'Security / Network' : isDevNode ? 'WAF / Router' : 'UOS / RHEL / MSSQL'} maxLength={40} />
            </Form.Item>
          </Col>
        </Row>

        {isDevNode && (
          <Form.Item name="parent_id" label="所属设备类型"
            rules={[{ required: true, message: '请选择设备类型' }]}>
            <Select placeholder="选择设备类型" showSearch optionFilterProp="label"
              options={deviceTypes.map((t) => ({ value: t.id, label: t.name }))} />
          </Form.Item>
        )}

        {kind === 'os' && (
          <Form.Item name="os_type" label="系统类型" tooltip="固定四类，不支持自定义"
            extra="Linux / Windows Server / Unix / 其他，类型固定不可新增">
            <Select options={OS_TYPES} />
          </Form.Item>
        )}

        {['vendor', 'os', 'database'].includes(kind) && (
          <Row gutter={12}>
            <Col span={12}>
              <Form.Item name="vendor" label="厂商" tooltip="可从已有厂商里选，也可以直接输入新的">
                <AutoComplete placeholder="选择或输入厂商" allowClear
                  filterOption={(input, opt) => (opt?.value || '').toLowerCase().includes(String(input).toLowerCase())}
                  options={vendors.map((v) => ({ value: v.name, label: v.name }))} />
              </Form.Item>
            </Col>
            {(kind === 'database' || kind === 'os') && (
              <Col span={12}>
                <Form.Item name="version" label="版本" tooltip="可留空，例如 8.0 / DM8 / 24.04 LTS">
                  <Input placeholder="8.0" maxLength={30} />
                </Form.Item>
              </Col>
            )}
          </Row>
        )}

        {kind === 'model' && (
          <Form.Item label="所属厂商">
            <Input value={value.vendor || '-'} disabled />
          </Form.Item>
        )}

        {!isDevNode && (
          <Form.Item label={isDevType ? '类型图标' : '图标'}
            extra="PNG / JPG / SVG / WebP，≤512KB；不上传就用名称首字色块">
            <Form.Item noStyle shouldUpdate>
              {() => (
                <Space size={12} align="center">
                  <CatLogo item={{ name: form.getFieldValue('name') || value.name, logo_url: preview }} size={44} />
                  <Upload accept="image/*" showUploadList={false} beforeUpload={pickLogo}>
                    <Button size="small" icon={<UploadOutlined />}>{preview ? '更换图片' : '选择图片'}</Button>
                  </Upload>
                  {preview && (
                    <Button size="small" type="text" danger
                      onClick={() => { setPreview(''); setLogoFile(null) }}>清除</Button>
                  )}
                </Space>
              )}
            </Form.Item>
          </Form.Item>
        )}

        <Form.Item name="note" label="说明">
          <Input placeholder={isDevType ? '这一类设备的用途，例如「边界防护与审计类」'
            : isDevNode ? '这个子项包含哪些设备，可留空' : '备注用途，例如「现场只有 1 套，日志走 syslog」'} maxLength={200} />
        </Form.Item>
      </Form>
    </Modal>
  )
}

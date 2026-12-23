import React, { useMemo, useState } from 'react'
import { Button, Empty, Input, Modal, Space, Spin, App as AntApp } from 'antd'
import { DownOutlined, PlusOutlined, SearchOutlined } from '@ant-design/icons'
import { api } from '../api'

// 设备类型选择器：点开是一个两级选择框——左边设备类型，右边该类型下的设备名称。
// 1) 选了子项就显示最末一级（「数据库审计」），只选类型就显示类型名，所见即所得；
// 2) 库里没有的类型/设备名称可以现场新建，写入资产标识库后自动选中。
export default function DeviceTypePicker({ value, onChange, catalog, node, onNodeChange }) {
  const { message } = AntApp.useApp()
  const [open, setOpen] = useState(false)
  const [typeKw, setTypeKw] = useState('')
  const [nodeKw, setNodeKw] = useState('')
  const [tempType, setTempType] = useState(null)
  const [tempNode, setTempNode] = useState(null)
  const [creating, setCreating] = useState('') // 'type' | 'node'
  const [newName, setNewName] = useState('')
  const [busy, setBusy] = useState(false)

  const types = catalog?.deviceTypes || []
  const nodes = tempType ? (catalog?.nodesOf(tempType.name) || []) : []
  const hit = (it, kw) => !kw || `${it.name || ''} ${it.alias || ''}`.toLowerCase().includes(kw.toLowerCase())
  const shownTypes = useMemo(() => types.filter((t) => hit(t, typeKw)), [types, typeKw])
  const shownNodes = useMemo(() => nodes.filter((n) => hit(n, nodeKw)), [nodes, nodeKw])

  // 框里显示的是「最终选中的」：有设备名称就显示它，否则显示设备类型。
  const display = node || value || ''

  const openPicker = () => {
    const cur = types.find((t) => t.name === value) || null
    setTempType(cur)
    setTempNode(node ? (catalog?.nodesOf(cur?.name) || []).find((n) => n.name === node) || null : null)
    setTypeKw(''); setNodeKw(''); setCreating(''); setNewName('')
    setOpen(true)
  }

  const chooseType = (t) => { setTempType(t); setTempNode(null); setCreating('') }
  const chooseNode = (n) => { setTempNode(n); setCreating('') }

  const confirm = () => {
    if (!tempType) { message.warning('请选择设备类型'); return }
    onChange(tempType.name)
    onNodeChange?.(tempNode?.name || '')
    setOpen(false)
  }

  const clear = () => {
    onChange(undefined)
    onNodeChange?.('')
    setOpen(false)
  }

  const create = async () => {
    const name = newName.trim()
    if (!name) { message.warning('请输入名称'); return }
    if (creating === 'node' && !tempType) { message.warning('请先选择设备类型'); return }
    setBusy(true)
    try {
      const body = creating === 'type'
        ? { kind: 'device_type', name }
        : { kind: 'device_node', name, parent_id: tempType.id }
      const created = await api('/catalog', { method: 'POST', body })
      const fresh = await catalog.reload?.()
      // reload 后拿到最新的类型对象，保证新建的子项能立刻在右栏出现
      const items = fresh || []
      if (creating === 'type') {
        const t = items.find((x) => x.id === created.id) || created
        setTempType(t); setTempNode(null)
      } else {
        const t = items.find((x) => x.id === tempType.id) || tempType
        const n = items.find((x) => x.id === created.id) || created
        setTempType(t); setTempNode(n)
      }
      setCreating(''); setNewName('')
      message.success(creating === 'type' ? '设备类型已新建' : '设备名称已新建')
    } catch (e) {
      message.error(e.message || '新建失败')
    } finally { setBusy(false) }
  }

  const createBox = (kind) => creating === kind ? (
    <Space.Compact className="ll-devpick-create">
      <Input autoFocus size="small" value={newName} maxLength={60}
        placeholder={kind === 'type' ? '输入设备类型名称' : '输入设备名称'}
        onChange={(e) => setNewName(e.target.value)}
        onPressEnter={create} />
      <Button size="small" type="primary" loading={busy} onClick={create}>添加</Button>
      <Button size="small" onClick={() => { setCreating(''); setNewName('') }}>取消</Button>
    </Space.Compact>
  ) : (
    <Button type="link" size="small" icon={<PlusOutlined />} className="ll-devpick-add"
      onClick={() => { setCreating(kind); setNewName('') }}>
      {kind === 'type' ? '新建设备类型' : '新建设备名称'}
    </Button>
  )

  return (
    <>
      <div className="ll-devpick-trigger" role="button" tabIndex={0}
        onClick={openPicker} onKeyDown={(e) => { if (e.key === 'Enter') openPicker() }}>
        <span className={display ? 'll-devpick-val' : 'll-devpick-ph'}>
          {display || '点击选择设备类型 / 设备名称'}
        </span>
        <DownOutlined className="ll-devpick-arrow" />
      </div>

      <Modal open={open} onCancel={() => setOpen(false)} title="选择设备类型" width={760}
        footer={
          <div className="ll-devpick-footer">
            <div className="ll-devpick-path">
              当前选择：
              {tempType
                ? <b>{tempType.name}{tempNode ? ` › ${tempNode.name}` : ''}</b>
                : <span>未选择</span>}
            </div>
            <Space>
              <Button onClick={clear}>清空</Button>
              <Button onClick={() => setOpen(false)}>取消</Button>
              <Button type="primary" onClick={confirm}>确定</Button>
            </Space>
          </div>
        }>
        <div className="ll-devpick-cols">
          <div className="ll-devpick-col">
            <div className="ll-devpick-h">设备类型</div>
            <Input size="small" allowClear prefix={<SearchOutlined />} placeholder="搜索设备类型"
              value={typeKw} onChange={(e) => setTypeKw(e.target.value)} className="ll-devpick-search" />
            <div className="ll-devpick-list">
              {shownTypes.length ? shownTypes.map((t) => (
                <div key={t.id} className={`ll-devpick-item${tempType?.id === t.id ? ' on' : ''}`}
                  onClick={() => chooseType(t)}>
                  <span className="ll-devpick-item-n">{t.name}</span>
                  {t.alias ? <span className="ll-devpick-item-x">{t.alias}</span> : null}
                </div>
              )) : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有匹配的设备类型" />}
            </div>
            {createBox('type')}
          </div>
          <div className="ll-devpick-col">
            <div className="ll-devpick-h">
              设备名称{tempType ? <span className="ll-devpick-h-sub">· {tempType.name}</span> : null}
            </div>
            <Input size="small" allowClear prefix={<SearchOutlined />} placeholder="搜索设备名称"
              value={nodeKw} onChange={(e) => setNodeKw(e.target.value)} className="ll-devpick-search"
              disabled={!tempType} />
            <div className="ll-devpick-list">
              {!tempType
                ? <div className="ll-devpick-tip">先在左边选择一个设备类型</div>
                : shownNodes.length
                  ? shownNodes.map((n) => (
                    <div key={n.id} className={`ll-devpick-item${tempNode?.id === n.id ? ' on' : ''}`}
                      onClick={() => chooseNode(n)}>
                      <span className="ll-devpick-item-n">{n.name}</span>
                      {n.alias ? <span className="ll-devpick-item-x">{n.alias}</span> : null}
                    </div>
                  ))
                  : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="该类型下暂无设备名称，可现场新建" />}
            </div>
            {createBox('node')}
          </div>
        </div>
      </Modal>
    </>
  )
}

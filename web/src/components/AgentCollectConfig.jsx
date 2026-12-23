import React, { useEffect, useState } from 'react'
import { Modal, Checkbox, Space, Button, Tag, Spin, Empty, message, Tooltip } from 'antd'
import { SettingOutlined, ReloadOutlined } from '@ant-design/icons'
import { api, fmtAgo } from '../api'

const fmtBytes = (n) => {
  n = Number(n) || 0
  if (n < 1024) return n + ' B'
  const u = ['KB', 'MB', 'GB', 'TB']
  let i = -1
  do { n /= 1024; i++ } while (n >= 1024 && i < u.length - 1)
  return n.toFixed(1) + ' ' + u[i]
}

// 历史明细里的 addrs 可能是对象、也可能是被二次编码的 JSON 字符串，统一取出地址文本。
const fmtAddrs = (addrs) => (Array.isArray(addrs) ? addrs : [])
  .map((a) => {
    if (a && typeof a === 'object') return a.addr || a.Addr || ''
    const s = String(a || '')
    if (s.startsWith('{')) {
      try { const o = JSON.parse(s); return o.addr || o.Addr || s } catch { return s }
    }
    return s
  })
  .filter(Boolean)
  .join(', ')

// Agent 采集配置：读取主机最近一次采集的分区/网口，勾选要采集哪些。
// 默认「采集全部」= 传空数组；一旦取消勾选某几项，就只采集勾中的。
export default function AgentCollectConfig({ host, open, onClose, onSaved }) {
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [cfg, setCfg] = useState(null)
  // allDisks/allIfaces 为 true 表示当前是「采集全部」；勾选状态单独维护。
  const [allDisks, setAllDisks] = useState(true)
  const [allIfaces, setAllIfaces] = useState(true)
  const [diskSel, setDiskSel] = useState([])
  const [ifaceSel, setIfaceSel] = useState([])

  const load = async () => {
    if (!host?.id) return
    setLoading(true)
    try {
      const d = await api(`/hosts/${host.id}/agent/collect-config`)
      setCfg(d)
      const disks = d.disks || []
      const ifaces = d.interfaces || []
      setAllDisks(!!d.all_disks)
      setAllIfaces(!!d.all_interfaces)
      // 采集全部时默认全勾；否则只勾白名单里的。
      setDiskSel(d.all_disks ? disks.map((x) => x.mount) : (d.disk_mounts || []))
      setIfaceSel(d.all_interfaces ? ifaces.map((x) => x.name) : (d.selected_interfaces || []))
    } catch (e) {
      message.error(e.message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (open) load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, host?.id])

  const save = async () => {
    setSaving(true)
    try {
      // 全选时传空数组=采集全部，让 Agent 自动覆盖以后新增的分区/网口。
      const disks = allDisks ? [] : diskSel
      const ifaces = allIfaces ? [] : ifaceSel
      const r = await api(`/hosts/${host.id}/agent/collect-config`, {
        method: 'PUT', body: { disk_mounts: disks, interfaces: ifaces }
      })
      message.success(r.message || '配置已下发')
      onSaved?.()
      onClose?.()
    } catch (e) {
      message.error(e.message)
    } finally {
      setSaving(false)
    }
  }

  const disks = cfg?.disks || []
  const ifaces = cfg?.interfaces || []

  return (
    <Modal
      open={open} onCancel={onClose} width={720} centered
      title={
        <Space size={8}>
          <SettingOutlined />
          <span>Agent 采集配置 · {host?.hostname || host?.ip || ''}</span>
          <Button type="text" size="small" icon={<ReloadOutlined />} onClick={load}>刷新</Button>
        </Space>
      }
      footer={
        <Space>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={saving} onClick={save}>保存并下发</Button>
        </Space>
      }
      destroyOnClose
    >
      <div className="ll-agent-cfg-tip">
        选择要采集的磁盘分区与网口。默认采集全部；取消勾选后只采集选中的项，配置将在 Agent 下次心跳后生效。
      </div>
      <Spin spinning={loading}>
        {!loading && !disks.length && !ifaces.length ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有采集到分区/网口信息，请确认 Agent 在线并已上报指标" />
        ) : (
          <>
            <div className="ll-agent-cfg-sect">
              <div className="ll-agent-cfg-head">
                <b>磁盘分区</b>
                <Checkbox checked={allDisks} onChange={(e) => setAllDisks(e.target.checked)}>采集全部</Checkbox>
                {cfg?.sample_ts && <span className="ll-agent-cfg-ts">采集于 {fmtAgo(cfg.sample_ts)}</span>}
              </div>
              {disks.length ? (
                <div className="ll-agent-cfg-list">
                  {disks.map((d) => (
                    <label key={d.mount} className="ll-agent-cfg-row">
                      <Checkbox
                        disabled={allDisks}
                        checked={allDisks ? true : diskSel.includes(d.mount)}
                        onChange={(e) => setDiskSel((v) => e.target.checked
                          ? [...v, d.mount] : v.filter((x) => x !== d.mount))}
                      />
                      <span className="ll-mono ll-agent-cfg-name">{d.mount}</span>
                      <span className="ll-agent-cfg-meta">{d.device} · {d.fstype} · {fmtBytes(d.total)} · 已用 {Number(d.used_pct).toFixed(0)}%</span>
                    </label>
                  ))}
                </div>
              ) : <div className="ll-agent-cfg-empty">暂无分区信息</div>}
              {!allDisks && (
                <div className="ll-agent-cfg-sel">已选 {diskSel.length} / {disks.length} 个分区</div>
              )}
            </div>

            <div className="ll-agent-cfg-sect">
              <div className="ll-agent-cfg-head">
                <b>网口</b>
                <Checkbox checked={allIfaces} onChange={(e) => setAllIfaces(e.target.checked)}>采集全部</Checkbox>
              </div>
              {ifaces.length ? (
                <div className="ll-agent-cfg-list">
                  {ifaces.map((x) => (
                    <label key={x.name} className="ll-agent-cfg-row">
                      <Checkbox
                        disabled={allIfaces}
                        checked={allIfaces ? true : ifaceSel.includes(x.name)}
                        onChange={(e) => setIfaceSel((v) => e.target.checked
                          ? [...v, x.name] : v.filter((n) => n !== x.name))}
                      />
                      <span className="ll-mono ll-agent-cfg-name">{x.name}</span>
                      <Tag bordered={false} color={x.state === 'up' ? 'success' : 'default'}>{x.state}</Tag>
                      <span className="ll-agent-cfg-meta">{(x.addrs || []).join(', ') || x.mac || '-'}</span>
                    </label>
                  ))}
                </div>
              ) : <div className="ll-agent-cfg-empty">暂无网口信息</div>}
              {!allIfaces && (
                <div className="ll-agent-cfg-sel">已选 {ifaceSel.length} / {ifaces.length} 个网口</div>
              )}
            </div>
          </>
        )}
      </Spin>
    </Modal>
  )
}

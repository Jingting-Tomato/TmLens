import React, { useEffect, useState } from 'react'
import { Modal, Table, Tag, Button, Space, Select, Input, InputNumber, Popconfirm, Typography, App as AntApp, Empty } from 'antd'
import { api, LOG_LEVEL_LABEL, LOG_LEVEL_HEX, logToRisk, riskToLog, logLevelLabel } from '../api'

const { Text } = Typography

const SCOPE_LABEL = { host: '整台资产', event: '某事件', parser: '某解析规则' }

// 从一条日志详情里调出：默认按「IP + 事件」预填，用户可改成整台资产或按规则 key。
// 改完即时生效（查询时覆盖），历史与后续日志一起变。
export default function LevelOverrideModal({ open, detail, onClose, onChanged }) {
  const { message } = AntApp.useApp()
  const [list, setList] = useState([])
  const [loading, setLoading] = useState(false)
  const [scope, setScope] = useState('event')
  const [matchKey, setMatchKey] = useState('')
  // 界面按 Log-Level 0-7 编辑；存库时由 logToRisk 折成后端 risk 口径。
  const [level, setLevel] = useState(1)
  const [note, setNote] = useState('')

  const load = async () => {
    setLoading(true)
    try {
      const d = await api('/log-level-overrides')
      setList(d.items || [])
    } catch (e) { message.error(e.message) } finally { setLoading(false) }
  }

  useEffect(() => {
    if (!open || !detail) return
    setScope('event')
    setMatchKey(detail.event || '')
    setLevel(riskToLog(Number(detail.risk) || 0))
    setNote('')
    load()
  }, [open, detail])

  const save = async () => {
    const ip = (detail?.host_ip || '').trim()
    if (!ip) { message.warning('这条日志没有资产 IP，无法按 IP 配置'); return }
    if (scope !== 'host' && !matchKey.trim()) { message.warning('请填写事件名或规则 key'); return }
    try {
      await api('/log-level-overrides', {
        method: 'POST',
        body: {
          host_ip: ip, scope, match_key: scope === 'host' ? '' : matchKey.trim(),
          risk: logToRisk(level), note: note.trim(), enabled: true
        }
      })
      message.success(`已设置：${ip} · ${SCOPE_LABEL[scope]} → Log-Level ${level} ${logLevelLabel(level)}`)
      await load()
      if (onChanged) onChanged()
    } catch (e) { message.error(e.message) }
  }

  const remove = async (id) => {
    try {
      await api(`/log-level-overrides/${id}`, { method: 'DELETE' })
      message.success('已删除，等级即时恢复')
      await load()
      if (onChanged) onChanged()
    } catch (e) { message.error(e.message) }
  }

  const columns = [
    { title: '资产 IP', dataIndex: 'host_ip', width: 130,
      render: (v) => v || <Text type="secondary">全部</Text> },
    { title: '作用域', dataIndex: 'scope', width: 100,
      render: (v) => <Tag>{SCOPE_LABEL[v] || v}</Tag> },
    { title: '匹配', dataIndex: 'match_key', ellipsis: true,
      render: (v, r) => r.scope === 'host' ? <Text type="secondary">—</Text> :
        <span className="ll-mono">{v}</span> },
    { title: '等级', dataIndex: 'risk', width: 110, align: 'center',
      render: (v) => {
        const lv = riskToLog(Number(v) || 0)
        return <Tag color={LOG_LEVEL_HEX[lv]}>Log-Level {lv} {logLevelLabel(lv)}</Tag>
      } },
    { title: '备注', dataIndex: 'note', ellipsis: true,
      render: (v) => v || <Text type="secondary">—</Text> },
    { title: '操作', width: 64, align: 'center',
      render: (_, r) => (
        <Popconfirm title="删除这条覆盖规则？" onConfirm={() => remove(r.id)}>
          <Button type="link" size="small" danger>删除</Button>
        </Popconfirm>
      ) }
  ]

  return (
    <Modal
      open={open} onCancel={onClose} footer={null} width={880}
      title={<span style={{ fontSize: 15, fontWeight: 600 }}>自定义日志等级 · {detail?.host_ip || ''}</span>}
    >
      <Text type="secondary" style={{ fontSize: 12 }}>
        按资产 IP + 事件/规则覆盖日志等级。改一次，该资产这类日志的历史与后续记录一起变，删掉规则即恢复原等级。
      </Text>
      <div className="ll-lv-form">
        <div className="ll-lv-row">
          <span className="ll-lv-lab">资产 IP</span>
          <Input value={detail?.host_ip || ''} readOnly style={{ width: 160 }} />
          <span className="ll-lv-lab">作用域</span>
          <Select value={scope} onChange={(v) => { setScope(v); setMatchKey(v === 'host' ? '' : (v === 'parser' ? (detail?.fields?.parser || '') : (detail?.event || ''))) }}
            style={{ width: 140 }}
            options={[
              { value: 'host', label: '整台资产（全部日志）' },
              { value: 'event', label: '某事件' },
              { value: 'parser', label: '某解析规则' }
            ]} />
        </div>
        {scope !== 'host' && (
          <div className="ll-lv-row">
            <span className="ll-lv-lab">{scope === 'event' ? '事件名' : '规则 key'}</span>
            <Input value={matchKey} onChange={(e) => setMatchKey(e.target.value)}
              placeholder={scope === 'event' ? '如 ssh.login_failed' : '如 builtin:ssh.login_failed'}
              style={{ width: 320 }} />
          </div>
        )}
        <div className="ll-lv-row">
          <span className="ll-lv-lab">改为等级</span>
          <Select value={level} onChange={setLevel} style={{ width: 200 }}
            options={LOG_LEVEL_LABEL.map((name, n) => ({ value: n, label: `Log-Level ${n} ${name}` }))} />
          <span className="ll-lv-lab">备注</span>
          <Input value={note} onChange={(e) => setNote(e.target.value)} placeholder="可选，说明为什么调级" style={{ flex: 1 }} />
          <Button type="primary" onClick={save}>保存</Button>
        </div>
      </div>

      <div style={{ marginTop: 16, fontWeight: 600, fontSize: 13 }}>已有规则（{list.length}）</div>
      <Table rowKey="id" size="small" dataSource={list} columns={columns} loading={loading}
        pagination={false} scroll={{ y: 260 }}
        locale={{ emptyText: <Empty description="还没有自定义等级规则" image={Empty.PRESENTED_IMAGE_SIMPLE} /> }} />
    </Modal>
  )
}

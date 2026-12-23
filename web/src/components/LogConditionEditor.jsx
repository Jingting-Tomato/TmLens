import React from 'react'
import { AutoComplete, Button, Input, InputNumber, Select, Space, Typography } from 'antd'
import { PlusOutlined, DeleteOutlined } from '@ant-design/icons'
import { LOG_LEVEL_LABEL, logToRiskSpan, riskToLog } from '../api'

const { Text } = Typography
// 等级条件对外用 Log-Level 0-7，存库仍写 risk 区间（后端匹配引擎口径）。
// 读回时把 risk 边界折回 log 显示；写回时把 log 折成该级完整的 risk 区间。
const LEVEL_OPTS = LOG_LEVEL_LABEL.map((name, n) => ({ value: n, label: `Log-Level ${n} ${name}` }))
const toLevel = (risk) => (risk === undefined || risk === null ? undefined : riskToLog(Number(risk)))

// 日志条件编辑器的公共片段：事件 / 资产IP / 资产名 / 源IP / 等级区间 / 时间窗 / JSON 字段条件。
// 告警规则（target）和事件订阅（conditions）共用同一套键，后端由 store.MatchLogConditions 统一解析。
// value 是一个普通对象，onChange(next) 回传，父组件决定写进 target 还是 conditions。
const OP_OPTS = [
  { value: 'eq', label: '等于' }, { value: 'ne', label: '不等于' },
  { value: 'contains', label: '包含' }, { value: 'not_contains', label: '不包含' },
  { value: 'gt', label: '大于' }, { value: 'gte', label: '大于等于' },
  { value: 'lt', label: '小于' }, { value: 'lte', label: '小于等于' },
  { value: 'regex', label: '正则匹配' }, { value: 'exists', label: '存在' },
  { value: 'not_exists', label: '不存在' }
]

const COMMON_FIELD_KEYS = [
  'user', 'src_ip', 'dst_ip', 'action', 'status', 'service', 'proc', 'pid',
  'cpu_pct', 'mem_pct', 'disk_pct', 'event', 'category', 'severity', 'host_ip', 'hostname', 'risk'
]

function toList(v) {
  if (Array.isArray(v)) return v.filter(Boolean)
  if (typeof v === 'string') return v.split(/[\n,，]/).map((x) => x.trim()).filter(Boolean)
  return []
}

export default function LogConditionEditor({ value = {}, onChange, showEvent = true }) {
  const c = value || {}
  const set = (k, v) => {
    const next = { ...c }
    if (v === '' || v === undefined || (Array.isArray(v) && v.length === 0)) delete next[k]
    else next[k] = v
    onChange(next)
  }
  const fields = Array.isArray(c.fields) ? c.fields : []

  const updateField = (idx, patch) => {
    const next = fields.map((f, i) => (i === idx ? { ...f, ...patch } : f))
    set('fields', next)
  }
  const addField = () => set('fields', [...fields, { key: 'cpu_pct', op: 'gte', value: '' }])
  const removeField = (idx) => set('fields', fields.filter((_, i) => i !== idx))

  return (
    <Space direction="vertical" size={10} style={{ width: '100%' }}>
      {showEvent && (
        <div className="ll-cond-row">
          <span className="ll-cond-lab">事件名</span>
          <Input
            value={toList(c.event).join('\n')}
            onChange={(e) => set('event', toList(e.target.value))}
            placeholder="如 ssh.login_failed；多个用换行，留空不限"
            style={{ flex: 1 }}
          />
        </div>
      )}
      <div className="ll-cond-row">
        <span className="ll-cond-lab">资产 IP</span>
        <Input value={c.host_ip || ''} onChange={(e) => set('host_ip', e.target.value)}
          placeholder="精确匹配，多个用逗号；留空不限" style={{ flex: 1 }} />
      </div>
      <div className="ll-cond-row">
        <span className="ll-cond-lab">资产名称</span>
        <Input value={c.hostname || ''} onChange={(e) => set('hostname', e.target.value)}
          placeholder="精确匹配，多个用逗号；留空不限" style={{ flex: 1 }} />
      </div>
      <div className="ll-cond-row">
        <span className="ll-cond-lab">源 IP</span>
        <Input value={c.src_ip || ''} onChange={(e) => set('src_ip', e.target.value)}
          placeholder="日志字段 src_ip；留空不限" style={{ flex: 1 }} />
      </div>
      <div className="ll-cond-row">
        <span className="ll-cond-lab">关键词</span>
        <Input value={toList(c.keyword).join('\n')}
          onChange={(e) => set('keyword', toList(e.target.value))}
          placeholder="消息/摘要/原文模糊匹配，多个用换行" style={{ flex: 1 }} />
      </div>
      <div className="ll-cond-row">
        <span className="ll-cond-lab">日志等级</span>
        <Select value={toLevel(c.risk_min)} onChange={(v) => set('risk_min', v === undefined ? undefined : logToRiskSpan(v)[0])}
          options={LEVEL_OPTS} placeholder="最低等级" style={{ width: 130 }} allowClear />
        <Text type="secondary" style={{ fontSize: 12 }}>≤</Text>
        <Select value={toLevel(c.risk_max)} onChange={(v) => set('risk_max', v === undefined ? undefined : logToRiskSpan(v)[1])}
          options={LEVEL_OPTS} placeholder="最高等级" style={{ width: 130 }} allowClear />
        <Text type="secondary" style={{ fontSize: 11.5, marginLeft: 6 }}>Log-Level 0 调试日志 → Log-Level 7 紧急日志，留空不限</Text>
      </div>
      <div className="ll-cond-row">
        <span className="ll-cond-lab">时间窗</span>
        <InputNumber value={c.window_s} onChange={(v) => set('window_s', v)} min={0}
          placeholder="秒" style={{ width: 110 }} />
        <Text type="secondary" style={{ fontSize: 11.5, marginLeft: 6 }}>只匹配最近 N 秒内产生的日志，0/留空不限</Text>
      </div>

      <div style={{ fontWeight: 600, fontSize: 12.5, marginTop: 2 }}>
        JSON 字段条件
        <Button type="link" size="small" icon={<PlusOutlined />} onClick={addField}>加条件</Button>
      </div>
      <Text type="secondary" style={{ fontSize: 11.5 }}>
        字段来自解析后的标准 JSON；同一字段写两条可实现区间（如 cpu_pct ≥ 90 且 ≤ 100）。值可手动输入，也可从字段字典选。
      </Text>
      {fields.map((f, idx) => (
        <div className="ll-cond-field" key={idx}>
          <AutoComplete
            value={f.key} onChange={(v) => updateField(idx, { key: v })}
            options={COMMON_FIELD_KEYS.map((k) => ({ value: k }))}
            style={{ width: 150 }}
            placeholder="字段名（可手输）"
            filterOption={(input, opt) => (opt?.value || '').toLowerCase().includes(input.toLowerCase())}
          />
          <Select value={f.op || 'eq'} onChange={(v) => updateField(idx, { op: v })}
            options={OP_OPTS} style={{ width: 120 }} />
          <Input value={f.value ?? ''} onChange={(e) => updateField(idx, { value: e.target.value })}
            placeholder="值（exists/not_exists 可留空）" style={{ flex: 1 }} />
          <Button type="text" danger icon={<DeleteOutlined />} onClick={() => removeField(idx)} />
        </div>
      ))}
    </Space>
  )
}

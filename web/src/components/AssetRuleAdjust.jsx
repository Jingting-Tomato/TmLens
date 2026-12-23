import React, { useEffect, useMemo, useState } from 'react'
import {
  Table, Tag, Button, Space, Select, Input, Modal, Form, Switch, Popconfirm,
  Typography, App as AntApp, Alert, Segmented, Empty, Tooltip
} from 'antd'
import { PlusOutlined, EditOutlined, DeleteOutlined, SettingOutlined, BranchesOutlined } from '@ant-design/icons'
import {
  api, LOG_LEVEL_LABEL, LOG_LEVEL_HEX, logToRisk, riskToLog, logLevelLabel, fieldLabel,
  CATEGORY_LABEL
} from '../api'
import HelpTip from './HelpTip'

const { Text } = Typography

const SCOPE_LABEL = { host: '整台资产', event: '某事件', parser: '某解析规则' }
const SCOPE_OPTS = [
  { value: 'host', label: '整台资产（该 IP 的全部日志）' },
  { value: 'event', label: '某事件（事件名）' },
  { value: 'parser', label: '某解析规则（规则 key）' }
]
const KIND_LABEL = { level: '日志等级', field_map: '字段映射', classify: '字段判定' }
const KIND_COLOR = { level: 'blue', field_map: 'purple', classify: 'green' }
const MATCH_OP_LABEL = { eq: '等于', contains: '包含', prefix: '开头是', regex: '正则', all: '不限字段' }

// 目标标准字段下拉：复用字段字典里的标准名 + 一组常见字段。
const TARGET_FIELDS = [
  'src_ip', 'dst_ip', 'client_ip', 'src_port', 'dst_port', 'user', 'host', 'proc',
  'session_id', 'status', 'action', 'reason', 'url', 'method', 'bytes', 'protocol'
].map((v) => ({ value: v, label: `${v} · ${fieldLabel(v)}` }))

// 判定用的字段候选：常见日志类型字段 + 标准字段。
const MATCH_FIELDS = [
  'log_type', 'event_type', 'category', 'type', 'level', 'severity',
  'src_ip', 'user', 'action', 'status', 'event_id'
].map((v) => ({ value: v, label: v }))

// 日志类型下拉：与全站 CATEGORY_LABEL 同源。
const CATEGORY_OPTS = Object.entries(CATEGORY_LABEL)
  .filter(([k]) => k !== 'unknown')
  .map(([v, label]) => ({ value: v, label }))

// 资产规则库调整：把「等级覆盖」「字段映射调整」「字段判定调整」三类
// 针对某资产/某日志的解析调整合到一张表里管理。三类底层来自不同接口，
// 这里只认统一的 assetAdjust 结构。
export default function AssetRuleAdjust({ isAdmin }) {
  const { message } = AntApp.useApp()
  const [list, setList] = useState([])
  const [loading, setLoading] = useState(false)
  const [kindFilter, setKindFilter] = useState('all')
  const [kw, setKw] = useState('')
  const [edit, setEdit] = useState(null)
  const [busy, setBusy] = useState(false)
  const [form] = Form.useForm()

  const load = () => {
    setLoading(true)
    api('/asset-rule-adjusts').then((d) => setList(d.items || []))
      .catch((e) => message.error(e.message)).finally(() => setLoading(false))
  }
  useEffect(() => { load() }, [])

  const rows = useMemo(() => {
    const k = kw.trim().toLowerCase()
    return list.filter((r) => {
      if (kindFilter !== 'all' && r.kind !== kindFilter) return false
      if (!k) return true
      return [r.host_ip, r.match_key, r.note, KIND_LABEL[r.kind],
        r.match_field, r.match_value, r.set_category, r.set_event]
        .filter(Boolean).join(' ').toLowerCase().includes(k)
    })
  }, [list, kindFilter, kw])

  // Form 里用数组承载字段映射，落库时再还原成「原始字段 → 标准字段」对象。
  const toForm = (kind, r) => {
    const base = { ...r, field_map: Object.entries(r.field_map || {}).map(([from, to]) => ({ from, to })) }
    if (kind === 'level') base.level = riskToLog(r.risk ?? 0)
    if (kind === 'classify') {
      base.set_risk = r.set_risk >= 0 ? riskToLog(r.set_risk) : -1
      base.match_op = r.match_op || 'eq'
      base.set_fields = Object.entries(r.set_fields || {}).map(([k, v]) => ({ k, v }))
      base.extract_pattern = r.extract_pattern || ''
      base.set_summary = r.set_summary || ''
    }
    return base
  }
  const openAdd = (kind) => {
    setEdit(toForm(kind, { kind, host_ip: '', scope: 'host', match_key: '', risk: logToRisk(1),
      field_map: {}, match_field: '', match_op: 'eq', match_value: '',
      set_category: '', set_event: '', set_risk: -1,
      extract_pattern: '', set_fields: [], set_summary: '', note: '', enabled: true }))
  }
  const openEdit = (r) => setEdit(toForm(r.kind, r))

  const save = async () => {
    const v = await form.validateFields()
    setBusy(true)
    try {
      const body = {
        kind: edit.kind, host_ip: (v.host_ip || '').trim(), scope: v.scope,
        match_key: v.scope === 'host' ? '' : (v.match_key || '').trim(),
        note: (v.note || '').trim(), enabled: v.enabled !== false
      }
      if (edit.kind === 'level') {
        body.risk = logToRisk(v.level)
      } else if (edit.kind === 'field_map') {
        const fm = {}
        ;(v.field_map || []).forEach((x) => {
          if (x && x.from && x.to) fm[x.from.trim()] = x.to.trim()
        })
        if (!Object.keys(fm).length) throw new Error('至少添加一条字段映射')
        body.field_map = fm
      } else if (edit.kind === 'classify') {
        body.match_field = (v.match_field || '').trim()
        body.match_op = v.match_op || 'eq'
        body.match_value = (v.match_value || '').trim()
        body.set_category = v.set_category || ''
        body.set_event = (v.set_event || '').trim()
        // 等级下拉是 Log-Level 0-7（-1=不改），转成后端 risk 口径。
        body.set_risk = v.set_risk === undefined || v.set_risk === null || v.set_risk < 0
          ? -1 : logToRisk(v.set_risk)
        // 字段抽取 / 字段赋值 / 摘要：不一起提交的话，PUT 会把这些覆盖成空值。
        body.extract_pattern = (v.extract_pattern || '').trim()
        const sf = {}
        ;(v.set_fields || []).forEach((x) => {
          const k = String(x?.k || '').trim()
          if (k) sf[k] = String(x?.v ?? '').trim()
        })
        body.set_fields = sf
        body.set_summary = (v.set_summary || '').trim()
      }
      const method = edit.id ? 'PUT' : 'POST'
      const path = edit.id ? `/asset-rule-adjusts/${edit.id}` : '/asset-rule-adjusts'
      await api(path, { method, body })
      message.success(edit.id ? '已更新，即时生效' : '已新增，即时生效')
      setEdit(null)
      await load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const remove = async (r) => {
    try {
      await api(`/asset-rule-adjusts/${r.kind}/${r.id}`, { method: 'DELETE' })
      message.success('已删除，即时恢复')
      await load()
    } catch (e) { message.error(e.message) }
  }

  const toggle = async (r) => {
    try {
      await api(`/asset-rule-adjusts/${r.id}`, {
        method: 'PUT',
        body: {
          ...r, enabled: !r.enabled
        }
      })
      await load()
    } catch (e) { message.error(e.message) }
  }

  const columns = [
    { title: '资产 IP', dataIndex: 'host_ip', width: 124,
      render: (v) => v ? <span className="ll-mono">{v}</span> : <Tag>全部资产</Tag> },
    { title: '调整类型', dataIndex: 'kind', width: 100,
      render: (v) => <Tag color={KIND_COLOR[v]}>{KIND_LABEL[v] || v}</Tag> },
    { title: '作用域', dataIndex: 'scope', width: 110,
      render: (v) => <Text type="secondary" style={{ fontSize: 12 }}>{SCOPE_LABEL[v] || v}</Text> },
    { title: '匹配', dataIndex: 'match_key', ellipsis: true,
      render: (v, r) => r.scope === 'host'
        ? <Text type="secondary">整台资产</Text>
        : <span className="ll-mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '调整内容', width: 300,
      render: (_, r) => {
        if (r.kind === 'level') return (
          <Tag color={LOG_LEVEL_HEX[riskToLog(r.risk)]} style={{ margin: 0 }}>
            Log-Level {riskToLog(r.risk)} {logLevelLabel(riskToLog(r.risk))}
          </Tag>
        )
        if (r.kind === 'field_map') return (
          <Space size={4} wrap>
            {Object.entries(r.field_map || {}).map(([k, v]) => (
              <span key={k} style={{ fontSize: 12 }}>
                <span className="ll-mono">{k}</span>
                <Text type="secondary"> → </Text>
                <span className="ll-mono" style={{ color: '#7c3aed' }}>{v}</span>
              </span>
            ))}
          </Space>
        )
        // classify：字段取值 → 判定结果；op=all 表示作用范围内全部日志
        const out = []
        out.push(<span key="cond" style={{ fontSize: 12 }}>
          {r.match_op === 'all' ? (
            <Text type="secondary">范围内全部日志</Text>
          ) : (
            <>
              <span className="ll-mono">{r.match_field}</span>
              <Text type="secondary"> {MATCH_OP_LABEL[r.match_op] || r.match_op} </Text>
              <span className="ll-mono" style={{ color: '#059669' }}>{r.match_value}</span>
            </>
          )}
        </span>)
        const sets = []
        if (r.set_category) sets.push(`类型 ${CATEGORY_LABEL[r.set_category] || r.set_category}`)
        if (r.set_event) sets.push(`归类 ${r.set_event}`)
        if (r.set_risk >= 0) sets.push(`Log-Level ${riskToLog(r.set_risk)} ${logLevelLabel(riskToLog(r.set_risk))}`)
        const sfCount = Object.keys(r.set_fields || {}).length
        if (sfCount) sets.push(`字段 ${sfCount}`)
        if (r.extract_pattern) sets.push('正则抽字段')
        if (r.set_summary) sets.push('改摘要')
        return (
          <Space direction="vertical" size={0}>
            <span>{out}</span>
            {sets.length > 0 && <Text type="secondary" style={{ fontSize: 11.5 }}>→ {sets.join(' · ')}</Text>}
          </Space>
        )
      } },
    { title: '备注', dataIndex: 'note', ellipsis: true, width: 140,
      render: (v) => v || <Text type="secondary">—</Text> },
    { title: '启用', dataIndex: 'enabled', width: 60, align: 'center',
      render: (v, r) => <Switch size="small" checked={!!v} disabled={!isAdmin} onChange={() => toggle(r)} /> },
    { title: '操作', width: 96, align: 'center',
      render: (_, r) => (
        <Space size={2}>
          <Tooltip title="编辑">
            <Button type="text" size="small" icon={<EditOutlined />} disabled={!isAdmin} onClick={() => openEdit(r)} />
          </Tooltip>
          <Popconfirm title="删除这条调整？删除后即时恢复原解析。" onConfirm={() => remove(r)}>
            <Button type="text" size="small" danger icon={<DeleteOutlined />} disabled={!isAdmin} />
          </Popconfirm>
        </Space>
      ) }
  ]

  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <div className="ll-inline-tip">
        针对某台资产或某类日志的解析调整
        <HelpTip title="资产解析调整说明">
          <div style={{ lineHeight: 1.9 }}>
            <b>字段判定</b>按原始日志字段的取值决定「这是什么日志」（类型/归类/等级），
            同时能从原文补字段、强制写字段、重写摘要；字段值优先于规则库兜底。
            等级调整可改日志等级，字段映射调整可把字段改成标准字段名。改动在查询时生效：该资产这类日志的历史与后续记录一起变，删掉即恢复，不用回填库里的原始日志。
            优先级：解析规则 &gt; 事件 &gt; 整台资产。日志详情里点「调整等级」新增的规则也会出现在这里。
          </div>
        </HelpTip>
      </div>
      <div>
        <Space wrap>
          <Segmented value={kindFilter} onChange={setKindFilter}
            options={[
              { value: 'all', label: `全部 ${list.length}` },
              { value: 'classify', label: `字段判定 ${list.filter((x) => x.kind === 'classify').length}` },
              { value: 'level', label: `日志等级 ${list.filter((x) => x.kind === 'level').length}` },
              { value: 'field_map', label: `字段映射 ${list.filter((x) => x.kind === 'field_map').length}` }
            ]} />
          <Input.Search allowClear placeholder="搜资产 IP / 匹配键 / 备注" style={{ width: 260 }}
            value={kw} onChange={(e) => setKw(e.target.value)} />
          <Button type="primary" icon={<BranchesOutlined />} disabled={!isAdmin}
            onClick={() => openAdd('classify')}>新增字段判定</Button>
          <Button icon={<PlusOutlined />} disabled={!isAdmin}
            onClick={() => openAdd('level')}>新增等级调整</Button>
          <Button icon={<SettingOutlined />} disabled={!isAdmin}
            onClick={() => openAdd('field_map')}>新增字段映射</Button>
        </Space>
      </div>
      <Table rowKey={(r) => `${r.kind}:${r.id}`} size="small" columns={columns}
        dataSource={rows} loading={loading}
        pagination={{ pageSize: 15, size: 'small', showSizeChanger: true, showTotal: (n) => `共 ${n} 条` }}
        locale={{ emptyText: <Empty description="还没有针对资产的解析调整" image={Empty.PRESENTED_IMAGE_SIMPLE} /> }} />

      {edit && (
        <Modal open title={`${edit.id ? '编辑' : '新增'}${KIND_LABEL[edit.kind]} · 资产规则库调整`}
          width={620} onCancel={() => setEdit(null)} confirmLoading={busy} destroyOnClose
          onOk={save}>
          <Alert type="info" showIcon style={{ marginBottom: 14 }}
            message={edit.kind === 'level'
              ? '按资产 IP + 事件/规则覆盖日志等级，界面用 Log-Level 0-7 编辑。'
              : edit.kind === 'field_map'
                ? '按资产 IP + 事件/规则把解析出的字段改成标准字段名，例如 srcip → src_ip。'
                : '按原始字段的取值决定「这是什么日志」：字段值优先于规则库与关键词兜底。'}
            description={<span style={{ fontSize: 12 }}>资产 IP 留空表示对所有资产生效；作用域越窄优先级越高。</span>} />
          <Form form={form} layout="vertical" className="ll-form"
            initialValues={edit}>
            <Form.Item name="scope" label="作用域" rules={[{ required: true }]}>
              <Select options={SCOPE_OPTS} />
            </Form.Item>
            <Form.Item name="host_ip" label="资产 IP"
              tooltip="留空表示对所有资产生效；填写则只对该 IP 的日志生效">
              <Input className="ll-mono" placeholder="留空 = 所有资产，例如 10.0.0.28" maxLength={64} />
            </Form.Item>
            <Form.Item noStyle shouldUpdate={(a, b) => a.scope !== b.scope}>
              {({ getFieldValue }) => getFieldValue('scope') !== 'host' && (
                <Form.Item name="match_key" label={getFieldValue('scope') === 'parser' ? '规则 key' : '事件名'}
                  rules={[{ required: true, message: '请填写事件名或规则 key' }]}>
                  <Input className="ll-mono" placeholder={getFieldValue('scope') === 'parser'
                    ? '如 builtin:ssh.login_failed' : '如 ssh.login_failed'} />
                </Form.Item>
              )}
            </Form.Item>
            {edit.kind === 'level' ? (
              <Form.Item name="level" label="调整为日志等级" rules={[{ required: true }]}>
                <Select options={LOG_LEVEL_LABEL.map((name, n) => ({ value: n, label: `Log-Level ${n} ${name}` }))} />
              </Form.Item>
            ) : edit.kind === 'classify' ? (
              <>
                <Form.Item label="匹配条件（字段取值）" required>
                  <Space.Compact style={{ width: '100%' }}>
                    <Form.Item name="match_field" noStyle
                      rules={[{ validator: (_, v) => (form.getFieldValue('match_op') === 'all' || v)
                        ? Promise.resolve() : Promise.reject(new Error('选择字段')) }]}>
                      <Select showSearch allowClear options={MATCH_FIELDS}
                        placeholder="原始字段名" style={{ width: 190 }}
                        filterOption={(v, o) => `${o?.value}`.toLowerCase().includes(v.toLowerCase())} />
                    </Form.Item>
                    <Form.Item name="match_op" noStyle>
                      <Select options={Object.entries(MATCH_OP_LABEL).map(([value, label]) => ({ value, label }))}
                        style={{ width: 118 }} />
                    </Form.Item>
                    <Form.Item name="match_value" noStyle
                      rules={[{ validator: (_, v) => (form.getFieldValue('match_op') === 'all' || v)
                        ? Promise.resolve() : Promise.reject(new Error('填写匹配值')) }]}>
                      <Input className="ll-mono" placeholder="匹配值，如 security" style={{ flex: 1 }} />
                    </Form.Item>
                  </Space.Compact>
                </Form.Item>
                <Form.Item name="set_category" label="判定为日志类型"
                  tooltip="留空表示不改；按原始字段值决定这条日志属于哪个技术域">
                  <Select allowClear options={CATEGORY_OPTS} placeholder="不改（留空）" />
                </Form.Item>
                <Form.Item name="set_event" label="判定为事件归类"
                  tooltip="留空表示不改；例如 ssh.brute_force、firewall.deny">
                  <Input className="ll-mono" placeholder="不改（留空）" />
                </Form.Item>
                <Form.Item name="set_risk" label="判定为日志等级"
                  tooltip="-1 表示不改等级；原文或显式等级覆盖优先于这里">
                  <Select options={[
                    { value: -1, label: '不改等级' },
                    ...LOG_LEVEL_LABEL.map((name, n) => ({ value: n, label: `Log-Level ${n} ${name}` }))
                  ]} />
                </Form.Item>
                <Form.Item name="extract_pattern" label="从原文补字段（抽取正则）"
                  tooltip="命名捕获组即字段名；只补日志本来没识别出来的空字段">
                  <Input className="ll-mono" maxLength={400} allowClear
                    placeholder="如 接口 (?<iface>\S+) 状态 (?<link_state>up|down)" />
                </Form.Item>
                <Form.Item label="字段赋值" tooltip="强制写入；值留空表示删掉该字段">
                  <Form.List name="set_fields">
                    {(fs, { add, remove: rm }) => (
                      <>
                        {fs.map((f) => (
                          <div key={f.key} className="ll-cp-fieldrow">
                            <Form.Item name={[f.name, 'k']} noStyle rules={[{ required: true, message: '字段名' }]}>
                              <Input className="ll-mono" placeholder="字段名，如 src_ip" style={{ width: 200 }} />
                            </Form.Item>
                            <Form.Item name={[f.name, 'v']} noStyle>
                              <Input className="ll-mono" placeholder="值；留空 = 删掉该字段" style={{ flex: 1 }} />
                            </Form.Item>
                            <Button type="text" danger icon={<DeleteOutlined />} onClick={() => rm(f.name)} />
                          </div>
                        ))}
                        <Button type="dashed" block icon={<PlusOutlined />} onClick={() => add({ k: '', v: '' })}
                          style={{ marginTop: fs.length ? 8 : 0 }}>
                          加一个字段
                        </Button>
                      </>
                    )}
                  </Form.List>
                </Form.Item>
                <Form.Item name="set_summary" label="重写摘要"
                  tooltip="用 {字段名} 取字段值；取不到值留空并自动并掉多余分隔符">
                  <Input className="ll-mono" maxLength={300} allowClear
                    placeholder="如 接口 {iface} 变为 {link_state}，源地址 {src_ip}" />
                </Form.Item>
              </>
            ) : (
              <Form.Item label="字段映射（原始字段 → 标准字段）" required>
                <Form.List name="field_map">
                  {(fs, { add, remove: rm }) => (
                    <>
                      {fs.map((f) => (
                        <Space key={f.key} style={{ display: 'flex', marginBottom: 6 }} align="baseline">
                          <Form.Item {...f} name={[f.name, 'from']} rules={[{ required: true, message: '原始字段' }]} style={{ marginBottom: 0 }}>
                            <Input className="ll-mono" placeholder="原始字段，如 srcip" style={{ width: 200 }} />
                          </Form.Item>
                          <Text type="secondary">→</Text>
                          <Form.Item {...f} name={[f.name, 'to']} rules={[{ required: true, message: '标准字段' }]} style={{ marginBottom: 0 }}>
                            <Select showSearch allowClear options={TARGET_FIELDS}
                              filterOption={(v, o) => `${o?.value} ${o?.label}`.toLowerCase().includes(v.toLowerCase())}
                              placeholder="标准字段" style={{ width: 220 }}
                              optionFilterProp="label" />
                          </Form.Item>
                          <Button type="text" danger icon={<DeleteOutlined />} onClick={() => rm(f.name)} />
                        </Space>
                      ))}
                      <Button type="dashed" block icon={<PlusOutlined />} onClick={() => add({ from: '', to: '' })}>
                        添加一条映射
                      </Button>
                    </>
                  )}
                </Form.List>
              </Form.Item>
            )}
            <Form.Item name="note" label="备注">
              <Input placeholder="可选，说明为什么调整" maxLength={200} />
            </Form.Item>
            <Form.Item name="enabled" label="启用" valuePropName="checked">
              <Switch />
            </Form.Item>
          </Form>
        </Modal>
      )}
    </Space>
  )
}

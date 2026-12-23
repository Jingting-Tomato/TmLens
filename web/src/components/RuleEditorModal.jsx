import React, { useEffect } from 'react'
import {
  Modal, Form, Input, InputNumber, Select, Switch, Button, Space, Typography, Tooltip
} from 'antd'
import { PlusOutlined } from '@ant-design/icons'
import LogConditionEditor from './LogConditionEditor'
import {
  CATEGORY_LABEL, LOG_LEVEL_LABEL, severityLabel, eventLabel
} from '../api'

const { Text, Paragraph } = Typography
const { TextArea } = Input

const EVENT_KINDS = {
  log: '日志', host_online: '主机上线', host_offline: '主机离线',
  asset_found: '资产发现', agent_task: 'Agent 任务'
}
// 告警订阅以安全告警为主：不再提供 CPU / 内存 / 磁盘这类性能指标订阅。
// 历史 metric 规则仍可编辑（见下方 kinds 兼容），但新建入口里没有这一项。
const ALERT_KINDS = {
  log: '安全日志规则', offline: '离线检测', new_port: '新增端口'
}
const SEV_OPTS = ['emergency', 'alert', 'critical', 'error', 'warning', 'notice', 'info', 'debug']
  .map((v) => ({ value: v, label: severityLabel(v) }))
const CAT_OPTS = ['security', 'system', 'app', 'network', 'database', 'metric', 'audit', 'unknown']
  .map((v) => ({ value: v, label: CATEGORY_LABEL[v] || v }))

// 资源百分比字段：指标日志（metriclog）会把这些值写进 fields，可直接做百分比条件。
const RESOURCE_KEYS = [
  { key: 'cpu_pct', label: 'CPU 使用率' },
  { key: 'cpu_max_pct', label: 'CPU 峰值' },
  { key: 'mem_pct', label: '内存使用率' },
  { key: 'mem_max_pct', label: '内存峰值' },
  { key: 'disk_pct', label: '磁盘使用率' },
  { key: 'disk_max_pct', label: '磁盘峰值' },
  { key: 'swap_pct', label: 'Swap 使用率' },
  { key: 'load1', label: '负载 load1' }
]
const PCT_OPS = [
  { value: 'gte', label: '≥ 大于等于' }, { value: 'gt', label: '> 大于' },
  { value: 'lte', label: '≤ 小于等于' }, { value: 'lt', label: '< 小于' }
]
const METRICS = [
  { value: 'cpu_pct', label: 'CPU 使用率 (%)' }, { value: 'mem_pct', label: '内存使用率 (%)' },
  { value: 'disk_pct', label: '磁盘使用率 (%)' }, { value: 'swap_pct', label: 'Swap 使用率 (%)' },
  { value: 'load1', label: '负载 load1' }, { value: 'net_rx_bps', label: '入口流量 (B/s)' },
  { value: 'net_tx_bps', label: '出口流量 (B/s)' }
]
const GROUP_OPTS = [
  { value: '', label: '默认（源 IP）' }, { value: 'src_ip', label: '源 IP' },
  { value: 'host_ip', label: '资产 IP' }, { value: 'hostname', label: '资产名' },
  { value: 'user', label: '用户' }, { value: 'dst_ip', label: '目的 IP' }
]

function clean(o) {
  const out = {}
  Object.keys(o || {}).forEach((k) => {
    const v = o[k]
    if (v === undefined || v === null) return
    if (typeof v === 'string' && v.trim() === '') return
    if (Array.isArray(v) && v.length === 0) return
    out[k] = v
  })
  return out
}

function toList(v) {
  if (Array.isArray(v)) return v.filter(Boolean)
  if (typeof v === 'string') return v.split(/[\n,，]/).map((x) => x.trim()).filter(Boolean)
  return []
}

// 从已有 fields 中拆出「资源百分比」条件，剩下的交给通用字段编辑器。
function splitResource(c) {
  const fields = Array.isArray(c.fields) ? c.fields : []
  const resource = {}
  const rest = []
  fields.forEach((f) => {
    const hit = RESOURCE_KEYS.find((r) => r.key === f.key)
    if (hit && f.value !== undefined && f.value !== '') {
      resource[f.key] = { op: f.op || 'gte', value: f.value }
    } else {
      rest.push(f)
    }
  })
  return { resource, rest }
}

/**
 * 事件订阅与告警规则共用的「详细规则」弹窗。
 * mode='event' 产出 event_subscriptions 的 body；mode='alert' 产出 alert_rules 的 body。
 */
export default function RuleEditorModal({ open, mode = 'event', initial, onClose, onOk, busy, disabled }) {
  const [form] = Form.useForm()
  const isAlert = mode === 'alert'
  const kind = Form.useWatch('kind', form) || initial?.kind || 'log'
  // 历史指标规则留一个兼容入口，避免打开旧规则时「触发类型」空白无法保存。
  const kinds = isAlert
    ? (initial?.kind === 'metric' ? { ...ALERT_KINDS, metric: '旧指标规则（仅兼容）' } : ALERT_KINDS)
    : EVENT_KINDS

  useEffect(() => {
    if (!open || !initial) return
    const c = isAlert ? (initial.target || {}) : (initial.conditions || {})
    const { resource, rest } = splitResource(c)
    form.setFieldsValue({
      name: initial.name || '',
      kind: initial.kind || 'log',
      enabled: initial.enabled !== false,
      level: (isAlert ? initial.alert_level : initial.event_level) ?? -1,
      severity: initial.severity || (isAlert ? 'warning' : 'info'),
      cond: clean({
        event: toList(c.event), keyword: toList(c.keyword),
        host_ip: c.host_ip || '', hostname: c.hostname || '', src_ip: c.src_ip || '',
        risk_min: c.risk_min, risk_max: c.risk_max, fields: rest
      }),
      condCategory: toList(c.category),
      condSeverity: toList(c.severity),
      source: c.source || '',
      ipPrefix: c.ip_prefix || '', taskType: c.task_type || '',
      hostCond: c.hostname || '',
      extract: Array.isArray(c.extract) ? c.extract : [],
      advice: c.advice || '',
      resource,
      merge_window_s: c.merge_window_s ?? 1800,
      group_by: c.group_by || '',
      window_s: initial.window_s ?? 300,
      threshold: initial.threshold ?? 1,
      cooldown_s: initial.cooldown_s ?? 300,
      notify: isAlert ? true : !!initial.notify,
      metric: c.metric || 'cpu_pct',
      metric_op: c.op || 'gte',
      metric_value: c.value ?? 80,
      app: c.app || '',
      pattern: c.pattern || ''
    })
  }, [open, initial, isAlert, form])

  const submit = async () => {
    const v = await form.validateFields()
    const fields = [...(v.cond?.fields || [])]
    Object.keys(v.resource || {}).forEach((key) => {
      const r = v.resource[key]
      if (r && r.op && r.value !== undefined && r.value !== '') {
        fields.push({ key, op: r.op, value: String(r.value) })
      }
    })
    const matched = clean({
      event: v.cond?.event, category: v.condCategory, keyword: v.cond?.keyword,
      severity: v.condSeverity,
      host_ip: v.cond?.host_ip,
      hostname: v.kind === 'host_online' || v.kind === 'host_offline' ? v.hostCond : v.cond?.hostname,
      src_ip: v.cond?.src_ip,
      risk_min: v.cond?.risk_min, risk_max: v.cond?.risk_max,
      fields, extract: v.extract, advice: v.advice,
      merge_window_s: Number(v.merge_window_s || 0), group_by: v.group_by,
      source: v.source, ip_prefix: v.ipPrefix, task_type: v.taskType
    })
    let body
    if (isAlert) {
      if (v.kind === 'metric') {
        matched.metric = v.metric
        matched.op = v.metric_op
        matched.value = Number(v.metric_value)
      }
      if (v.kind === 'log') {
        matched.app = v.app
        matched.pattern = v.pattern
      }
      body = {
        name: v.name, kind: v.kind, enabled: v.enabled !== false,
        severity: v.severity || 'warning', alert_level: Number(v.level ?? -1),
        window_s: Number(v.window_s || 300), threshold: Number(v.threshold || 1),
        cooldown_s: Number(v.cooldown_s || 300), target: matched, notify: {}
      }
    } else {
      body = {
        name: v.name, kind: v.kind, enabled: v.enabled !== false,
        severity: v.severity || 'info', event_level: Number(v.level ?? -1),
        conditions: matched, cooldown_s: Number(v.cooldown_s || 300),
        notify: !!v.notify
      }
    }
    onOk(body)
  }

  return (
    <Modal
      title={initial?.id ? `编辑${isAlert ? '安全规则' : '事件订阅'} · ${initial.name}` : `新建${isAlert ? '安全规则' : '事件订阅'}`}
      open={open} onCancel={onClose} destroyOnClose
      width={900}
      styles={{ body: { maxHeight: '72vh', overflowY: 'auto', paddingTop: 12 } }}
      footer={
        <Space style={{ float: 'right' }}>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={busy} disabled={disabled} onClick={submit}>保存</Button>
        </Space>
      }
    >
      <Form form={form} layout="vertical" requiredMark="optional" initialValues={{
        kind: 'log', enabled: true, level: -1, severity: isAlert ? 'warning' : 'info',
        cooldown_s: 300, window_s: 300, threshold: 1, merge_window_s: 1800
      }}>
        <div className="ll-form-sect">基本信息</div>
        <Space size={12} align="start" wrap style={{ width: '100%' }}>
          <Form.Item name="name" label="规则名称" rules={[{ required: true, message: '给规则起个名字' }]} style={{ width: 320 }}>
            <Input placeholder={isAlert ? '如：SSH 暴力破解攻击' : '如：核心服务进程异常退出'} maxLength={80} />
          </Form.Item>
          <Form.Item name="kind" label="触发类型" style={{ width: 150 }}>
            <Select options={Object.entries(kinds).map(([value, label]) => ({ value, label }))} />
          </Form.Item>
          <Form.Item name="level" label={isAlert ? 'Alert-level（告警级别）' : 'Event-Level（事件级别）'} style={{ width: 190 }}>
            <Select options={[{ value: -1, label: '自动（沿用设备级别）' },
              ...LOG_LEVEL_LABEL.map((n, i) => ({ value: i, label: `L${i} ${n}` }))]} />
          </Form.Item>
          <Form.Item name="severity" label="设备原始级别" style={{ width: 140 }}>
            <Select options={SEV_OPTS} />
          </Form.Item>
          <Form.Item name="enabled" label="启用" valuePropName="checked" style={{ width: 80 }}>
            <Switch />
          </Form.Item>
        </Space>
        <Paragraph type="secondary" style={{ fontSize: 12, marginTop: -4 }}>
          {isAlert
            ? '告警面向安全日志：接入安全设备/系统日志后，用下面的条件识别出真正需要处置的告警。'
            : '事件面向系统与应用故障：发生服务异常、主机故障、性能越界等值得留痕的事情时记一条事件。'}
        </Paragraph>

        {kind === 'log' && (
          <>
            <div className="ll-form-sect">日志匹配条件（留空表示不限）</div>
            <Form.Item name="cond" noStyle><LogConditionEditor /></Form.Item>
            <div style={{ display: 'flex', gap: 12, marginTop: 10, flexWrap: 'wrap' }}>
              <Form.Item name="condCategory" label="日志分类" style={{ flex: 1, minWidth: 200 }}>
                <Select mode="multiple" allowClear options={CAT_OPTS} placeholder="全部" />
              </Form.Item>
              <Form.Item name="condSeverity" label="设备级别（多选）" style={{ flex: 1, minWidth: 200 }}>
                <Select mode="multiple" allowClear options={SEV_OPTS} placeholder="全部" />
              </Form.Item>
              <Form.Item name="source" label="日志来源" style={{ flex: 1, minWidth: 200 }}
                extra="如 auth.log，模糊匹配；留空不限">
                <Input placeholder="留空不限" />
              </Form.Item>
            </div>

            <div className="ll-form-sect">正则识别字段（从原文抽取字段再匹配）</div>
            <Text type="secondary" style={{ fontSize: 11.5 }}>
              用 Go 正则的命名捕获组 <code>(?P&lt;字段名&gt;...)</code> 从日志正文抽取变量，抽取结果会并入字段表，可被上面的字段条件继续使用。
            </Text>
            <Form.List name="extract">
              {(fields, { add, remove }) => (
                <>
                  {fields.map((f) => (
                    <Space key={f.key} align="start" style={{ width: '100%', marginTop: 6 }} wrap>
                      <Form.Item {...f} name={[f.name, 'pattern']} style={{ flex: 1, minWidth: 420, marginBottom: 0 }}>
                        <Input placeholder={'例：Failed password for (?P<user>\\S+) from (?P<src_ip>\\S+)'} />
                      </Form.Item>
                      <Form.Item {...f} name={[f.name, 'source']} style={{ width: 120, marginBottom: 0 }}>
                        <Select options={[
                          { value: 'message', label: '消息' }, { value: 'raw', label: '原文' },
                          { value: 'summary', label: '摘要' }, { value: 'all', label: '全部' }
                        ]} />
                      </Form.Item>
                      <Button type="text" danger onClick={() => remove(f.name)}>删除</Button>
                    </Space>
                  ))}
                  <Button type="dashed" icon={<PlusOutlined />} onClick={() => add({ source: 'message' })} style={{ marginTop: 8 }}>
                    添加正则
                  </Button>
                </>
              )}
            </Form.List>

            {/* 告警订阅以安全告警为主，CPU / 内存 / 磁盘这类使用率条件不再提供；
                事件订阅保留资源条件，用于系统性能越界留痕。 */}
            {!isAlert && (
              <>
                <div className="ll-form-sect">资源 / 百分比条件（CPU · 内存 · 磁盘）</div>
                <Text type="secondary" style={{ fontSize: 11.5 }}>
                  指标日志会把使用率写进同名字段；这里设置的条件会并入上面的字段条件，可直接按百分比判断。
                </Text>
                <div className="ll-resource-grid">
                  {RESOURCE_KEYS.map((r) => (
                    <div className="ll-resource-row" key={r.key}>
                      <span className="ll-resource-lab">{r.label}</span>
                      <Form.Item name={['resource', r.key, 'op']} noStyle><Select options={PCT_OPS} style={{ width: 128 }} /></Form.Item>
                      <Form.Item name={['resource', r.key, 'value']} noStyle>
                        <InputNumber min={0} max={100000} placeholder="数值" style={{ width: 90 }} />
                      </Form.Item>
                      <span className="ll-resource-unit">{r.key.includes('load') || r.key.includes('bps') ? '' : '%'}</span>
                    </div>
                  ))}
                </div>
              </>
            )}

            {isAlert && (
              <>
                <div className="ll-form-sect">专有匹配项</div>
                <Form.Item name="app" label="应用 / 进程名" extra="精确匹配日志里的 app 字段，留空不限">
                  <Input placeholder="留空不限" />
                </Form.Item>
                <Form.Item name="pattern" label="整行正则（高级）" extra="直接对消息正文做正则匹配，留空不限">
                  <Input placeholder="留空不限" />
                </Form.Item>
              </>
            )}
          </>
        )}

        {isAlert && kind === 'metric' && (
          <>
            <div className="ll-form-sect">指标阈值条件</div>
            <Text type="secondary" style={{ fontSize: 11.5 }}>持续满足条件达到下面的时间窗才会触发告警。</Text>
            <Space size={12} wrap>
              <Form.Item name="metric" label="指标" style={{ width: 200 }}>
                <Select options={METRICS} />
              </Form.Item>
              <Form.Item name="metric_op" label="比较" style={{ width: 150 }}>
                <Select options={[{ value: 'gt', label: '>' }, { value: 'gte', label: '≥' },
                  { value: 'lt', label: '<' }, { value: 'lte', label: '≤' }]} />
              </Form.Item>
              <Form.Item name="metric_value" label="阈值" style={{ width: 140 }}>
                <InputNumber style={{ width: '100%' }} />
              </Form.Item>
            </Space>
          </>
        )}

        {(kind === 'host_online' || kind === 'host_offline') && !isAlert && (
          <>
            <div className="ll-form-sect">主机条件</div>
            <Form.Item name="hostCond" label="指定主机名" extra="留空则匹配所有主机的状态变化">
              <Input placeholder="精确匹配，留空表示全部" />
            </Form.Item>
          </>
        )}
        {kind === 'asset_found' && !isAlert && (
          <>
            <div className="ll-form-sect">资产条件</div>
            <Form.Item name="ipPrefix" label="IP 前缀" extra="例如 10.0.0. 表示只关心这个网段的新资产">
              <Input placeholder="10.0.0." />
            </Form.Item>
          </>
        )}
        {kind === 'agent_task' && !isAlert && (
          <>
            <div className="ll-form-sect">任务条件</div>
            <Form.Item name="taskType" label="任务类型" extra="留空则匹配所有 Agent 任务结果">
              <Select allowClear placeholder="全部任务" options={[
                { value: 'config', label: '配置更新' }, { value: 'restart', label: '重启' },
                { value: 'upgrade', label: '升级' }, { value: 'uninstall', label: '卸载' }
              ]} />
            </Form.Item>
          </>
        )}

        <div className="ll-form-sect">触发与时间设置</div>
        <Space size={12} wrap style={{ width: '100%' }}>
          {isAlert && kind === 'log' && (
            <Form.Item name="window_s" label="统计窗口（秒）" extra="窗口内命中次数达到阈值即触发">
              <InputNumber min={1} style={{ width: 150 }} />
            </Form.Item>
          )}
          {isAlert && (
            <Form.Item name="threshold" label="阈值 / 次数" style={{ width: 140 }}>
              <InputNumber min={1} style={{ width: '100%' }} />
            </Form.Item>
          )}
          <Form.Item name="cooldown_s" label="冷却（秒）" extra="避免同一条件重复通知">
            <InputNumber min={0} max={86400} style={{ width: 150 }} />
          </Form.Item>
          <Form.Item name="merge_window_s" label="合并窗口（秒）" extra="同一 IP 的相同事件在此时间内合并为一条">
            <InputNumber min={0} max={604800} style={{ width: 165 }} />
          </Form.Item>
          <Form.Item name="group_by" label="合并维度" style={{ width: 150 }}>
            <Select options={GROUP_OPTS} />
          </Form.Item>
        </Space>

        <div className="ll-form-sect">补充处置建议</div>
        <Form.Item name="advice" extra="会原样显示在详情的「处置建议」里，可写步骤、命令或负责人；留空则使用系统自动建议">
          <TextArea rows={4} placeholder={'例：\n1. 登录目标主机核查登录日志\n2. 确认是否为运维操作，必要时封禁来源 IP'} />
        </Form.Item>

        {!isAlert && (
          <Form.Item name="notify" label="命中时推送通知" valuePropName="checked"
            extra="通过平台管理里的 Webhook 推送；策略外送请在本页「通知外送」里选择协议与服务器，模板按协议在「平台管理 → 外发配置」中维护">
            <Switch />
          </Form.Item>
        )}
      </Form>
    </Modal>
  )
}

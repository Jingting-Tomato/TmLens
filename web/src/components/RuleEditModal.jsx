import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  Modal, Form, Input, Select, Switch, Tag, Button, Space, Row, Col,
  InputNumber, AutoComplete, Typography, App as AntApp
} from 'antd'
import { PlusOutlined, DeleteOutlined, ExperimentOutlined } from '@ant-design/icons'
import { api, FIELD_LABELS, CATEGORY_LABEL, LOG_LEVEL_LABEL, logToRisk, riskToLog } from '../api'
import { DualLevelHelp, logFallbackHint } from './LevelHelp'

const { Text, Paragraph } = Typography
const { TextArea } = Input

// 日志类型：规则命中后写进日志的 category，决定日志详情/列表里看到的「日志类型」。
// 选项与 CATEGORY_LABEL 保持一致：这里的每一项都是日志的一个技术来源类型。
const CATEGORY_OPTS = [
  { value: 'security', label: '安全日志' },
  { value: 'system', label: '系统日志' },
  { value: 'metric', label: '性能监控' },
  { value: 'app', label: '应用日志' },
  { value: 'database', label: '数据库日志' },
  { value: 'network', label: '网络设备日志' },
  { value: 'audit', label: '审计日志' }
]

// 用途标签，可多选、可叠加。没有「告警」——告警由告警规则按窗口和阈值判定，
// 不是规则能预先声明的东西。
const TAG_OPTS = [
  { value: 'audit', label: '审计留痕', desc: '谁在何时做了什么，需要可追溯' },
  { value: 'security', label: '安全关注', desc: '认证失败、策略拒绝、攻击检测' }
]

// 标准字段名候选：和日志详情/字段字典共用同一份中文名，可搜索也可手输新字段。
const STD_FIELD_OPTS = Object.entries(FIELD_LABELS)
  .map(([value, label]) => ({ value, label: `${value} · ${label}` }))
  .sort((a, b) => a.value.localeCompare(b.value))

// 规则编辑弹窗。规则库页面用它新建/编辑任意规则；
// 日志详情里「解析失败」那一条也用它 —— 那时 rule 只带 sample（这条日志的原文），
// 打开就是「给这条日志建规则」：样例已填好，AI 生成 + 试算都能直接跑。

// 试算：不发请求、不写库，直接用当前表单里的正则 + 字段映射 + 摘要模板跑一遍。
// 需求很朴素——「这条正则认什么、抓成哪些字段、摘要长什么样」必须在保存前看见，
// 而且改一个字符就能重算，不用来回保存试错。
function ParsePreview({ sample, form }) {
  const [raw, setRaw] = useState(sample || '')
  useEffect(() => { setRaw(sample || '') }, [sample])
  const pattern = Form.useWatch('pattern', form)
  const fieldMap = Form.useWatch('field_map', form)
  const summary = Form.useWatch('summary_override', form)

  const res = useMemo(() => {
    const text = (raw || '').trim()
    if (!text || !pattern) return null
    let re
    try {
      // Go 的 (?P<name>...) 与 JS 的 (?<name>...) 只差一个 P
      re = new RegExp(String(pattern).replace(/\(\?P</g, '(?<'))
    } catch (e) { return { err: e.message } }
    const m = re.exec(text)
    if (!m) return { hit: false }
    const map = Object.fromEntries(
      (fieldMap || []).filter((x) => x?.raw).map((x) => [String(x.raw).trim(), String(x.target || x.raw).trim()])
    )
    const fields = {}
    Object.entries(m.groups || {}).forEach(([k, v]) => {
      if (v !== undefined && v !== '') fields[map[k] || k] = v
    })
    const tpl = String(summary || '').trim()
    const text2 = tpl
      ? tpl.split('，').map((seg) => {
        let miss = false
        const out = seg.replace(/\{([A-Za-z_][A-Za-z0-9_]*)\}/g, (_, k) => {
          const v = fields[k]
          if (v === undefined) { miss = true; return '' }
          return v
        })
        return miss ? '' : out.trim()
      }).filter(Boolean).join('，')
      : ''
    return { hit: true, fields, summary: text2 }
  }, [raw, pattern, fieldMap, summary])

  return (
    <div className="ll-parse-preview">
      <div className="ll-pp-head">
        <span>试算</span>
        <Text type="secondary" style={{ fontSize: 11.5 }}>用当前正则跑一条真实日志，保存前先看它认出什么</Text>
      </div>
      <TextArea rows={3} className="ll-mono" value={raw} onChange={(e) => setRaw(e.target.value)}
        placeholder="粘一条设备原文，立刻看到会抓到哪些字段、摘要长什么样" />
      {res?.err && <Text type="danger" style={{ fontSize: 12 }}>正则无法编译：{res.err}</Text>}
      {res && !res.err && !res.hit && <Text type="warning" style={{ fontSize: 12 }}>这条日志没被当前正则命中</Text>}
      {res?.hit && (
        <>
          <div className="ll-pp-row">
            <span className="ll-pp-k">命中字段</span>
            <span className="ll-pp-v">
              {Object.keys(res.fields).length
                ? Object.entries(res.fields).map(([k, v]) => (
                  <Tag key={k} className="ll-mono" style={{ fontSize: 11 }}>{k} = {v}</Tag>
                ))
                : <Text type="secondary" style={{ fontSize: 12 }}>只命中，没有命名捕获组</Text>}
            </span>
          </div>
          <div className="ll-pp-row">
            <span className="ll-pp-k">摘要</span>
            <span className="ll-pp-v">
              {res.summary || <Text type="secondary" style={{ fontSize: 12 }}>没填摘要模板，沿用内置摘要</Text>}
            </span>
          </div>
        </>
      )}
    </div>
  )
}

function RuleEditModal({ rule, busy, vendors, sources, title, patternHint, onClose, onOk }) {
  const [form] = Form.useForm()
  const isNew = !rule.id
  const { message } = AntApp.useApp()
  const [sample, setSample] = useState('')
  const [aiBusy, setAiBusy] = useState(false)
  const [aiExplain, setAiExplain] = useState('')
  // 联动：兜底等级提示、安全开关的默认态都跟着当前值实时变
  const curLog = Form.useWatch('log_level', form)
  const curSecOn = Form.useWatch('sec_enabled', form)
  const curCategory = Form.useWatch('category', form)
  // 用户是否手动改过安全开关：手动改过后，切日志类型不再自动覆盖他的选择。
  const secTouched = useRef(false)
  useEffect(() => {
    // 各等级缺省 -1（自动推导），避免新增规则时空值被当成 0（最低级）
    // 安全日志默认打开安全等级；其余类型沿用规则自己的设置。
    const isSecurity = rule.category === 'security'
    form.setFieldsValue({
      ...rule,
      pattern: rule.pattern_override || rule.pattern || '',
      summary_override: rule.summary_override || '',
      risk: rule.risk ?? -1,
      log_level: rule.log_level ?? -1,
      sec_enabled: rule.sec_enabled === undefined ? isSecurity : !!rule.sec_enabled,
      source_ids: rule.source_ids || [],
      field_map: Object.entries(rule.field_map || {}).map(([raw, target]) => ({ raw, target }))
    })
    secTouched.current = false
    // 内置规则带厂商原文样例：直接填进 AI 输入框，顺手就能试跑验证正则是否还对得上。
    setSample(rule.sample || '')
    setAiExplain('')
  }, [rule])
  // 日志类型切成「安全日志」时自动打开安全判断（用户没手动改过的前提下）
  useEffect(() => {
    if (curCategory === 'security' && !secTouched.current && !curSecOn) {
      form.setFieldsValue({ sec_enabled: true })
    }
  }, [curCategory])
  const onSecToggle = (on) => { secTouched.current = true; form.setFieldsValue({ sec_enabled: on }) }

  // AI 一键生成：把原始日志交给后端识别，回填正则 + 事件/分类/等级/字段说明。
  const aiGenerate = async () => {
    if (!sample.trim()) return message.warning('先粘贴一条设备实际发来的原始日志')
    setAiBusy(true)
    try {
      const r = await api('/parsers/ai-generate', { method: 'POST', body: { message: sample } })
      form.setFieldsValue({
        // AI 只给正则和归类；事件归类它常常留空，那就保留用户（或「解析失败」入口）已经填好的那个，
        // 别把人家填好的值洗成空串
        pattern: r.pattern, event: r.event || form.getFieldValue('event') || '',
        category: r.category || 'app',
        risk: r.risk ?? -1,
        // AI 只给旧 risk，折成新日志等级填进表单，用户可再改
        log_level: r.risk >= 0 ? riskToLog(r.risk) : -1,
        tags: r.tags || [],
        // 安全日志类型由联动自动打开安全判断，其余类型沿用当前值
        sec_enabled: r.category === 'security' ? true : form.getFieldValue('sec_enabled')
      })
      setAiExplain(`${r.source === 'llm' ? 'AI 已生成' : '本地规则已生成'}：${r.explain || ''} 字段建议：${Object.entries(r.fields || {}).map(([k, v]) => `${k}(${v})`).join('、') || '无'}`)
      message.success(r.source === 'llm' ? 'AI 已生成解析规则，请试跑确认' : '已按日志结构生成，请试跑确认')
    } catch (e) { message.error(e.message) } finally { setAiBusy(false) }
  }

  // 从正则里抓出全部命名捕获组，自动生成字段映射行；已有行不覆盖用户改过的目标。
  const extractGroups = () => {
    const pattern = form.getFieldValue('pattern') || ''
    const names = []
    const re = /\(\?P?<([A-Za-z_][A-Za-z0-9_]*)>/g
    let m
    while ((m = re.exec(pattern)) !== null) {
      if (!names.includes(m[1])) names.push(m[1])
    }
    if (!names.length) return message.warning('正则里没有找到 (?P<字段名>...) 命名捕获组')
    const old = form.getFieldValue('field_map') || []
    const byRaw = new Map(old.filter((r) => r?.raw).map((r) => [r.raw, r.target]))
    form.setFieldsValue({
      field_map: names.map((raw) => ({ raw, target: byRaw.get(raw) || raw }))
    })
    message.success(`已提取 ${names.length} 个捕获组，填「标准字段」即可归一`)
  }

  // 浏览器端先校验一次正则，避免提交后才报错（服务端仍会再校验）
  const checkRe = (_, v) => {
    if (!v) return Promise.reject(new Error('正则不能为空'))
    try {
      // Go/RE2 的命名捕获组是 (?P<name>…)，JS 只认 (?<name>…)。
      // 校验前把前者折成后者，否则后端和 AI 生成出来的合法正则会在这里被误判成语法错误
      // （试算预览也是这么转的，两处口径必须一致）。
      new RegExp(String(v).replace(/\(\?P</g, '(?<'))
      return Promise.resolve()
    } catch (e) {
      return Promise.reject(new Error('正则无法编译：' + e.message))
    }
  }

  return (
    <Modal
      open width={720}
      title={title || (isNew ? '新增解析规则' : `编辑规则 · ${rule.key}`)}
      onCancel={onClose} confirmLoading={busy} destroyOnClose
      onOk={async () => {
        const v = await form.validateFields()
        v.field_map = Object.fromEntries(
          (v.field_map || []).filter((r) => r?.raw && r?.target)
            .map((r) => [String(r.raw).trim(), String(r.target).trim()])
        )
        const typed = String(v.pattern || '').trim()
        const def = String(rule?.pattern || '').trim()
        if (rule?.code_driven) {
          // 内置解析器：pattern 列是随版本更新的默认口径，用户改的另存 override。
          // 改回默认值就等于「恢复默认」，把 override 清掉。
          v.pattern_override = typed === def ? '' : typed
          v.restore_pattern = typed === def
          v.pattern = def
        } else {
          v.pattern_override = ''
          v.restore_pattern = false
        }
        v.summary_override = String(v.summary_override || '').trim()
        v.restore_summary = !v.summary_override
        onOk(v)
      }}
    >
      <Form form={form} layout="vertical" className="ll-form">
        <div className="ll-form-sect">AI 一键生成（可选）</div>
        <div className="ll-ai-gen">
          <TextArea rows={3} className="ll-mono" value={sample} onChange={(e) => setSample(e.target.value)}
            placeholder="粘贴一条设备实际发来的 syslog / Kafka 原始日志，AI 识别字段并生成正则" />
          <Button type="primary" icon={<ExperimentOutlined />} loading={aiBusy} onClick={aiGenerate}>识别并生成正则</Button>
        </div>
        {aiExplain && <Paragraph type="secondary" style={{ fontSize: 11.5, margin: '6px 0 0' }}>{aiExplain}</Paragraph>}
        {rule?.sample && (
          <Text type="secondary" style={{ fontSize: 11.5, display: 'block', marginTop: 4 }}>
            上方已填入这条规则自带的厂商原文样例，点「识别并生成正则」可验证当前正则是否还对得上。
          </Text>
        )}

        <div className="ll-form-sect">基本信息</div>
        <Row gutter={12}>
          <Col span={12}>
            <Form.Item name="name" label="规则名称" rules={[{ required: true, message: '请填写名称' }]}>
              <Input placeholder="华为 USG 会话日志" maxLength={60} />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="vendor" label="厂商名称" tooltip="从已有厂商里选，或直接输入新厂商名">
              <AutoComplete
                placeholder="选择或输入厂商"
                options={vendors.map((v) => ({ value: v, label: v }))}
                filterOption={(input, opt) => (opt?.value || '').toLowerCase().includes(input.toLowerCase())}
                allowClear
              />
            </Form.Item>
          </Col>
          <Col span={4}>
            <Form.Item name="priority" label="优先级" tooltip="数字越小越先匹配，设备专用建议 100-150">
              <InputNumber min={1} max={9999} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
        </Row>
        <Form.Item name="device" label="适用设备" tooltip="设备大类，如「USG 系列防火墙」「Web 服务器」">
          <Input placeholder="USG 系列防火墙" maxLength={60} />
        </Form.Item>
        <Row gutter={12}>
          <Col span={12}>
            <Form.Item name="model" label="型号" tooltip="具体型号，同厂商不同型号规则可不同，如 USG6000 / FGT-100F / ASA-5515">
              <Input placeholder="USG6000 / FGT-100F / ASA-5515" maxLength={80} />
            </Form.Item>
          </Col>
          <Col span={12}>
            <Form.Item name="tags" label="用途标签" tooltip="可多选：审计留痕＝谁在何时做了什么、需要可追溯；安全关注＝认证失败、策略拒绝、攻击检测。告警不在这里，由告警规则按窗口和阈值判定">
              <Select mode="multiple" options={TAG_OPTS} placeholder="不选表示只是普通记录" allowClear />
            </Form.Item>
          </Col>
        </Row>
        <Row gutter={12}>
          <Col span={9}>
            <Form.Item name="category" label="日志类型" tooltip="规则命中后日志就归到这个类型，决定详情/列表里显示的日志类型；选「安全日志」默认打开安全等级"
              rules={[{ required: true, message: '请选择日志类型' }]}>
              <Select options={CATEGORY_OPTS} />
            </Form.Item>
          </Col>
          <Col span={9}>
            <Form.Item name="event" label="事件归类">
              <Input placeholder="fw.session" maxLength={60} className="ll-mono" />
            </Form.Item>
          </Col>
        </Row>
        <div className="ll-rule-levels">
          <div className="ll-rule-levels-hd">
            <span className="ll-rule-levels-title">等级判定</span>
            <span className="ll-rule-levels-hint">日志等级原文优先，原文没带等级时才用这里的兜底值</span>
          </div>
          <Row gutter={12} style={{ alignItems: 'flex-start' }}>
            <Col span={8}>
              <Form.Item name="log_level" label={<span>兜底日志等级 <DualLevelHelp /></span>}
                tooltip="原始日志自带等级数字时以原文为准；只有原文没带等级，才用这个兜底值"
                extra={curLog >= 0 ? logFallbackHint(curLog) : '自动推导'}>
                <Select options={[{ value: -1, label: '自动推导' }, ...LOG_LEVEL_LABEL.map((name, n) => ({ value: n, label: `Log-Level ${n} ${name}` }))]} />
              </Form.Item>
            </Col>
            <Col span={16}>
              {/* 安全等级不再是独立下拉：只留一个开关决定这条日志是否参与安全判定，
                  档位由日志等级推导，避免同一批日志出现两套互相打架的等级。
                  值由 Form 隐藏字段承载，展示卡独立点击（避免给 div 注入受控属性）。 */}
              <Form.Item name="sec_enabled" hidden valuePropName="checked"><Switch /></Form.Item>
              <div className="ll-sec-field-label">安全等级</div>
              <div className={`ll-sec-switch ${curSecOn ? 'on' : ''}`} onClick={() => onSecToggle(!curSecOn)} role="switch" aria-checked={!!curSecOn}>
                <div className="ll-sec-switch-track"><span className="ll-sec-switch-knob" /></div>
                <div className="ll-sec-switch-body">
                  <div className="ll-sec-switch-title">
                    {curSecOn ? '已开启 · 参与安全判定' : '已关闭 · 只做日志等级'}
                    {curCategory === 'security' && <span className="ll-sec-switch-auto">安全日志默认开启</span>}
                  </div>
                  <div className="ll-sec-switch-desc">
                    {curSecOn
                      ? '安全等级直接按日志等级推导，详情可见，并参与安全告警判断'
                      : '这条日志只有日志等级，详情不显示安全等级'}
                  </div>
                </div>
              </div>
            </Col>
          </Row>
        </div>
        {patternHint && (
          <div className="ll-re-hint">
            <Text type="secondary" style={{ fontSize: 11.5 }}>{patternHint}</Text>
          </div>
        )}
        <Form.Item
          name="pattern" label="正则表达式" rules={[{ validator: checkRe }]}
          extra={rule?.code_driven
            ? `改完保存即生效（解析期优先按改写后的正则命中），点「恢复默认」回到内置口径：${rule.pattern}`
            : '用 (?P<字段名>...) 命名捕获组，例如 (?P<src_ip>[0-9.]+)；组名会直接写入 fields'}
        >
          <TextArea rows={5} className="ll-mono"
            placeholder="%%\d+(?P<module>[A-Z]+)/(?P<lvl>\d)/(?P<evt>[A-Za-z0-9_]+)" />
        </Form.Item>
        {rule?.code_driven && (
          <div className="ll-re-ops">
            <Text type="secondary" style={{ fontSize: 11.5 }}>
              内置默认口径：<span className="ll-mono">{rule.pattern}</span>
            </Text>
            <Button size="small" onClick={() => form.setFieldsValue({ pattern: rule.pattern || '' })}>
              恢复默认
            </Button>
          </div>
        )}
        {/* 规则级字段映射：捕获组名 → 标准字段名，优先于全局字段字典里的别名。 */}
        <Form.Item label={<span>字段映射 <span style={{ fontWeight: 400, color: '#94a3b8', fontSize: 12 }}>捕获组 → 标准字段</span></span>}
          tooltip="命中规则后，左边捕获组抓到的值会写成右边的标准字段名；留空或同名表示不改名。规则级映射优先于「字段字典」里的全局别名。"
          extra="例如把设备私有的 srcip 归一成 src_ip，详情/筛选/订阅就按同一个字段工作">
          <Form.List name="field_map">
            {(listFields, { add, remove }) => (
              <>
                {listFields.map((field) => (
                  <Space key={field.key} align="baseline" size={6} style={{ display: 'flex', marginBottom: 6 }}>
                    <Form.Item name={[field.name, 'raw']} rules={[{ required: true, message: '请填捕获组名' }]} noStyle>
                      <Input className="ll-mono" style={{ width: 190 }} placeholder="捕获组名，如 srcip" maxLength={64} />
                    </Form.Item>
                    <span style={{ color: '#94a3b8' }}>→</span>
                    <Form.Item name={[field.name, 'target']} rules={[{ required: true, message: '请填标准字段名' }]} noStyle>
                      <AutoComplete style={{ width: 210 }} options={STD_FIELD_OPTS}
                        filterOption={(v, opt) => `${opt?.value} ${opt?.label}`.toLowerCase().includes(v.toLowerCase())}
                        placeholder="标准字段，如 src_ip" />
                    </Form.Item>
                    <Button type="text" size="small" danger icon={<DeleteOutlined />} onClick={() => remove(field.name)} />
                  </Space>
                ))}
                <Space size={8}>
                  <Button type="dashed" size="small" icon={<PlusOutlined />} onClick={() => add({ raw: '', target: '' })}>
                    加一条映射
                  </Button>
                  <Button type="link" size="small" onClick={extractGroups}>从正则自动提取捕获组</Button>
                </Space>
              </>
            )}
          </Form.List>
        </Form.Item>
        <Form.Item
          name="summary_override" label="摘要模板"
          extra="用 {字段名} 占位，取不到值的段整段丢掉；留空表示沿用内置摘要。例：登录成功，用户 {user}，源地址 {src_ip}"
        >
          <Input className="ll-mono" placeholder="不用就留空；写入后详情里的「解析后的日志」按这个模板生成" maxLength={300} allowClear />
        </Form.Item>
        <ParsePreview sample={sample} form={form} />
        <Form.Item name="note" label="说明">
          <Input placeholder="这条规则解决什么问题、命中长什么样" maxLength={200} />
        </Form.Item>
        <Form.Item name="source_ids" label="生效日志源"
          extra="不选表示对所有日志源生效；选定后，只有来自这些资产的日志才会命中本规则。">
          <Select mode="multiple" allowClear showSearch optionFilterProp="label" placeholder="全部日志源"
            options={sources.map((s) => ({ value: s.id, label: `${s.name}${s.match_ip ? ` · ${s.match_ip}` : ''}` }))} />
        </Form.Item>
        <Form.Item name="enabled" label="启用" valuePropName="checked">
          <Switch />
        </Form.Item>
      </Form>
    </Modal>
  )
}

export { CATEGORY_OPTS, TAG_OPTS, STD_FIELD_OPTS, ParsePreview, RuleEditModal }

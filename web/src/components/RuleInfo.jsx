import React, { useEffect, useMemo, useState } from 'react'
import {
  Modal, Tag, Button, Space, Select, Input, Form, Switch, Alert, Typography,
  App as AntApp, Segmented, Tooltip, Spin
} from 'antd'
import {
  CopyOutlined, EditOutlined, CopyFilled, BranchesOutlined, SearchOutlined,
  DeleteOutlined, PlusOutlined
} from '@ant-design/icons'
import { useNavigate } from 'react-router-dom'
import { OverrideWorkbenchModal } from './ParseMatchWorkbench'
import {
  api, getUser, fmtAgo, CATEGORY_LABEL, CATEGORY_TAG, TAG_LABEL, TAG_TAG,
  eventLabel, fieldLabel, LOG_LEVEL_LABEL, logToRisk, logLevelLabel
} from '../api'
import HelpTip from './HelpTip'

const { Text } = Typography

const CATEGORY_OPTS = Object.entries(CATEGORY_LABEL)
  .filter(([k]) => k !== 'unknown')
  .map(([value, label]) => ({ value, label }))

// 规则 key 在日志里可能带 builtin: 前缀（代码里写死的解析器），库里存的是裸 key。
// 两种写法都要能找到同一条规则，否则「点击后不知道是哪一条」。
const bareKey = (k) => String(k || '').replace(/^builtin:/, '').trim()

function Row({ k, children, mono, span2 }) {
  return (
    <div className={'ll-ri-row' + (span2 ? ' span2' : '')}>
      <span className="k">{k}</span>
      <span className={mono ? 'v ll-mono' : 'v'}>{children}</span>
    </div>
  )
}

/**
 * 规则详情：一条日志命中的到底是哪条规则，一条规则到底长什么样。
 * 从日志详情的「命中解析规则」点进来、或在规则库里点一行，都用这块。
 *
 * props
 *  - open / onClose
 *  - ruleKey      日志里带的 parser key（可能带 builtin: 前缀）
 *  - ruleName     日志里带的规则显示名
 *  - fallback     { category, event } 库里找不到时用日志自身的信息兜底
 *  - hostIp       当前日志的资产 IP，自定义解析默认作用到这台机器
 *  - onEdit(rule) / onClone(rule)  在规则库页面里就地打开编辑；不传则跳转过去
 */
export function RuleInfoModal({
  open, onClose, ruleKey, ruleName, fallback, hostIp, entry, onEdit, onClone, onAdjustSaved
}) {
  const { message } = AntApp.useApp()
  const navigate = useNavigate()
  const [rules, setRules] = useState(null)
  const [resolving, setResolving] = useState(false)
  const [custom, setCustom] = useState(false)

  useEffect(() => {
    if (!open) return
    setResolving(true)
    api('/parsers')
      .then((d) => setRules(d.items || []))
      .catch((e) => { message.error(e.message); setRules([]) })
      .finally(() => setResolving(false))
  }, [open])

  const rule = useMemo(() => {
    if (!rules) return null
    const key = String(ruleKey || '')
    const k2 = bareKey(key)
    return rules.find((r) => r.key === key)
      || rules.find((r) => r.key === k2)
      || rules.find((r) => `builtin:${r.key}` === key)
      || (ruleName ? rules.find((r) => r.name === ruleName) : null)
      || null
  }, [rules, ruleKey, ruleName])

  const found = !!rule
  // 库里没有：说明这条日志由写在程序里的内置解析器处理。
  // 这不是错误，只是「规则库改不到它」，所以下面给的是克隆/自定义解析两条替代路。
  const ctxEvent = rule?.event || fallback?.event || ''
  const ctxCategory = rule?.category || fallback?.category || ''
  const isAdmin = getUser()?.role === 'admin' || getUser()?.role === 'operator'
  // 字段规则（parser=field:xxx）不是规则库里的正则，说明要换一套话术
  const fieldDriven = String(ruleKey || '').startsWith('field:')

  const copyKey = async () => {
    try { await navigator.clipboard.writeText(String(ruleKey || '')); message.success('已复制规则 Key') }
    catch { message.info(String(ruleKey || '')) }
  }

  return (
    <>
      <Modal
        open={open} onCancel={onClose} width={760} destroyOnClose
        style={{ top: 40 }}
        styles={{ body: { maxHeight: 'calc(100vh - 200px)', overflowY: 'auto', paddingRight: 4 } }}
        title={<span style={{ fontSize: 15, fontWeight: 600 }}>这条日志命中的规则</span>}
        footer={(
          <div className="ll-ri-foot">
            <Space size={8} wrap>
              <Tooltip title="对这台资产 / 这类日志补字段、改类型归类等级、重写摘要；保存后立即生效">
                <Button type="primary" icon={<BranchesOutlined />} onClick={() => setCustom(true)}>
                  编辑解析
                </Button>
              </Tooltip>
              {onClone && (
                <Button icon={<CopyFilled />} disabled={!isAdmin}
                  onClick={() => { onClone(rule || { ...(fallback || {}), key: bareKey(ruleKey), name: ruleName }); onClose() }}>
                  克隆成自定义规则
                </Button>
              )}
              {found && (onEdit
                ? <Button icon={<EditOutlined />} disabled={!isAdmin}
                    onClick={() => { onEdit(rule); onClose() }}>编辑这条规则</Button>
                : <Button icon={<SearchOutlined />}
                    onClick={() => navigate(`/parsers?rule=${encodeURIComponent(rule.key)}`)}>在规则库查看</Button>)}
            </Space>
            <Button onClick={onClose}>关闭</Button>
          </div>
        )}
      >
        <Spin spinning={resolving}>
          {found && rule?.code_driven && (
            <div className="ll-inline-tip" style={{ marginBottom: 12 }}>
              这条规则随程序发布，但和自定义规则一样可以改
              <HelpTip title="内置规则改写说明">
                正则、命名捕获组的字段映射、摘要模板、名称/厂商/系统型号、归类与等级都能直接改，保存即生效；
                点「编辑这条规则」改完，正则会作为这条规则的改写口径优先命中，改坏了「恢复默认」就回到内置文案。
              </HelpTip>
            </div>
          )}
          {!found && !resolving && (
            <Alert type="warning" showIcon style={{ marginBottom: 12 }}
              message={fieldDriven
                ? '这条日志由「字段规则」判定：先识别原始日志里的字段，再由字段条件决定事件与摘要'
                : '规则库里暂时没有找到这条解析器'}
              description={<span style={{ fontSize: 12 }}>
                {fieldDriven
                  ? <>规则 Key <span className="ll-mono">{ruleKey}</span> 是平台自带的字段判定，随版本升级变化；
                      它不是按整行原文写死的正则，所以换设备、换措辞也不用改。
                      要针对这台资产或这类日志做覆盖，用「自定义解析」。</>
                  : <>规则 Key <span className="ll-mono">{ruleKey || '-'}</span> 由平台代码提供，随版本升级变化。
                      要按现场情况调整，用「自定义解析」覆盖这台资产 / 这类日志的类型、归类与等级；
                      {onClone && '或在规则库里「克隆成自定义规则」留一份可改的副本（副本能改正则，但需自己填匹配条件）。'}</>}
              </span>} />
          )}

          <div className="ll-ri-hd">
            <div className="ll-ri-name">
              {rule?.name || ruleName || '未命名规则'}
              {rule?.pattern_override
                ? <Tag color="gold" style={{ marginInlineStart: 8 }}>正则已改写</Tag>
                : rule?.edited && <Tag color="blue" style={{ marginInlineStart: 8 }}>已调整</Tag>}
              {rule && !rule.builtin && <Tag color="green" style={{ marginInlineStart: 8 }}>自定义</Tag>}
            </div>
            <div className="ll-ri-key">
              <span className="k">Key</span>
              <span className="ll-mono">{rule?.key || ruleKey || '-'}</span>
              {!!ruleKey && <Button type="text" size="small" icon={<CopyOutlined />} onClick={copyKey} />}
            </div>
          </div>

          <div className="ll-ri-grid">
            <Row k="日志类型">
              {ctxCategory
                ? <Tag color={CATEGORY_TAG[ctxCategory] || 'default'} style={{ marginInlineEnd: 0 }}>
                    {CATEGORY_LABEL[ctxCategory] || ctxCategory}
                  </Tag>
                : <span className="dim">未判定</span>}
            </Row>
            <Row k="事件归类" mono>
              {ctxEvent ? `${eventLabel(ctxEvent)}${eventLabel(ctxEvent) !== ctxEvent ? ` · ${ctxEvent}` : ''}` : <span className="dim">未归类</span>}
            </Row>
            <Row k="来源" span2>{rule ? `${rule.vendor || '未分类'}${rule.device ? ` · ${rule.device}` : ''}${rule.os_name ? ` · ${rule.os_name}` : ''}${rule.os_version ? ` ${rule.os_version}` : ''}${rule.model ? ` · ${rule.model}` : ''}` : <span className="dim">未登记（平台兜底解析）</span>}</Row>
            <Row k="优先级" mono>{rule ? `${rule.priority}（数字小的先匹配）` : <span className="dim">-</span>}</Row>
            <Row k="生效日志源">
              {rule
                ? (rule.source_ids?.length
                    ? `指定 ${rule.source_ids.length} 个日志源`
                    : <Tag color="green" style={{ marginInlineEnd: 0 }}>全部日志源</Tag>)
                : <span className="dim">全部日志源</span>}
            </Row>
            <Row k="状态">
              {rule
                ? <Tag color={rule.enabled ? 'success' : 'default'} style={{ marginInlineEnd: 0 }}>
                    {rule.enabled ? '启用中' : '已停用'}
                  </Tag>
                : <span className="dim">-</span>}
            </Row>
            <Row k="命中次数" mono>{rule ? Number(rule.hits || 0).toLocaleString() : <span className="dim">-</span>}</Row>
            <Row k="最后命中" mono>{rule?.last_hit ? fmtAgo(rule.last_hit) : <span className="dim">—</span>}</Row>
            <Row k="用途标签">
              {rule?.tags?.length
                ? <Space size={2} wrap>{rule.tags.map((tg) => <Tag key={tg} color={TAG_TAG[tg] || 'default'}>{TAG_LABEL[tg] || tg}</Tag>)}</Space>
                : <span className="dim">普通记录</span>}
            </Row>
          </div>

          {rule?.pattern && (
            <div className="ll-ri-sec">
              <div className="ll-ri-sec-h">
                匹配正则
                <span className="hint">
                  {rule.pattern_override
                    ? '已按你的改写口径命中；下面是生效中的正则'
                    : '当前生效的正则；命名捕获组会按名字写成字段'}
                </span>
              </div>
              <pre className="ll-ri-pre">{rule.pattern_override || rule.pattern}</pre>
              {rule.pattern_override && (
                <div className="ll-ri-def">内置默认口径：<span className="ll-mono">{rule.pattern}</span></div>
              )}
            </div>
          )}

          {rule?.summary_override && (
            <div className="ll-ri-sec">
              <div className="ll-ri-sec-h">摘要模板<span className="hint">{'{字段}'} 占位，取不到值的段整段丢掉</span></div>
              <pre className="ll-ri-pre">{rule.summary_override}</pre>
            </div>
          )}

          {!!rule?.field_map && Object.keys(rule.field_map).length > 0 && (
            <div className="ll-ri-sec">
              <div className="ll-ri-sec-h">规则级字段映射</div>
              <Space size={10} wrap>
                {Object.entries(rule.field_map).map(([from, to]) => (
                  <span key={from} className="ll-ri-map">
                    <span className="ll-mono">{from}</span>
                    <Text type="secondary"> → </Text>
                    <span className="ll-mono to">{to} · {fieldLabel(to)}</span>
                  </span>
                ))}
              </Space>
            </div>
          )}

          {rule?.note && (
            <div className="ll-ri-sec">
              <div className="ll-ri-sec-h">说明</div>
              <div className="ll-ri-note">{rule.note}</div>
            </div>
          )}
        </Spin>
      </Modal>

      {custom && (
        <OverrideWorkbenchModal
          open={custom}
          hostIp={hostIp || ''}
          eventKey={ctxEvent}
          category={ctxCategory}
          entry={entry}
          rulePattern={rule?.pattern_override || rule?.pattern || ''}
          onClose={() => setCustom(false)}
          onSaved={() => { setCustom(false); onClose(); onAdjustSaved && onAdjustSaved() }}
        />
      )}
    </>
  )
}

/**
 * 编辑解析：从「这一条日志」出发，改它以后怎么被认出来。
 *
 * 不动程序里的解析器和内置正则，只对「这台资产 / 这类日志 / 这条规则」加一层覆盖：
 * 补字段（正则抽取 / 写死 / 删掉）、改类型与事件归类与等级、重写摘要。
 * 覆盖在查询时应用，所以保存后历史日志和后续日志一起变，不用回填。
 *
 * 预览是本地按当前输入算的：拿这条日志的原文跑一遍抽取正则、套一遍摘要模板，
 * 让人在保存之前先看到「抽到哪些字段、摘要长什么样」，而不是保存完再回列表猜。
 */
export function CustomParseModal({ open, hostIp, eventKey, category, entry, onClose, onSaved }) {
  const { message } = AntApp.useApp()
  const [form] = Form.useForm()
  const [busy, setBusy] = useState(false)
  const [byField, setByField] = useState(false)
  const [vals, setVals] = useState({})
  const isAdmin = getUser()?.role === 'admin' || getUser()?.role === 'operator'

  // 原文优先级：raw 是采集到的整行；没有时用 message（解析后去掉 syslog 头的正文），
  // 两者都能用来试抽。列表接口不一定带 raw，所以不能只认 raw。
  const rawText = entry?.raw || entry?.message || ''
  const baseFields = entry?.fields || {}

  useEffect(() => {
    if (!open) return
    // 判定结果留空：预填成当前取值，一按保存就把范围内全部日志改成同一种类型/事件。
    // 当前取值只放进 placeholder 当提示。
    const init = {
      scope: hostIp ? 'host' : 'event',
      host_ip: hostIp || '',
      match_key: eventKey || '',
      set_category: undefined,
      set_event: '',
      set_risk: -1,
      extract_pattern: '',
      set_fields: [],
      set_summary: '',
      note: ''
    }
    form.setFieldsValue(init)
    setVals(init)
    setByField(false)
  }, [open, hostIp, eventKey, category])

  const scope = vals.scope || (hostIp ? 'host' : 'event')
  const wCategory = vals.set_category
  const wEvent = vals.set_event
  const wRisk = vals.set_risk
  const wHostIp = vals.host_ip
  const wMatchKey = vals.match_key
  const wExtract = vals.extract_pattern || ''
  const wSummary = vals.set_summary || ''
  const wSetFields = vals.set_fields || []

  // Go 的命名捕获组两种写法都支持，统一成 JS 认的 (?<name>)
  const goReToJs = (p) => String(p || '').replace(/\(\?P</g, '(?<')

  const renderTpl = (tpl, fields) => {
    if (!tpl) return ''
    let out = String(tpl).replace(/\{([A-Za-z0-9_.]+)\}/g, (_, n) => {
      const v = fields[n]
      return v === undefined || v === null ? '' : String(v)
    })
    out = out.replace(/[，,、]\s*(?:[，,、]\s*)+/g, '，').replace(/[：:][，,]/g, '：')
    return out.replace(/^[\s，,、；;]+|[\s，,、；;]+$/g, '')
  }

  // 保存前预览：先按抽取正则补字段（只补空），再按字段赋值覆盖，最后套摘要模板。
  const preview = useMemo(() => {
    const fields = { ...(baseFields || {}) }
    const extracted = []
    const skipped = []
    let err = ''
    const pat = goReToJs(String(wExtract || '').trim())
    if (pat) {
      try {
        const re = new RegExp(pat)
        const m = re.exec(rawText)
        if (!m) {
          err = rawText ? '这条原文没有匹配到该正则' : '这条日志没有原文，无法试抽'
        } else if (m.groups) {
          Object.entries(m.groups).forEach(([k, v]) => {
            if (v === undefined || v === null || String(v).trim() === '') return
            const cur = fields[k]
            if (cur === undefined || cur === null || String(cur).trim() === '') {
              fields[k] = v
              extracted.push([k, v])
            } else {
              // 日志自己已经识别出来了，抽取不覆盖它们 —— 要说清楚，
              // 否则看起来像「正则写了没用」
              skipped.push(k)
            }
          })
        } else {
          err = '正则里没有命名捕获组，抽不到字段'
        }
      } catch (e) {
        err = '正则无法编译：' + e.message
      }
    }
    const touched = []
    ;(wSetFields || []).forEach((it) => {
      const k = String(it?.k || '').trim()
      if (!k) return
      const v = String(it?.v ?? '').trim()
      if (v === '') { delete fields[k]; touched.push([k, '（删除）']) }
      else { fields[k] = v; touched.push([k, v]) }
    })
    return { fields, extracted, skipped, touched, summary: renderTpl(wSummary, fields), err }
  }, [rawText, baseFields, wExtract, wSetFields, wSummary])

  const save = async () => {
    const v = await form.validateFields()
    const setFields = {}
    ;(v.set_fields || []).forEach((it) => {
      const k = String(it?.k || '').trim()
      if (k) setFields[k] = String(it?.v ?? '').trim()
    })
    const changed = !!(v.set_category || String(v.set_event || '').trim()
      || (v.set_risk !== undefined && v.set_risk !== null && v.set_risk >= 0)
      || String(v.extract_pattern || '').trim() || String(v.set_summary || '').trim()
      || Object.keys(setFields).length)
    if (!changed) {
      message.warning('至少要改一项：补字段 / 日志类型 / 事件归类 / 日志等级 / 摘要')
      return
    }
    setBusy(true)
    try {
      await api('/asset-rule-adjusts', {
        method: 'POST',
        body: {
          kind: 'classify',
          host_ip: (v.host_ip || '').trim(),
          scope: v.scope,
          match_key: v.scope === 'host' ? '' : (v.match_key || '').trim(),
          // op=all：作用范围内全部日志都按下面这几项重判，不必先挑字段
          match_op: byField ? (v.match_op || 'eq') : 'all',
          match_field: byField ? (v.match_field || '').trim() : '',
          match_value: byField ? (v.match_value || '').trim() : '',
          set_category: v.set_category || '',
          set_event: (v.set_event || '').trim(),
          set_risk: v.set_risk === undefined || v.set_risk === null || v.set_risk < 0 ? -1 : logToRisk(v.set_risk),
          extract_pattern: String(v.extract_pattern || '').trim(),
          set_fields: setFields,
          set_summary: String(v.set_summary || '').trim(),
          note: (v.note || '').trim(),
          enabled: true
        }
      })
      message.success('编辑已生效：历史与后续日志一起按新口径展示')
      onSaved()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const scopeText = scope === 'host'
    ? (wHostIp ? `${wHostIp} 上的全部日志` : '全部资产的日志')
    : `${wMatchKey || '（未填）'} 这类日志`

  return (
    <Modal open={open} onCancel={onClose} width={720} destroyOnClose
      style={{ top: 32 }}
      styles={{ body: { maxHeight: 'calc(100vh - 260px)', overflowY: 'auto', paddingRight: 6 } }}
      title="编辑解析 · 这条日志以后怎么被认出来"
      footer={(
        <div className="ll-cp-foot">
          <div className="ll-ri-preview">
            作用：<b>{scopeText}</b>
            <span className="arrow">→</span>
            {preview.extracted.length + preview.touched.length > 0 && (
              <><span>补/改 <b>{preview.extracted.length + preview.touched.length}</b> 个字段</span><span className="sep">·</span></>
            )}
            类型 <b>{wCategory ? (CATEGORY_LABEL[wCategory] || wCategory) : '不变'}</b>
            <span className="sep">·</span>分析 <b>{String(wEvent || '').trim() || '不变'}</b>
            <span className="sep">·</span>等级 <b>
              {wRisk === undefined || wRisk === null || wRisk < 0 ? '不变' : `Log-Level ${wRisk} ${logLevelLabel(wRisk)}`}
            </b>
            {String(wSummary || '').trim() && <><span className="sep">·</span>摘要 <b>改写</b></>}
          </div>
          <Space className="ll-cp-actions">
            <Button onClick={onClose}>取消</Button>
            <Button type="primary" loading={busy} onClick={save} disabled={!isAdmin}>保存并生效</Button>
          </Space>
        </div>
      )}>
      <div className="ll-inline-tip" style={{ marginBottom: 14 }}>
        只在查询时改判定结果，不改原始日志、不动程序里的解析器
        <HelpTip title="自定义解析说明">
          补字段分两步：先用「抽取正则」从原文里捞命名捕获组（只补日志本来没识别出来的空字段），
          再用「字段赋值」强制写入或清掉某个字段。优先级：解析规则 &#62; 某事件 &#62; 整台资产，同一条日志命中多条时窄的生效。
        </HelpTip>
      </div>

      <Form form={form} layout="vertical" className="ll-form" initialValues={{ scope: 'host', set_risk: -1 }}
        onValuesChange={(_, all) => setVals(all)}>
        <Form.Item name="scope" label="作用范围" rules={[{ required: true }]}>
          <Segmented
            options={[
              { value: 'host', label: '这台资产' },
              { value: 'event', label: '这类日志' },
              { value: 'parser', label: '这条规则' }
            ]} />
        </Form.Item>

        <Form.Item noStyle shouldUpdate={(a, b) => a.scope !== b.scope}>
          {({ getFieldValue }) => (
            <>
              {getFieldValue('scope') === 'host' ? (
                <Form.Item name="host_ip" label="资产 IP"
                  tooltip="留空表示对所有资产生效；填了就只有这个 IP 的日志按新口径判">
                  <Input className="ll-mono" placeholder="留空 = 全部资产，如 10.0.0.28" maxLength={64} />
                </Form.Item>
              ) : (
                <Form.Item name="match_key" label={getFieldValue('scope') === 'parser' ? '规则 Key' : '事件归类（事件名）'}
                  rules={[{ required: true, message: '请填写事件名或规则 Key' }]}>
                  <Input className="ll-mono" placeholder="如 ssh.login_failed" />
                </Form.Item>
              )}
            </>
          )}
        </Form.Item>

        <div className="ll-ri-cond">
          <div className="hd">
            <span>触发条件</span>
            <Space size={8}>
              <Switch size="small" checked={byField} onChange={setByField} />
              <Text style={{ fontSize: 12 }}>按原始字段取值（关：范围内全部日志都生效）</Text>
            </Space>
          </div>
          {byField && (
            <Space.Compact style={{ width: '100%', marginTop: 8 }}>
              <Form.Item name="match_field" noStyle rules={[{ required: true, message: '填写字段名' }]}>
                <Input className="ll-mono" placeholder="原始字段，如 msg / srcip" style={{ width: 200 }} />
              </Form.Item>
              <Form.Item name="match_op" noStyle initialValue="contains">
                <Select style={{ width: 110 }} options={[
                  { value: 'eq', label: '等于' },
                  { value: 'contains', label: '包含' },
                  { value: 'prefix', label: '开头是' },
                  { value: 'regex', label: '正则' }
                ]} />
              </Form.Item>
              <Form.Item name="match_value" noStyle rules={[{ required: true, message: '填写匹配值' }]}>
                <Input className="ll-mono" placeholder="匹配值" style={{ flex: 1 }} />
              </Form.Item>
            </Space.Compact>
          )}
        </div>

        <div className="ll-ri-set">
          <div className="hd">判定为</div>
          <Form.Item name="set_category" label="日志类型" tooltip="留空表示不改">
            <Select allowClear options={CATEGORY_OPTS}
              placeholder={category ? `不改（当前：${CATEGORY_LABEL[category] || category}）` : '不改（留空）'} />
          </Form.Item>
          <Form.Item name="set_event" label="事件归类" tooltip="留空表示不改；如 ssh.brute_force、fw.deny">
            <Input className="ll-mono" placeholder={eventKey ? `不改（当前：${eventKey}）` : '不改（留空）'} />
          </Form.Item>
          <Form.Item name="set_risk" label="日志等级" tooltip="-1 表示不改等级">
            <Select options={[
              { value: -1, label: '不改等级' },
              ...LOG_LEVEL_LABEL.map((name, n) => ({ value: n, label: `Log-Level ${n} ${name}` }))
            ]} />
          </Form.Item>
        </div>

        <div className="ll-ri-set">
          <div className="hd">从原文补字段</div>
          <Form.Item name="extract_pattern" label="抽取正则"
            tooltip="命名捕获组就是字段名；只补日志本来没识别出来的空字段，不覆盖已有值">
            <Input className="ll-mono" maxLength={400}
              placeholder="如 接口 (?<iface>\S+) 状态 (?<link_state>up|down)" allowClear />
          </Form.Item>
          <Form.Item label="字段赋值" tooltip="强制写入；值留空表示把这个字段删掉">
            <Form.List name="set_fields">
              {(fields, { add, remove }) => (
                <>
                  {fields.map((f) => (
                    <div key={f.key} className="ll-cp-fieldrow">
                      <Form.Item name={[f.name, 'k']} noStyle rules={[{ required: true, message: '字段名' }]}>
                        <Input className="ll-mono" placeholder="字段名，如 src_ip" style={{ width: 200 }} />
                      </Form.Item>
                      <Form.Item name={[f.name, 'v']} noStyle>
                        <Input className="ll-mono" placeholder="值；留空 = 删掉该字段" style={{ flex: 1 }} />
                      </Form.Item>
                      <Button type="text" danger icon={<DeleteOutlined />} onClick={() => remove(f.name)} />
                    </div>
                  ))}
                  <Button type="dashed" block icon={<PlusOutlined />} onClick={() => add({ k: '', v: '' })}
                    style={{ marginTop: fields.length ? 8 : 0 }}>
                    加一个字段
                  </Button>
                </>
              )}
            </Form.List>
          </Form.Item>
        </div>

        <div className="ll-ri-set">
          <div className="hd">重写摘要</div>
          <Form.Item name="set_summary" label="摘要模板"
            tooltip="用 {字段名} 取字段值；取不到值的占位会留空，多余的分隔符自动并掉">
            <Input className="ll-mono" maxLength={300} allowClear
              placeholder="如 接口 {iface} 变为 {link_state}，源地址 {src_ip}" />
          </Form.Item>
        </div>

        <Form.Item name="note" label="备注">
          <Input placeholder="可选，说明为什么这么调（会随调整记录一起留存）" maxLength={200} />
        </Form.Item>
      </Form>

      <div className="ll-cp-preview">
        <div className="hd">
          保存后这条日志会变成
          <span className="hint">按当前输入在本地试算，保存后以实际查询结果为准</span>
        </div>
        {preview.err && <Alert type="warning" showIcon style={{ marginBottom: 8 }} message={preview.err} />}
        {preview.extracted.length > 0 && (
          <div className="row">
            <span className="k">抽到字段</span>
            <span className="v">
              {preview.extracted.map(([k, v]) => (
                <Tag key={k} color="blue" className="ll-mono">{k}={v}</Tag>
              ))}
            </span>
          </div>
        )}
        {preview.skipped.length > 0 && (
          <div className="row">
            <span className="k">已有值</span>
            <span className="v">
              {preview.skipped.map((k) => (
                <Tag key={k} className="ll-mono">{k} 不覆盖</Tag>
              ))}
            </span>
          </div>
        )}
        {preview.touched.length > 0 && (
          <div className="row">
            <span className="k">赋值字段</span>
            <span className="v">
              {preview.touched.map(([k, v]) => (
                <Tag key={k} className="ll-mono">{k}={v}</Tag>
              ))}
            </span>
          </div>
        )}
        <div className="row">
          <span className="k">类型 / 归类</span>
          <span className="v">
            {wCategory ? (CATEGORY_LABEL[wCategory] || wCategory) : (category ? (CATEGORY_LABEL[category] || category) : '不变')}
            <span className="sep">·</span>
            {String(wEvent || '').trim() || eventKey || '不变'}
            <span className="sep">·</span>
            {wRisk === undefined || wRisk === null || wRisk < 0 ? '等级不变' : `Log-Level ${wRisk}`}
          </span>
        </div>
        <div className="row">
          <span className="k">摘要</span>
          <span className="v">{String(wSummary || '').trim() ? (preview.summary || '（占位都没取到值）') : '不改，保持原摘要'}</span>
        </div>
      </div>

    </Modal>
  )
}

export default RuleInfoModal

import React, { useCallback, useEffect, useMemo, useState } from 'react'
import {
  Card, Tag, Space, Button, Typography, Descriptions, Spin, Empty, Table, Tooltip,
  Row, Col, App as AntApp
} from 'antd'
import {
  ArrowLeftOutlined, CheckOutlined, ClockCircleOutlined,
  CopyOutlined, FileTextOutlined, ReloadOutlined
} from '@ant-design/icons'
import { useNavigate, useParams } from 'react-router-dom'
import {
  api, fmtTime, fmtAgo, copyText, severityLabel, SEVERITY_COLOR,
  LOG_LEVEL_LABEL, getUser
} from '../api'
import { formatConditions } from './eventNarrative'

const { Text } = Typography

const SEV_TO_LEVEL = { emergency: 7, emerg: 7, alert: 6, critical: 5, crit: 5,
  error: 4, err: 4, warning: 3, warn: 3, notice: 2, info: 1, debug: 0 }

// 事件 / 告警详情不再做「发生了什么」那套归纳叙述：
// 左边只打印事件/告警正文原文，右边是触发它的日志信息（命中明细）。
export default function EventDetail({ kind }) {
  const isAlert = kind === 'alert'
  const navigate = useNavigate()
  const { id } = useParams()
  const { message } = AntApp.useApp()

  const [row, setRow] = useState(null)
  const [all, setAll] = useState([])
  const [deliveries, setDeliveries] = useState([])
  const [rule, setRule] = useState(null)
  const [loading, setLoading] = useState(true)
  const [acting, setActing] = useState(false)

  const load = useCallback(async () => {
    if (!id) return
    setLoading(true)
    try {
      // 先按主键取单条（合并后的记录可能超出列表 500 上限），失败再退回列表按编号找。
      let found = null
      try {
        found = await api(`/${isAlert ? 'alerts' : 'events'}/${id}`)
      } catch { /* 兼容老的编号跳转 */ }
      if (!found) {
        const list = await api(isAlert ? '/alerts' : '/events', {
          params: { status: 'all', limit: 500 }
        })
        const items = list.items || []
        setAll(items)
        found = items.find((r) => String(r.id) === String(id) ||
          String(isAlert ? r.alert_id : r.event_id) === String(id)) || null
      } else {
        api(isAlert ? '/alerts' : '/events', { params: { status: 'all', limit: 500 } })
          .then((d) => setAll(d.items || [])).catch(() => {})
      }
      setRow(found)
      if (!found) { setDeliveries([]); setRule(null); return }

      const [dRes, ruleRes] = await Promise.all([
        api('/notify/deliveries', {
          params: { source: isAlert ? 'alert' : 'event', source_id: found.id }
        }).catch(() => ({ items: [] })),
        api(isAlert ? '/rules' : '/event/subscriptions').catch(() => ({ items: [] }))
      ])
      setDeliveries(dRes.items || [])
      const rr = (ruleRes.items || []).find((x) => isAlert
        ? ((found.rule_id && x.id === found.rule_id) || x.name === found.rule_name)
        : ((found.sub_id && x.id === found.sub_id) || x.name === found.sub_name))
      setRule(rr || null)
    } catch { /* 错误由空态呈现 */ } finally { setLoading(false) }
  }, [id, isAlert])

  useEffect(() => { load() }, [load])

  const levelOf = (r) => {
    const raw = isAlert ? r?.alert_level : r?.event_level
    if (raw !== undefined && raw !== null && raw >= 0) return raw
    return SEV_TO_LEVEL[String(r?.severity || '').toLowerCase()] ?? (isAlert ? 4 : 1)
  }
  const levelLabel = (n) => `L${n} ${LOG_LEVEL_LABEL[n] || ''}`
  const levelName = isAlert ? 'Alert-level' : 'Event-Level'
  const canAct = ['admin', 'operator'].includes(getUser()?.role)

  // 正文原文：事件取 summary（事件正文），告警取 detail 里的原始日志/消息，取不到再用标题。
  const contentOf = useCallback((r) => {
    if (!r) return ''
    const d = r.detail || {}
    const pick = (...ks) => {
      for (const k of ks) {
        const v = d[k]
        if (v !== undefined && v !== null && String(v).trim() !== '') return String(v)
      }
      return ''
    }
    const raw = pick('原始日志', '消息', '解析结果', '摘要', '内容')
    return String((isAlert ? raw : r.summary) || raw || r.title || '')
  }, [isAlert])

  // 触发日志：优先用归并时留下的 hits；老记录没有 hits 时用当前记录拼一条。
  const triggers = useMemo(() => {
    if (!row) return []
    const hits = Array.isArray(row.hits) ? row.hits.filter((h) => h && (h.raw || h.summary || h.detail)) : []
    if (hits.length) return hits
    const d = row.detail || {}
    const raw = ['原始日志', '消息', '解析结果', '摘要'].map((k) => d[k])
      .find((v) => v !== undefined && v !== null && String(v).trim() !== '')
    return [{
      ts: fmtTime(isAlert ? row.last_seen : row.created_at),
      summary: contentOf(row),
      raw: raw ? String(raw) : '',
      detail: d
    }]
  }, [row, isAlert, contentOf])

  const act = async (action) => {
    if (!row) return
    setActing(true)
    try {
      await api(`/${isAlert ? 'alerts' : 'events'}/${row.id}/${action}`, { method: 'POST' })
      message.success(action === 'resolve' || action === 'ack' ? '已标记为已处置' : '已标为已读')
      await load()
    } catch (e) { message.error(e.message) } finally { setActing(false) }
  }

  const copyContent = async () => {
    if (!row) return
    if (await copyText(contentOf(row))) message.success('内容已复制')
    else message.error('复制失败')
  }

  if (loading) return <div style={{ padding: 48, textAlign: 'center' }}><Spin size="large" /></div>
  if (!row) {
    return (
      <Card className="ll-card">
        <Empty description="没有找到这条记录（可能已被删除）" />
        <div style={{ textAlign: 'center' }}>
          <Button type="primary" onClick={() => navigate(isAlert ? '/alerts' : '/events')}>返回列表</Button>
        </div>
      </Card>
    )
  }

  const cond = isAlert ? rule?.target : rule?.conditions
  const condText = formatConditions(cond, isAlert ? 'alert' : 'log')
  const statusText = isAlert
    ? (row.status === 'open' ? '待处置' : '已处置')
    : ({ new: '未读', read: '已读', acked: '已处置' }[row.status] || row.status || '—')
  const statusColor = isAlert
    ? (row.status === 'open' ? 'red' : 'green')
    : ({ new: 'red', read: 'blue', acked: 'green' }[row.status] || 'default')
  const lv = levelOf(row)
  const ruleName = isAlert ? row.rule_name : row.sub_name

  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Card className="ll-card" size="small">
        <Space wrap>
          <Button icon={<ArrowLeftOutlined />} onClick={() => navigate(isAlert ? '/alerts' : '/events')}>返回列表</Button>
          <Text strong style={{ fontSize: 15 }}>{isAlert ? '告警详情' : '事件详情'}</Text>
          <Tag color={statusColor}>{statusText}</Tag>
          <Button size="small" icon={<ReloadOutlined />} onClick={load}>刷新</Button>
          <Button size="small" icon={<CopyOutlined />} onClick={copyContent}>复制内容</Button>
          {canAct && !isAlert && row.status === 'new' && (
            <Button size="small" loading={acting} onClick={() => act('read')}>标为已读</Button>
          )}
          {canAct && ((!isAlert && row.status !== 'acked') || (isAlert && row.status === 'open')) && (
            <Button size="small" type="primary" icon={<CheckOutlined />} loading={acting}
              onClick={() => act(isAlert ? 'resolve' : 'ack')}>标记已处置</Button>
          )}
        </Space>
      </Card>

      <Card className="ll-detail-hero ll-card" size="small">
        <Space wrap size={6} style={{ marginBottom: 8 }}>
          <Tag color={SEVERITY_COLOR[row.severity] || 'blue'} style={{ marginInlineEnd: 0 }}>
            {levelName} {lv} · {levelLabel(lv)}
          </Tag>
          {ruleName && <Tag bordered={false} color="blue" style={{ marginInlineEnd: 0 }}>{ruleName}</Tag>}
        </Space>
        <div className="ll-detail-hero-title">{row.title || (isAlert ? '告警记录' : '事件记录')}</div>
        <Space wrap size={16} className="ll-detail-hero-meta">
          <span><ClockCircleOutlined /> {fmtTime(isAlert ? row.last_seen : row.created_at)}</span>
          <span><FileTextOutlined /> 资产 {row.hostname || '—'}</span>
          {(row.hit_count || 0) > 1 && <span>同一事件命中 {row.hit_count} 次</span>}
        </Space>
      </Card>

      <Row gutter={[12, 12]} align="top">
        <Col xs={24} xl={14}>
          <Card className="ll-card" size="small"
            title={isAlert ? '告警内容' : '事件内容'}
            extra={<Text type="secondary" style={{ fontSize: 11.5 }}>原始内容，未做归纳改写</Text>}>
            <div className="ll-detail-content">{contentOf(row) || '—'}</div>
          </Card>

          <Card className="ll-card" size="small" title="关键字段"
            extra={<Text type="secondary" style={{ fontSize: 11.5 }}>触发时记录的原始字段</Text>}
            style={{ marginTop: 12 }}>
            <Table size="small" rowKey="key" pagination={false}
              dataSource={Object.entries(row.detail || {})
                .filter(([, v]) => v !== undefined && v !== null && String(v).trim() !== '')
                .map(([k, v]) => ({ key: k, label: k, value: typeof v === 'object' ? JSON.stringify(v) : String(v) }))}
              scroll={{ y: 320 }}
              columns={[
                { title: '字段', dataIndex: 'label', width: 160,
                  render: (v) => <Text className="ll-mono" style={{ fontSize: 12 }}>{v}</Text> },
                { title: '取值', dataIndex: 'value', render: (v) => <span className="ll-detail-value">{v}</span> }
              ]}
              locale={{ emptyText: <Empty description="没有字段明细" image={Empty.PRESENTED_IMAGE_SIMPLE} /> }} />
          </Card>
        </Col>

        <Col xs={24} xl={10}>
          <Card className="ll-card" size="small" title="触发的日志信息"
            extra={<Text type="secondary" style={{ fontSize: 11.5 }}>{triggers.length} 条</Text>}>
            {triggers.length ? triggers.map((h, i) => {
              const raw = h.raw || h.summary || ''
              const detail = h.detail || {}
              const keys = ['src_ip', 'dst_ip', 'user', 'action', 'status', '事件', '级别']
              const parts = keys.filter((k) => detail[k] !== undefined && detail[k] !== '')
                .map((k) => `${k} ${detail[k]}`)
              return (
                <div className="ll-trigger-hit" key={i}>
                  <div className="ll-trigger-hit-head">
                    <Text className="ll-mono" style={{ fontSize: 11.5 }}>{h.ts || '—'}</Text>
                    <Text type="secondary" style={{ fontSize: 11 }}>#{i + 1}</Text>
                  </div>
                  <div className="ll-trigger-hit-body">{raw || '—'}</div>
                  {parts.length > 0 && (
                    <div className="ll-trigger-hit-fields">{parts.join(' · ')}</div>
                  )}
                </div>
              )
            }) : <Empty description="没有触发日志" image={Empty.PRESENTED_IMAGE_SIMPLE} />}
          </Card>

          <Card className="ll-card" size="small" title="处置信息" style={{ marginTop: 12 }}>
            <Descriptions size="small" column={1} bordered colon={false}
              labelStyle={{ width: 112, color: 'var(--ll-text-2)', background: 'var(--ll-figure)' }}>
              <Descriptions.Item label={levelName}><Tag color={SEVERITY_COLOR[row.severity] || 'blue'}>{levelLabel(lv)}</Tag></Descriptions.Item>
              <Descriptions.Item label="设备级别">{severityLabel(row.severity) || '—'}</Descriptions.Item>
              <Descriptions.Item label="所属资产">{row.hostname || '—'}</Descriptions.Item>
              <Descriptions.Item label={isAlert ? '安全规则' : '订阅规则'}>{ruleName || '—'}</Descriptions.Item>
              <Descriptions.Item label="命中次数">{row.hit_count || 1}</Descriptions.Item>
              <Descriptions.Item label="首次发生">{fmtTime(row.first_seen || row.created_at)}</Descriptions.Item>
              <Descriptions.Item label="最近发生">{fmtTime(row.last_seen || row.created_at)}
                <div style={{ color: 'var(--ll-text-3)', fontSize: 11 }}>{fmtAgo(row.last_seen || row.created_at)}</div>
              </Descriptions.Item>
              <Descriptions.Item label="当前状态"><Tag color={statusColor}>{statusText}</Tag></Descriptions.Item>
              {row.acked_by && <Descriptions.Item label="处置人">{row.acked_by}</Descriptions.Item>}
              {row.acked_at && <Descriptions.Item label="处置时间">{fmtTime(row.acked_at)}</Descriptions.Item>}
            </Descriptions>
          </Card>

          <Card className="ll-card" size="small" title="规则与触发条件" style={{ marginTop: 12 }}>
            <div className="ll-detail-rule-name">{ruleName || '—'}</div>
            <div className="ll-detail-cond">{condText}</div>
            {cond && (
              <details className="ll-detail-json">
                <summary>查看原始条件 JSON</summary>
                <pre>{JSON.stringify(cond, null, 2)}</pre>
              </details>
            )}
          </Card>
        </Col>
      </Row>

      <Card className="ll-card" size="small" title="通知外送记录"
        extra={<Text type="secondary" style={{ fontSize: 11.5 }}>{deliveries.length} 次尝试</Text>}>
        {deliveries.length ? (
          <Table size="small" rowKey="id" pagination={false} dataSource={deliveries}
            columns={[
              { title: '时间', dataIndex: 'created_at', width: 160, render: (v) => <Text className="ll-mono" style={{ fontSize: 12 }}>{v}</Text> },
              { title: '策略', dataIndex: 'policy_id', width: 90, render: (v) => `#${v}` },
              { title: '渠道', dataIndex: 'channel_id', width: 90, render: (v) => `#${v}` },
              { title: '结果', dataIndex: 'status', width: 90, render: (v) => <Tag color={v === 'sent' ? 'green' : v === 'failed' ? 'red' : 'default'}>{v === 'sent' ? '已送达' : v === 'failed' ? '失败' : v}</Tag> },
              { title: '内容 / 错误', dataIndex: 'payload', render: (v, r) => (
                <div>
                  <div style={{ whiteSpace: 'pre-wrap', fontSize: 12, wordBreak: 'break-all' }}>{v}</div>
                  {r.error && <div style={{ color: '#dc2626', fontSize: 11.5, marginTop: 3 }}>{r.error}</div>}
                </div>
              ) }
            ]} />
        ) : <Empty description="这条记录没有触发任何外送策略" image={Empty.PRESENTED_IMAGE_SIMPLE} />}
      </Card>
    </Space>
  )
}

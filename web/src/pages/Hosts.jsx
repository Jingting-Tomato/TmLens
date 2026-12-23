import React, { useEffect, useMemo, useRef, useState } from 'react'
import { Card, Table, Tag, Input, Space, Button, Progress, App as AntApp, Typography, Tooltip, Empty, Alert } from 'antd'
import { ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import { useNavigate } from 'react-router-dom'
import { api, fmtAgo, editionLabel } from '../api'
import OSLogo from '../components/OSLogo'

const { Text } = Typography

function MiniBar({ value, suffix = '%' }) {
  const v = Number(value || 0)
  const color = v >= 90 ? '#dc2626' : v >= 75 ? '#f59e0b' : '#2563eb'
  return (
    <div style={{ width: '100%', minWidth: 52, textAlign: 'center' }}>
      <div style={{ fontSize: 12, fontWeight: 600, color, lineHeight: 1.5, fontVariantNumeric: 'tabular-nums' }}>
        {v.toFixed(1)}{suffix}
      </div>
      <div className="ll-bar" style={{ height: 5 }}><i style={{ width: `${Math.min(100, v)}%`, background: color }} /></div>
    </div>
  )
}

// 离线超过 3 分钟的主机不再显示 CPU / 内存 —— 那几个数字是上一轮的残值，
// 摆在「离线」旁边会让人误以为还在采样。主机本身仍然留在列表里。
const HEARTBEAT_MS = 3 * 60 * 1000
function isLive(h) {
  if (h.status === 'online') return true
  const t = h.last_seen ? new Date(h.last_seen).getTime() : 0
  return t > 0 && Date.now() - t < HEARTBEAT_MS
}
const dash = <span style={{ color: '#cbd5e1', fontSize: 12 }}>—</span>

const metricCell = (v, r) => {
  if (r.mode === 'syslog') return <span style={{ color: '#cbd5e1', fontSize: 12 }}>仅日志</span>
  return isLive(r) ? <MiniBar value={v} /> : dash
}

export default function Hosts() {
  const [data, setData] = useState({ items: [], license: {} })
  const [loading, setLoading] = useState(true)
  const [keyword, setKeyword] = useState('')
  const navigate = useNavigate()
  const { message } = AntApp.useApp()

  const load = async (silent) => {
    if (!silent) setLoading(true)
    try {
      setData(await api('/hosts'))
    } catch (e) {
      message.error(e.message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load()
    const t = setInterval(() => load(true), 15000)
    return () => clearInterval(t)
  }, [])

  // 只要在资产里开了主机监控（Agent / SNMP），这台机器就一直在列表里，
  // 离线只是不显示 CPU / 内存 / 运行时长，不会整行消失。
  const rows = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    const list = data.items || []
    if (!kw) return list
    return list.filter((h) =>
      [h.hostname, h.ip, h.os_name, h.os, h.asset_code].join(' ').toLowerCase().includes(kw))
  }, [data.items, keyword])
  const liveCount = (data.items || []).filter(isLive).length

  // 表格按视口剩余高度铺满：只有一台主机时卡片也不会在一行下面突然截断，
  // 行多了则在表格内部滚动，分页与页脚始终贴在卡片底部，整页不再出现第二条滚动条。
  const tableRef = useRef(null)
  const [bodyY, setBodyY] = useState(0)
  useEffect(() => {
    const el = tableRef.current
    if (!el) return
    const calc = () => {
      const top = el.getBoundingClientRect().top
      const head = el.querySelector('.ant-table-header')
      const headH = head ? head.getBoundingClientRect().height : 39
      const pager = el.querySelector('.ant-pagination')
      const pagerH = pager ? pager.getBoundingClientRect().height + 18 : 0
      const foot = el.querySelector('.ll-hosts-foot')
      const footH = foot ? foot.getBoundingClientRect().height : 0
      // 与日志/事件/安全/资产页统一：卡片下沿距视口底部 24px
      setBodyY(Math.max(180, Math.round(window.innerHeight - top - headH - pagerH - footH - 24)))
    }
    calc()
    window.addEventListener('resize', calc)
    let ro
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(calc)
      ro.observe(el)
    }
    return () => {
      window.removeEventListener('resize', calc)
      if (ro) ro.disconnect()
    }
  }, [rows.length, loading])

  const lic = data.license || {}
  // 额度用的是全量资产数（含 syslog 接入），不是当前表格里的可监控主机数
  const usedAssets = lic.used ?? data.items.length
  const full = lic.max_hosts && usedAssets >= lic.max_hosts

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      {full && (
        <Alert
          type="warning" showIcon
          message={`已达到 ${lic.max_hosts} 台资产上限（当前 ${editionLabel(lic.edition)}）`}
          description="新增主机与 syslog 设备接入都会被拒绝。请移除不再使用的资产，或在「平台管理」中导入商业授权以提升上限。"
        />
      )}
      <Card className="ll-card" size="small">
        <Space wrap style={{ justifyContent: 'space-between', width: '100%' }}>
          <Space wrap>
            <Input
              prefix={<SearchOutlined />} allowClear placeholder="搜索资产名称 / IP / 系统"
              style={{ width: 260 }} value={keyword} onChange={(e) => setKeyword(e.target.value)}
            />
            <Text type="secondary" style={{ fontSize: 12 }}>
              在监控 {data.items.length} 台 · 已用资产 {usedAssets}{lic.max_hosts ? ` / ${lic.max_hosts}` : ''} 台，
              在线 {liveCount} 台{data.items.length > liveCount ? `，离线 ${data.items.length - liveCount} 台` : ''}
            </Text>
          </Space>
          <Button icon={<ReloadOutlined />} onClick={() => load()} loading={loading}>刷新</Button>
        </Space>
      </Card>

      <div ref={tableRef} style={{ width: '100%', '--ll-tbl-h': `${bodyY || 180}px` }}>
      <Card className="ll-card ll-hosts-card" size="small" styles={{ body: { padding: 0 } }}>
        <Table
          size="small"
          rowKey="id"
          loading={loading}
          dataSource={rows}
          scroll={{ x: 'max-content', y: bodyY || undefined }}
          pagination={{ pageSize: 20, hideOnSinglePage: true, showSizeChanger: false }}
          locale={{
            emptyText: keyword.trim()
              ? <Empty description={`没有匹配「${keyword.trim()}」的主机`} />
              : <Empty description="还没有开启主机监控的资产。安装 Agent 或启用 SNMP 后，资产才会出现在这里；其他资产仅支持日志审计" />
          }}
          onRow={(r) => ({ onClick: () => navigate(`/hosts/${r.id}`), style: { cursor: 'pointer' } })}
          columns={[
            {
              title: '状态', dataIndex: 'status', width: 84,
              render: (_, r) => {
                const on = isLive(r)
                const br = r.agent_state?.breaker
                return (
                  <span style={{ display: 'inline-flex', flexDirection: 'column', gap: 2, alignItems: 'center' }}>
                    <span>
                      <i className={`ll-dot ${on ? 'on' : 'off'}`} />
                      <span style={{ fontSize: 12, color: on ? '#16a34a' : '#94a3b8' }}>
                        {on ? '在线' : '离线'}
                      </span>
                    </span>
                    {br?.open && (
                      <Tooltip title={`${({ cpu: 'CPU', mem: '内存', net: '网络' })[br.reason] || '负载'} ${br.value ?? '-'}% 超过阈值 ${br.limit ?? '-'}%，已暂停日志上报`}>
                        <Tag color="red" bordered={false} style={{ fontSize: 10, lineHeight: '15px', marginInlineEnd: 0 }}>
                          熔断中
                        </Tag>
                      </Tooltip>
                    )}
                  </span>
                )
              }
            },
            {
              // 名称与编号拆开：名称不再加粗，允许折行，尽量把长机器名显示全
              title: '资产名称', dataIndex: 'hostname', width: 268, align: 'left',
              render: (v, r) => (
                <a className="ll-log-host" title={v} onClick={() => navigate(`/hosts/${r.id}`)}
                  style={{
                    fontSize: 12.5, fontWeight: 400, color: '#2563eb', lineHeight: 1.35,
                    display: 'block', whiteSpace: 'normal', wordBreak: 'break-word', textAlign: 'left'
                  }}>{v}</a>
              )
            },
            {
              title: 'IP', dataIndex: 'ip', width: 132,
              render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v || '-'}</span>
            },
            {
              title: '操作系统', dataIndex: 'os_name', width: 208,
              render: (v, r) => (
                <Space size={8} style={{ whiteSpace: 'nowrap' }}>
                  <OSLogo os={r.os} osName={v} size={15} />
                  <span style={{ fontSize: 12, whiteSpace: 'nowrap' }}>{v || r.os}</span>
                  <Tooltip title={`原始架构：${r.arch || '-'}`}>
                    <Tag bordered={false} style={{ fontSize: 11, marginInlineEnd: 0 }}>{archLabel(r.arch)}</Tag>
                  </Tooltip>
                </Space>
              )
            },
            {
              title: '接入方式', dataIndex: 'mode', width: 92,
              render: (v) => {
                const map = {
                  agent: { label: 'Agent', color: 'blue' },
                  snmp: { label: 'SNMP', color: 'green' },
                  syslog: { label: 'syslog', color: 'gold' },
                  agentless: { label: '扫描', color: 'default' }
                }
                const it = map[v] || { label: v || '-', color: 'default' }
                return <Tag bordered={false} color={it.color} style={{ fontSize: 11 }}>{it.label}</Tag>
              }
            },
            { title: 'CPU', dataIndex: 'cpu_pct', width: 70, render: metricCell },
            { title: '内存', dataIndex: 'mem_pct', width: 70, render: metricCell },
            {
              title: '运行时长', dataIndex: 'uptime_s', width: 92,
              render: (v, r) => (isLive(r) ? <span className="ll-uptime-chip">{fmtUptime(v)}</span> : dash)
            },
            {
              title: '最后心跳', dataIndex: 'last_seen', width: 100,
              render: (v) => <span style={{ fontSize: 12, color: '#64748b' }}>{fmtAgo(v)}</span>
            },
            {
              title: '资产编号', dataIndex: 'asset_code', width: 142,
              render: (v) => <span className="ll-mono" style={{ fontSize: 11.5, color: '#64748b' }}>{v || '-'}</span>
            }
          ].map((c) => ({ align: 'center', ...c }))}
        />
        <div className="ll-hosts-foot">
          <span>
            共 {rows.length} 台{keyword.trim() ? `（已按「${keyword.trim()}」筛选）` : ''}
            {rows.length !== (data.items || []).length ? ` · 全部 ${data.items.length} 台` : ''}
          </span>
        </div>
      </Card>
      </div>
    </Space>
  )
}

export function archLabel(v) {
  const s = String(v || '').toLowerCase()
  if (!s) return '-'
  if (/x86_64|amd64|x64|i[3-6]86/.test(s)) return 'X86'
  if (/aarch64|arm64|armv/.test(s)) return 'ARM'
  return String(v)
}

function fmtUptime(sec) {
  const s = Number(sec || 0)
  if (!s) return '-'
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (d > 0) return `${d}天 ${h}时`
  if (h > 0) return `${h}时 ${m}分`
  return `${m}分`
}

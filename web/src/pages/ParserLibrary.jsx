import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  Card, Table, Tag, Button, Space, Modal, Form, Input, Select, Switch,
  Alert, Typography, Tooltip, Popconfirm, App as AntApp, Row, Col, InputNumber, AutoComplete, Tabs, Segmented, Empty,
  Pagination, Upload
} from 'antd'
import {
  PlusOutlined, ReloadOutlined, EditOutlined, DeleteOutlined, CopyOutlined,
  ExperimentOutlined, BookOutlined, UnorderedListOutlined, AppstoreOutlined,
  FolderOutlined, FolderOpenOutlined, ImportOutlined, ExportOutlined, DownloadOutlined, InboxOutlined,
  RightOutlined, DownOutlined
} from '@ant-design/icons'
import { api, BASE, getUser, getToken, fmtAgo, CATEGORY_LABEL, CATEGORY_TAG, TAG_LABEL, TAG_TAG, fieldLabel, eventLabel, FIELD_LABELS, setFieldLabels, LOG_LEVEL_LABEL, logToRisk, riskToLog } from '../api'
import { DualLevelHelp, logFallbackHint } from '../components/LevelHelp'
import { useI18n } from '../i18n'
import { useSearchParams } from 'react-router-dom'
import CatalogPanel from './CatalogPanel'
import AssetRuleAdjust from '../components/AssetRuleAdjust'
import { RuleInfoModal } from '../components/RuleInfo'
import { CATEGORY_OPTS, TAG_OPTS, STD_FIELD_OPTS } from '../components/RuleEditModal'
import { RuleWorkbenchModal } from '../components/ParseMatchWorkbench'
import HelpTip from '../components/HelpTip'

const { Text, Paragraph } = Typography
const { TextArea } = Input

// 规则库管理：规则 + 自定义字段字典，放在「系统」组下。
// 规则可指定只对某些登记日志源生效；字段字典覆盖前端内置的中文显示名。
export default function ParserLibrary() {
  const { message } = AntApp.useApp()
  const { t, lang } = useI18n()
  const [searchParams, setSearchParams] = useSearchParams()
  const isAdmin = getUser()?.role === 'admin'
  const [data, setData] = useState({ items: [], stats: {}, loaded: 0 })
  const [loading, setLoading] = useState(false)
  const [kw, setKw] = useState('')
  const [vendor, setVendor] = useState('')
  // 列表自己管分页：厂商列要跨行合并，分组一旦被页码切断就会露半边单元格
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(15)
  const [tags, setTags] = useState([])
  const [onlyOn, setOnlyOn] = useState(false)
  const [edit, setEdit] = useState(null)
  const [busy, setBusy] = useState(false)
  const [testOpen, setTestOpen] = useState(false)
  const [sources, setSources] = useState([])
  const [fields, setFields] = useState([])
  const [catVendors, setCatVendors] = useState([])
  const [hosts, setHosts] = useState([])
  // 顶部四块统计只属于「解析规则」，切到字段字典/资产标识时不占地方。
  const [tab, setTab] = useState(() => searchParams.get('tab') || 'rules')
  // 规则视图：文件夹（默认）/ 列表 / 卡片。
  // 文件夹视图把规则收进一个个厂商文件夹：既能点箭头就地展开、也能点文件夹名进去看全量，
  // 是维护规则库的主入口；列表把规则摊平方便逐条筛选，卡片按厂商归堆看规模。
  const [viewMode, setViewMode] = useState(() => {
    try {
      const v = localStorage.getItem('ll_parser_view')
      return v === 'list' || v === 'card' ? v : 'folder'
    } catch { return 'folder' }
  })
  const [drillVendor, setDrillVendor] = useState('')
  // 列表视图：折叠的厂商组；文件夹视图：展开的厂商文件夹。两套状态分开，互不干扰。
  const [folded, setFolded] = useState(() => new Set())
  const [expandedFolders, setExpandedFolders] = useState(() => new Set())
  // 规则详情：点一行或从日志详情跳过来时打开，先看清「是哪一条」，再决定改不改
  const [ruleInfo, setRuleInfo] = useState(null)
  const [focusKey, setFocusKey] = useState('')
  // 规则包导入导出：把厂商 syslog 文档和模板一起交给 AI，产出的 JSON 直接导入即可。
  const [bundleOpen, setBundleOpen] = useState(false)
  const [bundleText, setBundleText] = useState('')
  const [bundleDry, setBundleDry] = useState(true)
  const [bundleReport, setBundleReport] = useState(null)
  const [bundleBusy, setBundleBusy] = useState(false)

  const downloadBundle = async (path, name) => {
    try {
      const r = await fetch(`${BASE}/api${path}`, { headers: { Authorization: `Bearer ${getToken()}` } })
      if (!r.ok) throw new Error(`下载失败 ${r.status}`)
      const blob = await r.blob()
      const a = document.createElement('a')
      a.href = URL.createObjectURL(blob)
      a.download = name
      a.click()
      URL.revokeObjectURL(a.href)
    } catch (e) { message.error(e.message) }
  }

  const doImport = async () => {
    let body
    try { body = JSON.parse(bundleText) } catch (e) { return message.error('JSON 解析失败：' + e.message) }
    setBundleBusy(true)
    try {
      const r = await api('/parsers/import', { method: 'POST', body: { bundle: body, dry_run: bundleDry } })
      setBundleReport(r)
      if (!bundleDry) { load(); if (r.created + r.updated) message.success(r.message) }
    } catch (e) { message.error(e.message) } finally { setBundleBusy(false) }
  }

  const onBundleFile = (file) => {
    const reader = new FileReader()
    reader.onload = () => setBundleText(String(reader.result || ''))
    reader.readAsText(file)
    return false
  }

  const loadCatalogVendors = () => api('/catalog?kind=vendor')
    .then((d) => setCatVendors((d.items || []).map((v) => v.name)))
    .catch(() => {})

  const load = () => {
    setLoading(true)
    api('/parsers').then(setData).catch((e) => message.error(e.message)).finally(() => setLoading(false))
  }
  const loadFields = () => api('/parser-fields').then((d) => {
    setFields(d.items || [])
    setFieldLabels(d.items || [])
  }).catch((e) => message.error(e.message))
  useEffect(() => {
    load()
    loadFields()
    loadCatalogVendors()
    api('/syslog/sources').then((d) => setSources((d.sources || []).filter((s) => s.id))).catch(() => {})
    api('/hosts?scope=all').then((d) => setHosts(d.items || [])).catch(() => {})
  }, [])

  // 从别处带 ?rule= 跳过来：先打开规则详情并高亮命中那一行，
  // 找不到也照实说明（内置解析器不在库里），不再静默停在列表上。
  useEffect(() => {
    const target = searchParams.get('rule')
    if (!target || ruleInfo) return
    // 首帧 data 还是空数组，等规则真正加载完再判断「有没有这条」，否则会把库内规则误判成不存在
    if (!(data.items || []).length) return
    const bare = String(target).replace(/^builtin:/, '')
    const found = (data.items || []).find((r) => r.key === target || r.key === bare || String(r.id) === target)
    setRuleInfo({ ruleKey: target, ruleName: found?.name || target, rule: found || null })
    setFocusKey(found?.key || '')
    setSearchParams({}, { replace: true })
  }, [data, searchParams, ruleInfo])

  const vendors = useMemo(() => {
    const s = new Set(catVendors)
    ;(data.items || []).forEach((r) => r.vendor && s.add(r.vendor))
    return [...s].sort()
  }, [data, catVendors])
  // 设备/型号也从库里已有规则聚合出来，工作台里既能选也能新建。
  const devices = useMemo(() => {
    const s = new Set()
    ;(data.items || []).forEach((r) => r.device && s.add(r.device))
    return [...s].sort()
  }, [data])
  const models = useMemo(() => {
    const s = new Set()
    ;(data.items || []).forEach((r) => r.model && s.add(r.model))
    return [...s].sort()
  }, [data])

  // 按厂商汇总：规则数 / 启用数 / 涉及的用途标签，供厂商卡片墙下钻。
  const vendorCards = useMemo(() => {
    const m = new Map()
    ;(data.items || []).forEach((r) => {
      const name = (r.vendor || '').trim() || '未分类'
      if (!m.has(name)) m.set(name, { name, total: 0, enabled: 0, tags: new Set(), events: new Set() })
      const c = m.get(name)
      c.total++
      if (r.enabled) c.enabled++
      ;(r.tags || []).forEach((tg) => c.tags.add(tg))
      if (r.event) c.events.add(r.event)
    })
    return [...m.values()].sort((a, b) => b.total - a.total || a.name.localeCompare(b.name, 'zh'))
  }, [data])

  const rows = useMemo(() => {
    const k = kw.trim().toLowerCase()
    const filtered = (data.items || []).filter((r) => {
      if (onlyOn && !r.enabled) return false
      if (vendor && r.vendor !== vendor) return false
      if (drillVendor && ((r.vendor || '').trim() || '未分类') !== drillVendor) return false
      if (tags.length && !tags.every((t) => (r.tags || []).includes(t))) return false
      if (!k) return true
      return [r.name, r.vendor, r.device, r.os_name, r.os_version, r.model, r.event, r.key, r.note, r.pattern, r.sample]
        .join(' ').toLowerCase().includes(k)
    })
    // 按厂商排序，让同一厂商的规则连续排在一起，方便按厂商浏览。
    return filtered.slice().sort((a, b) => {
      const va = (a.vendor || '未分类').trim()
      const vb = (b.vendor || '未分类').trim()
      if (va !== vb) return va.localeCompare(vb, 'zh')
      return (a.priority || 999) - (b.priority || 999)
    })
  }, [data, kw, vendor, tags, onlyOn, drillVendor])

  const vendorOf = (r) => (r.vendor || '').trim() || '未分类'

  // 文件夹视图：每个厂商一个文件夹，沿用上面的搜索 / 标签 / 只看启用筛选结果。
  const folderGroups = useMemo(() => {
    const m = new Map()
    rows.forEach((r) => {
      const v = vendorOf(r)
      if (!m.has(v)) m.set(v, { name: v, items: [], tags: new Set() })
      const g = m.get(v)
      g.items.push(r)
      ;(r.tags || []).forEach((tg) => g.tags.add(tg))
    })
    return [...m.values()].sort((a, b) => a.name.localeCompare(b.name, 'zh'))
  }, [rows])

  // 折叠的厂商整组不参与分页，否则「折叠了却还占着当页的位置」看着像丢数据。
  const shownRows = useMemo(
    () => rows.filter((r) => !folded.has(vendorOf(r))),
    [rows, folded]
  )

  // 当前页内按厂商插组头：组头是「文件夹」，点是折叠/展开；
  // 一个厂商被页切开时，下一页不再重复插组头（行内仍带厂商名）。
  const paged = useMemo(() => {
    const start = (page - 1) * pageSize
    const slice = shownRows.slice(start, start + pageSize)
    const stat = new Map()
    rows.forEach((r) => {
      const v = vendorOf(r)
      const c = stat.get(v) || { total: 0, on: 0 }
      c.total++
      if (r.enabled) c.on++
      stat.set(v, c)
    })
    const out = []
    let last = null
    for (const r of slice) {
      const v = vendorOf(r)
      if (v !== last) {
        const c = stat.get(v) || { total: 0, on: 0 }
        out.push({ id: `g:${v}:${start}`, _group: v, _total: c.total, _on: c.on })
        last = v
      }
      out.push(r)
    }
    return out
  }, [shownRows, rows, page, pageSize])

  // 换筛选条件就回到第一页，避免停在已被筛空的页码上
  useEffect(() => { setPage(1) }, [kw, vendor, tags, onlyOn, drillVendor])

  // 带上规则跳过来时，翻到它所在的那一页并滚到眼前：
  // 规则库上百条，只高亮不翻页等于没定位。
  useEffect(() => {
    if (!focusKey) return
    const idx = rows.findIndex((r) => r.key === focusKey)
    if (idx >= 0) setPage(Math.floor(idx / pageSize) + 1)
  }, [focusKey, rows, pageSize])
  useEffect(() => {
    if (!focusKey) return
    const el = document.querySelector('.ll-parser-table tr.is-focus')
    if (el) el.scrollIntoView({ block: 'center', behavior: 'smooth' })
  }, [focusKey, page, paged])

  const toggleFold = (v) => setFolded((prev) => {
    const next = new Set(prev)
    if (next.has(v)) next.delete(v); else next.add(v)
    return next
  })

  const toggleFolder = (v) => setExpandedFolders((prev) => {
    const next = new Set(prev)
    if (next.has(v)) next.delete(v); else next.add(v)
    return next
  })

  const toggle = async (r, on) => {
    try {
      await api(`/parsers/${r.id}/toggle`, { method: 'POST', body: { enabled: on } })
      setData((d) => ({ ...d, items: d.items.map((x) => (x.id === r.id ? { ...x, enabled: on } : x)) }))
    } catch (e) { message.error(e.message) }
  }

  const save = async (v) => {
    setBusy(true)
    try {
      // 表单只暴露新的日志等级；内部 risk 由它折回，避免旧字段下架后走 Go 零值 0（流水级）。
      // log_level=-1 表示自动推导，risk 也交给自动推导。
      const body = {
        ...v,
        risk: v.log_level >= 0 ? logToRisk(v.log_level) : -1,
        sec_enabled: !!v.sec_enabled,
        // 安全等级不再是独立字段：开关只决定是否参与安全判定，档位由日志等级推导。
        sec_level: -1
      }
      if (edit?.id) {
        await api(`/parsers/${edit.id}`, { method: 'PUT', body })
      } else {
        await api('/parsers', { method: 'POST', body })
      }
      message.success('已保存，规则立即生效')
      setEdit(null)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const clone = (r) => {
    const { id, key, builtin, code_driven, hits, last_hit, enabled, ...rest } = r
    setEdit({ ...rest, name: `${r.name}（副本）`, priority: (r.priority || 200) + 1 })
  }

  const remove = async (r) => {
    try {
      await api(`/parsers/${r.id}`, { method: 'DELETE' })
      message.success('已删除')
      load()
    } catch (e) { message.error(e.message) }
  }

  const sourceLabel = (ids) => {
    if (!ids || ids.length === 0) return <Tag color="green">全部日志源</Tag>
    const names = ids.map((id) => sources.find((s) => s.id === id)?.name || `#${id}`)
    return (
      <Tooltip title={names.join('、')}>
        <Tag color="blue">{names.length === 1 ? names[0] : `指定 ${names.length} 个日志源`}</Tag>
      </Tooltip>
    )
  }

  const st = data.stats || {}
  const cols = [
    {
      title: t('parser.col.rule'), dataIndex: 'name', width: 340,
      render: (v, r) => {
        // 厂商文件夹：一行独占整行，点一下折叠/展开这一组
        if (r._group) {
          const isFolded = folded.has(r._group)
          return (
            <div className="ll-pg-head" onClick={() => toggleFold(r._group)}>
              <span className="ll-pg-ico">{isFolded ? <FolderOutlined /> : <FolderOpenOutlined />}</span>
              <span className="ll-pg-name">{r._group}</span>
              <span className="ll-pg-n">{r._total} 条 · 启用 {r._on}</span>
              <span className="ll-pg-fold">{isFolded ? '展开' : '收起'}</span>
            </div>
          )
        }
        return (
          <div style={{ lineHeight: 1.4 }}>
            <div style={{ fontWeight: 500 }}>
              {v}
              {r.pattern_override && (
                <Tooltip title="这条规则的正则被改写过，解析期优先按改写后的正则命中；在编辑弹窗里可以「恢复默认」">
                  <Tag style={{ marginLeft: 6, fontSize: 10, lineHeight: '16px' }} color="gold">已改写</Tag>
                </Tooltip>
              )}
              {!r.pattern_override && r.edited && (
                <Tooltip title="这条规则被调过（名称 / 等级 / 归类 / 标签 / 摘要）">
                  <Tag style={{ marginLeft: 6, fontSize: 10, lineHeight: '16px' }} color="blue">已调整</Tag>
                </Tooltip>
              )}
            </div>
            <div style={{ color: '#94a3b8', fontSize: 11.5 }}>
              {r.device || ''}
              {r.os_name ? ` · ${r.os_name}` : ''}
              {r.os_version ? ` ${r.os_version}` : ''}
              {r.model ? ` · ${r.model}` : ''}
              {/* 规则都带厂商原文样例，鼠标放上去就能对一眼「这条规则认哪种日志」 */}
              {r.sample && (
                <Tooltip title={<span className="ll-mono" style={{ fontSize: 11.5 }}>{r.sample}</span>} placement="right">
                  <Tag style={{ marginLeft: 6, fontSize: 10, lineHeight: '16px', cursor: 'help' }}>示例</Tag>
                </Tooltip>
              )}
            </div>
          </div>
        )
      }
    },
    {
      title: t('parser.col.tags'), dataIndex: 'tags', width: 128,
      render: (v) => (v && v.length)
        ? <Space size={2} wrap>{v.map((x) => (
          <Tag key={x} color={TAG_TAG[x] || 'default'}>{TAG_LABEL[x] || x}</Tag>
        ))}</Space>
        : <span style={{ color: '#c0c7d0' }}>—</span>
    },
    {
      title: t('parser.col.category'), dataIndex: 'category', width: 80,
      render: (v) => <Tag color={CATEGORY_TAG[v] || 'default'}>{CATEGORY_LABEL[v] || v}</Tag>
    },
    {
      title: t('parser.col.event'), dataIndex: 'event', width: 140,
      render: (v) => <span className="ll-mono" style={{ fontSize: 11.5, color: '#475467' }}>{v ? `${eventLabel(v)}` : '-'}</span>
    },
    { title: t('parser.col.priority'), dataIndex: 'priority', width: 70 },
    {
      title: '生效日志源', dataIndex: 'source_ids', width: 140,
      render: (v) => sourceLabel(v)
    },
    {
      title: t('parser.col.hits'), dataIndex: 'hits', width: 110,
      render: (v, r) => (
        <Tooltip title={r.last_hit ? `${t('parser.lastHit')} ${fmtAgo(r.last_hit)}` : t('parser.noHit')}>
          <span style={{ fontSize: 12, color: v > 0 ? '#475467' : '#94a3b8' }}>
            {v > 0 ? Number(v).toLocaleString() : '—'}
          </span>
        </Tooltip>
      )
    },
    {
      title: t('parser.col.enabled'), dataIndex: 'enabled', width: 66,
      render: (v, r) => <Switch size="small" checked={v} disabled={!isAdmin} onChange={(on) => toggle(r, on)} />
    },
    {
      title: t('parser.col.op'), key: 'op', width: 130,
      render: (_, r) => (
        <Space size={2}>
          <Tooltip title="编辑正则 / 字段映射 / 摘要模板 / 名称 / 等级">
            <Button type="text" size="small" icon={<EditOutlined />} disabled={!isAdmin} onClick={() => setEdit(r)} />
          </Tooltip>
          <Tooltip title="克隆为自定义规则">
            <Button type="text" size="small" icon={<CopyOutlined />} disabled={!isAdmin} onClick={() => clone(r)} />
          </Tooltip>
          {!r.builtin && (
            <Popconfirm title="删除这条规则？" onConfirm={() => remove(r)}>
              <Button type="text" size="small" danger icon={<DeleteOutlined />} disabled={!isAdmin} />
            </Popconfirm>
          )}
        </Space>
      )
    }
  ]

  // 组头行要用整行宽度：第一列吃掉全部列宽，其余列让位（colSpan=0）
  const tableCols = cols.map((c, i) => ({
    ...c,
    onCell: (r) => (r._group
      ? { colSpan: i === 0 ? cols.length : 0 }
      : (c.onCell ? c.onCell(r) : {}))
  }))

  // 文件夹视图的顶层列：一行一个「厂商文件夹」，点名字进文件夹、点左侧箭头就地展开。
  const folderCols = [
    {
      title: '厂商文件夹', dataIndex: 'name',
      render: (v, g) => (
        <span className="ll-folder-line">
          {/* 名字本身是进入文件夹的入口；展开交给 Table 行首的箭头，两个动作互不干扰 */}
          <button type="button" className="ll-folder-name" onClick={() => setDrillVendor(v)} title={`进入 ${v} 文件夹`}>{v}</button>
          <span className="ll-folder-n">{g.items.length} 条规则</span>
        </span>
      )
    },
    {
      title: '启用', dataIndex: 'on', width: 90,
      render: (v, g) => <span className="ll-folder-on">{v}/{g.items.length} 已启用</span>
    },
    {
      title: '用途标签', dataIndex: 'tags', width: 200,
      render: (_, g) => g.tags.size
        ? <Space size={2} wrap>{[...g.tags].map((tg) => <Tag key={tg} color={TAG_TAG[tg] || 'default'}>{TAG_LABEL[tg] || tg}</Tag>)}</Space>
        : <span style={{ color: '#c0c7d0' }}>—</span>
    },
    {
      title: '操作', key: 'op', width: 110,
      render: (_, g) => (
        <Button type="link" size="small" onClick={() => setDrillVendor(g.name)}>进入文件夹 <RightOutlined /></Button>
      )
    }
  ]

  // 展开文件夹后，就地列出该厂商的规则（复用规则列，去掉组头那种 colSpan 处理）。
  const folderExpanded = (g) => (
    <Table
      className="ll-parser-table ll-folder-sub"
      size="small" rowKey="id" dataSource={g.items} columns={cols} pagination={false}
      rowClassName={(r) => (focusKey && r.key === focusKey ? 'is-focus' : '')}
      onRow={(r) => ({
        onClick: (e) => {
          if (e.target.closest('button, a, .ant-switch, .ant-tag-close-icon, input')) return
          setRuleInfo({ ruleKey: r.key, ruleName: r.name, rule: r })
          setFocusKey(r.key)
        }
      })}
    />
  )

  return (
    // ll-parser-page：告诉全局「表格页撑满视口」样式跳过本页。
    // 规则库卡片里是工具栏 + 提示 + 表格多块内容，被 flex:1 竖向拉伸后按钮会竖排居中。
    <Space direction="vertical" size={14} className="ll-parser-page" style={{ width: '100%' }}>
      <Tabs className="ll-tabs" activeKey={tab}
        onChange={(k) => { setTab(k); setSearchParams(k === 'rules' ? {} : { tab: k }, { replace: true }) }}
        items={[
        {
          key: 'rules', label: '解析规则', children: (
      <>
          <Row gutter={[12, 12]} style={{ marginBottom: 14 }}>
            {[
              { k: '内置规则', v: st.builtin || 0, s: st.code_driven ? `含解析器 ${st.code_driven} 条 · 均可编辑` : '随版本升级同步' },
              { k: '自定义', v: st.custom || 0, s: '现场适配用' },
              { k: '已启用', v: st.enabled || 0, s: `共 ${st.total || 0} 条` },
              { k: '内存生效', v: data.loaded || 0, s: '保存即热更新' }
            ].map((c) => (
              <Col xs={12} md={6} key={c.k}>
                <div className="ll-stat ll-stat-compact">
                  <div className="label">{c.k}</div>
                  <div className="value">{c.v}</div>
                  <div className="hint">{c.s}</div>
                </div>
              </Col>
            ))}
          </Row>

      <Card className="ll-card" size="small" title={<Space size={10}><ExperimentOutlined /><span>{t('parser.title')}</span></Space>}
        extra={<Space><Text type="secondary" style={{ fontSize: 12 }}>按优先级从小到大匹配，首条命中生效</Text></Space>}>
        <Space style={{ marginBottom: 12 }} wrap>
          <Segmented value={viewMode}
            onChange={(v) => {
              setViewMode(v); setDrillVendor('')
              try { localStorage.setItem('ll_parser_view', v) } catch { /* 隐私模式忽略 */ }
            }}
            options={[
              { value: 'folder', label: '文件夹', icon: <FolderOutlined /> },
              { value: 'list', label: '列表', icon: <UnorderedListOutlined /> },
              { value: 'card', label: '卡片', icon: <AppstoreOutlined /> }
            ]} />
          <Input.Search
            allowClear placeholder="搜规则名 / 厂商 / 设备 / 系统 / 版本 / 事件 / 正则" style={{ width: 260 }}
            value={kw} onChange={(e) => setKw(e.target.value)}
          />
          <Select
            allowClear placeholder="厂商" style={{ width: 180 }} value={vendor || undefined}
            onChange={(v) => setVendor(v || '')}
            options={vendors.map((v) => ({ value: v, label: v }))}
          />
          <Select
            mode="multiple" allowClear placeholder="用途标签" style={{ minWidth: 170 }}
            value={tags} onChange={(v) => setTags(v || [])}
            options={TAG_OPTS}
          />
          <Space size={6}>
            <Switch size="small" checked={onlyOn} onChange={setOnlyOn} />
            <Text style={{ fontSize: 12 }}>只看启用</Text>
          </Space>
          <Button type="primary" icon={<PlusOutlined />} disabled={!isAdmin}
            onClick={() => setEdit({ category: 'app', tags: [], priority: 200, enabled: true, sec_enabled: false })}>
            新增规则
          </Button>
          <Button icon={<ImportOutlined />} disabled={!isAdmin} onClick={() => setBundleOpen(true)}>导入规则包</Button>
          <Button icon={<ExportOutlined />} onClick={() => downloadBundle('/parsers/export', `tmllens-rules-${new Date().toISOString().slice(0, 10)}.json`)}>导出</Button>
          <Button type="text" icon={<DownloadOutlined />} onClick={() => downloadBundle('/parsers/template', 'tmllens-rule-template.json')} title="下载标准格式模板，和厂商 syslog 文档一起交给 AI 生成规则">模板</Button>
          <Button icon={<ExperimentOutlined />} onClick={() => setTestOpen(true)}>试跑</Button>
          <Button type="text" icon={<ReloadOutlined />} onClick={load} />
        </Space>

        <div className="ll-inline-tip" style={{ marginBottom: 12 }}>
          规则按优先级从小到大匹配，首条命中生效
          <HelpTip title="规则库说明">
            <div style={{ lineHeight: 1.9 }}>
              命中后补全事件名、分类、级别，并把命名捕获组写进 fields。
              内置模板覆盖华为/H3C、Cisco、FortiGate、Palo Alto、Juniper、深信服、山石、天融信、绿盟、启明、锐捷、F5 等网络设备，
              以及 Nginx、Apache、Tomcat、MySQL、PostgreSQL、Redis、Docker、K8s、Postfix 等中间件。
              设备固件改了格式时，直接点开这条规则改正则——保存即生效，改错了「恢复默认」就回到内置口径。
              所有规则（包括随程序发布的解析器）都能改名称、厂商、系统型号、正则、字段映射、摘要模板与等级。
              某条规则只适用于特定设备时，在编辑弹窗里指定日志源即可，未指定则对所有日志源生效。
            </div>
          </HelpTip>
        </div>

        {/* 文件夹视图（默认）：一行一个厂商文件夹，点行首箭头就地展开规则，
            点文件夹名 /「进入文件夹」下钻到该厂商的完整规则列表（带分页、筛选）。 */}
        {viewMode === 'folder' && !drillVendor && (
          <Table
            className="ll-parser-table ll-folder-table"
            size="small" rowKey="name" dataSource={folderGroups}
            columns={folderCols} pagination={false} loading={loading}
            expandable={{
              expandedRowKeys: [...expandedFolders],
              onExpandedRowsChange: (keys) => setExpandedFolders(new Set(keys.map(String))),
              expandedRowRender: folderExpanded,
              expandIcon: ({ expanded, onExpand, record }) => (
                <button type="button" className="ll-folder-arrow"
                  onClick={(e) => { e.stopPropagation(); onExpand(record, e) }}
                  title={expanded ? '收起该文件夹' : '展开该文件夹'}>
                  {expanded ? <DownOutlined /> : <RightOutlined />}
                </button>
              )
            }}
            locale={{ emptyText: '没有匹配的规则文件夹' }}
          />
        )}

        {/* 卡片视图：按厂商下钻，先看规模再点进去看具体规则。 */}
        {viewMode === 'card' && !drillVendor && (
          <div className="ll-vendor-grid">
            {vendorCards.map((c) => (
              <button type="button" key={c.name} className="ll-vendor-card"
                onClick={() => setDrillVendor(c.name)}>
                <div className="ll-vc-top">
                  <span className="ll-vc-name">{c.name}</span>
                  <span className="ll-vc-count">{c.total} 条</span>
                </div>
                <div className="ll-vc-sub">启用 {c.enabled} · 事件 {c.events.size} 类</div>
                <div className="ll-vc-tags">
                  {c.tags.size
                    ? [...c.tags].map((tg) => <Tag key={tg} color={TAG_TAG[tg] || 'default'}>{TAG_LABEL[tg] || tg}</Tag>)
                    : <Text type="secondary" style={{ fontSize: 11 }}>普通记录</Text>}
                </div>
              </button>
            ))}
            {vendorCards.length === 0 && <Empty description="还没有厂商规则" />}
          </div>
        )}

        {(viewMode === 'list' || drillVendor) && (
          <>
            {drillVendor && (
              <div className="ll-drill-bar">
                <Button type="link" size="small" icon={<ReloadOutlined />} onClick={() => setDrillVendor('')}>
                  {viewMode === 'folder' ? '返回文件夹' : '返回厂商列表'}
                </Button>
                <Text strong style={{ fontSize: 13 }}>{drillVendor}</Text>
                <Text type="secondary" style={{ fontSize: 12 }}>· {rows.length} 条规则</Text>
              </div>
            )}
            {/* 下钻到单个厂商时厂商列没有信息量（顶栏已写明），先不显示 */}
            <Table
              className="ll-parser-table"
              size="small" rowKey="id" dataSource={paged} loading={loading}
              columns={tableCols}
              pagination={false}
              rowClassName={(r) => (focusKey && r.key === focusKey ? 'is-focus' : '')}
              onRow={(r) => r._group ? {} : ({
                onClick: (e) => {
                  // 行内的开关 / 按钮 / 链接各自有动作，不抢行点击
                  if (e.target.closest('button, a, .ant-switch, .ant-tag-close-icon, input')) return
                  setRuleInfo({ ruleKey: r.key, ruleName: r.name, rule: r })
                  setFocusKey(r.key)
                }
              })}
              locale={{ emptyText: '没有匹配的规则' }}
            />
            {rows.length > 0 && (
              <div className="ll-parser-pager">
                <Pagination
                  size="small" current={page} pageSize={pageSize} total={shownRows.length}
                  showSizeChanger pageSizeOptions={[15, 30, 50, 100]} showTotal={(n) => `共 ${n} 条`}
                  onChange={(p, ps) => { setPage(ps !== pageSize ? 1 : p); setPageSize(ps) }}
                />
              </div>
            )}
          </>
        )}

        {edit && (
          <RuleWorkbenchModal
            rule={edit} busy={busy} vendors={vendors} devices={devices} models={models}
            sources={sources} hosts={hosts}
            onClose={() => setEdit(null)} onOk={save}
          />
        )}
        {testOpen && <ParserTestModal sources={sources} onClose={() => setTestOpen(false)} />}
        <Modal
          open={bundleOpen} title="导入解析规则包" width={780}
          onCancel={() => setBundleOpen(false)}
          footer={<Space>
            <Button type="text" icon={<DownloadOutlined />}
              onClick={() => downloadBundle('/parsers/template', 'tmllens-rule-template.json')}>下载标准模板</Button>
            <span style={{ flex: 1 }} />
            <Button onClick={() => setBundleOpen(false)}>关闭</Button>
            <Button type="primary" loading={bundleBusy} disabled={!bundleText.trim()} onClick={doImport}>
              {bundleDry ? '试运行（不写库）' : '导入并生效'}
            </Button>
          </Space>}
        >
          <div className="ll-inline-tip" style={{ marginBottom: 12 }}>
            标准格式：把厂商 syslog 文档和「标准模板」一起交给 AI，产出的 JSON 直接贴进来即可
            <HelpTip title="导入规则包说明">
              按 key 增量更新：已有的规则会被覆盖（含随程序发布的规则，其正则作为改写口径），新 key 直接创建。
              建议先「试运行」看报告，确认无错再「导入并生效」。正则不合法等单条错误只跳过该条，不影响其它规则。
            </HelpTip>
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, marginBottom: 8 }}>
            <Upload accept=".json,application/json" showUploadList={false} beforeUpload={onBundleFile}>
              <Button size="small" icon={<InboxOutlined />}>选择 .json 文件</Button>
            </Upload>
            <Switch size="small" checked={bundleDry} onChange={setBundleDry} />
            <Text style={{ fontSize: 12 }}>试运行（只校验，不写库）</Text>
          </div>
          <Input.TextArea rows={12} className="ll-mono" value={bundleText}
            onChange={(e) => { setBundleText(e.target.value); setBundleReport(null) }}
            placeholder={'{\n  "format": "tmllens-parse-rules",\n  "version": 1,\n  "rules": [ ... ]\n}'} />
          {bundleReport && (
            <Alert style={{ marginTop: 12 }} type={bundleReport.errors?.length ? 'warning' : 'success'} showIcon
              message={bundleReport.message}
              description={<div style={{ fontSize: 12, maxHeight: 220, overflow: 'auto' }}>
                {(bundleReport.items || []).map((it) => (
                  <div key={it.key + it.action} style={{ padding: '1px 0' }}>
                    <Tag color={{ created: 'green', updated: 'blue', error: 'red', skipped: 'default' }[it.action] || 'default'}>{it.action}</Tag>
                    <span className="ll-mono">{it.key}</span>
                    {it.detail && <span style={{ color: '#b45309', marginLeft: 8 }}>{it.detail}</span>}
                  </div>
                ))}
              </div>} />
          )}
        </Modal>
        {ruleInfo && (
          <RuleInfoModal
            open
            ruleKey={ruleInfo.ruleKey}
            ruleName={ruleInfo.ruleName}
            fallback={ruleInfo.rule ? { category: ruleInfo.rule.category, event: ruleInfo.rule.event } : null}
            onClose={() => setRuleInfo(null)}
            onEdit={(r) => { setRuleInfo(null); if (r?.id) setEdit(r) }}
            onClone={(r) => { setRuleInfo(null); if (r?.id) clone(r) }}
          />
        )}
      </Card>
      </>
          )
        },
        {
          key: 'fields', label: '字段字典', children:
          <FieldDictPanel
            items={fields} isAdmin={isAdmin}
            onChanged={() => { loadFields(); load() }}
          />
        },
        {
          key: 'adjust', label: '资产级自定义解析', children:
          <AssetRuleAdjust isAdmin={isAdmin} />
        },
        {
          key: 'catalog', label: '资产标识', children:
          <CatalogPanel isAdmin={isAdmin} onChanged={loadCatalogVendors} />
        }
      ]} />
    </Space>
  )
}


// 字段字典：自定义 fields 里每个 key 在日志详情、试跑结果里的中文显示名。
function FieldDictPanel({ items, isAdmin, onChanged }) {
  const { message } = AntApp.useApp()
  const [kw, setKw] = useState('')
  const [edit, setEdit] = useState(null)
  const [busy, setBusy] = useState(false)
  const [importOpen, setImportOpen] = useState(false)
  const [importText, setImportText] = useState('')
  const [form] = Form.useForm()

  const builtinKeys = Object.keys(FIELD_LABELS)
  const rows = useMemo(() => {
    const k = kw.trim().toLowerCase()
    const custom = new Map((items || []).map((it) => [it.key, it]))
    const all = [
      ...builtinKeys.map((key) => ({ key, label: FIELD_LABELS[key], note: '', builtin: true, ...(custom.get(key) || {}) })),
      ...(items || []).filter((it) => !FIELD_LABELS[it.key])
    ]
    all.sort((a, b) => a.key.localeCompare(b.key))
    if (!k) return all
    return all.filter((it) => `${it.key} ${it.label} ${it.note || ''}`.toLowerCase().includes(k))
  }, [items, kw])

  const save = async (v) => {
    setBusy(true)
    try {
      await api('/parser-fields', { method: 'POST', body: v })
      message.success('已保存，字段显示名立即生效')
      setEdit(null)
      onChanged()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  const remove = async (it) => {
    try {
      await api(`/parser-fields/${encodeURIComponent(it.key)}`, { method: 'DELETE' })
      message.success('已删除，恢复默认显示名')
      onChanged()
    } catch (e) { message.error(e.message) }
  }

  const doImport = async () => {
    try {
      const d = await api('/parser-fields/import', { method: 'POST', body: { content: importText } })
      message.success(`已导入 ${d.imported} 条`)
      setImportOpen(false)
      setImportText('')
      onChanged()
    } catch (e) { message.error(e.message) }
  }

  const cols = [
    { title: '字段名（正则捕获组）', dataIndex: 'key', width: 220, render: (v) => <span className="ll-mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '显示名称', dataIndex: 'label', width: 160 },
    {
      title: <span>映射到标准字段 <Tooltip title="填写后，所有规则捕获组和 JSON 解析都把左侧字段名写成这里的目标字段；留空表示只改显示名"><span style={{ cursor: 'help' }}>ⓘ</span></Tooltip></span>,
      dataIndex: 'target_key', width: 180,
      render: (v) => v
        ? <Tag color="blue" className="ll-mono">{v}</Tag>
        : <Text type="secondary" style={{ fontSize: 12 }}>仅改显示名</Text>
    },
    { title: '说明', dataIndex: 'note', render: (v) => <Text type="secondary" style={{ fontSize: 12 }}>{v || '-'}</Text> },
    { title: '来源', dataIndex: 'builtin', width: 90, render: (v) => <Tag color={v ? 'default' : 'blue'}>{v ? '内置' : '自定义'}</Tag> },
    {
      title: '操作', key: 'op', width: 120,
      render: (_, r) => (
        <Space size={2}>
          <Button type="text" size="small" icon={<EditOutlined />} disabled={!isAdmin} onClick={() => setEdit(r)} />
          <Popconfirm title="删除后会恢复默认显示名，确定？" onConfirm={() => remove(r)}>
            <Button type="text" size="small" danger icon={<DeleteOutlined />} disabled={!isAdmin} />
          </Popconfirm>
        </Space>
      )
    }
  ]

  return (
    <Card className="ll-card" size="small"
      title={<Space size={10}><BookOutlined /><span>字段字典</span></Space>}
      extra={<Text type="secondary" style={{ fontSize: 12 }}>显示名 + 全局字段别名映射，改动后立即热更新</Text>}>
      <Space style={{ marginBottom: 12 }} wrap>
        <Input.Search allowClear placeholder="搜字段名 / 显示名" style={{ width: 240 }}
          value={kw} onChange={(e) => setKw(e.target.value)} />
        <Button type="primary" icon={<PlusOutlined />} disabled={!isAdmin}
          onClick={() => setEdit({ key: '', label: '', note: '', builtin: false })}>新增字段</Button>
        <Button icon={<CopyOutlined />} disabled={!isAdmin} onClick={() => setImportOpen(true)}>批量导入</Button>
      </Space>
      <div className="ll-inline-tip" style={{ marginBottom: 12 }}>
        字段名要与正则捕获组或 JSON key 一致
        <HelpTip title="字段字典说明">
          自定义显示名会覆盖内置中文名。「映射到标准字段」对所有规则生效，规则里单独配的字段映射优先级更高。
          批量导入每行一条：字段名,显示名,说明,映射到的标准字段（第四列可空）。例如 <code>srcip,源 IP,设备私有写法,src_ip</code>。
        </HelpTip>
      </div>
      <Table size="small" rowKey="key" columns={cols} dataSource={rows}
        pagination={{ pageSize: 15, size: 'small', showSizeChanger: true, showTotal: (n) => `共 ${n} 条` }}
        locale={{ emptyText: '没有匹配的字段' }} />
      {edit && (
        <Modal open title={edit.key ? `编辑字段 · ${edit.key}` : '新增字段'} width={520}
          onCancel={() => setEdit(null)} confirmLoading={busy} destroyOnClose
          onOk={async () => save(await form.validateFields())}>
          <FieldEditForm form={form} value={edit} />
        </Modal>
      )}
      {importOpen && (
        <Modal open title="批量导入字段字典" width={600} onCancel={() => setImportOpen(false)}
          onOk={doImport} okText="导入">
          <Text type="secondary" style={{ fontSize: 12 }}>每行一条：字段名,显示名,说明,映射到的标准字段（可空）。以 # 开头的行会被忽略。</Text>
          <TextArea rows={8} className="ll-mono" style={{ marginTop: 8 }}
            placeholder={'src_ip,源 IP,设备源地址,\nsrcip,源 IP,设备私有写法,src_ip\ncustom_field,自定义字段,现场私有字段,'}
            value={importText} onChange={(e) => setImportText(e.target.value)} />
        </Modal>
      )}
    </Card>
  )
}

function FieldEditForm({ form, value }) {
  useEffect(() => { form.setFieldsValue(value) }, [value, form])
  return (
    <Form form={form} layout="vertical" className="ll-form">
      <Form.Item name="key" label="字段名" rules={[{ required: true, message: '请填写字段名' }]}>
        <Input className="ll-mono" placeholder="src_ip" disabled={!!value.key} maxLength={64} />
      </Form.Item>
      <Form.Item name="label" label="显示名称" rules={[{ required: true, message: '请填写显示名称' }]}>
        <Input placeholder="源 IP" maxLength={40} />
      </Form.Item>
      <Form.Item name="target_key" label="映射到标准字段" tooltip="留空表示只改显示名；填写后解析时把这个字段名统一写成目标字段，对所有规则生效">
        <AutoComplete allowClear options={STD_FIELD_OPTS}
          filterOption={(v, opt) => `${opt?.value} ${opt?.label}`.toLowerCase().includes(v.toLowerCase())}
          placeholder="留空则不改名，例如 src_ip" />
      </Form.Item>
      <Form.Item name="note" label="说明">
        <Input placeholder="这个字段表示什么" maxLength={200} />
      </Form.Item>
    </Form>
  )
}

function ParserTestModal({ sources, onClose }) {
  const [msg, setMsg] = useState('')
  const [res, setRes] = useState(null)
  const [busy, setBusy] = useState(false)
  const [sourceID, setSourceID] = useState(null)
  const { message } = AntApp.useApp()

  const run = async () => {
    if (!msg.trim()) return message.warning('请粘贴一条原始日志')
    const src = sources.find((s) => s.id === sourceID)
    setBusy(true)
    try {
      setRes(await api('/parsers/test', { method: 'POST', body: {
        message: msg, source_id: sourceID || 0,
        src_ip: src?.match_ip ? String(src.match_ip).split(/[,;\s]/)[0] : '',
        hostname: src?.match_host ? String(src.match_host).split(/[,;\s]/)[0] : ''
      } }))
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  return (
    <Modal open title="解析试跑" width={760} onCancel={onClose} footer={null} destroyOnClose>
      <Text type="secondary" style={{ fontSize: 12 }}>
        把设备实际发过来的原文粘进来，看会命中哪条规则、提到什么字段。未启用的规则也会参与试跑。
        选定日志源后，只列出对该源生效的规则（含全局规则）。
      </Text>
      <Select allowClear showSearch optionFilterProp="label" style={{ width: '100%', marginTop: 8 }}
        placeholder="按日志源试跑（不选则试全部规则）" value={sourceID || undefined} onChange={(v) => setSourceID(v)}
        options={sources.map((s) => ({ value: s.id, label: s.name }))} />
      <TextArea
        rows={4} className="ll-mono" style={{ marginTop: 8 }}
        placeholder='例如：Jan  1 2024 12:00:00 FW-01 %%01SEC/4/POLICY_DENY(l):vsys="public",protocol=TCP,srcip=10.0.0.2,dstip=8.8.8.8'
        value={msg} onChange={(e) => setMsg(e.target.value)}
      />
      <Space style={{ marginTop: 10 }}>
        <Button type="primary" icon={<ExperimentOutlined />} onClick={run} loading={busy}>开始试跑</Button>
        <Text type="secondary" style={{ fontSize: 12 }}>优先按优先级从上往下试</Text>
      </Space>

      {res && (
        <div style={{ marginTop: 14 }}>
          {(res.hits || []).length === 0 && <Alert type="warning" showIcon message="没有任何规则命中，这条日志会走通用解析" />}
          {(res.hits || []).map((h, i) => (
            <Card key={i} size="small" className="ll-card" style={{ marginBottom: 10 }}
              title={<Space size={8}>
                <Tag color={i === 0 ? 'blue' : 'default'}>{i === 0 ? '首选命中' : `备选 ${i}`}</Tag>
                <span style={{ fontSize: 13 }}>{h.rule_name}</span>
                <Text type="secondary" style={{ fontSize: 11.5 }}>{h.vendor}</Text>
              </Space>}
            >
              <Space size={6} wrap style={{ marginBottom: 8 }}>
                {(h.tags || []).map((x) => (
                  <Tag key={x} color={TAG_TAG[x] || 'default'}>{TAG_LABEL[x] || x}</Tag>
                ))}
                <Tag color={CATEGORY_TAG[h.category] || 'default'}>{CATEGORY_LABEL[h.category] || h.category}</Tag>
                <Text type="secondary" style={{ fontSize: 12 }}>
                  事件归类：{h.event ? `${eventLabel(h.event)}（${h.event}）` : '-'}
                </Text>
              </Space>
              {Object.keys(h.field_map || {}).length > 0 && (
                <div className="ll-test-map">
                  字段映射：{Object.entries(h.field_map).map(([k, v]) => `${v} → ${k}`).join('、')}
                </div>
              )}
              {Object.keys(h.fields || {}).length > 0 && (
                <div style={{ fontSize: 12 }}>
                  {Object.entries(h.fields).map(([k, v]) => (
                    <Tooltip key={k} title={h.field_map?.[k] ? `原始字段：${h.field_map[k]}` : ''}>
                      <div style={{ display: 'flex', gap: 8, padding: '2px 0' }}>
                        <span style={{ color: '#2563eb', minWidth: 90 }}>
                          {fieldLabel(k)}{h.field_map?.[k] ? <span className="ll-mono" style={{ color: '#94a3b8' }}>（{h.field_map[k]}）</span> : null}
                        </span>
                        <span className="ll-mono" style={{ color: '#475467', wordBreak: 'break-all' }}>{v}</span>
                      </div>
                    </Tooltip>
                  ))}
                </div>
              )}
            </Card>
          ))}
          {res.parsed && (
            <Card size="small" className="ll-card" title="走完整解析链后的结果">
              <Paragraph style={{ margin: 0, fontSize: 12 }}>
                <div>日志类型：{CATEGORY_LABEL[res.parsed.category] || res.parsed.category}　事件归类：{res.parsed.event ? `${eventLabel(res.parsed.event)}（${res.parsed.event}）` : '-'}</div>
                {res.parsed.fields?.tags && (
                  <div style={{ marginTop: 4 }}>
                    用途标签：
                    {String(res.parsed.fields.tags).split(',').filter(Boolean).map((x) => (
                      <Tag key={x} color={TAG_TAG[x] || 'default'}>{TAG_LABEL[x] || x}</Tag>
                    ))}
                  </div>
                )}
                <div style={{ marginTop: 6, color: '#475467' }}>{res.parsed.message}</div>
              </Paragraph>
            </Card>
          )}
          {(res.bad || []).length > 0 && (
            <Alert type="error" showIcon style={{ marginTop: 8 }}
              message="以下规则正则无法编译，已被跳过" description={res.bad.join('；')} />
          )}
        </div>
      )}
    </Modal>
  )
}

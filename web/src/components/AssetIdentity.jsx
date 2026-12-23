import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { AutoComplete, Tooltip, Typography } from 'antd'
import { api } from '../api'

const { Text } = Typography

// 资产标识：设备类型 / 子项 / 系统 / 数据库 / 厂商 / 型号。
// 候选值全部来自「资产标识库」（/api/catalog），但一律允许手写——
// 现场总有还来不及入库的设备，强迫先维护标识库只会让人放弃填。
//
// 这里放的是「取数 + 展示」两件事，台账列表和资产编辑弹窗共用同一份，
// 避免两处对同一个字段给出不同的样子。

// 历史分类（syslog_sources.kind）：新资产已经改用 device_type，这里只给老数据兜底。
const LEGACY_KIND = {
  firewall: '防火墙', switch: '交换机', router: '路由器', server: '服务器',
  storage: '存储', wireless: '无线 AP', loadbalancer: '负载均衡', other: '其他'
}

const norm = (v) => String(v == null ? '' : v).trim().toLowerCase()

// ---- 标识库数据：整个前端只取一次，列表页和弹窗共用 ----
let cache = null
let inflight = null

export function loadCatalog(force = false) {
  if (cache && !force) return Promise.resolve(cache)
  if (inflight && !force) return inflight
  inflight = api('/catalog')
    .then((d) => {
      cache = d.items || []
      inflight = null
      return cache
    })
    .catch((e) => {
      inflight = null
      throw e
    })
  return inflight
}

// 把扁平的条目按用途分好组：类型是一级，子项挂在类型名下，型号挂在厂商名下。
export function useCatalog() {
  const [items, setItems] = useState(cache || [])
  const [loading, setLoading] = useState(!cache)

  useEffect(() => {
    let alive = true
    loadCatalog()
      .then((x) => { if (alive) { setItems(x); setLoading(false) } })
      .catch(() => { if (alive) setLoading(false) })
    return () => { alive = false }
  }, [])

  // 现场新建类型/子项后强制刷新：绕过 cache 重新拉库并更新本页视图。
  const reload = useCallback(async () => {
    setLoading(true)
    try {
      const x = await loadCatalog(true)
      setItems(x)
      return x
    } finally { setLoading(false) }
  }, [])

  return useMemo(() => {
    const byId = new Map(items.map((it) => [it.id, it]))
    const parentName = (it) => byId.get(it.parent_id)?.name || ''
    const bySort = (a, b) => ((a.sort || 0) - (b.sort || 0)) || String(a.name).localeCompare(String(b.name))

    const deviceTypes = items.filter((it) => it.kind === 'device_type').slice().sort(bySort)
    const osList = items.filter((it) => it.kind === 'os').slice().sort(bySort)
    const dbList = items.filter((it) => it.kind === 'database').slice().sort(bySort)
    const vendorList = items.filter((it) => it.kind === 'vendor').slice().sort(bySort)

    const nodes = new Map() // 一级类型名 -> 子项
    items.filter((it) => it.kind === 'device_node').forEach((it) => {
      const k = parentName(it) || ''
      if (!nodes.has(k)) nodes.set(k, [])
      nodes.get(k).push(it)
    })
    nodes.forEach((v) => v.sort(bySort))

    const models = new Map() // 厂商名 -> 型号
    items.filter((it) => it.kind === 'model').forEach((it) => {
      const k = it.vendor || parentName(it) || ''
      if (!models.has(k)) models.set(k, [])
      models.get(k).push(it)
    })
    models.forEach((v) => v.sort(bySort))

    return {
      items,
      loading,
      reload,
      deviceTypes,
      osList,
      dbList,
      vendorList,
      nodesOf: (type) => nodes.get(type) || [],
      modelsOf: (vendor) => models.get(vendor) || [],
      osTypes: [...new Set(osList.map((it) => it.os_type).filter(Boolean))]
    }
  }, [items, loading, reload])
}

// 标识库条目 -> AutoComplete 选项。label 只放名称 + 一句副信息，
// 但 search 里塞了名称/别名/厂商/版本，所以输入 waf、华为、8.0 都能命中。
export function identOptions(list, sub) {
  return (list || []).map((it) => ({
    value: it.name,
    search: [it.name, it.alias, it.vendor, it.version, it.os_type].filter(Boolean).join(' '),
    label: (
      <span className="ll-idopt">
        <span className="ll-idopt-n">{it.name}</span>
        {sub && sub(it) ? <span className="ll-idopt-x">{sub(it)}</span> : null}
      </span>
    )
  }))
}

// 可搜索、可手输的下拉框。打开就列出全部候选（不用先背关键词），
// 输入没有命中时直接回车把输入内容当值用。
export function IdentAuto({
  value, onChange, options, placeholder, disabled, allowClear = true, extra, onPick
}) {
  const [open, setOpen] = useState(false)
  // AutoComplete 把输入框里的文字当成搜索词，而刚点开时里面躺着的是已选值。
  // 记住「打开这一刻的值」，输入等于它就不算用户搜索——否则点开只会剩当前那一项。
  // 用 state 而不是 ref：ref 变了不触发重渲染，下拉会拿着上一轮的过滤结果。
  const [openedWith, setOpenedWith] = useState('')
  // 手写值的落库时机：AutoComplete 在输入过程中不保证回调 onChange，
  // 所以自己记住最后一次输入，失焦时再和表单值对一次账，避免「打了字不算数」。
  const typed = useRef('')

  return (
    <AutoComplete
      className="ll-ident-auto"
      value={value}
      options={options}
      disabled={disabled}
      allowClear={allowClear}
      placeholder={placeholder}
      defaultActiveFirstOption
      open={disabled ? false : open}
      onFocus={() => { setOpenedWith(norm(value)); typed.current = value || ''; setOpen(true) }}
      onSearch={(t) => { typed.current = t == null ? '' : String(t) }}
      onChange={(v) => {
        const s = v ? String(v) : ''
        const opt = options.find((o) => o.value === s)
        // 层级选项：选中子项时由 pick 同时写入一级类型和子项，而不是把「类型 / 子项」塞进类型字段
        if (opt?.pick) { typed.current = ''; opt.pick(); return }
        typed.current = s
        onChange?.(v)
      }}
      onBlur={() => {
        setOpen(false)
        const t = (typed.current || '').trim()
        if (t !== String(value || '').trim()) {
          const opt = options.find((o) => o.value === t)
          if (opt?.pick) opt.pick()
          else onChange?.(t)
        }
      }}
      onDropdownVisibleChange={(v) => setOpen(v)}
      filterOption={(input, opt) => {
        const k = norm(input)
        if (!k || k === openedWith) return true
        return norm(opt?.search || opt?.value).includes(k)
      }}
      notFoundContent={extra || '没有匹配项，回车可直接使用输入的内容'}
    />
  )
}

// 台账里的「设备类型」单元格：只显示最终选中的名称（有设备名称就显示名称，否则显示类型）。
// 厂商 / 型号 / 系统 / 数据库等全部收进悬停提示，列宽不挤、信息也不丢。
export function AssetIdent({ row }) {
  const type = row?.device_type || LEGACY_KIND[row?.kind] || ''
  const node = row?.device_node || ''
  const vendor = row?.vendor || ''
  const model = row?.model || ''
  const os = row?.os_name || ''
  const db = row?.db_name || ''
  const finalName = node || type

  if (!finalName) {
    return <Text type="secondary" style={{ fontSize: 12 }}>未登记</Text>
  }

  // 资产信息只在填了值时才列出，没填的不占位（与资产编辑的「填了才显示」一致）
  const infos = [
    ['负责人', row?.owner], ['地理位置', row?.location],
    ['机房位置', row?.room_location], ['上架位置', row?.rack_location]
  ].filter(([, v]) => v)
  const tip = (
    <div style={{ fontSize: 12, lineHeight: 1.8 }}>
      <div>设备类型：{[type, node].filter(Boolean).join(' / ') || '—'}</div>
      <div>厂商 / 型号：{[vendor, model].filter(Boolean).join(' / ') || '—'}</div>
      <div>系统：{os || '—'}</div>
      <div>数据库：{db || '—'}</div>
      {infos.map(([k, v]) => <div key={k}>{k}：{v}</div>)}
    </div>
  )

  return (
    <Tooltip title={tip}>
      <span className="ll-ident">
        <span className="ll-ident-type">{finalName}</span>
      </span>
    </Tooltip>
  )
}

export default AssetIdent

import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button, Checkbox, Popover, Space, Tooltip, Typography } from 'antd'
import { SettingOutlined, ReloadOutlined } from '@ant-design/icons'

const { Text } = Typography

// 列宽 / 显示偏好按表分别存在 localStorage，刷新后保持用户调过的布局。
// 这些只是前端展示偏好，不写服务端设置：换浏览器就该回到默认视图。
const readPrefs = (key) => {
  try {
    const v = JSON.parse(localStorage.getItem(key) || '{}')
    return v && typeof v === 'object' ? v : {}
  } catch { return {} }
}
const writePrefs = (key, v) => {
  try { localStorage.setItem(key, JSON.stringify(v)) } catch { /* 隐私模式忽略 */ }
}

// 可拖拽列宽的表头单元格：在右侧放一条 8px 的拖拽条。
// 不引入 react-resizable，避免为一个鼠标交互再加一个依赖。
export function ResizableTitle(props) {
  const { onResize, width, children, ...rest } = props
  if (!onResize) return <th {...rest}>{children}</th>
  return (
    <th {...rest} style={{ ...(rest.style || {}), position: 'relative' }}>
      {children}
      <span
        className="ll-col-resizer"
        title="拖动调整列宽"
        onMouseDown={onResize}
        onClick={(e) => e.stopPropagation()}
      />
    </th>
  )
}

/**
 * useColumnPrefs —— 列宽拖拽 + 列显隐，带本地持久化。
 *
 * allColumns: antd 列定义数组，额外支持
 *   - key            必填，作为偏好存储的标识
 *   - width          默认宽度
 *   - always: true   不允许隐藏（例如「资产」「操作」）
 * 返回：
 *   columns    过滤 + 注入 onHeaderCell 后的列定义，直接给 <Table columns>
 *   allColumns 原始列（给列选择器展示）
 *   totalWidth 当前列宽合计，用于 scroll.x
 *   picker     列选择器 React 元素
 */
export function useColumnPrefs(storageKey, allColumns, selectionWidth = 40) {
  const [prefs, setPrefs] = useState(() => readPrefs(storageKey))
  const prefsRef = useRef(prefs)
  useEffect(() => { prefsRef.current = prefs }, [prefs])

  // 默认不显示的列：声明成 `hideByDefault: true`，用户没动过列设置时按这个来；
  // 一旦用户自己勾选过（localStorage 里有 hidden），就完全听用户的。
  const defaults = useMemo(
    () => allColumns.filter((c) => c.hideByDefault && !c.always).map((c) => c.key),
    [allColumns]
  )
  const hidden = Array.isArray(prefs.hidden) ? prefs.hidden : defaults
  const widths = prefs.widths || {}

  const commit = useCallback((next) => {
    prefsRef.current = next
    setPrefs(next)
    writePrefs(storageKey, next)
  }, [storageKey])

  // 拖拽过程中只更新内存，松手才落盘，避免鼠标移动时反复写 localStorage。
  const startResize = useCallback((e, key, startWidth) => {
    e.preventDefault()
    e.stopPropagation()
    const startX = e.clientX
    let current = startWidth
    document.body.classList.add('ll-col-resizing')
    const onMove = (ev) => {
      current = Math.max(64, startWidth + ev.clientX - startX)
      setPrefs((p) => ({ ...p, widths: { ...(p.widths || {}), [key]: Math.round(current) } }))
    }
    const onUp = () => {
      document.removeEventListener('mousemove', onMove)
      document.removeEventListener('mouseup', onUp)
      document.body.classList.remove('ll-col-resizing')
      commit({
        ...prefsRef.current,
        widths: { ...(prefsRef.current.widths || {}), [key]: Math.round(current) }
      })
    }
    document.addEventListener('mousemove', onMove)
    document.addEventListener('mouseup', onUp)
  }, [commit])

  const setHidden = useCallback((next) => {
    // always 列永远可见：即使旧偏好里存了也要剔除
    const locked = allColumns.filter((c) => c.always).map((c) => c.key)
    commit({ ...prefsRef.current, hidden: next.filter((k) => !locked.includes(k)) })
  }, [allColumns, commit])

  // 「默认」= 回到声明的默认列集，而不是把所有列都摊开
  const reset = useCallback(() => {
    commit({ hidden: defaults, widths: {} })
  }, [commit, defaults])

  const visible = allColumns
    .filter((c) => c.always || !hidden.includes(c.key))
    .map((c) => {
      const { always, resizable, hideByDefault, ...rest } = c
      const width = widths[c.key] || c.width || 140
      return {
        ...rest,
        width,
        onHeaderCell: () => ({
          width,
          onResize: resizable === false ? undefined : (e) => startResize(e, c.key, width)
        })
      }
    })

  const totalWidth = visible.reduce((n, c) => n + (c.width || 0), 0) + selectionWidth

  const picker = (
    <ColumnPicker
      allColumns={allColumns} hidden={hidden} onChange={setHidden} onReset={reset}
    />
  )

  return { columns: visible, allColumns, totalWidth, hidden, setHidden, reset, picker }
}

// 列选择器：勾选要显示的列，附带「全部显示」与「恢复默认宽度」。
export function ColumnPicker({ allColumns, hidden, onChange, onReset }) {
  const items = allColumns.filter((c) => c.key)
  const shown = items.filter((c) => c.always || !hidden.includes(c.key)).map((c) => c.key)
  const toggle = (key, on) => {
    const next = on ? shown.concat(key) : hidden.concat(key)
    onChange(next)
  }
  const content = (
    <div style={{ width: 218 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 6 }}>
        <Text type="secondary" style={{ fontSize: 12 }}>显示的列（{shown.length}/{items.length}）</Text>
        <Space size={4}>
          <Button type="link" size="small" style={{ padding: 0 }}
            onClick={() => onChange([])}>全选</Button>
          <Button type="link" size="small" style={{ padding: 0 }} icon={<ReloadOutlined />}
            onClick={onReset}>默认</Button>
        </Space>
      </div>
      <div className="ll-colpick-list">
        {items.map((c) => (
          <Checkbox
            key={c.key}
            checked={c.always || shown.includes(c.key)}
            disabled={!!c.always}
            onChange={(e) => toggle(c.key, e.target.checked)}
          >
            <span style={{ fontSize: 12.5 }}>{typeof c.title === 'string' ? c.title : c.key}</span>
          </Checkbox>
        ))}
      </div>
      <div style={{ fontSize: 11.5, color: 'var(--ll-text-2, #667085)', marginTop: 8, lineHeight: 1.6 }}>
        拖动表头右侧竖线可调整列宽；调整会记住，点「默认」恢复。
      </div>
    </div>
  )
  return (
    <Popover content={content} trigger="click" placement="bottomRight" destroyTooltipOnHide>
      <Tooltip title="自定义显示的列">
        <Button icon={<SettingOutlined />} />
      </Tooltip>
    </Popover>
  )
}

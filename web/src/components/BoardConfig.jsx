import React, { useState } from 'react'
import { Card, Button, Space, Switch, Select, App as AntApp } from 'antd'
import HelpTip from './HelpTip'
import {
  AppstoreOutlined, ReloadOutlined, ArrowUpOutlined, ArrowDownOutlined, CheckOutlined
} from '@ant-design/icons'
import {
  DEF_BY_ID, WIDTH_OPTIONS, TYPE_LABEL, defaultLayout, loadLayout, saveLayout
} from '../boardLayout'

// 首页看板布局配置：首页抽屉与平台管理页签共用同一份 UI。
// 配置仍然存在本机浏览器（boardLayout），保存后发事件让首页即时刷新。
export default function BoardConfig() {
  const { message } = AntApp.useApp()
  const [draft, setDraft] = useState(() => loadLayout())

  const move = (id, dir) => {
    const order = [...draft.order]
    const i = order.indexOf(id)
    const j = i + dir
    if (i < 0 || j < 0 || j >= order.length) return
    ;[order[i], order[j]] = [order[j], order[i]]
    setDraft({ ...draft, order })
  }
  const apply = () => {
    saveLayout(draft)
    window.dispatchEvent(new Event('ll-layout-changed'))
    message.success('看板布局已保存')
  }

  return (
    <div>
      <div className="ll-inline-tip" style={{ marginBottom: 14 }}>
        按需组织监控大屏
        <HelpTip title="自定义看板说明">
          勾选决定是否显示，用上下箭头调整顺序；每张卡都能单独设宽度（1/4、1/3、1/2、2/3、整行），图表还能切换样式。配置保存在本机浏览器，保存后立即生效。
        </HelpTip>
      </div>
      <div className="ll-card-list">
        {draft.order.map((id, idx) => {
          const c = DEF_BY_ID[id]
          if (!c) return null
          return (
            <div className="ll-card-row" key={id}>
              <div className="main">
                <Switch size="small" checked={draft.visible[id] !== false}
                  onChange={(v) => setDraft({ ...draft, visible: { ...draft.visible, [id]: v } })} />
                <div className="txt">
                  <div style={{ fontWeight: 500 }}>{c.title}</div>
                  <div style={{ fontSize: 11, color: '#94a3b8' }}>
                    {{ kpi: '关键指标', chart: '趋势图表', panel: '监控明细' }[c.kind] || '卡片'}
                  </div>
                </div>
              </div>
              <div className="ops">
                <Select size="small" style={{ width: 86 }} value={draft.widths[id] || c.span}
                  onChange={(v) => setDraft({ ...draft, widths: { ...draft.widths, [id]: v } })}
                  options={WIDTH_OPTIONS} />
                {c.chartTypes && (
                  <Select size="small" style={{ width: 70 }} value={draft.chartTypes[id] || c.chartTypes[0]}
                    onChange={(v) => setDraft({ ...draft, chartTypes: { ...draft.chartTypes, [id]: v } })}
                    options={c.chartTypes.map((t) => ({ value: t, label: TYPE_LABEL[t] || t }))} />
                )}
                <Button type="text" size="small" icon={<ArrowUpOutlined />} disabled={idx === 0} onClick={() => move(id, -1)} />
                <Button type="text" size="small" icon={<ArrowDownOutlined />} disabled={idx === draft.order.length - 1} onClick={() => move(id, 1)} />
              </div>
            </div>
          )
        })}
      </div>
      <div style={{ marginTop: 14, display: 'flex', justifyContent: 'space-between' }}>
        <Button size="small" icon={<ReloadOutlined />} onClick={() => setDraft(defaultLayout())}>恢复默认</Button>
        <Button type="primary" icon={<CheckOutlined />} onClick={apply}>保存布局</Button>
      </div>
    </div>
  )
}

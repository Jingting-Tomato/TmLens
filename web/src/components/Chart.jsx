import React, { useEffect, useRef } from 'react'
import * as echarts from 'echarts'

export default function Chart({ option, height = 260, onEvents }) {
  const ref = useRef(null)
  const inst = useRef(null)

  useEffect(() => {
    const el = ref.current
    if (!el) return
    inst.current = echarts.init(el, null, { renderer: 'canvas' })
    const ro = new ResizeObserver(() => inst.current && inst.current.resize())
    ro.observe(el)
    // 首帧布局可能晚于 init，延迟一帧再 resize，避免图表空白
    const raf = requestAnimationFrame(() => inst.current && inst.current.resize())
    return () => {
      cancelAnimationFrame(raf)
      ro.disconnect()
      inst.current && inst.current.dispose()
      inst.current = null
    }
  }, [])

  useEffect(() => {
    if (!inst.current || !option) return
    inst.current.setOption(option, true)
    // 切换图表类型或布局后同样需要重算尺寸
    const raf = requestAnimationFrame(() => inst.current && inst.current.resize())
    return () => cancelAnimationFrame(raf)
  }, [option])

  useEffect(() => {
    if (!inst.current || !onEvents) return
    Object.entries(onEvents).forEach(([evt, fn]) => inst.current.on(evt, fn))
    return () => {
      Object.keys(onEvents).forEach((evt) => inst.current && inst.current.off(evt))
    }
  }, [onEvents])

  return <div ref={ref} style={{ width: '100%', height }} />
}

export const baseGrid = { left: 46, right: 16, top: 24, bottom: 28 }
export const axisStyle = {
  axisLine: { lineStyle: { color: '#e2e8f0' } },
  axisLabel: { color: '#94a3b8', fontSize: 11 },
  splitLine: { lineStyle: { color: '#f1f5f9' } }
}

export function timeSeriesOption({ data, series, unit = '%', max = 100, colors = ['#2563eb'] }) {
  return {
    grid: baseGrid,
    tooltip: { trigger: 'axis', valueFormatter: (v) => `${v}${unit}` },
    legend: { show: series.length > 1, top: 0, textStyle: { fontSize: 11, color: '#64748b' } },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data,
      axisLine: axisStyle.axisLine,
      axisLabel: { ...axisStyle.axisLabel, hideOverlap: true }
    },
    yAxis: {
      type: 'value', max: max === null ? undefined : max, min: 0,
      axisLine: { show: false },
      axisLabel: { ...axisStyle.axisLabel, formatter: `{value}${unit}` },
      splitLine: axisStyle.splitLine
    },
    series: series.map((s, i) => ({
      name: s.name,
      type: 'line',
      smooth: true,
      symbol: 'circle',
      symbolSize: 5,
      showSymbol: data.length <= 6,
      data: s.data,
      lineStyle: { width: 1.8, color: s.color || colors[i % colors.length] },
      areaStyle: {
        opacity: 0.12,
        color: s.color || colors[i % colors.length]
      }
    }))
  }
}

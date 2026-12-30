import { useEffect, useState } from 'react'
import { BASE } from './api'

// 当前发布通道标识（在平台版本号旁展示 Beta 标记）。
export const RELEASE_CHANNEL = 'Beta'

// 品牌信息由服务端返回（平台管理 → 品牌外观可改），前端只保留兜底默认值。
export const DEFAULT_BRAND = {
  name: 'TmLens',
  subtitle: '日志审计与主机监控平台',
  tagline: '日志采集 · 主机指标 · 安全告警 · 资产发现',
  logo: '',           // 为空时用内置的 TM 方块
  hero: '',           // 登录页左半屏图（为空时用内置插画 + 渐变）
  background: ''      // 为空时用家族默认渐变；上传后整屏背景（含登录窗口）替换
}

let cache = null
let metaCache = null

// 平台元信息（版本、授权、是否运行在飞牛 fnOS 应用包内等），只取一次。
export function loadMeta() {
  if (!metaCache) {
    metaCache = fetch(`${BASE}/api/meta`)
      .then((r) => (r.ok ? r.json() : {}))
      .then((d) => d || {})
      .catch(() => ({}))
  }
  return metaCache
}

export function loadBrand() {
  if (!cache) {
    cache = fetch(`${BASE}/api/meta`)
      .then((r) => (r.ok ? r.json() : null))
      .then((d) => ({ ...DEFAULT_BRAND, ...((d && d.brand) || {}) }))
      .catch(() => DEFAULT_BRAND)
  }
  return cache
}

export function resetBrand() {
  cache = null
}

export function useBrand() {
  const [brand, setBrand] = useState(DEFAULT_BRAND)
  useEffect(() => {
    let alive = true
    loadBrand().then((b) => { if (alive) setBrand(b) })
    return () => { alive = false }
  }, [])
  useEffect(() => {
    if (brand.name) document.title = `${brand.name} · ${brand.subtitle}`
  }, [brand])
  return brand
}

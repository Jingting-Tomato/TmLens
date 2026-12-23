import React from 'react'
import { useTheme } from '../i18n'

// TmLens V2 横版字标（对应 tmlens-logo.svg）：蓝青渐变镜头圆盘 + 三行日志（中间为异常脉搏）
// + Tm（系列名，深墨蓝）/ Lens（产品名，品牌蓝）。内联 SVG，保证单文件内嵌与离线包可用。
export function TmLensWordmark({ className, style, title = 'TmLens' }) {
  const { isDark } = useTheme()
  const tmFill = isDark ? '#F4FAFF' : '#0B1730'
  const lensFill = isDark ? '#60A5FA' : '#2563EB'
  return (
    <svg className={className} style={style} viewBox="0 0 372 128"
      xmlns="http://www.w3.org/2000/svg" role="img" aria-label={title}>
      <title>{title}</title>
      <defs>
        <linearGradient id="tmlens-v2-disc" x1="14" y1="10" x2="114" y2="118" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#2563EB" />
          <stop offset="0.55" stopColor="#1E8BEA" />
          <stop offset="1" stopColor="#22D3EE" />
        </linearGradient>
      </defs>
      <g transform="translate(4 8) scale(0.875)">
        <circle cx="64" cy="64" r="54" fill="url(#tmlens-v2-disc)" />
        <path d="M36 35 H74 M36 93 H64" fill="none" stroke="#FFFFFF" strokeOpacity="0.85"
          strokeWidth="7" strokeLinecap="round" />
        <path d="M29 64 H47 L55 50 L64 82 L74 46 L82 64 H99" fill="none" stroke="#FFFFFF"
          strokeWidth="8.5" strokeLinecap="round" strokeLinejoin="round" />
      </g>
      <text x="134" y="84"
        fontFamily="'Avenir Next', 'SF Pro Display', 'Helvetica Neue', Arial, sans-serif"
        fontSize="62" fontWeight="700" letterSpacing="-1.5">
        <tspan fill={tmFill}>Tm</tspan><tspan fill={lensFill}>Lens</tspan>
      </text>
    </svg>
  )
}

// TmLens V2 圆形图标（对应 tmlens-mark.svg）：用于飞牛/桌面图标、favicon 等纯图标场景。
export function TmLensMark({ className, style, title = 'TmLens' }) {
  return (
    <svg className={className} style={style} viewBox="0 0 128 128"
      xmlns="http://www.w3.org/2000/svg" role="img" aria-label={title}>
      <title>{title}</title>
      <defs>
        <linearGradient id="tmlens-v2-mark-disc" x1="10" y1="6" x2="118" y2="122" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#2563EB" />
          <stop offset="0.55" stopColor="#1E8BEA" />
          <stop offset="1" stopColor="#22D3EE" />
        </linearGradient>
      </defs>
      <circle cx="64" cy="64" r="58" fill="url(#tmlens-v2-mark-disc)" />
      <path d="M36 35 H74 M36 93 H64" fill="none" stroke="#FFFFFF" strokeOpacity="0.85"
        strokeWidth="7" strokeLinecap="round" />
      <path d="M29 64 H47 L55 50 L64 82 L74 46 L82 64 H99" fill="none" stroke="#FFFFFF"
        strokeWidth="8.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

// 品牌标志统一入口：上传过 logo 就渲染图片，否则默认渲染 V2 横版字标（标题栏使用）。
// variant="mark" 可渲染纯圆形图标。
export default function BrandMark({ brand, size = 'sm', variant, className }) {
  if (brand && brand.logo) {
    return <img className={`ll-logo ll-logo-${size}`} src={brand.logo} alt={brand.name || 'logo'} />
  }
  if (variant === 'mark') {
    return <TmLensMark className={className || `ll-mark${size === 'lg' ? ' ll-mark-lg' : ''}`} />
  }
  return <TmLensWordmark className={className || `ll-wordmark ll-wordmark-${size}`} />
}

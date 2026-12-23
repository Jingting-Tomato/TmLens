import React from 'react'
import { WindowsOutlined, AppleOutlined } from '@ant-design/icons'

// 操作系统图标：Windows / macOS 用官方图标，其余 Linux 发行版（Ubuntu、Rocky、
// Debian、CentOS 等）统一用经典 Tux 企鹅。列表里图标做小一点，系统名称保持单行完整显示。

function Tux({ size, className, title }) {
  return (
    <svg
      className={className}
      width={size}
      height={size}
      viewBox="0 0 24 24"
      role="img"
      aria-label="Linux"
      style={{ flex: '0 0 auto', display: 'inline-block', verticalAlign: 'middle' }}
    >
      {title ? <title>{title}</title> : null}
      {/* 身体 */}
      <ellipse cx="12" cy="15.4" rx="6.4" ry="7.6" fill="#2f3241" />
      {/* 白色肚皮 */}
      <ellipse cx="12" cy="16.8" rx="4.1" ry="5.5" fill="#ffffff" />
      {/* 头 */}
      <circle cx="12" cy="7.4" r="4.7" fill="#2f3241" />
      {/* 眼白 + 瞳孔 */}
      <ellipse cx="10.3" cy="7" rx="1.15" ry="1.4" fill="#ffffff" />
      <ellipse cx="13.7" cy="7" rx="1.15" ry="1.4" fill="#ffffff" />
      <circle cx="10.5" cy="7.1" r="0.55" fill="#161823" />
      <circle cx="13.5" cy="7.1" r="0.55" fill="#161823" />
      {/* 喙 */}
      <path d="M12 8.6 L14.2 10.1 L12 11.1 L9.8 10.1 Z" fill="#f7a928" />
      {/* 双脚 */}
      <path d="M8 21.6 Q10 20 12 21.6 Q10 22.5 8 21.6 Z" fill="#f7a928" />
      <path d="M12 21.6 Q14 20 16 21.6 Q14 22.5 12 21.6 Z" fill="#f7a928" />
    </svg>
  )
}

export default function OSLogo({ os, osName, size = 15, className = '' }) {
  const text = `${os || ''} ${osName || ''}`
  const title = osName || os || 'Linux'

  if (/windows|win\d|microsoft/i.test(text)) {
    return <WindowsOutlined className={className} style={{ color: '#0078D4', fontSize: size }} />
  }
  if (/darwin|mac\s*os|macos|macintosh|apple/i.test(text)) {
    return <AppleOutlined className={className} style={{ color: '#334155', fontSize: size }} />
  }
  return <Tux size={size} className={className} title={title} />
}

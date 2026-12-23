import React from 'react'

const FEATURES = ['日志分析', '主机监控', '告警通知', '事件订阅']
function HeroFeatures() {
  return (
    <div className="ll-hero-features">
      {FEATURES.map((f, i) => (
        <React.Fragment key={f}>
          {i > 0 && <i className="ll-hero-feature-sep" />}
          <span className="ll-hero-feature">{f}</span>
        </React.Fragment>
      ))}
    </div>
  )
}

// 登录页左侧视觉：家族化 SVG 插画（仪表盘 + 数据面板）。
// 自定义视觉统一走整屏背景，登录页图上传已移除，避免两个入口冲突。
export default function LoginHero() {
  // logo + 平台名作为角标定在插画左上角（由父级 .ll-login-hero 叠放，这里只出图）
  return (
    <div className="ll-hero-default">
      <svg className="ll-hero-art" viewBox="0 0 520 430" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
        <defs>
          <linearGradient id="dash" x1="90" y1="70" x2="430" y2="330" gradientUnits="userSpaceOnUse">
            <stop stopColor="#2dd4bf" /><stop offset="1" stopColor="#0ea5e9" />
          </linearGradient>
          <linearGradient id="panel" x1="0" y1="0" x2="1" y2="1">
            <stop stopColor="#ffffff" stopOpacity="0.96" /><stop offset="1" stopColor="#ffffff" stopOpacity="0.72" />
          </linearGradient>
          <linearGradient id="floor" x1="0" y1="0" x2="1" y2="0">
            <stop stopColor="#dbeafe" /><stop offset="0.5" stopColor="#e0f2fe" /><stop offset="1" stopColor="#ccfbf1" />
          </linearGradient>
          <filter id="soft" x="-30%" y="-30%" width="160%" height="160%">
            <feDropShadow dx="0" dy="10" stdDeviation="14" floodColor="#3b5bdb" floodOpacity="0.16" />
          </filter>
        </defs>

        {/* 背景装饰碎片 */}
        <ellipse cx="268" cy="360" rx="205" ry="46" fill="url(#floor)" opacity="0.75" />
        <circle cx="70" cy="80" r="7" fill="#f97316" opacity="0.55" />
        <circle cx="450" cy="120" r="5" fill="#8b5cf6" opacity="0.5" />
        <rect x="418" y="292" width="13" height="13" rx="3" fill="#34d399" opacity="0.65" transform="rotate(18 418 292)" />
        <rect x="92" y="286" width="9" height="9" rx="2" fill="#60a5fa" opacity="0.7" transform="rotate(-12 92 286)" />
        <path d="M64 196l16-9 16 9-16 9-16-9z" fill="#a78bfa" opacity="0.45" />
        <path d="M452 218l12 7-12 7-12-7 12-7z" fill="#fb7185" opacity="0.4" />

        {/* 主仪表盘：弧面 */}
        <g filter="url(#soft)">
          <path d="M112 118c0-18 15-32 33-32h246c18 0 33 14 33 32v172c0 18-15 32-33 32H145c-18 0-33-14-33-32V118z" fill="url(#panel)" stroke="url(#dash)" strokeWidth="2.5" />
          <rect x="132" y="104" width="272" height="22" rx="8" fill="url(#dash)" opacity="0.16" />
          <circle cx="150" cy="115" r="4" fill="#f87171" /><circle cx="164" cy="115" r="4" fill="#fbbf24" /><circle cx="178" cy="115" r="4" fill="#34d399" />
          {/* 折线图 */}
          <path d="M146 232l36-30 34 16 38-52 34 22 42-46 40 30" stroke="#0ea5e9" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round" />
          <path d="M146 232l36-30 34 16 38-52 34 22 42-46 40 30v72H146v-12z" fill="#0ea5e9" opacity="0.09" />
          {/* 柱状图 */}
          <rect x="150" y="248" width="12" height="26" rx="3" fill="#2dd4bf" opacity="0.75" />
          <rect x="172" y="238" width="12" height="36" rx="3" fill="#2dd4bf" opacity="0.75" />
          <rect x="194" y="250" width="12" height="24" rx="3" fill="#2dd4bf" opacity="0.75" />
          {/* 环形饼图 */}
          <circle cx="348" cy="212" r="30" stroke="#e2e8f0" strokeWidth="10" />
          <circle cx="348" cy="212" r="30" stroke="#6366f1" strokeWidth="10" strokeDasharray="132 188" strokeLinecap="round" transform="rotate(-90 348 212)" />
          <circle cx="348" cy="212" r="13" fill="#ffffff" />
          <text x="348" y="216" textAnchor="middle" fontSize="11" fontWeight="700" fill="#475467">68%</text>
          {/* 数据行 */}
          <rect x="148" y="150" width="120" height="7" rx="3.5" fill="#cbd5e1" opacity="0.8" />
          <rect x="148" y="166" width="86" height="7" rx="3.5" fill="#e2e8f0" />
          <rect x="292" y="150" width="112" height="7" rx="3.5" fill="#cbd5e1" opacity="0.8" />
          <rect x="292" y="166" width="76" height="7" rx="3.5" fill="#e2e8f0" />
        </g>

        {/* 悬浮小卡 */}
        <g filter="url(#soft)">
          <rect x="72" y="252" width="112" height="78" rx="14" fill="#ffffff" opacity="0.95" />
          <circle cx="98" cy="279" r="12" fill="#ede9fe" />
          <path d="M93 279h10M98 274v10" stroke="#7c3aed" strokeWidth="2" strokeLinecap="round" />
          <rect x="118" y="272" width="52" height="6" rx="3" fill="#cbd5e1" />
          <rect x="118" y="284" width="34" height="6" rx="3" fill="#e2e8f0" />
          <rect x="86" y="306" width="84" height="5" rx="2.5" fill="#a5b4fc" opacity="0.7" />
        </g>

        {/* 底座与人形剪影 */}
        <path d="M168 318h186l34 26H134l34-26z" fill="#eef2ff" stroke="#c7d2fe" strokeWidth="1.5" />
        <ellipse cx="262" cy="344" rx="92" ry="10" fill="#c7d2fe" opacity="0.55" />
        <circle cx="262" cy="298" r="13" fill="#4f46e5" />
        <path d="M246 344c0-22 7-34 16-34s16 12 16 34" fill="#6366f1" />
        <path d="M250 316l-18 20M274 316l18 20" stroke="#4338ca" strokeWidth="6" strokeLinecap="round" />
      </svg>
      <HeroFeatures />
    </div>
  )
}

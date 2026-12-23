import React from 'react'

// 侧边栏图标：24 网格、1.8 描边、圆头圆角、currentColor 继承菜单色。
// 设计原则：18px 下每个图标只保留一个明确主体，线条不超过 4 笔，避免细碎描边糊成一团。
// 必须透传 AntD cloneElement 注入的 className（ant-menu-item-icon），
// 否则 Menu 的尺寸 / 图标与文字间距规则都不会命中。
const PATHS = {
  // 总览：仪表盘 + 指针
  overview: (
    <>
      <path d="M4 17.5a8.5 8.5 0 1 1 16 0" />
      <path d="M4 17.5h16" />
      <path d="M12 14.8 15.4 9.8" />
      <circle cx="12" cy="15.3" r="1.3" fill="currentColor" stroke="none" />
    </>
  ),
  // 日志分析：折角文档 + 两行记录
  logs: (
    <>
      <path d="M7 3.5h7l4 4v12a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1v-15a1 1 0 0 1 1-1z" />
      <path d="M14 3.5v4h4" />
      <path d="M9 12h6M9 16h4" />
    </>
  ),
  // 主机监控：显示器 + 屏幕内心跳线
  hosts: (
    <>
      <rect x="2.8" y="4" width="18.4" height="12.5" rx="2.2" />
      <path d="M8.5 20h7M12 16.5V20" />
      <path d="M6.2 10.6h2.6l1.7-3 2.4 5.6 1.6-2.6h3.3" />
    </>
  ),
  // 事件中心：铃铛
  events: (
    <>
      <path d="M18 9a6 6 0 0 0-12 0c0 6-2.5 7-2.5 8.5h17C20.5 16 18 15 18 9z" />
      <path d="M10 20.5h4" />
    </>
  ),
  // 安全中心：盾牌 + 对勾，表达「防护通过」而非警告
  alerts: (
    <>
      <path d="M12 3.2 19.5 6v5.4c0 4.5-3 7.7-7.5 9.4-4.5-1.7-7.5-4.9-7.5-9.4V6z" />
      <path d="M9 12.1l2.2 2.2 3.8-4" />
    </>
  ),
  // 资产管理：立方体
  assets: (
    <>
      <path d="M12 2.8 20 7.2v9.6l-8 4.4-8-4.4V7.2z" />
      <path d="M4 7.2 12 11.6l8-4.4M12 11.6v9.6" />
    </>
  ),
  // 收发管理：一进一出两条相反方向的水平箭头，不加外框，18px 下更清爽
  ingest: (
    <>
      <path d="M4 9h15" />
      <path d="M15.5 5.5 19 9l-3.5 3.5" />
      <path d="M20 15H5" />
      <path d="M8.5 11.5 5 15l3.5 3.5" />
    </>
  ),
  // 平台管理：两个滑杆（tune），比多齿齿轮在 18px 下更清晰
  settings: (
    <>
      <path d="M4 7h8M16 7h4M4 17h4M12 17h8" />
      <circle cx="14" cy="7" r="2" />
      <circle cx="10" cy="17" r="2" />
    </>
  ),
  // 系统设置：显示器 + 主机
  systemSettings: (
    <>
      <rect x="3" y="4" width="16" height="11" rx="2" />
      <path d="M9 19h4M11 15v4" />
      <path d="M6.5 8h6M6.5 11h4" />
    </>
  ),
  // 规则库管理：折角文档 + 代码尖括号
  parsers: (
    <>
      <path d="M7 3.5h7l4 4v12a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1v-15a1 1 0 0 1 1-1z" />
      <path d="M14 3.5v4h4" />
      <path d="M10.2 12.2 8.2 14.4l2 2.2M13.8 12.2l2 2.2-2 2.2" />
    </>
  ),
  // 用户与认证：单人 + 右下角锁
  users: (
    <>
      <circle cx="9.5" cy="8" r="3.2" />
      <path d="M3.6 19.6a6 6 0 0 1 10.6-3.6" />
      <rect x="14.6" y="13.6" width="6.2" height="5.6" rx="1.4" />
      <path d="M16.3 13.6v-1.5a1.4 1.4 0 0 1 2.8 0v1.5" />
    </>
  )
}

export default function NavIcon({ name, className }) {
  return (
    <svg className={className ? `ll-nav-ico ${className}` : 'll-nav-ico'}
      viewBox="0 0 24 24" width="1em" height="1em"
      fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round"
      aria-hidden="true">
      {PATHS[name] || null}
    </svg>
  )
}

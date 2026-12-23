import React from 'react'
import { Popover } from 'antd'
import { QuestionCircleOutlined } from '@ant-design/icons'

// 功能旁的「?」说明：点击弹出，不占正文位置；标题与内容由调用方提供。
export default function HelpTip({ title, children, width = 460, placement = 'bottomRight', className = '' }) {
  return (
    <Popover
      trigger="click"
      placement={placement}
      title={<span style={{ fontSize: 13 }}>{title}</span>}
      content={
        <div style={{
          width,
          maxWidth: 'min(90vw, 620px)',
          fontSize: 12,
          lineHeight: 1.75,
          color: 'var(--ll-text-2, #667085)'
        }}>
          {children}
        </div>
      }
    >
      <span
        role="button"
        tabIndex={0}
        aria-label={`查看${title}说明`}
        className={`ll-help-tip ${className}`}
        onClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') e.preventDefault()
        }}
      >
        <QuestionCircleOutlined />
      </span>
    </Popover>
  )
}

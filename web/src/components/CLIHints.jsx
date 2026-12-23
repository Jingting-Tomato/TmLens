import React from 'react'
import { Tooltip, message } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { copyText } from '../api'

// 命令行提示：把「在服务器 / 主机上敲什么」直接摆在页面上，点一下即可复制。
// 服务端（tmlens）与 Agent（tmagent）共用，保证两个页面口径一致。
export default function CLIHints({ items }) {
  return (
    <div className="ll-cli-list">
      {items.map((it) => (
        <div className="ll-cli-row" key={it.cmd}>
          <span className="ll-cli-cmd">{it.cmd}</span>
          <span className="ll-cli-desc">{it.desc}</span>
          <Tooltip title="复制命令">
            <CopyOutlined
              className="ll-cli-copy"
              onClick={async () => {
                const done = await copyText(it.cmd)
                if (done) message.success(`已复制：${it.cmd}`)
                else message.error('复制失败，请手动选择')
              }}
            />
          </Tooltip>
        </div>
      ))}
    </div>
  )
}

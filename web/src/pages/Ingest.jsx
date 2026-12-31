import React from 'react'
import { Tabs } from 'antd'
import { Navigate, useSearchParams } from 'react-router-dom'
import { getUser } from '../api'
import AgentManage from './AgentManage'
import { ForwardTab, CollectTab, GuideTab } from './IngestPanels'
import HelpTip from '../components/HelpTip'

// 收发配置：管「怎么收、怎么转」，以及 Agent 的接入与管理。
// 资产匹配/自动确认规则已在「资产管理 → 资产确认」维护；
// Agent 管理（含默认配置与在线主机批量运维）从「平台管理 → Agent 配置」迁移而来。
export default function Ingest() {
  const isAdmin = getUser()?.role === 'admin'
  const [searchParams, setSearchParams] = useSearchParams()
  const raw = searchParams.get('tab')
  if (raw === 'rules') return <Navigate to="/assets/manage?tab=confirm" replace />
  // 旧链接兼容：客户端下载已并入「Agent 管理 → 客户端下载」
  if (raw === 'agent') return <Navigate to="/ingest?tab=agent-manage&sub=client" replace />
  // 旧链接 ?tab=kafka 仍可用；?tab=collect-agent 兼容原「平台管理 → Agent 配置」深链
  const tab = raw === 'kafka' ? 'collect'
    : raw === 'collect-agent' || raw === 'agent-manage' ? 'agent-manage'
    : (['forward', 'collect', 'guide', 'agent-manage'].includes(raw) ? raw : 'collect')
  const setTab = (v) => setSearchParams({ tab: v }, { replace: true })

  return (
    <Tabs
      className="ll-tabs"
      activeKey={tab}
      onChange={setTab}
      items={[
        { key: 'collect', label: '采集管理', children: <CollectTab isAdmin={isAdmin} /> },
        { key: 'forward', label: <span>日志转发 <HelpTip title="日志转发 · 常见用法" width={460} placement="bottomLeft">
          <div>转发到 SIEM：syslog TCP/UDP + rfc5424；转发到数据湖或业务系统：Kafka + json。</div>
          <div>过滤条件留空表示全部转发，建议至少按分类或级别过滤一次，避免把调试日志灌进下游。</div>
          <div>日志入库后旁路转发，不影响存储；一个目标阻塞不会拖慢其他目标。</div>
        </HelpTip></span>, children: <ForwardTab isAdmin={isAdmin} /> },
        { key: 'agent-manage', label: 'Agent 管理', children: <AgentManage isAdmin={isAdmin} /> },
        { key: 'guide', label: '接入指南', children: <GuideTab /> }
      ]}
    />
  )
}

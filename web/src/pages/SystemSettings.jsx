import React from 'react'
import { Navigate, useSearchParams } from 'react-router-dom'

// 系统设置已并入「平台管理」：时间设置是第一个页签（system），网络设置是同级页签（network）。
// 本路由仅作旧链接兼容，按原 tab 参数转到平台管理对应页签。
export default function SystemSettings() {
  const [searchParams] = useSearchParams()
  const asked = searchParams.get('tab')
  const tab = asked === 'network' ? 'network' : 'system'
  return <Navigate to={`/settings?tab=${tab}`} replace />
}

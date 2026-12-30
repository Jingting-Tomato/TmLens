import React, { useEffect, useMemo, useState } from 'react'
import {
  Row, Col, Tag, Space, Button, Alert, Modal, Empty, Input, InputNumber,
  Switch, Popconfirm, App as AntApp, Typography, Checkbox, Tabs, Dropdown, Tooltip
} from 'antd'
import {
  ReloadOutlined, SyncOutlined, DownloadOutlined, PlusOutlined, CloseOutlined,
  FileTextOutlined, DownOutlined, CloudUploadOutlined, DeleteOutlined, CloudServerOutlined,
  ExperimentOutlined, CheckCircleOutlined, ExclamationCircleOutlined
} from '@ant-design/icons'
import { api, fmtTime, fmtAgo, getUser } from '../api'
import { usePublicBase } from '../brand'

const { Paragraph } = Typography

// 1.0.1 起 Agent 会在心跳里拉取远程指令（重启 / 升级 / 卸载 / 配置）。
function versionGE(v, min) {
  const a = String(v || '').replace(/^v/, '').split('.').map((x) => parseInt(x, 10) || 0)
  const b = min.split('.').map(Number)
  for (let i = 0; i < 3; i++) {
    if ((a[i] || 0) !== b[i]) return (a[i] || 0) > b[i]
  }
  return true
}

// 版本按段比较：a 小于 b 返回 -1，相等 0，大于 1（用于「是否还有新版可升」）。
function cmpVer(a, b) {
  const A = String(a || '').replace(/^v/, '').split('.').map((x) => parseInt(x, 10) || 0)
  const B = String(b || '').replace(/^v/, '').split('.').map((x) => parseInt(x, 10) || 0)
  for (let i = 0; i < 3; i++) {
    if ((A[i] || 0) !== (B[i] || 0)) return (A[i] || 0) < (B[i] || 0) ? -1 : 1
  }
  return 0
}

function agentCommands(host, origin) {
  const arch = /arm64|aarch64/i.test(host?.arch || '') ? 'arm64' : 'amd64'
  const isWin = /windows/i.test(`${host?.os || ''} ${host?.os_name || ''}`)
  if (isWin) {
    return {
      upgrade: `[Net.ServicePointManager]::ServerCertificateValidationCallback={$true}; Invoke-WebRequest -Uri "${origin}/download/loglens-agent-windows-${arch}.exe" -OutFile "$env:LOCALAPPDATA\\Temp\\loglens-agent.exe" -UseBasicParsing; Unblock-File "$env:LOCALAPPDATA\\Temp\\loglens-agent.exe" -ErrorAction SilentlyContinue; Copy-Item "$env:LOCALAPPDATA\\Temp\\loglens-agent.exe" "C:\\ProgramData\\TmLens\\loglens-agent.exe" -Force; Restart-ScheduledTask -TaskName LogLensAgent`,
      uninstall: `Stop-ScheduledTask -TaskName LogLensAgent; Unregister-ScheduledTask -TaskName LogLensAgent -Confirm:$false; Remove-Item "C:\\ProgramData\\TmLens" -Recurse -Force`
    }
  }
  const os = /darwin|mac/i.test(`${host?.os || ''} ${host?.os_name || ''}`) ? 'darwin' : 'linux'
  return {
    upgrade: `curl -fsSLk ${origin}/download/loglens-agent-${os}-${arch} -o /tmp/loglens-agent && sudo install -m 0755 /tmp/loglens-agent /opt/loglens/bin/loglens-agent && sudo systemctl restart loglens-agent`,
    uninstall: `sudo systemctl stop loglens-agent && sudo rm -f /etc/loglens/agent.json /opt/loglens/bin/loglens-agent && sudo systemctl disable loglens-agent`
  }
}

const fmtBytes = (n) => {
  n = Number(n) || 0
  if (n < 1024) return n + ' B'
  const u = ['KB', 'MB', 'GB', 'TB']
  let i = -1
  do { n /= 1024; i++ } while (n >= 1024 && i < u.length - 1)
  return n.toFixed(1) + ' ' + u[i]
}

// 历史明细里的 addrs 可能是对象、也可能是被二次编码的 JSON 字符串，统一取出地址文本。
const fmtAddrs = (addrs) => (Array.isArray(addrs) ? addrs : [])
  .map((a) => {
    if (a && typeof a === 'object') return a.addr || a.Addr || ''
    const s = String(a || '')
    if (s.startsWith('{')) {
      try { const o = JSON.parse(s); return o.addr || o.Addr || s } catch { return s }
    }
    return s
  })
  .filter(Boolean)
  .join(', ')

// 分区 / 网口的语义标注按挂载点与地址自动推断，不用用户逐个手点：
//   / → 根分区；/boot、/efi（含 /boot/efi）→ 引导分区；/swap 或 swap 文件系统 → 交换分区；其余 → 数据分区。
//   lo 或地址里出现 127.0.0.1 → 环回接口。
// 这是「这块盘/这个口是什么」的客观属性，和系统/业务这种业务角色不是一回事。
const diskKind = (d) => {
  const mount = String(d?.mount || '').trim()
  const fstype = String(d?.fstype || '').toLowerCase()
  if (mount === '/') return { key: 'root', label: '根分区', color: 'blue' }
  if (/^\/(boot|efi)(\/|$)/.test(mount) || /^\/boot\/efi$/.test(mount)) return { key: 'boot', label: '引导分区', color: 'purple' }
  if (mount === '/swap' || mount === 'swap' || fstype === 'swap') return { key: 'swap', label: '交换分区', color: 'cyan' }
  return { key: 'data', label: '数据分区', color: 'green' }
}
const isLoopback = (x) => {
  if (String(x?.name || '') === 'lo') return true
  const addr = fmtAddrs(x?.addrs)
  return /(^|[\s,/])127\.0\.0\.1(\/|$)/.test(addr)
}

const TASK_COLOR = { pending: 'blue', sent: 'geekblue', done: 'green', failed: 'red' }
const TASK_LABEL = { pending: '待执行', sent: '执行中', done: '成功', failed: '失败' }
const TYPE_LABEL = { config: '配置', restart: '重启', upgrade: '升级', uninstall: '卸载' }

// Agent 统一弹窗：日志采集 / 主机监控采集 / 熔断配置 / 运行日志 四块，全部收在这一个窗里。
// hostId 是 hosts 表的 id，host 是主机概要（hostname/os/arch/status 等）。
export default function AgentPanel({ hostId, host, open, onClose, onSaved }) {
  const { message } = AntApp.useApp()
  const isAdmin = getUser()?.role === 'admin'
  const [tab, setTab] = useState('logs')
  const [data, setData] = useState({ host: null, tasks: [] })
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [upgradeOpen, setUpgradeOpen] = useState(false)
  // 路径测试：下发 probe 指令让 Agent 当场检查这些路径，结果随 ack 回来
  const [probe, setProbe] = useState(null) // { taskId, paths, status, results, error }
  const [probeBusy, setProbeBusy] = useState(false)
  const [defaults, setDefaults] = useState(null)
  // 提示条允许关掉：两条黄色告警一直占位置，关掉后本次弹窗内不再出现，重开恢复
  const [dismissed, setDismissed] = useState({})

  // —— 配置（日志目录 / 采集频率 / 熔断）——
  const [cfg, setCfg] = useState(null)
  const [logPaths, setLogPaths] = useState([])
  const [newPath, setNewPath] = useState('')

  // —— 采集范围（分区 / 网口）——
  // 弹窗默认展示现有分区与网口；「获取分区配置 / 获取网口配置」打开勾选框，
  // 默认全选，取消勾选即不采集。系统分区 / 管理网口只是标签，随点随存，不下发指令。
  const [scope, setScope] = useState(null)
  const [scopeLoading, setScopeLoading] = useState(false)
  const [roleBusy, setRoleBusy] = useState(false)
  const [pick, setPick] = useState('')            // '' | 'disks' | 'ifaces'
  const [pickList, setPickList] = useState([])
  const [pickSel, setPickSel] = useState([])
  const [pickLoading, setPickLoading] = useState(false)
  const [pickSaving, setPickSaving] = useState(false)
  const [agentOn, setAgentOn] = useState(true)
  const [agentBusy, setAgentBusy] = useState(false)

  const loadScope = async () => {
    if (!hostId) return
    setScopeLoading(true)
    try {
      const d = await api(`/hosts/${hostId}/agent/collect-config`)
      setScope(d)
    } catch (e) {
      message.error(e.message)
    } finally {
      setScopeLoading(false)
    }
  }

  const load = () => {
    setLoading(true)
    api(`/hosts/${hostId}/agent`)
      .then((d) => { setData(d); if (d?.host) setAgentOn(d.host.agent_enabled !== false) })
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
    loadScope()
  }
  useEffect(() => { if (open && hostId) load() }, [hostId, open])
  // 每次重新打开，重置提示条与页签
  useEffect(() => { if (open) { setDismissed({}); setTab('logs'); setPick('') } }, [open])
  // 平台默认配置：主机没有下发过 config 时，用它作为表单初值
  useEffect(() => {
    api('/settings').then((s) => setDefaults(s.agent_defaults || null)).catch(() => {})
  }, [])

  const dismiss = (k) => setDismissed((v) => ({ ...v, [k]: true }))

  // 当前值优先取最近一条 config 指令，没有再回落到平台默认配置
  useEffect(() => {
    if (!open || !data.tasks) return
    // 服务端记住的「当前生效配置」优先。指令历史只留最近若干条，一旦那条 config
    // 被挤出列表，用平台默认值回填会把日志路径显示成空，用户再点一次
    // 「保存并下发」就把 Agent 的采集路径真清掉了（现场踩过这个坑）。
    const stored = data.config && Object.keys(data.config).length ? data.config : null
    const lastCfg = (data.tasks || []).find((t) => t.type === 'config')
    const p = stored || lastCfg?.payload || {}
    const b = p.breaker || defaults?.breaker || {}
    setCfg({
      interval_sec: p.interval_sec || defaults?.interval_sec || 10,
      heartbeat_sec: p.heartbeat_sec || defaults?.heartbeat_sec || 30,
      breaker: {
        enabled: b.enabled ?? true,
        cpu_pct: b.cpu_pct ?? 90,
        mem_pct: b.mem_pct ?? 90,
        net_pct: b.net_pct ?? 80,
        net_ref_mbps: b.net_ref_mbps ?? 1000,
        hold_sec: b.hold_sec ?? 120,
        slow_sec: b.slow_sec ?? 30
      }
    })
    setLogPaths(p.log_paths || defaults?.log_paths || [])
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, data.tasks, defaults])

  // 下发一整套配置：采集白名单必须一并带上，否则 Agent 会按「采集全部」覆盖已有选择。
  const dispatchConfig = async (patch = {}) => {
    if (!cfg) return
    if (!scope) return message.warning('采集范围还没加载完，稍候再保存')
    const next = { ...cfg, ...patch }
    setBusy(true)
    try {
      await api(`/hosts/${hostId}/agent/tasks`, {
        method: 'POST',
        body: {
          type: 'config',
          payload: {
            log_paths: logPaths,
            interval_sec: next.interval_sec,
            heartbeat_sec: next.heartbeat_sec,
            breaker: next.breaker,
            disk_mounts: scope.disk_mounts || [],
            interfaces: scope.selected_interfaces || []
          }
        }
      })
      setCfg(next)
      message.success('配置已下发，Agent 下次心跳拉取后重启生效')
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 采集范围勾选框：每次打开都向 Agent 取一次最新清单，默认全选。
  const openPick = async (which) => {
    setPick(which)
    setPickLoading(true)
    setPickList([])
    setPickSel([])
    try {
      const d = await api(`/hosts/${hostId}/agent/collect-config`)
      setScope(d)
      const list = which === 'disks' ? d.disks || [] : d.interfaces || []
      const saved = which === 'disks' ? d.disk_mounts || [] : d.selected_interfaces || []
      const all = which === 'disks' ? !!d.all_disks : !!d.all_interfaces
      setPickList(list)
      setPickSel(all ? list.map((x) => (which === 'disks' ? x.mount : x.name)) : saved)
      if (!list.length) message.warning(`Agent 还没有上报${which === 'disks' ? '分区' : '网口'}信息，确认在线后再取`)
    } catch (e) {
      message.error(e.message)
      setPick('')
    } finally { setPickLoading(false) }
  }

  const savePick = async () => {
    const allSelected = pickSel.length === pickList.length
    const body = pick === 'disks'
      ? { disk_mounts: allSelected ? [] : pickSel, interfaces: scope?.selected_interfaces || [] }
      : { disk_mounts: scope?.disk_mounts || [], interfaces: allSelected ? [] : pickSel }
    setPickSaving(true)
    try {
      const r = await api(`/hosts/${hostId}/agent/collect-config`, { method: 'PUT', body })
      message.success(r.message || '采集范围已下发')
      setPick('')
      onSaved?.()
      load()
    } catch (e) { message.error(e.message) } finally { setPickSaving(false) }
  }

  // 系统分区 / 管理网口：只存标签，不下发指令（避免为改个标签重启 Agent）。
  const saveRoles = async (systemDisks, adminIfaces) => {
    setRoleBusy(true)
    try {
      await api(`/hosts/${hostId}/agent/collect-roles`, {
        method: 'PUT', body: { system_disks: systemDisks, admin_ifaces: adminIfaces }
      })
      setScope((s) => (s ? { ...s, system_disks: systemDisks, admin_ifaces: adminIfaces, roles_set: true } : s))
      return true
    } catch (e) {
      message.error(e.message)
      return false
    } finally { setRoleBusy(false) }
  }

  // 开关 Agent：服务端不再接收这台主机的日志与指标，Agent 进程与心跳不受影响。
  const toggleAgent = async (on) => {
    setAgentBusy(true)
    try {
      const r = await api(`/hosts/${hostId}/agent/enabled`, { method: 'PUT', body: { enabled: on } })
      setAgentOn(on)
      message.success(r.message || (on ? 'Agent 采集已开启' : 'Agent 采集已关闭'))
      onSaved?.()
    } catch (e) { message.error(e.message) } finally { setAgentBusy(false) }
  }

  const sendTask = async (type, payload = {}) => {
    setBusy(true)
    try {
      await api(`/hosts/${hostId}/agent/tasks`, { method: 'POST', body: { type, payload } })
      message.success('指令已下发，等待 Agent 心跳拉取执行')
      setUpgradeOpen(false)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy(false) }
  }

  // 升级包就在平台本机（release 目录），这里只下发版本号，地址由服务端补全，
  // 用户不用再上传一次 Agent 文件。
  const doUpgrade = () => sendTask('upgrade', { version: release?.version || '' })

  // 测试日志路径：只测已经加进列表的路径。输入框里还没「添加」的内容不测——
  // 没添加之前测试按钮根本不显示（见下面的渲染条件），避免出现「点了添加却没测」的错觉。
  const testPaths = async () => {
    const list = [...logPaths]
    if (!list.length) return message.warning('先添加一条日志路径再测试')
    setProbeBusy(true)
    try {
      const r = await api(`/hosts/${hostId}/agent/tasks`, {
        method: 'POST',
        body: { type: 'probe', payload: { paths: list } }
      })
      setProbe({ taskId: r.task?.id, paths: list, status: 'waiting', results: [] })
      message.info(online
        ? '已交给 Agent 检查，等它下次心跳执行（一般 30 秒内）'
        : '该主机当前离线，指令已排队，上线后才会执行')
    } catch (e) { message.error(e.message) } finally { setProbeBusy(false) }
  }

  // 等 Agent 回报：只查这一条指令，不重载整份配置，免得把正在编辑的路径冲掉
  useEffect(() => {
    if (!probe || probe.status !== 'waiting' || !probe.taskId) return
    let stop = false
    const tick = async () => {
      try {
        const t = await api(`/hosts/${hostId}/agent/tasks/${probe.taskId}`)
        if (stop || !t || t.status === 'pending') return
        if (t.status === 'failed') {
          setProbe((p) => ({ ...p, status: 'failed', error: t.result || '执行失败' }))
          return
        }
        let results = []
        try { results = JSON.parse(t.result || '{}').paths || [] } catch { results = [] }
        setProbe((p) => ({ ...p, status: 'done', results }))
      } catch { /* 下一轮再试 */ }
    }
    const iv = setInterval(tick, 3000)
    tick()
    return () => { stop = true; clearInterval(iv) }
  }, [probe?.taskId, probe?.status, hostId])

  // 完整主机信息以 /hosts/{id}/agent 返回的 data.host 为准，外层 host 作兜底
  const h = data.host || host || {}
  const online = h.status === 'online'
  const supportsRemoteTasks = versionGE(h.agent_version, '1.0.1')
  // 平台这边备好的 Agent 包；比它旧才有「升级」，已是最新就不显示按钮
  const release = data.agent_release || null
  const canUpgrade = !!release?.available && !!release?.version
    && cmpVer(h.agent_version, release.version) < 0
  const supportsBreaker = versionGE(h.agent_version, '1.0.2')
  const br = h.agent_state?.breaker || null
  const brReason = { cpu: 'CPU 使用率', mem: '内存使用率', net: '网络使用率' }[br?.reason] || '负载'
  const pubBase = usePublicBase()
  const cmds = agentCommands(h, pubBase)

  const disks = scope?.disks || []
  const ifaces = scope?.interfaces || []
  // 没配过白名单=采集全部；配过则只看白名单里的项
  const diskOn = (m) => !!scope?.all_disks || (scope?.disk_mounts || []).includes(m)
  const ifaceOn = (n) => !!scope?.all_interfaces || (scope?.selected_interfaces || []).includes(n)
  // 分区类型改成按挂载点自动判定后，system_disks 不再由用户手点；保留服务端已有值原样回传，
  // 只是界面上不再提供「系统/业务分区」下拉。管理网口仍是第一个非环回口，用户改过就按保存值。
  const sysDisks = scope?.system_disks || []
  const adminIfaces = scope?.roles_set
    ? (scope?.admin_ifaces || [])
    : (() => { const x = ifaces.find((i) => !isLoopback(i)); return x ? [x.name] : [] })()
  const isAdminIface = (n) => adminIfaces.includes(n)

  const setIfaceRole = async (name, role) => {
    if (roleBusy) return
    const next = role === 'admin'
      ? (adminIfaces.includes(name) ? adminIfaces : [name])
      : adminIfaces.filter((n) => n !== name)
    await saveRoles(sysDisks, next)
  }

  const addPath = () => {
    const p = newPath.trim()
    if (!p) return
    if (logPaths.includes(p)) { setNewPath(''); return message.info('该路径已在列表里') }
    setLogPaths((v) => [...v, p])
    setNewPath('')
  }

  // 运行日志：服务端记录的事件（注册、心跳、明细上报、熔断、指令执行）
  const events = useMemo(() => {
    const out = []
    if (h.first_seen) {
      out.push({
        ts: h.first_seen, level: 'info',
        msg: `Agent 注册上线 · v${h.agent_version || '-'} · ${(h.os_name || h.os || '-') + '/' + (h.arch || '-')}`
      })
    }
    if (br?.open) {
      out.push({
        ts: h.last_seen || h.first_seen, level: 'warn',
        msg: `熔断保护触发：${brReason} ${br.value ?? '-'}%（阈值 ${br.limit ?? '-'}%），日志上报暂停、指标降频至 ${br.slow_sec || '-'} 秒，累计丢弃 ${br.dropped || 0} 条`
      })
    }
    ;(data.tasks || []).forEach((t) => {
      out.push({
        ts: t.created_at,
        level: t.status === 'failed' ? 'error' : 'info',
        msg: `指令「${TYPE_LABEL[t.type] || t.type}」${TASK_LABEL[t.status] || t.status}`
          + (t.result ? ` · ${t.result}` : '')
          + (t.created_by ? ` · 由 ${t.created_by} 下发` : '')
      })
    })
    if (scope?.sample_ts) {
      out.push({
        ts: scope.sample_ts, level: 'info',
        msg: `明细上报：${disks.length} 个分区、${ifaces.length} 个网口${scope.all_disks && scope.all_interfaces ? '（全部采集）' : ''}`
      })
    }
    if (h.last_seen) {
      out.push({ ts: h.last_seen, level: online ? 'info' : 'warn', msg: `最近一次心跳${online ? '' : '（已超过心跳间隔，主机可能离线）'}` })
    }
    return out.sort((a, b) => new Date(b.ts) - new Date(a.ts)).slice(0, 60)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [h.first_seen, h.last_seen, h.agent_version, h.os, h.os_name, h.arch, br?.open, data.tasks, scope?.sample_ts, online, disks.length, ifaces.length])

  // ---------------- 日志采集 ----------------
  const logsPane = (
    <div className="ll-ag-pane">
      <div className="ll-ag-sect">
        <div className="ll-ag-sect-hd">
          <b>采集的日志文件</b>
          <span className="ll-ag-sect-n">{logPaths.length ? `${logPaths.length} 个路径` : '未配置'}</span>
        </div>
        <div className="ll-ag-sect-bd">
          {logPaths.length ? (
            <div className="ll-ag-paths">
              {logPaths.map((p) => (
                <div className="ll-ag-path" key={p}>
                  <FileTextOutlined className="ic" />
                  <span className="mono">{p}</span>
                  <Button
                    type="text" size="small" className="del" icon={<CloseOutlined />}
                    onClick={() => setLogPaths((v) => v.filter((x) => x !== p))}
                    disabled={!isAdmin}
                  />
                </div>
              ))}
            </div>
          ) : (
            <div className="ll-ag-empty">还没有指定日志文件，Agent 只采集系统默认日志（syslog / journald）。</div>
          )}
          <div className="ll-ag-path-add">
            <Input
              size="small" value={newPath} onChange={(e) => setNewPath(e.target.value)}
              onPressEnter={addPath} placeholder="/var/log/nginx/access.log"
              className="ll-mono" disabled={!isAdmin}
            />
            <Button size="small" icon={<PlusOutlined />} onClick={addPath} disabled={!isAdmin}>添加</Button>
          </div>
        </div>
      </div>
      <div className="ll-ag-note">
        支持绝对路径（Linux 如 <span className="mono">/var/log/app/error.log</span>，Windows 如 <span className="mono">C:\logs\app.log</span>）。
        留空则采集系统默认日志。保存后 Agent 下次心跳拉取并重启生效。
      </div>
      {logPaths.length > 0 && (
        <div className="ll-ag-test-row">
          <Button size="small" icon={<ExperimentOutlined />} onClick={testPaths}
            loading={probeBusy} disabled={!isAdmin}>测试已添加路径</Button>
          <span className="hint">让 Agent 到目标主机上确认这些文件在不在、能不能读，不用等采集失败才发现填错</span>
        </div>
      )}
      {probe && (
        <div className={`ll-ag-probe ${probe.status}`}>
          {probe.status === 'waiting' && (
            <div className="ll-ag-probe-wait">
              <SyncOutlined spin /> 已交给 Agent，等它下次心跳执行…
              {online ? '一般 30 秒内出结果' : '该主机当前离线，上线后才会执行'}
            </div>
          )}
          {probe.status === 'failed' && (
            <div className="ll-ag-probe-err">
              <ExclamationCircleOutlined /> {probe.error || 'Agent 执行失败'}
              {/未知指令|unknown/i.test(probe.error || '') ? '（当前 Agent 版本不支持路径测试，先升级 Agent）' : ''}
            </div>
          )}
          {probe.status === 'done' && (probe.results.length ? probe.results.map((r) => {
            const okFile = r.exists && !r.is_dir && r.readable
            return (
              <div className={`ll-ag-probe-row ${okFile ? 'ok' : 'bad'}`} key={r.path}>
                {okFile ? <CheckCircleOutlined className="ic" /> : <ExclamationCircleOutlined className="ic" />}
                <span className="mono path">{r.path}</span>
                <span className="meta">
                  {!r.exists ? (r.error || '路径不存在')
                    : r.is_dir ? '是目录，不是日志文件'
                      : !r.readable ? (r.error || '没有读取权限')
                        : `可读 · ${fmtBytes(r.size)} · 最后修改 ${fmtTime(r.mtime)}`}
                </span>
              </div>
            )
          }) : <div className="ll-ag-probe-err">Agent 没有返回结果</div>)}
        </div>
      )}
    </div>
  )

  // ---------------- 主机监控采集 ----------------
  const diskCount = scope?.all_disks ? disks.length : (scope?.disk_mounts || []).filter((m) => disks.some((d) => d.mount === m)).length
  const ifaceCount = scope?.all_interfaces ? ifaces.length : (scope?.selected_interfaces || []).filter((n) => ifaces.some((i) => i.name === n)).length

  const roleBtn = (role, onPick, opts) => (
    <Dropdown
      trigger={['click']}
      disabled={!isAdmin || roleBusy}
      menu={{
        items: opts.map((o) => ({
          key: o.key, label: o.label, disabled: o.disabled,
          icon: o.key === role ? <span className="ll-ag-role-dot" /> : <span className="ll-ag-role-dot ph" />
        })),
        onClick: ({ key }) => onPick(key)
      }}
    >
      <button className={`ll-ag-role ${role === 'system' || role === 'admin' ? 'sys' : ''}`}>
        {opts.find((o) => o.key === role)?.label}<DownOutlined className="car" />
      </button>
    </Dropdown>
  )

  const monitorPane = (
    <div className="ll-ag-pane">
      <div className="ll-ag-note" style={{ marginTop: 0 }}>
        清单取自 Agent 最近一次上报{scope?.sample_ts ? `（${fmtAgo(scope.sample_ts)}）` : '（还没有上报）'}，默认全部采集。
        点右侧「获取分区配置 / 获取网口配置」可勾选要采集的项；分区类型按挂载点自动判定（根 / 引导 / 交换 / 数据），
        环回口自动标注「环回接口」；管理 / 业务网口可点标签切换。
      </div>

      <div className="ll-ag-sect">
        <div className="ll-ag-sect-hd">
          <b>磁盘分区</b>
          <span className="ll-ag-sect-n">{diskCount} / {disks.length} 个采集</span>
          <Button size="small" icon={<DownloadOutlined />} className="ll-ag-sect-btn"
            disabled={!isAdmin} onClick={() => openPick('disks')}>获取分区配置</Button>
        </div>
        <div className="ll-ag-sect-bd">
          {!disks.length ? (
            <div className="ll-ag-empty">Agent 还没上报分区信息{online ? '' : '（当前离线）'}，确认在线后再获取。</div>
          ) : (
            <div className="ll-ag-items">
              {disks.map((d) => (
                <div className={`ll-ag-item ${diskOn(d.mount) ? '' : 'off'}`} key={d.mount}>
                  <span className="ll-ag-item-nm mono">{d.mount}</span>
                  <span className="ll-ag-item-meta">
                    {d.device} · {d.fstype} · {fmtBytes(d.total)} · 已用 {Number(d.used_pct).toFixed(0)}%
                  </span>
                  {!diskOn(d.mount) && <Tag bordered={false} className="ll-ag-off-tag">未采集</Tag>}
                  {/* 分区类型按挂载点自动判定，是客观属性，不再让用户手点「系统/业务」 */}
                  <Tag bordered={false} color={diskKind(d).color}>{diskKind(d).label}</Tag>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      <div className="ll-ag-sect">
        <div className="ll-ag-sect-hd">
          <b>网络接口</b>
          <span className="ll-ag-sect-n">{ifaceCount} / {ifaces.length} 个采集</span>
          <Button size="small" icon={<DownloadOutlined />} className="ll-ag-sect-btn"
            disabled={!isAdmin} onClick={() => openPick('ifaces')}>获取网口配置</Button>
        </div>
        <div className="ll-ag-sect-bd">
          {!ifaces.length ? (
            <div className="ll-ag-empty">Agent 还没上报网口信息{online ? '' : '（当前离线）'}，确认在线后再获取。</div>
          ) : (
            <div className="ll-ag-items">
              {ifaces.map((x) => (
                <div className={`ll-ag-item ${ifaceOn(x.name) ? '' : 'off'}`} key={x.name}>
                  <span className="ll-ag-item-nm mono">{x.name}</span>
                  <Tag bordered={false} className={`ll-ag-state ${x.state === 'up' ? 'up' : ''}`}>{x.state}</Tag>
                  <span className="ll-ag-item-meta">{fmtAddrs(x.addrs) || x.mac || '-'}</span>
                  {!ifaceOn(x.name) && <Tag bordered={false} className="ll-ag-off-tag">未采集</Tag>}
                  {isLoopback(x) ? (
                    <Tooltip title={`${x.name} 的地址是 127.0.0.1（环回），不参与实际采集`}>
                      <Tag bordered={false} color="default" className="ll-ag-loop">环回接口</Tag>
                    </Tooltip>
                  ) : roleBtn(isAdminIface(x.name) ? 'admin' : 'biz', (k) => setIfaceRole(x.name, k), [
                    { key: 'admin', label: '管理网口' },
                    { key: 'biz', label: '业务网口' }
                  ])}
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      <div className="ll-ag-sect">
        <div className="ll-ag-sect-hd"><b>采集频率</b></div>
        <div className="ll-ag-sect-bd ll-ag-freq">
          <span className="ll-ag-freq-item">
            <i>指标采集间隔</i>
            <InputNumber size="small" min={2} max={3600} addonAfter="秒" style={{ width: 170 }} disabled={!isAdmin}
              value={cfg?.interval_sec} onChange={(v) => setCfg((c) => ({ ...c, interval_sec: v }))} />
          </span>
          <span className="ll-ag-freq-item">
            <i>心跳间隔</i>
            <InputNumber size="small" min={10} max={3600} addonAfter="秒" style={{ width: 170 }} disabled={!isAdmin}
              value={cfg?.heartbeat_sec} onChange={(v) => setCfg((c) => ({ ...c, heartbeat_sec: v }))} />
          </span>
        </div>
      </div>

    </div>
  )

  // ---------------- 熔断配置 ----------------
  const b = cfg?.breaker || {}
  const setB = (k, v) => setCfg((c) => ({ ...c, breaker: { ...c.breaker, [k]: v } }))
  const breakerPane = (
    <div className="ll-ag-pane">
      <div className="ll-ag-note" style={{ marginTop: 0 }}>
        任一指标超过阈值即暂停日志上报、指标降频采集；负载回落并保持设定时长后自动恢复，心跳与指标继续。
      </div>
      <div className="ll-ag-sect">
        <div className="ll-ag-sect-hd">
          <b>熔断保护</b>
          <span className="ll-ag-sect-btn">
            <Switch size="small" checked={!!b.enabled} disabled={!isAdmin}
              checkedChildren="启用" unCheckedChildren="关闭" onChange={(v) => setB('enabled', v)} />
          </span>
        </div>
        <div className="ll-ag-sect-bd">
          {!supportsBreaker && (
            <Alert type="warning" showIcon className="ll-ag-alert"
              message="需要 Agent 1.0.2 及以上版本，当前版本的 Agent 会忽略熔断参数" />
          )}
          <Row gutter={12}>
            <Col span={8}>
              <div className="ll-ag-field"><i>CPU 使用率 ≥</i>
                <InputNumber size="small" min={1} max={100} addonAfter="%" disabled={!isAdmin || !supportsBreaker || !b.enabled}
                  value={b.cpu_pct} onChange={(v) => setB('cpu_pct', v)} />
              </div>
            </Col>
            <Col span={8}>
              <div className="ll-ag-field"><i>内存使用率 ≥</i>
                <InputNumber size="small" min={1} max={100} addonAfter="%" disabled={!isAdmin || !supportsBreaker || !b.enabled}
                  value={b.mem_pct} onChange={(v) => setB('mem_pct', v)} />
              </div>
            </Col>
            <Col span={8}>
              <div className="ll-ag-field"><i>网络使用率 ≥</i>
                <InputNumber size="small" min={1} max={100} addonAfter="%" disabled={!isAdmin || !supportsBreaker || !b.enabled}
                  value={b.net_pct} onChange={(v) => setB('net_pct', v)} />
              </div>
            </Col>
          </Row>
          <Row gutter={12}>
            <Col span={8}>
              <div className="ll-ag-field"><i>参考带宽</i>
                <InputNumber size="small" min={1} max={100000} addonAfter="Mbps" disabled={!isAdmin || !supportsBreaker || !b.enabled}
                  value={b.net_ref_mbps} onChange={(v) => setB('net_ref_mbps', v)} />
              </div>
            </Col>
            <Col span={8}>
              <div className="ll-ag-field"><i>最短保持</i>
                <InputNumber size="small" min={10} max={3600} addonAfter="秒" disabled={!isAdmin || !supportsBreaker || !b.enabled}
                  value={b.hold_sec} onChange={(v) => setB('hold_sec', v)} />
              </div>
            </Col>
            <Col span={8}>
              <div className="ll-ag-field"><i>熔断期间隔</i>
                <InputNumber size="small" min={5} max={3600} addonAfter="秒" disabled={!isAdmin || !supportsBreaker || !b.enabled}
                  value={b.slow_sec} onChange={(v) => setB('slow_sec', v)} />
              </div>
            </Col>
          </Row>
        </div>
      </div>
    </div>
  )

  // ---------------- 运行日志 ----------------
  const runtimePane = (
    <div className="ll-ag-pane">
      <div className="ll-ag-runtime-hd">
        <span><i>最后心跳</i><b>{h.last_seen ? fmtAgo(h.last_seen) : '—'}</b></span>
        <span><i>明细上报</i><b>{scope?.sample_ts ? fmtAgo(scope.sample_ts) : '—'}</b></span>
        <span><i>指标间隔</i><b>{cfg?.interval_sec ? `${cfg.interval_sec} 秒` : '—'}</b></span>
        <span><i>心跳间隔</i><b>{cfg?.heartbeat_sec ? `${cfg.heartbeat_sec} 秒` : '—'}</b></span>
        <span><i>熔断</i><b>{br?.open ? '已触发' : (b.enabled ? '监控中' : '关闭')}</b></span>
      </div>
      <div className="ll-ag-logbox">
        {!events.length ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无运行事件" />
        ) : events.map((e, i) => (
          <div className={`ll-ag-log-row ${e.level}`} key={`${e.ts}-${i}`}>
            <span className="ts">{fmtTime(e.ts)}</span>
            <span className="lv">{e.level === 'error' ? '错误' : e.level === 'warn' ? '警告' : '信息'}</span>
            <span className="msg">{e.msg}</span>
          </div>
        ))}
      </div>
      <div className="ll-ag-note" style={{ marginBottom: 0 }}>
        这里是服务端记录的 Agent 运行事件（注册、心跳、明细上报、熔断、指令执行）。
        本机完整运行日志在主机上执行 <Paragraph copyable className="ll-mono ll-ag-cmd">tmagent logs -f</Paragraph> 查看。
      </div>
    </div>
  )

  return (
    <Modal
      open={open} onCancel={onClose} width={820} centered destroyOnClose
      styles={{ body: { maxHeight: 'calc(100vh - 230px)', overflowY: 'auto', paddingTop: 12 } }}
      title={
        <Space size={8}>
          <CloudServerOutlined />
          <span>Agent 管理与配置 · {h.hostname || h.ip || ''}</span>
          <Button size="small" type="text" icon={<ReloadOutlined />} onClick={load} loading={loading}>刷新</Button>
        </Space>
      }
      footer={
        <div className="ll-ag-modal-foot">
          <span className="ll-ag-foot-hint">
            {tab === 'runtime' ? '运行日志为只读' : '保存会把日志采集、采集频率、熔断配置一起下发给 Agent，重启后生效'}
          </span>
          <Space>
            {tab !== 'runtime' && (
              <Button type="primary" loading={busy} disabled={!isAdmin || !cfg}
                onClick={() => dispatchConfig()}>保存并下发</Button>
            )}
            <Button onClick={onClose}>关闭</Button>
          </Space>
        </div>
      }
    >
      <div className="ll-agent-hd">
        <div className="ll-agent-hd-top">
          <span className={`ll-agent-hd-state ${online ? 'on' : 'off'}`}>
            <i className="dot" />{online ? '在线' : '离线'}
          </span>
          <div className="ll-agent-hd-facts">
            <span><i>版本</i><b>{h.agent_version || '-'}</b>
              {canUpgrade ? (
                <Tooltip title={`平台已备好 v${release.version}，可直接下发升级`}>
                  <em className="ll-ag-ver up">可升 v{release.version}</em>
                </Tooltip>
              ) : release?.version && h.agent_version ? (
                <em className="ll-ag-ver ok">已最新</em>
              ) : null}
            </span>
            <span><i>系统架构</i><b>{(h.os_name || h.os || '-') + ' / ' + (h.arch || '-')}</b></span>
            <span><i>内核</i><b>{h.kernel || '-'}</b></span>
            <span><i>注册</i><b>{h.first_seen ? fmtTime(h.first_seen) : '-'}</b></span>
            <span><i>最后心跳</i><b>{h.last_seen ? fmtAgo(h.last_seen) : '—'}</b></span>
          </div>
        </div>
        <div className="ll-agent-hd-ops">
          <span className="ll-agent-hd-sw">
            <span className="lab">Agent 采集</span>
            {agentOn ? (
              <Popconfirm
                title="关闭这台主机的 Agent 采集？"
                description="关闭后服务端不再接收它的日志与指标，Agent 进程继续运行、心跳照常，可随时再打开。"
                okText="关闭采集" cancelText="取消"
                onConfirm={() => toggleAgent(false)} disabled={!isAdmin}
              >
                <Switch size="small" checked loading={agentBusy} disabled={!isAdmin} />
              </Popconfirm>
            ) : (
              <Switch size="small" checked={false} loading={agentBusy} disabled={!isAdmin}
                onChange={() => toggleAgent(true)} />
            )}
            <span className={`ll-agent-hd-sw-state ${agentOn ? 'on' : 'off'}`}>
              {agentOn ? '采集中' : '已停采'}
            </span>
          </span>
          <span className="ll-agent-hd-div" />
          <Popconfirm
            title="重启该主机的 Agent？"
            description="重启后采集会短暂中断几秒。"
            onConfirm={() => sendTask('restart')}
            disabled={!isAdmin}
          >
            <Button size="small" icon={<SyncOutlined />} disabled={!isAdmin} loading={busy}>重启 Agent</Button>
          </Popconfirm>
          {canUpgrade && (
            <Button size="small" icon={<CloudUploadOutlined />} disabled={!isAdmin}
              onClick={() => setUpgradeOpen(true)}>升级 Agent</Button>
          )}
          <Popconfirm
            title="卸载该主机的 Agent？"
            description="卸载后该主机停止上报，历史数据保留。"
            onConfirm={() => sendTask('uninstall')}
            disabled={!isAdmin}
          >
            <Button size="small" danger icon={<DeleteOutlined />} disabled={!isAdmin}>卸载 Agent</Button>
          </Popconfirm>
        </div>
      </div>

      {br?.open && !dismissed.breaker && (
        <Alert
          type="error" showIcon closable style={{ marginBottom: 12 }}
          onClose={() => dismiss('breaker')}
          message={`熔断保护已触发：${brReason} ${br.value ?? '-'}%（阈值 ${br.limit ?? '-'}%）`}
          description={
            <span style={{ fontSize: 12 }}>
              Agent 已暂停日志上报、指标降频至 {br.slow_sec || '-'} 秒；本次累计丢弃 {br.dropped || 0} 条，
              负载回落后自动恢复，无需人工干预。
            </span>
          }
        />
      )}

      {!supportsRemoteTasks && !dismissed.old && (
        <Alert
          type="warning" showIcon closable style={{ marginBottom: 12 }}
          onClose={() => dismiss('old')}
          message="当前 Agent 版本较旧，远程指令不会被执行"
          description={
            <div style={{ fontSize: 12 }}>
              <div style={{ marginBottom: 6 }}>
                下发后会一直显示「待执行」。先在目标主机执行下面的升级命令（保留原配置），再回来点击重启 / 升级 / 卸载。
              </div>
              <Paragraph copyable className="ll-mono" style={{ fontSize: 11.5, marginBottom: 6 }}>{cmds.upgrade}</Paragraph>
              <div style={{ marginBottom: 6 }}>如果只是要立即卸载，可以直接执行：</div>
              <Paragraph copyable className="ll-mono" style={{ fontSize: 11.5, marginBottom: 0 }}>{cmds.uninstall}</Paragraph>
            </div>
          }
        />
      )}

      <Tabs
        activeKey={tab} onChange={setTab} size="small" className="ll-ag-tabs"
        items={[
          { key: 'logs', label: '日志采集', children: logsPane },
          { key: 'monitor', label: '主机监控采集', children: monitorPane },
          { key: 'breaker', label: '熔断配置', children: breakerPane },
          { key: 'runtime', label: '运行日志', children: runtimePane }
        ]}
      />

      <Modal
        open={!!pick} width={560} destroyOnClose
        title={pick === 'disks' ? '获取分区配置' : '获取网口配置'}
        confirmLoading={pickSaving} onCancel={() => setPick('')} onOk={savePick}
        okText="保存并下发" cancelText="取消"
        okButtonProps={{ disabled: pickLoading || !pickList.length }}
      >
        <div className="ll-agent-cfg-tip">
          从 Agent 最近一次上报取的清单，默认全选；取消勾选的项不再采集。
          保存后 Agent 下次心跳拉取并重启生效。
        </div>
        {pickLoading ? (
          <div className="ll-agent-cfg-empty">正在向 Agent 取最新清单…</div>
        ) : !pickList.length ? (
          <div className="ll-agent-cfg-empty">
            Agent 还没有上报{pick === 'disks' ? '分区' : '网口'}信息，确认 Agent 在线后重试。
          </div>
        ) : (
          <>
            <div className="ll-agent-cfg-list">
              {pickList.map((x) => {
                const key = pick === 'disks' ? x.mount : x.name
                return (
                  <label key={key} className="ll-agent-cfg-row">
                    <Checkbox
                      checked={pickSel.includes(key)}
                      onChange={(e) => setPickSel((v) => e.target.checked
                        ? [...v, key] : v.filter((k) => k !== key))}
                    />
                    <span className="ll-mono ll-agent-cfg-name">{key}</span>
                    {pick === 'disks' ? (
                      <span className="ll-agent-cfg-meta">{x.device} · {x.fstype} · {fmtBytes(x.total)} · 已用 {Number(x.used_pct).toFixed(0)}%</span>
                    ) : (
                      <>
                        <Tag bordered={false} color={x.state === 'up' ? 'success' : 'default'}>{x.state}</Tag>
                        <span className="ll-agent-cfg-meta">{fmtAddrs(x.addrs) || x.mac || '-'}</span>
                      </>
                    )}
                  </label>
                )
              })}
            </div>
            <div className="ll-agent-cfg-sel">
              已选 {pickSel.length} / {pickList.length} 个{pick === 'disks' ? '分区' : '网口'}
              {pickSel.length === pickList.length ? '（全部采集，以后新增的也会自动采集）' : ''}
            </div>
          </>
        )}
      </Modal>

      <Modal
        open={upgradeOpen} title="升级 Agent" width={560} destroyOnClose
        confirmLoading={busy} onCancel={() => setUpgradeOpen(false)} onOk={doUpgrade}
        okText="下发升级" cancelText="取消"
      >
        <div className="ll-ag-upg">
          <div className="ll-ag-upg-row">
            <i>目标主机</i><b>{h.hostname || h.ip || '-'}</b>
            <span className="dim">{release?.platform || '-'}</span>
          </div>
          <div className="ll-ag-upg-row">
            <i>版本变化</i>
            <b>{h.agent_version || '未知'} <span className="arrow">→</span> {release?.version || '未知'}</b>
          </div>
          <div className="ll-ag-upg-row">
            <i>下发文件</i><span className="mono">{release?.file || '-'}</span>
          </div>
        </div>
        <Alert type="info" showIcon style={{ marginBottom: 0 }}
          message="平台会把这台机器对应架构的 Agent 直接下发过去"
          description={<span style={{ fontSize: 12 }}>
            文件来自平台本机（平台构建时已经准备好各架构的 Agent，无需再上传）；
            Agent 收到后替换自身二进制并自动重启，配置与已采集数据都保留。
            指令按心跳拉取，通常 30 秒内执行。
          </span>} />
      </Modal>
    </Modal>
  )
}

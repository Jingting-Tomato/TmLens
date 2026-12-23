// 事件 / 告警详情页的「说明 + 处理建议」生成器。
// 这里只做前端展示层的归纳：不新增后端字段，不改写规则，也不替代原始字段表。
// 匹配不到已知场景时给通用说明，保证任何记录都能打开一份能读的报告。

const str = (v) => (v == null ? '' : String(v))
const low = (v) => str(v).toLowerCase()
const hit = (hay, words) => words.some((w) => low(hay).includes(w))
const arr = (v) => (Array.isArray(v) ? v : v ? [v] : [])
const clip = (v, n = 140) => (str(v).length > n ? str(v).slice(0, n) + '…' : str(v))

export const FIELD_LABELS = {
  时间: '命中时间', 主机: '资产主机', 主机名: '主机名', 资产IP: '资产 IP', 主机IP: '主机 IP',
  IP: 'IP 地址', 来源: '采集来源', user: '用户', 用户: '用户', username: '用户',
  src_ip: '源地址', 源地址: '源地址', src_port: '源端口', 目的地址: '目的地址', dst_ip: '目的地址',
  事件: '事件归类', event: '事件归类', 分类: '日志类型', category: '日志类型',
  级别: '设备级别', severity: '设备级别', 日志等级: '日志等级', risk: '日志等级',
  摘要: '解析摘要', 消息: '原始消息', 原始日志: '原始日志', 解析结果: '解析结果',
  触发窗口秒数: '统计窗口', 命中次数: '窗口命中', 阈值: '触发阈值', 分组: '分组键',
  指标: '指标', 当前值: '当前值', 比较: '比较方式', 持续秒数: '持续时长',
  最后心跳: '最后心跳', 新增端口: '新增端口', 数量: '端口数量', 开放端口: '开放端口',
  任务ID: '任务 ID', 类型: '任务类型', 结果: '任务结果', 返回: '任务返回',
  厂商: '厂商', 系统: '系统', 出厂型号: '型号', model: '型号'
}

const PRIORITY = [
  '时间', '主机', '主机名', '资产IP', '主机IP', 'IP', '用户', 'user',
  'src_ip', '源地址', 'src_port', '目的地址', '事件', 'event', '分类', 'category',
  '日志等级', 'risk', '级别', 'severity', '解析结果', '摘要', '原始日志', '消息',
  '触发窗口秒数', '命中次数', '阈值', '分组', '指标', '当前值', '比较', '持续秒数',
  '最后心跳', '新增端口', '数量', '开放端口', '任务ID', '类型', '结果', '返回',
  '厂商', '系统', '出厂型号', 'model', '来源'
]

export function friendlyFields(row) {
  const d = row?.detail || {}
  const keys = Object.keys(d).sort((a, b) => {
    const ia = PRIORITY.indexOf(a), ib = PRIORITY.indexOf(b)
    return (ia < 0 ? 999 : ia) - (ib < 0 ? 999 : ib)
  })
  return keys.map((k) => {
    const v = d[k]
    return {
      key: k,
      label: FIELD_LABELS[k] || k,
      value: typeof v === 'object' && v !== null ? JSON.stringify(v) : str(v)
    }
  }).filter((x) => x.value !== '' && x.value !== 'null' && x.value !== 'undefined')
}

export function formatConditions(cond, kind) {
  const c = cond || {}
  const bits = []
  const evs = arr(c.event).map((x) => (typeof x === 'object' ? str(x.key || x.value) : str(x))).filter(Boolean)
  if (evs.length) bits.push('事件 ' + evs.join(' / '))
  if (arr(c.keyword).length) bits.push('关键词 ' + arr(c.keyword).join(' / '))
  if (arr(c.severity).length) bits.push('设备级别 ' + arr(c.severity).join(' / '))
  if (arr(c.category).length) bits.push('日志类型 ' + arr(c.category).join(' / '))
  if (c.hostname) bits.push('资产 ' + str(c.hostname))
  if (c.host_ip) bits.push('资产 IP ' + str(c.host_ip))
  if (c.src_ip) bits.push('源 IP ' + str(c.src_ip))
  if (c.source) bits.push('来源 ' + str(c.source))
  if (c.risk_min !== undefined || c.risk_max !== undefined) {
    bits.push(`日志等级 ${c.risk_min ?? 0} - ${c.risk_max ?? 7}`)
  }
  if (arr(c.fields).length) {
    bits.push(...arr(c.fields).map((f) => {
      if (typeof f === 'string') return '字段 ' + f
      return `字段 ${f.key || ''} ${f.op || 'eq'} ${str(f.value ?? '')}`
    }))
  }
  if (c.ip_prefix) bits.push('网段 ' + str(c.ip_prefix))
  if (c.task_type) bits.push('任务 ' + str(c.task_type))
  if (c.metric) bits.push('指标 ' + str(c.metric))
  if (c.op) bits.push('比较 ' + str(c.op))
  if (c.value !== undefined) bits.push('阈值 ' + str(c.value))
  if (kind === 'alert' && c.group_by) bits.push('分组 ' + str(c.group_by))
  return bits.length ? bits.join(' · ') : '未设置额外条件（全量匹配）'
}

const PRESETS = {
  brute_force: {
    label: '疑似暴力破解',
    domain: '身份鉴别 · 高频失败',
    summary: (c) => `${c.host ? `资产「${c.host}」` : '某台资产'}在 ${c.time || '最近'} 出现连续登录失败，${c.src ? `主要来源为 ${c.src}` : '来源集中在同一地址'}${c.user ? `，尝试账号 ${c.user}` : ''}。该模式符合口令猜测 / 暴力破解特征。`,
    impact: '若攻击者猜中凭据，可能取得主机或业务系统访问权限；持续失败也会挤占认证服务并污染审计日志。',
    cause: '常见原因包括自动化脚本猜口令、弱口令扫描、配置错误的定时任务，或运维人员短时间多次输错密码。',
    advice: [
      { title: '先确认来源是否可信', detail: '在字段里查看源地址与账号，对照堡垒机 / 运维网段；若是自己的扫描器，先加白名单。' },
      { title: '立即抑制高频来源', detail: '在边界防火墙或主机侧临时封禁源 IP，并启用 fail2ban / 登录失败锁定策略。' },
      { title: '核对是否出现成功登录', detail: '在同一时间窗检索该来源的成功登录事件；一旦成功，按入侵事件处理并保留日志。' },
      { title: '收紧凭据策略', detail: '禁用弱口令与共享账号，启用 SSH 密钥登录、MFA，限制 root 直接登录。' },
      { title: '收敛订阅噪声', detail: '确认为正常运维后，调整规则的阈值 / 冷却或对可信来源加白名单。' }
    ]
  },
  ssh_failed: {
    label: 'SSH 登录失败',
    domain: '身份鉴别 · 单次失败',
    summary: (c) => `${c.host ? `资产「${c.host}」` : '某台资产'}在 ${c.time || '最近'} 记录一次 SSH 登录失败${c.src ? `，来源 ${c.src}` : ''}${c.user ? `，账号 ${c.user}` : ''}。${c.raw ? `命中内容：${clip(c.raw)}。` : ''}`,
    impact: '单次失败多为误输或配置问题；若同一来源反复出现，则升级为暴力破解风险。',
    cause: '密码输错、账号被锁定、密钥过期、sshd 配置变更，或自动化工具使用旧凭据。',
    advice: [
      { title: '核对账号与来源', detail: '确认用户是否在维护窗口内登录，源地址是否为堡垒机或运维终端。' },
      { title: '查看同时间窗', detail: '筛选该源地址最近 30 分钟的登录记录，看是否伴随其它失败或成功登录。' },
      { title: '检查认证服务', detail: '在主机上查看 /var/log/auth.log 或 journald -u sshd，确认失败原因与锁定状态。' },
      { title: '必要时调整规则', detail: '若为已知自动化账号，修正凭据或调整订阅条件，避免长期刷屏。' }
    ]
  },
  host_offline: {
    label: '主机离线',
    domain: '可用性 · 心跳中断',
    summary: (c) => `资产「${c.host || '未命名主机'}」在 ${c.time || '最近'} 被判定为离线${c.last ? `，最后心跳 ${c.last}` : ''}。平台在心跳超时后生成此记录。`,
    impact: '该主机上的日志与性能指标会停止更新，监控出现盲区；若承载业务，可能已影响服务可用性。',
    cause: '主机宕机或重启、Agent 进程退出、网络 / 防火墙变更、采集端服务异常，或主机时间与平台偏差过大。',
    advice: [
      { title: '确认主机是否存活', detail: '先 ping / SSH 登录主机，无法登录则联系机房或云厂商确认电源与网络。' },
      { title: '检查 Agent 状态', detail: '登录主机执行 systemctl status loglens-agent；进程不在则重启并查看运行日志。' },
      { title: '核对最近变更', detail: '查看最后心跳时间点前后的网络、防火墙、系统升级或安全软件变更。' },
      { title: '恢复后验证数据', detail: '确认主机监控曲线与日志是否续传；若长时间缺口，检查 Agent 缓存补报。' }
    ]
  },
  host_online: {
    label: '主机上线',
    domain: '可用性 · 状态恢复',
    summary: (c) => `资产「${c.host || '未命名主机'}」在 ${c.time || '最近'} 恢复心跳，平台判定为主机上线。`,
    impact: '说明采集链路已恢复；如果此前有离线告警，可据此关闭对应告警。',
    cause: '主机重启完成、网络恢复、Agent 重新启动，或新主机首次接入。',
    advice: [
      { title: '确认数据是否续传', detail: '到主机监控页看 CPU / 内存曲线是否重新出现，日志页看最新时间是否跟上。' },
      { title: '核对未处置告警', detail: '若此前有离线告警，确认后执行处置，避免重复通知。' },
      { title: '记录变更原因', detail: '如属计划内重启或扩容，在工单里记录，便于以后区分真实故障。' }
    ]
  },
  asset_found: {
    label: '资产发现',
    domain: '资产盘点 · 新资产',
    summary: (c) => `在 ${c.time || '最近'} 发现新资产${c.ip ? ` ${c.ip}` : ''}${c.host ? `（${c.host}）` : ''}${c.vendor ? `，厂商 ${c.vendor}` : ''}${c.os ? `，系统 ${c.os}` : ''}${c.ports ? `，开放端口 ${c.ports}` : ''}。`,
    impact: '未登记资产可能绕过日志与监控策略，需要先确认归属与用途，再纳入台账。',
    cause: '新设备上线、扫描网段扩大、临时设备接入，或原有资产更换 IP。',
    advice: [
      { title: '确认资产归属', detail: '核对 IP / MAC / 主机名，找到责任人和业务用途。' },
      { title: '检查开放端口', detail: '对照字段中的端口列表，确认是否有非授权服务暴露。' },
      { title: '纳入资产台账', detail: '补全设备类型、负责人、位置与采集方式，开启日志审计 / 主机监控。' },
      { title: '更新基线', detail: '若属正常扩容，更新资产基线；若非授权，按安全事件流程隔离。' }
    ]
  },
  agent_task: {
    label: 'Agent 任务结果',
    domain: '运维任务 · 执行反馈',
    summary: (c) => `任务 ${c.task || '—'} 在 ${c.time || '最近'} 返回「${c.result || '未知结果'}」${c.host ? `，目标主机 ${c.host}` : ''}。${c.return ? `返回内容：${clip(c.return)}` : ''}`,
    impact: '任务失败会导致配置未下发、升级未完成或 Agent 不在位，影响后续采集与处置。',
    cause: '目标主机离线、权限不足、安装包损坏、网络中断，或任务参数不匹配。',
    advice: [
      { title: '查看任务返回', detail: '展开下方字段表里的「任务返回」，按错误信息定位失败原因。' },
      { title: '确认主机在线', detail: '先在主机监控确认目标主机在线，再重试任务。' },
      { title: '核对任务参数', detail: '检查配置 / 升级包版本与平台版本是否匹配。' },
      { title: '重试并记录', detail: '修复后重新下发任务，并在工单中记录最终结果。' }
    ]
  },
  metric: {
    label: '性能指标超阈',
    domain: '性能容量 · 持续超阈',
    summary: (c) => `资产「${c.host || '未命名主机'}」的 ${c.metric || '性能指标'} 在 ${c.time || '最近'} 达到 ${c.value ?? '—'}，${c.op || '超过'} 阈值 ${c.threshold ?? '—'}，已持续 ${c.duration ?? '—'}。`,
    impact: '持续超阈会导致业务响应变慢、请求失败，严重时引发服务不可用。',
    cause: '业务流量突增、进程泄漏、磁盘写满、定时任务叠加，或阈值设置偏紧。',
    advice: [
      { title: '先看趋势再动手', detail: '到主机监控查看该指标曲线，确认是瞬时抖动还是持续恶化。' },
      { title: '定位资源占用', detail: 'CPU 用 top / ps，内存用 free，磁盘用 df -h，I/O 用 iostat，网络用 sar -n DEV。' },
      { title: '关联变更与业务', detail: '核对同一时间的发布、备份、定时任务和访问量变化。' },
      { title: '执行缓解措施', detail: '按指标限流 / 重启异常进程 / 清理磁盘 / 扩容，处理后观察是否回落。' },
      { title: '校准告警阈值', detail: '若属正常业务峰值，调整规则阈值或持续时间，减少误报。' }
    ]
  },
  new_port: {
    label: '新增开放端口',
    domain: '攻击面 · 端口变更',
    summary: (c) => `扫描发现 ${c.ip || c.host || '某台资产'} 新增 ${c.count || '若干'} 个开放端口：${c.ports || '见下方字段'}。`,
    impact: '新端口扩大了资产暴露面，若未授权可能意味着后门、临时服务或配置错误。',
    cause: '业务上线新服务、容器 / 代理端口映射变更、系统组件自动监听，或恶意程序植入。',
    advice: [
      { title: '核对端口归属', detail: '在主机上执行 ss -lntp，确认监听进程、服务名与责任人。' },
      { title: '判断是否授权', detail: '对照变更单与资产基线；非授权端口按安全事件处理。' },
      { title: '检查暴露范围', detail: '确认端口是否对公网开放，必要时用防火墙限制来源。' },
      { title: '更新资产台账', detail: '授权服务补登端口与用途；非授权服务下线并保留取证信息。' }
    ]
  },
  service_stopped: {
    label: '服务已停止',
    domain: '运行状态 · 服务异常',
    summary: (c) => `${c.host ? `资产「${c.host}」` : '某台资产'}在 ${c.time || '最近'} 记录服务停止${c.raw ? `：${clip(c.raw)}` : ''}。`,
    impact: '服务停止会中断对应业务或采集链路，需尽快确认是否为计划内操作。',
    cause: '计划内维护、服务崩溃、依赖资源不足、配置错误或被人为停止。',
    advice: [
      { title: '确认是否计划内', detail: '先核对变更单与值班记录，排除正常维护。' },
      { title: '查看服务状态', detail: '登录主机执行 systemctl status <服务名>，并查看 journalctl -u <服务名>。' },
      { title: '恢复服务', detail: '确认配置与依赖后重启服务；反复失败时先看日志再处理。' },
      { title: '验证业务', detail: '服务恢复后检查端口、健康检查与相关日志是否恢复正常。' }
    ]
  },
  session: {
    label: '用户会话变化',
    domain: '身份鉴别 · 会话生命周期',
    summary: (c) => `${c.host ? `资产「${c.host}」` : '某台资产'}在 ${c.time || '最近'} 发生用户会话变化${c.user ? `，用户 ${c.user}` : ''}。${c.raw ? `命中内容：${clip(c.raw)}。` : ''}`,
    impact: '会话打开 / 关闭本身属于正常行为；关注非工作时间的异常会话或陌生账号。',
    cause: '用户登录 / 退出、SSH 连接建立与断开、定时任务以服务账号执行。',
    advice: [
      { title: '核对用户与时间', detail: '确认账号是否应在该时间登录，来源 IP 是否为常用终端。' },
      { title: '关联登录事件', detail: '结合登录成功 / 失败记录，判断会话是否伴随异常认证。' },
      { title: '必要时收紧策略', detail: '对陌生账号或非工作时间会话，检查密钥、MFA 与权限范围。' }
    ]
  },
  access_denied: {
    label: '访问被拒绝',
    domain: '访问控制 · 策略拦截',
    summary: (c) => `${c.host ? `资产「${c.host}」` : '某台资产'}在 ${c.time || '最近'} 记录一次访问拒绝${c.src ? `，来源 ${c.src}` : ''}${c.user ? `，用户 ${c.user}` : ''}。${c.raw ? `命中内容：${clip(c.raw)}。` : ''}`,
    impact: '若属正常策略拦截无需处理；若是业务访问被阻断，会影响可用性。',
    cause: 'ACL / 防火墙规则、权限不足、IP 白名单、服务鉴权配置变更。',
    advice: [
      { title: '确认是否符合预期', detail: '核对源地址与目标服务，判断是安全策略生效还是误拦截。' },
      { title: '查看策略命中', detail: '在防火墙 / 应用日志中定位拒绝规则，必要时联系网络或安全团队。' },
      { title: '业务受影响时', detail: '临时放通最小范围并观察，事后补全白名单或权限申请。' }
    ]
  },
  event_generic: {
    label: '订阅事件',
    domain: '业务订阅 · 自定义关注',
    summary: (c) => `${c.host ? `资产「${c.host}」` : '某台资产'}在 ${c.time || '最近'} 触发了「${c.name || '订阅事件'}」${c.event ? `，事件归类为 ${c.event}` : ''}。${c.raw ? `命中内容：${clip(c.raw)}。` : ''}`,
    impact: '这是按订阅规则记录的业务 / 安全关注项，影响程度取决于该规则对应的场景。',
    cause: '日志字段命中订阅条件，或主机 / 资产 / Agent 状态发生变化。',
    advice: [
      { title: '先读命中内容', detail: '结合下方「解析摘要 / 原始消息」判断实际发生了什么。' },
      { title: '核对关键字段', detail: '查看源地址、用户、事件归类等字段，确认是否与业务预期一致。' },
      { title: '判断是否需处置', detail: '需要动作时按资产类型走对应排查流程；只是留痕则标记已读即可。' },
      { title: '优化订阅规则', detail: '若这类事件长期无价值，调整订阅条件或冷却时间。' }
    ]
  },
  alert_generic: {
    label: '告警事件',
    domain: '异常检测 · 规则触发',
    summary: (c) => `${c.host ? `资产「${c.host}」` : '某台资产'}在 ${c.time || '最近'} 触发「${c.name || '告警'}」${c.hits ? `，窗口内命中 ${c.hits} 次` : ''}。${c.raw ? `命中内容：${clip(c.raw)}。` : ''}`,
    impact: '告警代表规则判定为异常，需要确认是真实故障、配置问题还是误报。',
    cause: '日志 / 指标达到规则阈值，或平台检测到离线、新端口等状态变化。',
    advice: [
      { title: '确认触发条件', detail: '查看下方规则与条件，明确是哪一项触发了告警。' },
      { title: '核对原始证据', detail: '展开原始日志与字段表，确认异常是否真实存在。' },
      { title: '执行处置', detail: '按资产与场景排查，恢复后回到这里标记已处置。' },
      { title: '调整规则', detail: '若确认为误报，修正阈值、条件或冷却时间。' }
    ]
  }
}

function scenarioOf(row, isAlert, ctx) {
  const hay = [ctx.name, str(row?.kind), ctx.eventKey, ctx.raw, ctx.metric, ctx.ports].join(' ')
  if (isAlert && (row?.kind === 'metric' || ctx.metric)) return 'metric'
  if (row?.kind === 'new_port' || ctx.ports) return 'new_port'
  if (row?.kind === 'offline' || hit(hay, ['主机离线', 'host_offline', '心跳超时'])) return 'host_offline'
  if (row?.kind === 'host_online' || hit(hay, ['主机上线', 'host_online'])) return 'host_online'
  if (row?.kind === 'asset_found' || hit(hay, ['资产发现', 'asset_found'])) return 'asset_found'
  if (row?.kind === 'agent_task' || ctx.task) return 'agent_task'
  if (hit(hay, ['暴力', '爆破', 'brute', '多次登录失败', 'failed password for invalid'])) return 'brute_force'
  if (hit(hay, ['ssh', '登录失败', 'failed password', 'authentication failure', 'invalid user'])) return 'ssh_failed'
  if (hit(hay, ['服务已停止', 'service stopped', 'stopped'])) return 'service_stopped'
  if (hit(hay, ['session opened', 'session closed', '用户会话'])) return 'session'
  if (hit(hay, ['拒绝', 'dropped', 'denied', 'reject', 'blocked'])) return 'access_denied'
  return isAlert ? 'alert_generic' : 'event_generic'
}

export function buildNarrative(row, isAlert) {
  const d = row?.detail || {}
  const t = (k) => str(d[k])
  const ctx = {
    name: str(row?.title || row?.sub_name || (isAlert ? row?.rule_name : '')),
    host: str(row?.hostname || t('主机') || t('主机名') || t('主机IP') || t('资产IP')),
    src: str(t('源地址') || d.src_ip || t('来源IP') || t('资产IP') || t('IP')),
    user: str(t('用户') || d.user || d.username),
    eventKey: str(t('事件') || d.event || t('解析结果')),
    raw: str(t('原始日志') || t('消息') || row?.summary || t('摘要')),
    time: str(t('时间') || row?.created_at || (isAlert ? row?.last_seen : '')).replace(/\.\d+/, ''),
    last: t('最后心跳'),
    metric: t('指标'),
    value: t('当前值'),
    threshold: t('阈值'),
    op: t('比较'),
    duration: t('持续秒数'),
    ports: t('新增端口'),
    count: t('数量'),
    task: t('任务ID'),
    result: t('结果'),
    return: t('返回'),
    vendor: t('厂商'),
    os: t('系统'),
    hits: str(row?.hit_count || t('命中次数'))
  }
  const scenario = scenarioOf(row, isAlert, ctx)
  const preset = PRESETS[scenario] || (isAlert ? PRESETS.alert_generic : PRESETS.event_generic)
  const summary = preset.summary(ctx)
  const timeline = []
  if (isAlert && row?.first_seen) timeline.push({ time: row.first_seen, label: '首次触发', tone: 'blue' })
  timeline.push({
    time: isAlert ? (row?.last_seen || ctx.time) : (row?.created_at || ctx.time),
    label: isAlert ? '最近触发' : '事件发生',
    tone: isAlert ? 'orange' : 'blue'
  })
  if (row?.acked_at) timeline.push({ time: row.acked_at, label: `已处置${row.acked_by ? ' · ' + row.acked_by : ''}`, tone: 'green' })
  else if (isAlert) timeline.push({ time: '', label: '待处置', tone: 'red' })
  else if (row?.status === 'new') timeline.push({ time: '', label: '未读', tone: 'red' })

  const reportLines = [
    `【${isAlert ? '告警' : '事件'}报告】${ctx.name || preset.label}`,
    `类型：${preset.label} / ${preset.domain}`,
    `时间：${ctx.time || '—'}`,
    `资产：${ctx.host || '—'}`,
    `说明：${summary}`,
    `影响：${preset.impact}`,
    `可能原因：${preset.cause}`
  ]
  if (row?.advice) reportLines.push(`规则补充处置建议：\n${row.advice}`)
  reportLines.push('处理建议：', ...preset.advice.map((a, i) => `${i + 1}. ${a.title}：${a.detail}`))
  if ((row?.hits || []).length > 1) {
    reportLines.push('', `合并命中明细（共 ${row.hits.length} 条）：`)
    row.hits.forEach((h, i) => reportLines.push(`${i + 1}. ${h.ts || '—'} ${h.summary || h.raw || ''}`))
  }
  const report = reportLines.join('\n')

  return { scenario, ...preset, ctx, summary, timeline, report }
}

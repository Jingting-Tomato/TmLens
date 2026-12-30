// 统一网关子路径部署（飞牛版 /app/tmlens）时由服务端注入；独立部署为空串。
export const BASE = (typeof window !== 'undefined' && window.__TM_BASE__) || ''

const TOKEN_KEY = 'loglens_token'
const USER_KEY = 'loglens_user'

export const getToken = () => localStorage.getItem(TOKEN_KEY) || ''
export const getUser = () => {
  try { return JSON.parse(localStorage.getItem(USER_KEY) || 'null') } catch { return null }
}
export const saveSession = (token, user) => {
  localStorage.setItem(TOKEN_KEY, token)
  localStorage.setItem(USER_KEY, JSON.stringify(user || null))
}
export const clearSession = () => {
  localStorage.removeItem(TOKEN_KEY)
  localStorage.removeItem(USER_KEY)
}

function qs(params) {
  if (!params) return ''
  const p = new URLSearchParams()
  Object.entries(params).forEach(([k, v]) => {
    if (v !== undefined && v !== null && v !== '') p.append(k, v)
  })
  const s = p.toString()
  return s ? `?${s}` : ''
}

export async function api(path, { method = 'GET', body, params, silent401 = false } = {}) {
  const headers = { 'Content-Type': 'application/json' }
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`
  const res = await fetch(`${BASE}/api${path}${qs(params)}`, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body)
  })
  const text401 = res.status === 401 ? await res.text() : ''
  if (res.status === 401) {
    if (!silent401) {
      clearSession()
      if (!location.pathname.startsWith(BASE + '/login')) location.href = BASE + '/login'
    }
    let d401 = null
    try { d401 = text401 ? JSON.parse(text401) : null } catch { d401 = null }
    const msg = (d401 && d401.error) || '登录已过期'
    const err = new Error(msg)
    err.status = 401
    throw err
  }
  const text = text401 || await res.text()
  let data = null
  try { data = text ? JSON.parse(text) : null } catch { data = { error: text } }
  if (!res.ok) throw new Error((data && data.error) || `请求失败(${res.status})`)
  return data
}

// 文件下载：带鉴权拉取二进制后由浏览器保存。
// 用于许可申请文件这类「点了就直接给文件」的导出动作，不经过 JSON 封装。
export async function apiDownload(path, fallbackName = 'download') {
  const headers = {}
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`
  const res = await fetch(`${BASE}/api${path}`, { headers })
  if (res.status === 401) {
    clearSession()
    if (!location.pathname.startsWith(BASE + '/login')) location.href = BASE + '/login'
    throw new Error('登录已过期')
  }
  if (!res.ok) {
    const text = await res.text()
    let msg = `下载失败(${res.status})`
    try { msg = JSON.parse(text).error || msg } catch { /* 保留默认提示 */ }
    throw new Error(msg)
  }
  const cd = res.headers.get('Content-Disposition') || ''
  const hit = cd.match(/filename="?([^";]+)"?/)
  const name = hit ? hit[1] : fallbackName
  const url = URL.createObjectURL( await res.blob() )
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
  return name
}

// 文件上传（安装包等大文件）：fetch + FormData，不手动设置 Content-Type，
// 由浏览器自动补 multipart boundary。鉴权头与普通接口一致。
export async function apiUpload(path, file, extra = {}) {
  const fd = new FormData()
  fd.append('file', file)
  Object.entries(extra).forEach(([k, v]) => {
    if (v !== undefined && v !== null && v !== '') fd.append(k, v)
  })
  const headers = {}
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`
  const res = await fetch(`${BASE}/api${path}`, { method: 'POST', headers, body: fd })
  if (res.status === 401) {
    clearSession()
    if (!location.pathname.startsWith(BASE + '/login')) location.href = BASE + '/login'
    throw new Error('登录已过期')
  }
  const text = await res.text()
  let data = null
  try { data = text ? JSON.parse(text) : null } catch { data = { error: text } }
  if (!res.ok) throw new Error((data && data.error) || `上传失败(${res.status})`)
  return data
}

export const fmtTime = (v) => {
  if (!v) return '-'
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return String(v)
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

// 人读的本地时间（含毫秒）：`2026-12-06 22:50:15.595`。
// 仅在需要精确到毫秒的场合用；页面展示统一走 fmtTime（不带毫秒），
// 免得详情里带毫秒、列表/信息条不带，看起来像时间对不上。精确值另见 ts_unix_ms。
export const fmtTimeMs = (v) => {
  if (!v) return ''
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return String(v)
  const p = (n, w = 2) => String(n).padStart(w, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ` +
    `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${p(d.getMilliseconds(), 3)}`
}

// ISO 8601（本机时区偏移 + 毫秒）：需要严格 ISO 的场合才用，详情展示不用它。
export const isoTime = (v) => {
  if (!v) return ''
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return String(v)
  const p = (n, w = 2) => String(n).padStart(w, '0')
  const off = -d.getTimezoneOffset() // 分钟，东八区是 +480
  const sign = off < 0 ? '-' : '+'
  const oh = p(Math.floor(Math.abs(off) / 60))
  const om = p(Math.abs(off) % 60)
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T` +
    `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${p(d.getMilliseconds(), 3)}${sign}${oh}:${om}`
}

// 原始日志是否自带等级：syslog 报文以 <PRI> 开头，JSON 应用日志带 level/severity/priority。
// 文件尾随的纯文本日志没有等级数字——后端的 severity 只是关键词推断，
// 这种情况下不输出 severity/level，免得给一条没有等级的日志凭空造出一个等级。
export const rawHasLevel = (r) => {
  const raw = String(r?.raw || '').trim()
  if (!raw) return false
  // syslog RFC3164/5424 的 <PRI>，0-191 是合法范围
  const pri = raw.match(/^<(\d{1,3})>/)
  if (pri) return Number(pri[1]) <= 191
  // JSON 应用日志：解析原文里的顶层键（不是解析后的 fields）
  if (raw.startsWith('{')) {
    try {
      const m = JSON.parse(raw)
      return ['level', 'severity', 'lvl', 'priority', 'PRIORITY', 'Level', 'LevelDisplayName']
        .some((k) => m[k] !== undefined && m[k] !== '')
    } catch { /* 原文不是合法 JSON，按无等级处理 */ }
  }
  return false
}

// 原始日志自带的等级 → Log-Level。syslog PRI 的 severity 是 0-7，越小越严重
//（0 emerg … 7 debug），和 Log-Level 0-7 越大越严重正好相反，所以是倒序映射。
// 0 emerg → 7 紧急，1 alert → 6 警报，2 crit → 5 严重，
// 3 error → 4 错误，4 warn → 3 警告，5 notice → 2 提示，6 info → 1 信息，7 debug → 0 调试。
const PRI_TO_LOG = [7, 6, 5, 4, 3, 2, 1, 0]

// 原文带等级时，直接按原始等级数字定 Log-Level；没带则返回 null 交给规则兜底。
// r.level 是后端把 syslog PRI / JSON level / Windows Level 统一归一化后的 0-7。
export const rawLogLevel = (r) => {
  if (!rawHasLevel(r)) return null
  const lv = Number(r?.level)
  return Number.isInteger(lv) && lv >= 0 && lv <= 7 ? PRI_TO_LOG[lv] : null
}

// 一条日志的标准化记录：详情里的「标准化 JSON」和列表导出共用这一份结构，
// 资产（名称/ID/IP）、时间格式只有一处定义，不会两边各写一套走样。
export const logRecord = (r) => {
  if (!r) return null
  // 字段映射溯源单独提到顶层，fields 里不再重复一遍；详情字段表据此显示「原始 → 标准」。
  const fields = { ...(r.fields || {}) }
  const fieldMap = fields.field_map
  if (fieldMap && Object.keys(fieldMap).length) delete fields.field_map
  const rec = {
    log_id: r.log_id || '',
    ts: fmtTime(r.ts),
    ts_unix_ms: new Date(r.ts).getTime() || null,
    hostname: r.hostname || '',
    host_ip: r.host_ip || '',
    // 设备类型来自资产台账（日志行不存），台账没登记就是空串。
    device_type: r.device_type || '',
    device_node: r.device_node || '',
    source: r.source || '',
    category: r.category || '',
    // 对外只输出新的 0-7 日志等级；内部 risk 0-7 只是后端口径，不再暴露到界面/JSON。
    log_level: logLevelOf(r),
    facility: r.facility || '',
    app: r.app || '',
    event: r.event || '',
    message: r.message || '',
    summary: r.summary || '',
    fields,
    raw: r.raw || ''
  }
  if (fieldMap && Object.keys(fieldMap).length) rec.field_map = fieldMap
  // severity/level 只在原文真带等级时出现：文件尾随的纯文本日志没有等级数字，
  // 后端按关键词推断出的 severity 不该冒充原始等级写进 JSON。
  if (rawHasLevel(r)) {
    rec.severity = r.severity || ''
    rec.level = Number(r.level) || 0
  }
  // 安全等级只有规则打开「安全等级」开关（或本身就是安全日志）才输出：关闭时整档不出现，
  // 不写 null 占位，严格做到「只做日志等级」（详情信息条同样整栏隐藏）。
  const sl = secLevelOf(r)
  if (sl !== null) rec.sec_level = sl
  // 入库时间只有后端真写了才有；取不到就不输出，免得给出 0001-01-01 的假值
  if (r.ingested_at && !String(r.ingested_at).startsWith('0001-')) {
    rec.ingested_at = fmtTime(r.ingested_at)
  }
  return rec
}

export const fmtAgo = (v) => {
  if (!v) return '-'
  const diff = (Date.now() - new Date(v).getTime()) / 1000
  if (diff < 60) return `${Math.max(1, Math.floor(diff))} 秒前`
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  return `${Math.floor(diff / 86400)} 天前`
}

export const fmtBytes = (v) => {
  const n = Number(v || 0)
  if (n < 1024) return `${Math.round(n)} B`
  if (n < 1024 ** 2) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 ** 3) return `${(n / 1024 ** 2).toFixed(1)} MB`
  if (n < 1024 ** 4) return `${(n / 1024 ** 3).toFixed(2)} GB`
  return `${(n / 1024 ** 4).toFixed(2)} TB`
}

export const fmtBps = (v) => `${fmtBytes(v)}/s`

export const SEVERITY_COLOR = {
  emergency: 'magenta', alert: 'red', critical: 'red',
  error: 'volcano', warning: 'orange', notice: 'blue',
  info: 'default', debug: 'default'
}

//  syslog 级别 → 中文。同时收录常见缩写（err/warn/crit），
//  日志里偶有设备直接上报缩写，保证也能显示中文。
export const SEVERITY_LABEL = {
  emergency: '紧急', emerg: '紧急', alert: '警报', critical: '严重', crit: '严重',
  error: '错误', err: '错误', warning: '警告', warn: '警告',
  notice: '通知', info: '信息', debug: '调试'
}
export const severityLabel = (v) => SEVERITY_LABEL[String(v || '').toLowerCase()] || v

// —— 全站统一等级口径 ——
// 后端仍以 risk 0-7 作为内部计算/存储口径（告警引擎、历史数据依赖它），
// 但界面、筛选、导出、订阅告警条件一律用日志等级，0-7 不再出现在任何用户可见处。
// 日志等级对齐 syslog 八级（debug/info/notice/warn/error/crit/alert/emerg），
// 用中文名从 L0 起共八级：调试/信息/提示 + 低级/中级/高级/重大/紧急风险。
// 安全等级不再单独判定：规则打开开关后按日志等级推导，档位只有一套。
// syslog 的 severity 只是设备原始值，仅用于溯源，不作为展示口径。
export const LOG_LEVEL_LABEL = ['调试日志', '信息日志', '提示日志', '低级风险', '中级风险', '高级风险', '重大风险', '紧急风险']
export const SEC_LEVEL_LABEL = ['行为审计', '低危告警', '中危告警', '高危告警', '紧急告警']
// 每档一句说明，只在等级帮助里用；和等级名分开，避免名称又被塞回"对应信息"那种长句。
export const LOG_LEVEL_DESC = [
  '调试详情，生产一般不开，只记录不处置',
  '普通信息（启动、重载），行为审计不告警',
  '正常但值得留意的事件，行为审计不告警',
  '异常但不阻断请求，巡检时关注',
  '请求处理出错（上游超时、权限等），当日跟进',
  '严重条件、影响服务，1 小时内响应',
  '必须立刻处置，避免影响扩大',
  '系统不可用，立即抢修'
]
export const SEC_LEVEL_DESC = [
  '正常行为留痕',
  '轻微安全征兆',
  '需要关注的安全风险',
  '核心资产受到威胁',
  '确认的安全事件，立即处置'
]
export const LOG_LEVEL_HEX = ['#94a3b8', '#2563eb', '#0e9f9f', '#d97706', '#ea580c', '#dc2626', '#b91c1c', '#a21caf']
export const SEC_LEVEL_HEX = ['#2563eb', '#d97706', '#ea580c', '#dc2626', '#a21caf']
// 四张映射表与后端 internal/logparse/levels.go 一一对应，改一处要同步另一处。
// risk 0流水/1调试/2审计/3异常/4低危/5中危/6高危/7灾难 → 日志八级。
// 内部只有 8 档 risk，L6（警报日志）与 L7（紧急日志）共用 risk 7 最高档。
export const RISK_TO_LOG = [0, 0, 1, 2, 3, 4, 5, 7]
export const LOG_TO_RISK = [0, 2, 3, 4, 5, 6, 7, 7]
// 安全等级由日志等级直接推导：L0-L2 → 行为审计；L3-L7 → 低/中/高/紧急告警（L6/L7 同为紧急）。
export const LOG_TO_SEC = [0, 0, 0, 1, 2, 3, 4, 4]
export const SEC_TO_LOG = [2, 3, 4, 5, 6]
const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, Number(v) || 0))
export const riskToLog = (v) => RISK_TO_LOG[clamp(v, 0, 7)]
export const logToRisk = (v) => LOG_TO_RISK[clamp(v, 0, 7)]
// 精确筛选 L{n} 时，后端 risk 口径要覆盖所有映射到该级的 risk 值：
// L0→{0,1}  L1→{2}  L2→{3}  L3→{4}  L4→{5}  L5→{6}  L6/L7→{7}
export const LOG_RISK_SPAN = [[0, 1], [2, 2], [3, 3], [4, 4], [5, 5], [6, 6], [7, 7], [7, 7]]
export const logToRiskSpan = (v) => LOG_RISK_SPAN[clamp(v, 0, 7)]
export const logToSec = (v) => LOG_TO_SEC[clamp(v, 0, 7)]
export const secToLog = (v) => SEC_TO_LOG[clamp(v, 0, 4)]
export const logLevelLabel = (v) => LOG_LEVEL_LABEL[clamp(v, 0, 7)]
export const secLevelLabel = (v) => SEC_LEVEL_LABEL[clamp(v, 0, 4)]
// 兜底解析（没命中任何规则，parser=fallback 且无事件）：界面统一按「原始日志 / 兜底解析 / L0」展示，
// 不再沿用从来源猜出来的分类（如安全日志）和等级，避免没解析的日志看着像解析成功。
// 用户在详情里手动调整过属性（risk_override / log_level_override）后按调整后的口径展示。
export const isFallbackLog = (r) => !r?.event && String(r?.fields?.parser || '').toLowerCase() === 'fallback'
  && !r?.fields?.risk_override && r?.fields?.log_level_override === undefined

// 一条日志最终展示的日志等级：
// ① 兜底解析固定 L0；
// ② 原文自带等级数字 → 直接按原始等级映射（rawLogLevel）；
// ③ 原文没带 → 用规则库的兜底日志等级（log_rule）；
// ④ 规则也没指定 → 由内部 risk 折下来。
export const logLevelOf = (r) => {
  if (isFallbackLog(r)) return 0
  // 用户在详情里调整过的等级最优先：详情「编辑属性」记精确档位（log_level_override），
  // 「调整等级」/解析编辑按 risk 覆盖（risk_override）。覆盖必须压过原文自带等级与规则默认档，
  // 否则原文带 <PRI> 或规则配了 log_rule 的日志怎么改都不变。
  const ov = r?.fields?.log_level_override
  if (ov !== undefined && ov !== null && ov !== '') return clamp(ov, 0, 7)
  if (r?.fields?.risk_override) return riskToLog(r?.risk)
  const raw = rawLogLevel(r)
  if (raw !== null) return raw
  const v = r?.fields?.log_rule
  return v === undefined || v === null || v === '' ? riskToLog(r?.risk) : clamp(v, 0, 7)
}
// 安全等级：规则打开「安全等级」开关才展示，档位直接由日志等级推导，
// 规则不能再单独指定一个和日志等级不一致的值（避免两套等级打架）。兜底解析不参与。
export const secLevelOf = (r) => {
  if (isFallbackLog(r) || !r?.fields || !r.fields.sec_on) return null
  return logToSec(logLevelOf(r))
}
// 日志类型 / 事件归类的展示口径：兜底解析显示「原始日志」「兜底解析」。
export const logCategoryLabel = (r) => (isFallbackLog(r) ? '原始日志' : (CATEGORY_LABEL[r?.category] || r?.category || ''))
export const logCategoryTag = (r) => (isFallbackLog(r) ? 'default' : (CATEGORY_TAG[r?.category] || 'default'))
export const logEventLabel = (r) => (isFallbackLog(r) ? '兜底解析' : (r?.event ? eventLabel(r.event) : ''))
// 日志类型：由规则库里每条规则的 category 决定，命中规则后写进日志；
// 未命中规则时按接入来源兜底。内部仍用英文 key（历史数据不动），这里只管中文显示。
export const CATEGORY_LABEL = {
  security: '安全日志', system: '系统日志', audit: '审计日志',
  app: '应用日志', network: '网络设备日志', metric: '性能监控',
  database: '数据库日志', unknown: '未分类'
}

// 标签用预设色名（浅底 + 同色文字），图表用上面的十六进制
export const CATEGORY_TAG = {
  security: 'red', system: 'blue', audit: 'purple',
  app: 'cyan', network: 'green', metric: 'geekblue',
  database: 'volcano', unknown: 'default'
}

export const CATEGORY_COLOR = {
  security: '#dc2626', system: '#2563eb', audit: '#7c3aed',
  app: '#0891b2', network: '#059669', metric: '#4f46e5',
  database: '#ea580c', unknown: '#94a3b8'
}

// 日志类型 → 中文名 + 标签色。审计日志（audit）与告警日志（alert）是安全场景最关心的两类，
// 流量（traffic）、访问（access）、系统（system）、应用（app）用于区分设备行为与业务日志。
// 用途标签：与分类正交，一条日志可以同时是审计留痕和安全事件。
// 没有「告警」——告警由告警规则运行时判定，不是日志的种类。
export const TAG_LABEL = {
  audit: '审计留痕', security: '安全关注'
}
export const TAG_TAG = {
  audit: 'purple', security: 'red'
}

// 解析字段名 → 中文名。日志详情/试跑里把 src_ip 这类英文 key 显示成中文，
// 未收录的字段保持原样，不影响后端存储。
export const FIELD_LABELS = {
  src_ip: '源 IP', dst_ip: '目的 IP', src_port: '源端口', dst_port: '目的端口',
  client_ip: '客户端 IP', client_port: '客户端端口', ip: 'IP 地址', mac: 'MAC 地址',
  proto: '协议', module: '模块', evt: '事件', event_id: '事件 ID', facility: '设施',
  user: '用户', username: '用户名', role: '角色', pid: '进程号', proc: '进程', tid: '线程号',
  session: '会话', session_id: '会话 ID', service: '服务',
  action: '动作', status: '状态', method: '方法', url: 'URL', path: '路径',
  reason: '失败原因', dropped: '丢弃条数',
  file: '文件', bytes: '字节数', dur: '时长', flags: '标志', flag: '标志',
  backend: '后端', frontend: '前端', server: '服务器', client: '客户端',
  chain: '规则链', cache: '缓存', comp: '组件', req: '请求', sub: '子类型', subtype: '子类型',
  id: 'ID', line: '行号', mmdd: '月日', time: '时间', topic: '主题', sa: '安全关联',
  msg: '消息', lvl: '级别', ts: '时间',
  // 标准化记录（logRecord）的顶层字段：详情「日志详情」区用「中文（key）」紧凑展示
  log_id: '日志编号', ts_unix_ms: '毫秒时间戳', host_id: '资产 ID',
  hostname: '主机名', host_ip: '资产 IP', source: '日志来源', category: '日志类型',
  device_type: '设备类型', device_node: '设备子项',
  severity: '设备级别', level: '设备原始级别', app: '应用',
  log_level: '日志等级', sec_level: '安全等级',
  log_rule: '规则日志等级', sec_on: '安全等级', risk_rule: '规则日志等级',
  event: '事件归类', message: '日志内容', summary: '解析结果', raw: '原始日志',
  ingested_at: '入库时间',
  tags: '用途标签', device_ip: '采集地址', reported_hostname: '报文主机名',
  // Agent 性能采样（metric.snapshot）的标准字段，与 host_metrics 列同名
  cpu_pct: 'CPU 使用率', cpu_max_pct: 'CPU 峰值', mem_pct: '内存使用率', mem_max_pct: '内存峰值',
  swap_pct: 'Swap 使用率', load1: '负载 1m', load5: '负载 5m', load15: '负载 15m',
  disk_pct: '磁盘使用率', disk_max_pct: '磁盘峰值', disk_mount: '最忙分区', disk_mount_pct: '分区使用率',
  disk_parts: '磁盘分区明细',
  net_rx_bps: '入向流量', net_tx_bps: '出向流量', proc_count: '进程数', proc_max: '进程数峰值',
  window_s: '汇总窗口(秒)', sample_count: '采样点数', cpu_count: 'CPU 核数',
  mem_total_mb: '内存总量(MB)', uptime_s: '运行时长(秒)', tcp_conns: 'TCP 连接数',
  agent_version: 'Agent 版本', agent_mode: 'Agent 模式',
  field_map: '字段映射', parser: '解析规则 Key', parser_rule: '命中解析规则', parser_rule_id: '规则 ID',
  // 代码里实现的解析器命中时记的 key（与 parser 的 field:/builtin: 前缀一一对应）；
  // 不给中文名的话详情字段表里只会孤零零显示一个 internal_rule，看着像漏了标签
  internal_rule: '内置解析器 Key',
  // 网络设备会话/流日志（H3C Comware session 等）解析出来的字段。
  // 设备的 NatSrc/NatDst 是「转换后」的地址，源目地址字段本身是转换前，标签里写清前后。
  nat_src_ip: 'NAT 后源地址', nat_src_port: 'NAT 后源端口',
  nat_dst_ip: 'NAT 后目的地址', nat_dst_port: 'NAT 后目的端口', nat: '地址转换',
  init_pkts: '发起报文数', init_bytes: '发起字节数', reply_pkts: '响应报文数', reply_bytes: '响应字节数',
  app_proto: '应用协议', app_category: '应用分类', session_action: '会话动作',
  log_source: '日志源版本', log_type: '报文类型', device_level: '模块级别',
  begin_time: '开始时间', end_time: '结束时间', vsys: '虚拟系统', vlan: 'VLAN 号', vni: 'VNI',
  recv_vpn: '接收 VPN', send_vpn: '发送 VPN', iface: '接口',
  // 设备时钟与接收时刻不一致时留的档（见 parse.go 的未来时间修正）
  clock_skew_s: '时钟偏差(秒)', reported_ts: '报文时间',
  // 交换机 / 防火墙 / 安全设备（Cisco、华为、H3C、锐捷、飞塔、派拓、瞻博、山石…）
  // 统一落到这几个字段上，页面按同一套中文名展示，换厂商也不用重新对表。
  link_state: '接口状态', policy: '命中策略', policy_id: '策略 ID', acl: 'ACL 名称',
  threat: '威胁名称', threat_category: '威胁类别', threat_id: '威胁 ID',
  severity_raw: '设备严重度', direction: '流量方向', log_subtype: '报文子类型',
  src_zone: '源安全域', dst_zone: '目的安全域',
  src_intf: '源接口', dst_intf: '目的接口', serial: '设备序列号',
  mnemonic: '助记符', detail: '日志描述', msgid: '报文 ID',
  pkts_in: '入向报文数', pkts_out: '出向报文数',
  bytes_in: '入向字节数', bytes_out: '出向字节数', duration: '持续时长',
  nat_type: '转换类型', rule_count: '规则条数', count: '条数'
}

// 现场自定义字段字典（来自 /api/parser-fields），覆盖同名内置项。
let CUSTOM_FIELD_LABELS = {}
export const setFieldLabels = (items = []) => {
  const map = {}
  ;(items || []).forEach((it) => { if (it?.key && it?.label) map[it.key] = it.label })
  CUSTOM_FIELD_LABELS = map
}
// 把字段名翻译成中文，自定义优先，未收录的返回原名。
export const fieldLabel = (k) => CUSTOM_FIELD_LABELS[k] || FIELD_LABELS[k] || k

// 归一化事件名 → 中文。事件名是规则里约定的分类编码（如 fw.session / http.access），
// 页面展示时翻译成中文更直观；未收录的保持原样。
export const EVENT_LABELS = {
  // 系统例行（高频，列表里最常见）
  'metric.snapshot': '性能采样',
  'auth.session': '用户会话', 'service.started': '服务已启动', 'service.stopped': '服务已停止',
  'service.failed': '服务启动失败', 'service.scope_consumed': '会话资源消耗',
  'cron.job': '定时任务', 'selinux.denied': 'SELinux 拦截',
  'kernel.oom_kill': '内核 OOM', 'kernel.segfault': '内核段错误', 'kern.log': '内核日志',
  // SSH / sudo / 认证
  'ssh.login_success': 'SSH 登录成功', 'ssh.login_failed': 'SSH 登录失败',
  'ssh.invalid_user': 'SSH 非法用户', 'ssh.auth_exceeded': 'SSH 认证超限',
  'ssh.connection_closed': 'SSH 连接关闭', 'sudo.command': 'sudo 提权',
  'auth.failure': '认证失败', 'auth.radius': 'RADIUS 认证',
  // Windows
  'win.event': 'Windows 事件', 'win.login_success': 'Windows 登录成功',
  'win.login_failed': 'Windows 登录失败', 'win.logoff': 'Windows 注销',
  'win.account_locked': '账户锁定', 'win.process_created': '进程创建',
  'win.service_installed': '服务安装', 'win.explicit_logon': '显式登录',
  'win.group_member_added': '用户组变更', 'win.audit_log_cleared': '审计日志清除',
  // 网络设备 / 防火墙
  'fw.session': '防火墙会话', 'fw.policy': '防火墙策略', 'ids.alert': '入侵检测告警',
  // 交换机 / 路由器 / 安全设备的设备侧事件（字段规则判定，不依赖某家厂商的正则）
  'net.link_state': '接口状态变化',
  'net.link_down': '接口 Down', 'net.link_up': '接口 Up',
  'net.login_success': '设备登录成功', 'net.login_failed': '设备登录失败',
  'net.logout': '设备登出', 'net.config': '配置变更', 'net.attack': '设备攻击告警',
  'net.loop': '环路检测', 'net.routing': '路由协议',
  'net.cisco': '思科设备', 'net.ruijie': '锐捷设备', 'net.mikrotik': 'MikroTik 设备',
  'net.module': '网络模块', 'ruijie.syslog': '锐捷日志', 'mikrotik.routeros': 'MikroTik 路由',
  'fortigate.kv': '飞塔设备', 'paloalto.csv': '派拓设备', 'sangfor.firewall': '深信服防火墙',
  'topsec.firewall': '天融信防火墙', 'hillstone.firewall': '山石防火墙',
  'nsfocus.ips': '绿盟 IPS', 'venustech.ids': '启明星辰 IDS', 'aruba.wlc': 'Aruba 无线',
  'citrix.netscaler': 'Citrix 设备', 'f5.bigip': 'F5 负载均衡',
  'juniper.flow': '瞻博流量', 'juniper.ids': '瞻博 IDS', 'openvpn.server': 'OpenVPN',
  'strongswan.ike': 'IPsec IKE', 'keepalived.vrrp': 'VRRP 切换',
  // 应用 / 中间件 / 数据库
  'http.access': 'HTTP 访问', 'http.error': 'HTTP 错误', 'lb.event': '负载均衡',
  'nginx.access': 'Nginx 访问', 'nginx.error': 'Nginx 错误',
  'apache.access': 'Apache 访问', 'apache.error': 'Apache 错误',
  'tomcat.catalina': 'Tomcat 日志', 'haproxy.http': 'HAProxy 访问',
  'squid.access': 'Squid 访问', 'mail.event': '邮件事件', 'mail.auth': '邮件认证',
  'postfix.maillog': 'Postfix 邮件', 'dovecot.mail': 'Dovecot 邮件',
  'db.log': '数据库日志', 'db.error': '数据库错误', 'mysql.error': 'MySQL 错误',
  'postgres.log': 'PostgreSQL 日志', 'redis.log': 'Redis 日志',
  'rabbitmq.log': 'RabbitMQ 日志', 'elasticsearch.log': 'ES 日志', 'app.es': 'Elasticsearch',
  'app.java': 'Java 应用', 'app.lifecycle': '应用生命周期',
  'mq.event': '消息队列', 'monitor.event': '监控事件',
  'huorong.hress': '火绒终端日志',
  'agent.upgrade': 'Agent 升级', 'agent.uninstall': 'Agent 卸载',
  // 基础设施
  'dhcp.lease': 'DHCP 租约', 'dhcpd.lease': 'DHCP 租约', 'dhcpd.mac': 'DHCP MAC',
  'dns.query': 'DNS 查询', 'bind.dns': 'BIND DNS', 'vpn.session': 'VPN 会话',
  'vpn.ike': 'VPN IKE', 'virt.event': '虚拟化事件', 'vmware.esxi': 'VMware ESXi',
  'storage.event': '存储事件', 'wifi.event': '无线事件',
  'docker.daemon': 'Docker 日志', 'container.event': '容器事件',
  'k8s.event': 'K8s 事件', 'kubernetes.component': 'K8s 组件',
  'ha.failover': '高可用切换', 'cloud.audit': '云审计', 'vendors.nas': 'NAS 设备',
  // Agent 采集器自身
  'agent.start': 'Agent 启动', 'agent.stop': 'Agent 停止',
  'agent.register': 'Agent 注册成功', 'agent.register_fail': 'Agent 注册失败',
  'agent.config': 'Agent 配置更新', 'agent.heartbeat_fail': 'Agent 心跳失败',
  'agent.logs_fail': 'Agent 日志失败', 'agent.metrics_fail': 'Agent 指标失败',
  'agent.collect_drop': 'Agent 缓冲已满', 'agent.collect_error': 'Agent 采集异常',
  'agent.task_ok': 'Agent 指令成功', 'agent.task_fail': 'Agent 指令失败',
  'agent.breaker_on': 'Agent 触发熔断', 'agent.breaker_off': 'Agent 熔断解除',
  // systemd 单元生命周期 / 系统服务（syslog 里出现频率最高的一族）
  'systemd.boot': '系统启动', 'systemd.unit_state': 'systemd 单元状态',
  'systemd.unit_activating': 'systemd 启动中', 'systemd.unit_deactivating': 'systemd 停止中',
  'systemd.unit_reloading': 'systemd 重载中', 'systemd.unit_reloaded': 'systemd 重载完成',
  'systemd.unit_skipped': 'systemd 单元跳过', 'systemd.daemon_reload': 'systemd 重载配置',
  'systemd.job_queued': 'systemd 任务入队', 'systemd.mount': 'systemd 挂载',
  'systemd.unmount': 'systemd 卸载', 'systemd.socket_listen': 'systemd 监听套接字',
  'systemd.socket_close': 'systemd 关闭套接字', 'systemd.target_reached': 'systemd 达成目标',
  'systemd.slice_created': 'systemd 创建切片', 'systemd.slice_removed': 'systemd 移除切片',
  'dbus.service_activate': '服务按需激活', 'dbus.service_activated': '服务激活成功',
  'dns.cache_flush': 'DNS 缓存刷新', 'dns.feature_degraded': 'DNS 特性降级',
  'dns.feature_resumed': 'DNS 特性恢复',
  'fwupd.metadata': '固件元数据更新', 'fwupd.ready': '固件服务就绪',
  'fwupd.refresh': '固件元数据刷新', 'fwupd.stop': '固件服务停止',
  'kernel.workqueue_hog': '内核工作队列占用',
  'logrotate.duplicate': '日志轮转配置重复', 'logrotate.file_error': '日志轮转读取失败',
  'motd.banner': '登录欢迎信息',
  'net.dhcp_acquired': 'DHCP 地址获取', 'net.dhcp_lost': 'DHCP 租约失效',
  'net.enumeration_done': '网络配置枚举', 'net.iface_config': '网卡配置应用',
  'net.ipv6ll': 'IPv6 链路本地地址',
  'packagekit.start': '软件包服务启动', 'packagekit.stop': '软件包服务停止',
  'python.warning': 'Python 运行告警', 'python.warning_context': 'Python 告警上下文',
  'user.created': '用户已创建', 'user.password_changed': '密码已修改',
  // SSH 断开与 Windows 剩余事件
  'ssh.disconnected': 'SSH 连接断开',
  'win.special_privileges': '分配特殊权限', 'win.user_created': '创建用户账户',
  'win.user_deleted': '删除用户账户', 'win.service_state': '服务状态变更'
}
export const eventLabel = (e) => EVENT_LABELS[e]
  || (typeof e === 'string' && e.startsWith('win.event_') ? `Windows 事件 ${e.slice(10)}` : e)

// 授权类型：研发授权 / 试用授权 / 企业版 / 旗舰版，未装许可默认社区版。
// 后端 license.EditionName 是同一套口径；ultimate 兼容早期许可里的旗舰版写法。
export const EDITION_LABEL = {
  community: '社区版', dev: '研发授权', trial: '试用授权',
  enterprise: '企业版', flagship: '旗舰版', ultimate: '旗舰版'
}
export const editionLabel = (e) => EDITION_LABEL[String(e || '').toLowerCase()] || (e || '社区版')
// 研发授权只显示「研发授权」，界面不展示公司名称。
export const editionShowCustomer = (e) => String(e || '').toLowerCase() !== 'dev'

// 复制到剪贴板。内网多是 http 访问，navigator.clipboard 只在安全上下文可用，
// 所以统一带一条 textarea + execCommand 的兜底路径。
export async function copyText(text) {
  const v = String(text ?? '')
  if (!v) return false
  if (navigator.clipboard && window.isSecureContext) {
    try { await navigator.clipboard.writeText(v); return true } catch { /* 继续降级 */ }
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = v
    ta.setAttribute('readonly', '')
    ta.style.cssText = 'position:fixed;top:-1000px;left:-9999px;opacity:0'
    document.body.appendChild(ta)
    ta.select()
    ta.setSelectionRange(0, v.length)
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch { return false }
}

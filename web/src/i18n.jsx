import React, { createContext, useContext, useEffect, useMemo, useState } from 'react'
import { ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import enUS from 'antd/locale/en_US'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'

// 轻量 i18n：不引入 react-i18next 这类重依赖，用「上下文 + 字典」覆盖核心文案。
// 语言是纯展示层偏好，存 localStorage，服务端无需持久化。
// 约定：t(key) 返回当前语言文案；未收录的 key 原样返回，方便渐进式接入。

const LS_KEY = 'll.lang'

export const LANGS = {
  zh: { label: '中文', antd: zhCN },
  en: { label: 'English', antd: enUS }
}

// 核心文案字典。key 用语义化命名，值按语言区分。
const DICT = {
  zh: {
    // 导航
    'nav.overview': '总览',
    'nav.monitor': '监控分析',
    'nav.assets': '资产',
    'nav.system': '系统',
    'nav.hosts': '主机监控',
    'nav.logs': '日志分析',
    'nav.alerts': '安全中心',
    'nav.events': '事件中心',
    'nav.assets.manage': '资产管理',
    'nav.assets.ingest': '收发管理',
    'nav.assets.scan': '资产探测',
    'nav.assets.agent': '客户端',
    'nav.settings': '平台管理',
    'nav.systemSettings': '系统设置',
    'nav.users': '用户与认证',
    'nav.parsers': '规则库管理',
    // 页面标题
    'page.overview': '总览',
    'page.overview.desc': '主机状态、日志吞吐、告警与事件的实时概览',
    'page.hosts': '主机监控',
    'page.hosts.desc': 'CPU、内存、磁盘、网卡接口、进程与连接的实时指标',
    'page.logs': '日志分析',
    'page.logs.desc': '设备与应用的日志审计与 Agent 采样：按资产、分类、级别、接入方式与关键字检索',
    'page.alerts': '安全中心',
    'page.alerts.desc': '安全日志类事件：暴力破解、异常登录、提权等安全告警及其处置状态',
    'page.events': '事件中心',
    'page.events.desc': '订阅关心的日志条件与主机、资产、任务行为，并集中呈现主机离线、系统日志等运维告警',
    'page.ingest': '收发管理',
    'page.ingest.desc': '日志转发、采集管理、Agent 管理与客户端下载、各厂商上报示例',
    'page.assets': '资产探测',
    'page.assets.desc': 'nmap 存活探测、端口服务指纹，未确认主机可一键纳入资产台账',
    'page.assets.manage': '资产管理',
    'page.assets.manage.desc': '统一资产台账：日志审计 / 主机监控开关、IP 地址、厂商型号、位置与责任人',
    'page.assets.agent': '客户端',
    'page.assets.agent.desc': 'Windows / macOS / Linux 三平台 Agent 下载，安装后自动上报日志与指标',
    'page.parsers': '规则库管理',
    'page.parsers.desc': '内置厂商 syslog 解析规则，支持自定义、克隆与在线试跑',
    'page.settings': '平台管理',
    'page.settings.desc': '系统设置、网络、访问与安全、服务状态、存储与外发配置、授权许可',
    'page.systemSettings': '系统设置',
    'page.systemSettings.desc': '主机时间与网络配置，改动将写入操作系统',
    'page.users': '用户与认证',
    'page.users.desc': '管理系统账号、角色与访问权限',
    // 规则库
    'parser.title': '规则库管理',
    'parser.search': '搜规则名 / 厂商 / 型号 / 事件 / 正则',
    'parser.byVendor': '厂商',
    'parser.byTags': '用途标签',
    'parser.onlyOn': '只看启用',
    'parser.new': '新增规则',
    'parser.test': '试跑',
    'parser.col.rule': '规则',
    'parser.col.vendor': '厂商',
    'parser.col.tags': '用途标签',
    'parser.col.category': '日志类型',
    'parser.col.event': '事件名',
    'parser.col.priority': '优先级',
    'parser.col.hits': '命中',
    'parser.col.enabled': '启用',
    'parser.col.op': '操作',
    'parser.builtin': '内置',
    'parser.none': '没有匹配的规则',
    'parser.lastHit': '最近命中',
    'parser.noHit': '还没命中过',
    'parser.ruleName': '规则名称',
    'parser.model': '型号',
    'parser.device': '适用设备',
    'parser.tags': '用途标签',
    'parser.category': '分类',
    'parser.severity': '级别',
    'parser.eventName': '事件名',
    'parser.pattern': '正则表达式',
    'parser.note': '说明',
    // 通用
    'common.save': '保存',
    'common.cancel': '取消',
    'common.delete': '删除',
    'common.edit': '编辑',
    'common.clone': '克隆',
    'common.search': '搜索',
    'common.enabled': '启用',
    'common.disabled': '禁用',
    'common.all': '全部',
    'common.none': '无'
  },
  en: {
    'nav.overview': 'Overview',
    'nav.monitor': 'Monitor',
    'nav.assets': 'Assets',
    'nav.system': 'System',
    'nav.hosts': 'Hosts',
    'nav.logs': 'Log Analysis',
    'nav.alerts': 'Security Center',
    'nav.events': 'Events',
    'nav.assets.manage': 'Asset Manage',
    'nav.assets.ingest': 'Ingest & Forward',
    'nav.assets.scan': 'Asset Scan',
    'nav.assets.agent': 'Agent Client',
    'nav.settings': 'Platform Management',
    'nav.systemSettings': 'System Settings',
    'nav.users': 'Users & Roles',
    'nav.parsers': 'Rule Library',
    'page.overview': 'Overview',
    'page.overview.desc': 'Host status, log throughput, alerts and events at a glance',
    'page.hosts': 'Host Monitoring',
    'page.hosts.desc': 'Realtime CPU, memory, disk, NIC, process and connection metrics',
    'page.logs': 'Log Analysis',
    'page.logs.desc': 'Device logs and Agent samples: search by asset, category, level, source and keyword',
    'page.alerts': 'Security Center',
    'page.alerts.desc': 'Security log events: brute force, abnormal login, privilege escalation and their resolution status',
    'page.events': 'Event Center',
    'page.events.desc': 'Subscribe to log, host, asset and task behaviors, plus host offline and system log ops alerts',
    'page.ingest': 'Ingest & Forward',
    'page.ingest.desc': 'Log forwarding, collection, agent management & client download, vendor reporting samples',
    'page.assets': 'Asset Scan',
    'page.assets.desc': 'nmap liveness scan, port/service fingerprint, one-click confirm into ledger',
    'page.assets.manage': 'Asset Management',
    'page.assets.manage.desc': 'Unified asset ledger: source, code, vendor model, location and owner',
    'page.assets.agent': 'Agent Client',
    'page.assets.agent.desc': 'Windows / macOS / Linux agent downloads with automatic log & metric reporting',
    'page.parsers': 'Rule Library',
    'page.parsers.desc': 'Built-in vendor syslog rules with custom, clone and online test',
    'page.settings': 'Platform Management',
    'page.settings.desc': 'System, network, access & security, service status, storage, outbound and license',
    'page.systemSettings': 'System Settings',
    'page.systemSettings.desc': 'Host time and network config, applied to the operating system',
    'page.users': 'Users & Roles',
    'page.users.desc': 'Manage system accounts, roles and access permissions',
    'parser.title': 'Rule Library',
    'parser.search': 'Search name / vendor / model / event / regex',
    'parser.byVendor': 'Vendor',
    'parser.byTags': 'Usage Tags',
    'parser.onlyOn': 'Enabled only',
    'parser.new': 'New Rule',
    'parser.test': 'Test',
    'parser.col.rule': 'Rule',
    'parser.col.vendor': 'Vendor',
    'parser.col.tags': 'Usage Tags',
    'parser.col.category': 'Log Type',
    'parser.col.event': 'Event',
    'parser.col.priority': 'Priority',
    'parser.col.hits': 'Hits',
    'parser.col.enabled': 'Enabled',
    'parser.col.op': 'Actions',
    'parser.builtin': 'Builtin',
    'parser.none': 'No matching rules',
    'parser.lastHit': 'Last hit',
    'parser.noHit': 'Never hit',
    'parser.ruleName': 'Rule Name',
    'parser.model': 'Model',
    'parser.device': 'Device',
    'parser.tags': 'Usage Tags',
    'parser.category': 'Category',
    'parser.severity': 'Severity',
    'parser.eventName': 'Event',
    'parser.pattern': 'Regex Pattern',
    'parser.note': 'Note',
    'common.save': 'Save',
    'common.cancel': 'Cancel',
    'common.delete': 'Delete',
    'common.edit': 'Edit',
    'common.clone': 'Clone',
    'common.search': 'Search',
    'common.enabled': 'Enabled',
    'common.disabled': 'Disabled',
    'common.all': 'All',
    'common.none': 'None'
  }
}

const I18nCtx = createContext(null)
const ThemeCtx = createContext(null)
const THEME_KEY = 'll.theme'
const MODES = ['system', 'light', 'dark']

function systemDark() {
  try { return window.matchMedia('(prefers-color-scheme: dark)').matches } catch { return false }
}

function readThemeMode() {
  try {
    const v = localStorage.getItem(THEME_KEY)
    return MODES.includes(v) ? v : 'light'
  } catch { return 'light' }
}

export function I18nProvider({ children, theme, themes }) {
  // 界面文案目前只有中文完整覆盖，英文切换入口已暂时下线；
  // 强制锁定中文，避免历史 localStorage 里残留的 en 让界面变成半英半中。
  const [lang, setLang] = useState('zh')

  // 主题偏好：默认浅色，与浅色品牌标识协调；仍可在顶栏手动切换深色或跟随系统。
  const [mode, setMode] = useState(readThemeMode)
  const [sysDark, setSysDark] = useState(systemDark)

  useEffect(() => {
    try { localStorage.setItem(LS_KEY, lang) } catch {}
  }, [lang])

  // AntD 日期面板的月份/星期名来自 dayjs，而不是 antd locale；
  // 同步切换，中文界面下不再出现 Jan/Feb 这类英文。英文设置时恢复 en。
  useEffect(() => {
    dayjs.locale(lang === 'en' ? 'en' : 'zh-cn')
  }, [lang])

  useEffect(() => {
    try { localStorage.setItem(THEME_KEY, mode) } catch {}
  }, [mode])

  useEffect(() => {
    const mq = window.matchMedia('(prefers-color-scheme: dark)')
    const onChange = (e) => setSysDark(e.matches)
    try { mq.addEventListener('change', onChange) } catch { mq.addListener(onChange) }
    return () => { try { mq.removeEventListener('change', onChange) } catch { mq.removeListener(onChange) } }
  }, [])

  const isDark = mode === 'dark' || (mode === 'system' && sysDark)

  // 把深浅色写到 <html>，供自定义 CSS 变量切换；AntD 组件走 ConfigProvider。
  useEffect(() => {
    const root = document.documentElement
    if (isDark) root.setAttribute('data-theme', 'dark')
    else root.removeAttribute('data-theme')
    root.style.colorScheme = isDark ? 'dark' : 'light'
  }, [isDark])

  const value = useMemo(() => {
    const dict = DICT[lang] || DICT.zh
    const t = (key) => dict[key] || DICT.zh[key] || key
    return { lang, setLang, t }
  }, [lang])

  const themeValue = useMemo(() => ({ mode, setMode, isDark }), [mode, isDark])
  const antdLocale = LANGS[lang]?.antd || zhCN
  // 兼容旧的单一 theme 入参；新入口用 themes.{light,dark}
  const activeTheme = themes ? (isDark ? themes.dark : themes.light) : theme

  return (
    <I18nCtx.Provider value={value}>
      <ThemeCtx.Provider value={themeValue}>
        <ConfigProvider locale={antdLocale} theme={activeTheme}>{children}</ConfigProvider>
      </ThemeCtx.Provider>
    </I18nCtx.Provider>
  )
}

export function useI18n() {
  const v = useContext(I18nCtx)
  if (!v) return { lang: 'zh', setLang: () => {}, t: (k) => k }
  return v
}

export function useTheme() {
  const v = useContext(ThemeCtx)
  if (!v) return { mode: 'system', setMode: () => {}, isDark: false }
  return v
}

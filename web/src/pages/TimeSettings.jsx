import React, { useEffect, useState } from 'react'
import {
  Card, Row, Col, Tag, Button, Space, Typography, App as AntApp,
  Input, Modal, Spin, Select, Divider, Switch, Tooltip
} from 'antd'
import {
  ClockCircleOutlined, SyncOutlined, EditOutlined, CloudServerOutlined,
  WarningOutlined, GlobalOutlined, PictureOutlined
} from '@ant-design/icons'
import { api } from '../api'

const { Text, Paragraph } = Typography

// 常见时区，也允许直接输入 IANA 名称。
// 界面上优先给人看中文名：IANA 名字（Asia/Shanghai）对管理员不直观，
// 统一显示成「亚洲/上海 GMT+8」，下拉里再附 IANA 名，复制粘贴时仍能拿到原值。
const TZ_CN = {
  'Asia/Shanghai': '亚洲/上海',
  'Asia/Hong_Kong': '亚洲/香港',
  'Asia/Taipei': '亚洲/台北',
  'Asia/Tokyo': '亚洲/东京',
  'Asia/Seoul': '亚洲/首尔',
  'Asia/Singapore': '亚洲/新加坡',
  'Asia/Bangkok': '亚洲/曼谷',
  'Asia/Dubai': '亚洲/迪拜',
  'Asia/Kolkata': '亚洲/加尔各答',
  'Europe/London': '欧洲/伦敦',
  'Europe/Berlin': '欧洲/柏林',
  'Europe/Paris': '欧洲/巴黎',
  'Europe/Moscow': '欧洲/莫斯科',
  'America/New_York': '美洲/纽约',
  'America/Chicago': '美洲/芝加哥',
  'America/Denver': '美洲/丹佛',
  'America/Los_Angeles': '美洲/洛杉矶',
  'Australia/Sydney': '澳洲/悉尼',
  UTC: '协调世界时'
}

// 偏移量不写死：夏令时地区（伦敦/纽约等）一年里会变，交给 Intl 按当前日期算。
// GMT+08:00 → GMT+8，GMT+05:30 → GMT+5:30，GMT+00:00 → GMT+0。
function tzOffset(tz) {
  try {
    const s = new Intl.DateTimeFormat('en-US', { timeZone: tz, timeZoneName: 'longOffset' }).format(new Date())
    const m = /GMT([+-])(\d{2}):(\d{2})/.exec(s)
    if (!m) return 'GMT+0'
    const hh = parseInt(m[2], 10)
    const mm = parseInt(m[3], 10)
    return `GMT${m[1]}${hh}${mm ? ':' + String(mm).padStart(2, '0') : ''}`
  } catch (e) {
    return ''
  }
}

// 中文名 + 偏移；不认识的时区原样显示 IANA 名，保证不会变成空白。
function tzLabel(tz) {
  if (!tz) return '-'
  const cn = TZ_CN[tz]
  const off = tzOffset(tz)
  return `${cn || tz}${off ? ' ' + off : ''}`
}

const TZ_OPTIONS = Object.keys(TZ_CN).map((tz) => ({
  value: tz,
  label: `${TZ_CN[tz]} · ${tz} · ${tzOffset(tz)}`
}))

// 服务状态「时间设置」：只显示时间与时区；改时间 / 改时区 / NTP 配置。
// 设置时间时后端默认同步写硬件时钟，界面不再单独列 UTC、NTP 服务器、RTC 卡片。
export default function TimeSettings({ isAdmin }) {
  const { message, modal } = AntApp.useApp()
  const [st, setSt] = useState(null)
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState('')
  const [manualOpen, setManualOpen] = useState(false)
  const [manual, setManual] = useState('')
  const [tzOpen, setTzOpen] = useState(false)
  const [timezone, setTimezone] = useState('')
  const [ntpServer, setNtpServer] = useState('')
  const [ntpOpen, setNtpOpen] = useState(false)

  const load = () => {
    setLoading(true)
    api('/system/time')
      .then((d) => { setSt(d); setTimezone(d.timezone || 'Asia/Shanghai'); setNtpServer(d.server === 'system default' ? '' : (d.server || '')) })
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
  }
  useEffect(() => { load() }, [])

  const exec = async (payload, tip) => {
    setBusy(payload.action)
    try {
      const res = await api('/system/time', { method: 'POST', body: payload })
      message.success(res.message || tip)
      load()
    } catch (e) { message.error(e.message) } finally { setBusy('') }
  }

  // 一键同步浏览器时间：把本机当前时间写到服务器（后端会默认写硬件时钟）
  const syncBrowser = () => {
    modal.confirm({
      title: '用浏览器时间校准服务器？',
      icon: <ClockCircleOutlined />,
      content: '将以你本机当前时间设置服务器系统时间，并同步写入硬件时钟、临时关闭 NTP 自动同步。确认继续？',
      okText: '确认同步', cancelText: '取消',
      onOk: () => exec({ action: 'set', time: new Date().toLocaleString('sv-SE', { hour12: false }).slice(0, 19) }, '系统时间已同步')
    })
  }

  const submitManual = () => {
    const t = manual.trim()
    if (!/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(t)) {
      message.warning('时间格式应为 YYYY-MM-DD HH:MM:SS')
      return
    }
    modal.confirm({
      title: '手动设置系统时间',
      icon: <WarningOutlined style={{ color: '#f59e0b' }} />,
      content: `将服务器时间设为 ${t}，并同步写入硬件时钟、关闭 NTP 自动同步。确认继续？`,
      okText: '确认设置', cancelText: '取消',
      onOk: async () => { setManualOpen(false); await exec({ action: 'set', time: t }, '系统时间已设置') }
    })
  }

  // 时区确认文案也走中文名，避免用户对着 Asia/Shanghai 判断改的是哪儿
  const submitTimezone = () => {
    const tz = timezone.trim()
    if (!tz) { message.warning('请选择或输入时区'); return }
    modal.confirm({
      title: '修改系统时区',
      icon: <GlobalOutlined />,
      content: `将系统时区改为 ${tzLabel(tz)}。确认继续？`,
      okText: '确认修改', cancelText: '取消',
      onOk: async () => { setTzOpen(false); await exec({ action: 'timezone', timezone: tz }, '系统时区已修改') }
    })
  }

  const toggleNtp = (on) => {
    modal.confirm({
      title: on ? '开启 NTP 自动校时？' : '关闭 NTP 自动校时？',
      content: on ? '开启后系统会定期向 NTP 服务器同步时间。' : '关闭后系统时间不再自动同步，需手动校准。',
      okText: '确认', cancelText: '取消',
      onOk: () => exec({ action: 'ntp', mode: on ? 'on' : 'off' }, on ? 'NTP 已开启' : 'NTP 已关闭')
    })
  }

  // NTP 服务器不再裸露在卡片里：走「NTP 配置」弹窗，弹窗里的「保存」本身就是确认动作，
  // 点完直接落盘并重启校时服务。
  const openNtp = () => {
    setNtpServer(st?.server === 'system default' ? '' : (st?.server || ''))
    setNtpOpen(true)
  }

  const saveNtpServer = async () => {
    const h = ntpServer.trim()
    if (!h) { message.warning('请填写 NTP 服务器地址'); return }
    setNtpOpen(false)
    await exec({ action: 'ntp-server', server: h }, 'NTP 服务器已更新')
  }

  return (
    <>
    <Card className="ll-card" size="small" style={{ marginBottom: 14 }}
      title={<Space size={8}><ClockCircleOutlined /><span>时间设置</span></Space>}
      extra={
        <Space>
          <Text type="secondary" style={{ fontSize: 11 }}>
            {st ? `${st.local}` : '正在获取…'}
          </Text>
          <Button size="small" icon={<SyncOutlined />} loading={loading} onClick={load}>刷新</Button>
        </Space>
      }
    >
      <Spin spinning={loading}>
        <Row gutter={[14, 12]}>
          <Col xs={24} sm={12}>
            <div className="ll-time-stat">
              <span>系统时间</span>
              <b>{st?.local || '-'}</b>
              <Space size={6}>
                <Tag color={st?.ntp === 'yes' ? 'green' : 'orange'}>{st?.ntp === 'yes' ? '自动校时' : '手动'}</Tag>
                <Tag color={st?.synchronized === 'yes' ? 'blue' : 'default'}>
                  {st?.synchronized === 'yes' ? '已同步' : '未同步'}
                </Tag>
              </Space>
            </div>
          </Col>
          <Col xs={24} sm={12}>
            <div className="ll-time-stat">
              <span>时区</span>
              <b>{tzLabel(st?.timezone) || '-'}</b>
              <Button type="link" size="small" style={{ padding: 0, height: 'auto' }}
                icon={<GlobalOutlined />} disabled={!isAdmin}
                onClick={() => { setTimezone(st?.timezone || 'Asia/Shanghai'); setTzOpen(true) }}>
                修改时区
              </Button>
            </div>
          </Col>
        </Row>

        <Divider style={{ margin: '12px 0' }} />

        <Space wrap size={8}>
          <Button icon={<SyncOutlined />} loading={busy === 'set'} disabled={!isAdmin} onClick={syncBrowser}>
            一键同步浏览器时间
          </Button>
          <Button icon={<EditOutlined />} disabled={!isAdmin} onClick={() => { setManual(new Date().toLocaleString('sv-SE', { hour12: false }).slice(0, 19)); setManualOpen(true) }}>
            手动输入
          </Button>
          <Button icon={<CloudServerOutlined />} type={st?.ntp === 'yes' ? 'default' : 'primary'}
            loading={busy === 'ntp'} disabled={!isAdmin} onClick={() => toggleNtp(st?.ntp !== 'yes')}>
            {st?.ntp === 'yes' ? '关闭 NTP' : '开启 NTP'}
          </Button>
          {!isAdmin && <Text type="secondary" style={{ fontSize: 11 }}>仅管理员可修改时间设置</Text>}
        </Space>

        <div style={{ display: 'flex', gap: 10, marginTop: 12, alignItems: 'center', flexWrap: 'wrap' }}>
          <Text type="secondary" style={{ fontSize: 12 }}>NTP 服务器</Text>
          <Text className="ll-mono" style={{ fontSize: 12, color: 'var(--ll-text)' }}>
            {st?.server && st.server !== 'system default' ? st.server : '系统默认'}
          </Text>
          <Button type="link" size="small" style={{ padding: 0, height: 'auto', marginLeft: 2 }}
            icon={<CloudServerOutlined />} disabled={!isAdmin} onClick={openNtp}>
            NTP 配置
          </Button>
        </div>
      </Spin>

      <Modal open={manualOpen} onCancel={() => setManualOpen(false)} title="手动设置系统时间"
        okText="确认设置" cancelText="取消" onOk={submitManual} destroyOnClose>
        <Paragraph type="secondary" style={{ fontSize: 12 }}>
          按 <b>YYYY-MM-DD HH:MM:SS</b> 格式输入，设置后会同步写入硬件时钟并关闭 NTP 自动校时。
        </Paragraph>
        <Input value={manual} onChange={(e) => setManual(e.target.value)} placeholder="2026-12-09 22:30:00" autoFocus />
      </Modal>

      <Modal open={tzOpen} onCancel={() => setTzOpen(false)} title="修改系统时区"
        okText="确认修改" cancelText="取消" onOk={submitTimezone} destroyOnClose>
        <Paragraph type="secondary" style={{ fontSize: 12 }}>
          选择常见时区，也可直接输入 IANA 时区名（如 Asia/Shanghai）；列表里已标注中文名与当前 GMT 偏移。
        </Paragraph>
        <Select showSearch allowClear value={timezone || undefined}
          onChange={(v) => setTimezone(v || '')}
          style={{ width: '100%' }} options={TZ_OPTIONS} placeholder="选择或输入时区"
          filterOption={(input, opt) => {
            const q = String(input || '').toLowerCase()
            return String(opt?.value || '').toLowerCase().includes(q) || String(opt?.label || '').toLowerCase().includes(q)
          }} />
      </Modal>

      <Modal open={ntpOpen} onCancel={() => setNtpOpen(false)} title="NTP 配置"
        okText="保存" cancelText="取消" onOk={saveNtpServer} confirmLoading={busy === 'ntp-server'} destroyOnClose>
        <Paragraph type="secondary" style={{ fontSize: 12 }}>
          填写 NTP 服务器地址后保存，系统会重启校时服务并按新服务器同步。
          当前 NTP 校时：<b>{st?.ntp === 'yes' ? '已开启' : '已关闭'}</b>，可在卡片上直接开关。
        </Paragraph>
        <Input value={ntpServer} onChange={(e) => setNtpServer(e.target.value)}
          placeholder="如 ntp.aliyun.com" autoFocus />
      </Modal>
    </Card>
    </>
  )
}

// 自定义品牌外观：独立成块，系统设置页里放在最下面。
// 许可不含 custom_brand 时整块不渲染（连开关都不显示），有许可才出现开关。
export function BrandAppearanceCard({ isAdmin, onBrandChange }) {
  const { message } = AntApp.useApp()
  const [brandCustom, setBrandCustom] = useState(false)
  const [brandAllowed, setBrandAllowed] = useState(false)
  const [brandBusy, setBrandBusy] = useState(false)

  useEffect(() => {
    api('/settings').then((s) => {
      setBrandCustom(!!s.brand_custom_enabled)
      setBrandAllowed(!!s.brand_custom_allowed)
    }).catch(() => {})
  }, [])

  const toggleBrandCustom = async (on) => {
    if (on && !brandAllowed) {
      message.warning('当前许可不包含自定义品牌外观能力，请重新申请授权')
      return
    }
    setBrandBusy(true)
    try {
      await api('/settings', { method: 'PUT', body: { brand_custom_enabled: on } })
      setBrandCustom(on)
      // 关掉之后「品牌外观」页签会从平台管理里摘掉，得让外层重新算一次页签
      onBrandChange?.(on)
      message.success(on ? '已开启，平台管理里出现「品牌外观」页签' : '已关闭，「品牌外观」页签已隐藏')
    } catch (e) { message.error(e.message) } finally { setBrandBusy(false) }
  }

  // 无许可：整块不显示，连开关都不留
  if (!brandAllowed) return null

  return (
    <Card className="ll-card" size="small" style={{ marginTop: 14 }}
      title={<Space size={8}><PictureOutlined /><span>自定义品牌外观</span></Space>}
      extra={<Tag color={brandCustom ? 'blue' : 'default'}>{brandCustom ? '已开启' : '未开启'}</Tag>}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 16 }}>
        <div style={{ minWidth: 0 }}>
          <div style={{ fontSize: 13, color: 'var(--ll-text)' }}>
            开启后，平台管理中会出现「品牌外观」页签，可改平台名称、标志、登录图与背景；
            关闭后该页签直接隐藏，已改好的品牌仍按原样生效。
          </div>
          <div className="ll-hint" style={{ marginTop: 4 }}>
            该能力需在签发许可时勾选「自定义品牌外观」，未勾选时这里不显示。
          </div>
        </div>
        <Tooltip title={brandCustom ? '关闭后「品牌外观」页签将从平台管理中移除' : '打开后平台管理中出现「品牌外观」页签'}>
          <Switch checked={brandCustom} loading={brandBusy}
            disabled={!isAdmin} onChange={toggleBrandCustom} />
        </Tooltip>
      </div>
    </Card>
  )
}

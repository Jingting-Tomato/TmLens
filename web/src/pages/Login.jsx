import React, { useState, useEffect } from 'react'
import { Form, Input, Button, Modal, Spin, Checkbox, QRCode, Typography } from 'antd'
import {
  UserOutlined, LockOutlined, SafetyCertificateOutlined,
  ArrowLeftOutlined, MailOutlined, EyeInvisibleOutlined, EyeTwoTone, QrcodeOutlined
} from '@ant-design/icons'
import { api } from '../api'
import { useBrand } from '../brand'
import { withFamilyDefaults } from '../design'
import BrandMark from '../components/BrandMark'
import LoginHero from '../components/LoginHero'

// 登录框文案统一中文（右侧不出现英文，除账号/邮箱等专有占位）。
// 后端错误原文即中文，仅把"登录已过期"归一为"用户名或密码错误"。
const CN = {
  welcome: (name) => `欢迎使用 ${name}`,
  signin: '登 录',
  username: '用户名或邮箱地址',
  usernameReq: '请输入用户名或邮箱地址',
  password: '密码',
  passwordReq: '请输入密码',
  forgot: '忘记密码？',
  remember: '记住账号',
  submit: '登 录',
  back: '返回',
  twofa: '双因子验证',
  heading2fa: '输入验证码',
  lead2fa: '请打开验证器 App，输入当前显示的 6 位动态口令',
  code: '动态口令',
  codeReq: '请输入 6 位数字验证码',
  verify: '验证并登录',
  // 管理员开启了「OTP 令牌验证」但本账号还没绑定：登录时必须先扫码绑定，
  // 不能像以前那样直接给出一个用户从没配置过的输码框。
  bindWelcome: '首次登录 · 绑定验证器',
  bindHeading: '扫码绑定 OTP 令牌',
  bindLead: '管理员已开启 OTP 令牌验证。请用验证器 App 扫描下方二维码，输入 6 位口令完成绑定后即可登录。',
  bindSecret: '无法扫码时手动录入密钥：',
  bindSubmit: '完成绑定并登录',
  bindLoadFail: '获取绑定二维码失败，请返回重新登录',
  // 出厂默认密码首次登录：必须先改成自己的密码才放行
  changeWelcome: '首次登录 · 设置密码',
  changeHeading: '修改初始密码',
  changeLead: '当前使用的是出厂初始密码，为保障账号安全，请先设置一个新密码。',
  newPassword: '新密码',
  newPasswordReq: '请输入新密码',
  confirmPassword: '确认新密码',
  confirmPasswordReq: '请再次输入新密码',
  passwordMismatch: '两次输入的密码不一致',
  changeSubmit: '确认修改并登录',
  forgotTitle: '找回密码',
  forgotHint: '输入账号绑定的邮箱，我们会发送一封带重置链接的邮件。',
  email: '注册邮箱',
  emailReq: '请输入有效的邮箱地址',
  send: '发送重置链接',
  sent: '如果该邮箱已绑定账号，重置链接已发送，请在 30 分钟内完成设置。',
  gotIt: '知道了'
}
const errCN = (msg) => (msg === '登录已过期' ? '用户名或密码错误' : msg)

// 只记住账号，密码绝不落到浏览器本地存储：前端混淆不是加密，无法防同机查看，
// 因此不再保存任何密码凭据，并主动清理历史版本残留的旧凭据。
const REMEMBER_KEY = 'loglens_remember_user'
const LEGACY_KEY = 'loglens_remember'
const readRemember = () => {
  try { return localStorage.getItem(REMEMBER_KEY) || '' } catch { return '' }
}
const writeRemember = (username) => {
  try { localStorage.setItem(REMEMBER_KEY, username || '') } catch { /* 隐私模式等禁用存储时静默跳过 */ }
}
const clearRememberLegacyOnly = () => {
  try { localStorage.removeItem(LEGACY_KEY) } catch { /* ignore */ }
}
const clearRemember = () => {
  try {
    localStorage.removeItem(REMEMBER_KEY)
    localStorage.removeItem(LEGACY_KEY)
  } catch { /* ignore */ }
}

export default function Login({ onLogin }) {
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [stage, setStage] = useState('password') // password | totp | bind
  const [challenge, setChallenge] = useState('')
  const [bindData, setBindData] = useState(null)
  const [forgotOpen, setForgotOpen] = useState(false)
  const [forgotSent, setForgotSent] = useState(false)
  const [remember, setRemember] = useState(() => !!readRemember())
  const [form] = Form.useForm()
  const [totpForm] = Form.useForm()
  const [pwdForm] = Form.useForm()
  const [forgotForm] = Form.useForm()
  const brand = withFamilyDefaults(useBrand())
  // 左侧图（hero）只铺左半屏：右侧始终是白底表单，交界处硬切不描边
  const hasHero = !!brand.hero

  // 挂载时只回填已记住的账号，并清掉旧版本可能残留的密码凭据
  useEffect(() => {
    clearRememberLegacyOnly()
    const saved = readRemember()
    if (saved) {
      form.setFieldsValue({ username: saved })
      setRemember(true)
    }
  }, [form])

  // 记住/取消记住：立即落盘或清除，不依赖是否登录成功
  const onRememberChange = (checked) => {
    setRemember(checked)
    if (!checked) clearRemember()
  }

  // 绑定阶段：凭 challenge 取二维码（这一步还没登录成功，走公开的登录绑定接口）
  const loadBind = async (chal) => {
    try {
      const d = await api('/auth/login/2fa/setup', {
        method: 'POST', body: { challenge: chal }, silent401: true
      })
      setBindData(d)
    } catch (e) {
      setError(errCN(e.message) || CN.bindLoadFail)
    }
  }

  const submitPassword = async (v) => {
    setLoading(true)
    setError('')
    try {
      const data = await api('/auth/login', { method: 'POST', body: v, silent401: true })
      // 密码校验通过（无论是否进入 2FA），按勾选状态只记住账号
      if (remember) writeRemember(v.username)
      else clearRemember()
      if (data.need_change_password) {
        // 出厂默认密码：先改密，challenge 证明这一步密码已通过校验
        setChallenge(data.challenge)
        pwdForm.resetFields()
        setStage('change-pwd')
      } else if (data.need_2fa) {
        setChallenge(data.challenge)
        setStage('totp')
      } else if (data.need_2fa_bind) {
        // 策略要求 OTP 但本账号还没绑定：先扫码绑定，绑完直接登录
        setChallenge(data.challenge)
        setBindData(null)
        setStage('bind')
        loadBind(data.challenge)
      } else {
        onLogin(data.token, data.user)
      }
    } catch (e) {
      // 只记住账号，密码错误时无需清掉账号，方便重试
      setError(errCN(e.message))
    } finally {
      setLoading(false)
    }
  }

  const submitTOTP = async (v) => {
    setLoading(true)
    setError('')
    try {
      const data = await api('/auth/login', {
        method: 'POST', body: { challenge, code: v.code }, silent401: true
      })
      if (data.need_2fa) { setError('验证码已过期，请重新输入密码'); setStage('password'); return }
      onLogin(data.token, data.user)
    } catch (e) {
      setError(errCN(e.message))
    } finally {
      setLoading(false)
    }
  }

  const submitBind = async (v) => {
    setLoading(true)
    setError('')
    try {
      const data = await api('/auth/login/2fa/bind', {
        method: 'POST', body: { challenge, code: v.code }, silent401: true
      })
      onLogin(data.token, data.user)
    } catch (e) {
      setError(errCN(e.message))
    } finally {
      setLoading(false)
    }
  }

  // 首次登录强制改密：改完后后端会接着判断 OTP，可能返回扫码绑定、输动态码或直接登录。
  const submitChangePassword = async (v) => {
    if (v.new_password !== v.confirm_password) {
      setError(CN.passwordMismatch)
      return
    }
    setLoading(true)
    setError('')
    try {
      const data = await api('/auth/login/password-change', {
        method: 'POST', body: { challenge, new_password: v.new_password }, silent401: true
      })
      // 清理历史版本残留的已记住凭据；新版本不存密码，无需额外处理。
      clearRememberLegacyOnly()
      if (data.need_2fa_bind) {
        setChallenge(data.challenge)
        setBindData(null)
        setStage('bind')
        loadBind(data.challenge)
      } else if (data.need_2fa) {
        setChallenge(data.challenge)
        setStage('totp')
      } else {
        onLogin(data.token, data.user)
      }
    } catch (e) {
      setError(errCN(e.message))
    } finally {
      setLoading(false)
    }
  }

  const sendReset = async (v) => {
    setLoading(true)
    try {
      await api('/auth/forgot-password', { method: 'POST', body: v })
      setForgotSent(true)
    } catch (e) {
      setError(errCN(e.message))
    } finally {
      setLoading(false)
    }
  }

  return (
    <div
      className={'ll-login' + (brand.background ? ' ll-login-custom-bg' : '')}
      style={{
        '--ll-login-accent': brand.accent,
        '--ll-login-grad': brand.gradient,
        ...(brand.background ? { backgroundImage: `url(${brand.background})`, backgroundSize: 'cover', backgroundPosition: 'center', backgroundRepeat: 'no-repeat' } : {})
      }}
    >
      <div className={'ll-login-shell' + (hasHero ? ' ll-login-has-hero' : '')}>
        <div
          className={'ll-login-hero' + (hasHero ? ' ll-hero-photo' : '')}
          style={hasHero ? { backgroundImage: `url(${brand.hero})` } : undefined}
        >
          {/* 上传了左侧图就只留图，内置插画与功能点会盖住照片，不再渲染 */}
          {!brand.background && !hasHero && <LoginHero />}
          <div className="ll-hero-badge">
            <BrandMark brand={brand} size="lg" className="ll-hero-wordmark" />
            <div className="ll-hero-badge-text">
              <span className="ll-hero-badge-sub">{brand.subtitle}</span>
            </div>
          </div>
        </div>
        <div className="ll-login-panel">
          <div className="ll-login-card">
            <div className="ll-login-formwrap">
              {stage === 'password' ? (
                <>
                  <div className="ll-login-welcome">{CN.welcome(brand.name)}</div>
                  <h1 className="ll-login-heading">{CN.signin}</h1>
                  <p className="ll-login-lead">{brand.subtitle}</p>
                  {error && <div className="ll-login-error">{error}</div>}
                  <Form form={form} layout="vertical" onFinish={submitPassword} initialValues={{ username: '' }}>
                    <Form.Item label={CN.username} name="username"
                      rules={[{ required: true, message: CN.usernameReq }]}>
                      <Input size="large" prefix={<UserOutlined />} placeholder={CN.username}
                        autoComplete="username" />
                    </Form.Item>
                    <Form.Item label={CN.password} name="password"
                      rules={[{ required: true, message: CN.passwordReq }]}>
                      <Input.Password size="large" prefix={<LockOutlined />} placeholder={CN.password}
                        autoComplete="current-password"
                        iconRender={(visible) => (visible ? <EyeTwoTone /> : <EyeInvisibleOutlined />)} />
                    </Form.Item>
                    <div className="ll-login-row">
                      <label className="ll-login-remember">
                        <input type="checkbox" checked={remember}
                          onChange={(e) => onRememberChange(e.target.checked)} />
                        {CN.remember}
                      </label>
                      <button type="button" className="ll-login-link"
                        onClick={() => { setError(''); setForgotSent(false); setForgotOpen(true) }}>
                        {CN.forgot}
                      </button>
                    </div>
                    <Button type="primary" htmlType="submit" size="large" block
                      className="ll-login-submit" loading={loading}>
                      {CN.submit}
                    </Button>
                  </Form>
                </>
              ) : stage === 'change-pwd' ? (
                <>
                  <div className="ll-login-welcome">{CN.changeWelcome}</div>
                  <h1 className="ll-login-heading">{CN.changeHeading}</h1>
                  <p className="ll-login-lead">{CN.changeLead}</p>
                  {error && <div className="ll-login-error">{error}</div>}
                  <Form form={pwdForm} layout="vertical" onFinish={submitChangePassword}>
                    <Form.Item label={CN.newPassword} name="new_password"
                      rules={[{ required: true, message: CN.newPasswordReq }, { min: 8, message: '密码至少 8 位' }]}>
                      <Input.Password size="large" prefix={<LockOutlined />} placeholder={CN.newPassword}
                        autoComplete="new-password"
                        iconRender={(visible) => (visible ? <EyeTwoTone /> : <EyeInvisibleOutlined />)} />
                    </Form.Item>
                    <Form.Item label={CN.confirmPassword} name="confirm_password" dependencies={['new_password']}
                      rules={[
                        { required: true, message: CN.confirmPasswordReq },
                        ({ getFieldValue }) => ({
                          validator: (_, value) => !value || getFieldValue('new_password') === value
                            ? Promise.resolve() : Promise.reject(new Error(CN.passwordMismatch))
                        })
                      ]}>
                      <Input.Password size="large" prefix={<LockOutlined />} placeholder={CN.confirmPassword}
                        autoComplete="new-password"
                        iconRender={(visible) => (visible ? <EyeTwoTone /> : <EyeInvisibleOutlined />)} />
                    </Form.Item>
                    <Button type="primary" htmlType="submit" size="large" block
                      className="ll-login-submit" loading={loading}>{CN.changeSubmit}</Button>
                  </Form>
                </>
              ) : stage === 'bind' ? (
                <>
                  <button type="button" className="ll-login-back"
                    onClick={() => { setStage('password'); setError(''); setBindData(null) }}>
                    <ArrowLeftOutlined /> {CN.back}
                  </button>
                  <div className="ll-login-welcome">{CN.bindWelcome}</div>
                  <h1 className="ll-login-heading">{CN.bindHeading}</h1>
                  <p className="ll-login-lead">{CN.bindLead}</p>
                  {error && <div className="ll-login-error">{error}</div>}
                  {bindData ? (
                    <>
                      <div style={{ textAlign: 'center', margin: '4px 0 10px' }}>
                        <QRCode value={bindData.uri} size={150} bordered={false} />
                      </div>
                      <div className="ll-login-hint" style={{ marginBottom: 10 }}>
                        {CN.bindSecret}
                        <Typography.Text copyable style={{ fontSize: 11, wordBreak: 'break-all' }}>
                          {bindData.secret}
                        </Typography.Text>
                      </div>
                      <Form form={totpForm} layout="vertical" onFinish={submitBind}>
                        <Form.Item label={CN.code} name="code"
                          rules={[{ required: true, len: 6, pattern: /^\d{6}$/, message: CN.codeReq }]}>
                          <Input size="large" inputMode="numeric" maxLength={6}
                            prefix={<QrcodeOutlined />} placeholder="000000" autoFocus />
                        </Form.Item>
                        <Button type="primary" htmlType="submit" size="large" block
                          className="ll-login-submit" loading={loading}>{CN.bindSubmit}</Button>
                      </Form>
                    </>
                  ) : <div style={{ textAlign: 'center', padding: 26 }}><Spin /></div>}
                </>
              ) : (
                <>
                  <button type="button" className="ll-login-back" onClick={() => { setStage('password'); setError('') }}>
                    <ArrowLeftOutlined /> {CN.back}
                  </button>
                  <div className="ll-login-welcome">{CN.twofa}</div>
                  <h1 className="ll-login-heading">{CN.heading2fa}</h1>
                  <p className="ll-login-lead">{CN.lead2fa}</p>
                  {error && <div className="ll-login-error">{error}</div>}
                  <Form form={totpForm} layout="vertical" onFinish={submitTOTP}>
                    <Form.Item label={CN.code} name="code"
                      rules={[{ required: true, len: 6, pattern: /^\d{6}$/, message: CN.codeReq }]}>
                      <Input size="large" inputMode="numeric" maxLength={6}
                        prefix={<SafetyCertificateOutlined />} placeholder="000000" autoFocus />
                    </Form.Item>
                    <Button type="primary" htmlType="submit" size="large" block
                      className="ll-login-submit" loading={loading}>{CN.verify}</Button>
                  </Form>
                </>
              )}
            </div>
          </div>
        </div>
      </div>

      <Modal title={CN.forgotTitle} open={forgotOpen} onCancel={() => setForgotOpen(false)}
        footer={null} destroyOnClose width={400}>
        {forgotSent ? (
          <div className="ll-login-sent">
            <SafetyCertificateOutlined style={{ fontSize: 34, color: brand.accent }} />
            <p>{CN.sent}</p>
            <Button block onClick={() => setForgotOpen(false)}>{CN.gotIt}</Button>
          </div>
        ) : (
          <Form form={forgotForm} layout="vertical" onFinish={sendReset}>
            <p className="ll-login-hint">{CN.forgotHint}</p>
            {error && <div className="ll-login-error">{error}</div>}
            <Form.Item label={CN.email} name="email"
              rules={[{ required: true, type: 'email', message: CN.emailReq }]}>
              <Input prefix={<MailOutlined />} placeholder="name@example.com" />
            </Form.Item>
            <Button type="primary" htmlType="submit" block loading={loading}>{CN.send}</Button>
          </Form>
        )}
      </Modal>
    </div>
  )
}

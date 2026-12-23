import React, { useEffect, useRef, useState } from 'react'
import {
  Card, Row, Col, Space, Button, Switch, InputNumber, Typography, Tag,
  Alert, App as AntApp, Modal, Input, Spin, Tooltip, Divider
} from 'antd'
import {
  CodeOutlined, SafetyCertificateOutlined, LockOutlined, LinkOutlined,
  CloudUploadOutlined, UndoOutlined, FileTextOutlined
} from '@ant-design/icons'
import { api } from '../api'

const { Text, Paragraph } = Typography

// 平台管理 → 系统设置 →「访问与安全」。
// 三块都在宿主机侧：SSH 管理开关与端口、Web 入口 HTTPS 端口、Web 证书。
// 页面只负责收集参数，落盘与 reload 由服务端调用受控脚本完成。
function originOf(port) {
  const p = Number(port)
  const host = window.location.hostname
  return `https://${host}${p && p !== 443 ? ':' + p : ''}`
}

export default function AccessSettings({ isAdmin, hideSSH = false }) {
  const { message, modal } = AntApp.useApp()
  const [st, setSt] = useState(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  // SSH：开关 + 端口分开编辑，保存时一起提交（关闭状态下也能先改端口，重新开启即生效）
  const [sshOn, setSshOn] = useState(false)
  const [sshPort, setSshPort] = useState(22)
  const [httpsPort, setHttpsPort] = useState(443)

  const [certOpen, setCertOpen] = useState(false)
  const [certPem, setCertPem] = useState('')
  const [keyPem, setKeyPem] = useState('')
  const [certName, setCertName] = useState('')
  const [keyName, setKeyName] = useState('')
  const certFile = useRef(null)
  const keyFile = useRef(null)

  const load = async () => {
    setLoading(true)
    try {
      const s = await api('/system/access')
      setSt(s)
      setSshOn(!!s.ssh_enabled)
      setSshPort(s.ssh_port || 22)
      setHttpsPort(s.https_port || 443)
    } catch (e) {
      message.error(e.message)
    } finally {
      setLoading(false)
    }
  }
  useEffect(() => { load() }, [])

  const pickFile = (ref, kind) => {
    const f = ref.current?.files?.[0]
    if (!f) return
    if (f.size > 512 * 1024) { message.warning('证书文件过大，正常 PEM 只有几 KB'); return }
    f.text().then((t) => {
      if (kind === 'cert') { setCertPem(t); setCertName(f.name) } else { setKeyPem(t); setKeyName(f.name) }
    })
  }

  // SSH：关掉等于把远程维护通道关死，必须让管理员确认一次；
  // 改端口则说明现有会话不会断、但今后要用新端口连接。
  const saveSSH = () => {
    if (!isAdmin) return
    const turningOff = st?.ssh_enabled && !sshOn
    const portChanged = Number(sshPort) !== Number(st?.ssh_port)
    if (!turningOff && !portChanged) { message.info('没有需要保存的改动'); return }
    modal.confirm({
      title: turningOff ? '关闭 SSH 管理通道？' : `修改 SSH 端口为 ${sshPort}？`,
      icon: <CodeOutlined />,
      content: turningOff
        ? '关闭后本机不再接受 SSH 连接，只能到机器控制台（或 IPMI）操作。Agent 上报与 Web 访问不受影响。'
        : `已建立的连接不会断开，但之后必须用 ${sshPort} 端口连接（ssh -p ${sshPort} 用户@主机）。请确认防火墙放行了该端口。`,
      okText: turningOff ? '确认关闭' : '确认修改',
      okButtonProps: turningOff ? { danger: true } : undefined,
      cancelText: '取消',
      onOk: async () => {
        setBusy('ssh')
        try {
          const r = await api('/system/access', { method: 'POST', body: { action: 'ssh', enabled: sshOn, port: Number(sshPort) } })
          message.success(r.message || '已保存')
          await load()
        } catch (e) { message.error(e.message) } finally { setBusy('') }
      }
    })
  }

  const saveHTTPS = () => {
    if (!isAdmin) return
    const port = Number(httpsPort)
    if (port === Number(st?.https_port)) { message.info('端口没有变化'); return }
    modal.confirm({
      title: `把 Web 入口改到 ${port} 端口？`,
      icon: <LockOutlined />,
      content: (
        <div>
          <p style={{ marginTop: 0 }}>保存后平台会在 <Text code>{originOf(port)}</Text> 提供服务，当前页面的地址会失效，请改用新地址登录。</p>
          <p style={{ marginBottom: 0 }}>443 端口若已被本机其它站点占用，保存时会直接报错并保持原状；Agent 的服务端地址也要一并改成新端口。</p>
        </div>
      ),
      okText: '确认修改',
      cancelText: '取消',
      onOk: async () => {
        setBusy('https')
        try {
          const r = await api('/system/access', { method: 'POST', body: { action: 'https-port', port } })
          message.success(r.message || '端口已修改')
          const next = originOf(r.https_port || port)
          modal.success({
            title: '端口已修改',
            content: (
              <div>
                <p style={{ marginTop: 0 }}>请用新地址访问：<Text code copyable>{next}</Text></p>
                <Button type="primary" size="small" onClick={() => { window.location.href = next + '/' }}>打开新地址</Button>
              </div>
            )
          })
          setSt((old) => (old ? { ...old, https_port: r.https_port || port } : old))
        } catch (e) { message.error(e.message) } finally { setBusy('') }
      }
    })
  }

  const submitCert = async () => {
    if (!certPem.trim() || !keyPem.trim()) { message.warning('请提供证书与私钥（可粘贴或选择文件）'); return }
    setBusy('cert')
    try {
      const r = await api('/system/access', { method: 'POST', body: { action: 'cert', cert: certPem, key: keyPem } })
      message.success('证书已更新，刷新页面即可看到新证书')
      setCertOpen(false)
      setCertPem(''); setKeyPem(''); setCertName(''); setKeyName('')
      await load()
    } catch (e) { message.error(e.message) } finally { setBusy('') }
  }

  const resetCert = () => {
    modal.confirm({
      title: '恢复系统自签证书？',
      content: '自签证书浏览器会提示不受信任，但内网自用足够。自定义证书会从平台目录移除（需要重新上传）。',
      okText: '确认恢复', cancelText: '取消',
      onOk: async () => {
        setBusy('reset')
        try {
          await api('/system/access', { method: 'POST', body: { action: 'cert-reset' } })
          message.success('已恢复自签证书')
          await load()
        } catch (e) { message.error(e.message) } finally { setBusy('') }
      }
    })
  }

  const sshPortDirty = Number(sshPort) !== Number(st?.ssh_port)
  const sshToggleDirty = !!st?.ssh_enabled !== sshOn
  const httpsDirty = Number(httpsPort) !== Number(st?.https_port)

  return (
    <Spin spinning={loading}>
      {!hideSSH && <Card className="ll-card" size="small"
        title={<Space size={8}><CodeOutlined /><span>SSH 管理</span></Space>}
        extra={<Tag color={st?.ssh_enabled ? 'green' : 'default'}>{st?.ssh_enabled ? '已开启' : '已关闭'}</Tag>}>
        <Row gutter={16} align="middle">
          <Col xs={24} md={9}>
            <Space size={10}>
              <Switch checked={sshOn} disabled={!isAdmin} onChange={setSshOn} />
              <span>允许 SSH 远程登录</span>
            </Space>
            <div className="ll-hint" style={{ marginTop: 6 }}>
              关闭后只能到机器控制台操作；Agent 上报与 Web 访问不受影响。
            </div>
          </Col>
          <Col xs={24} md={9}>
            <Space size={8}>
              <span>SSH 端口</span>
              <InputNumber min={1} max={65535} value={sshPort} disabled={!isAdmin}
                onChange={(v) => setSshPort(v || 22)} style={{ width: 110 }} />
              {sshPortDirty && <Tag color="orange">未保存</Tag>}
            </Space>
            <div className="ll-hint" style={{ marginTop: 6 }}>
              当前生效：{st?.ssh_port || 22}；传输方式 {st?.ssh_activation === 'socket' ? 'socket 激活' : '服务常驻'}。
            </div>
          </Col>
          <Col xs={24} md={6} style={{ textAlign: 'right' }}>
            <Button type="primary" size="small" loading={busy === 'ssh'} disabled={!isAdmin || (!sshPortDirty && !sshToggleDirty)}
              onClick={saveSSH}>保存 SSH 设置</Button>
          </Col>
        </Row>
      </Card>}

      <Card className="ll-card" size="small" style={{ marginTop: hideSSH ? 0 : 14 }}
        title={<Space size={8}><LockOutlined /><span>管理平台访问端口</span></Space>}
        extra={<Tag color="blue">当前 {st?.https_port || 443} 端口</Tag>}>
        <Row gutter={16} align="middle">
          <Col xs={24} md={12}>
            <Space size={8}>
              <span>HTTPS 端口</span>
              <InputNumber min={1} max={65535} value={httpsPort} disabled={!isAdmin}
                onChange={(v) => setHttpsPort(v || 443)} style={{ width: 110 }} />
              {httpsDirty && <Tag color="orange">未保存</Tag>}
            </Space>
            <div className="ll-hint" style={{ marginTop: 6 }}>
              默认 443；若 443 已被本机其它站点占用，改成 8443 / 20443 这类空闲端口。保存后请用新地址访问。
            </div>
          </Col>
          <Col xs={24} md={12}>
            <Space size={8}>
              <span>访问地址</span>
              <Text code copyable style={{ fontSize: 12 }}>{originOf(httpsPort)}</Text>
            </Space>
            <div className="ll-hint" style={{ marginTop: 6 }}>
              平台仅提供 HTTPS 访问，旧地址（含 8088）会直接连不上。
            </div>
          </Col>
        </Row>
        <div style={{ marginTop: 10, textAlign: 'right' }}>
          <Button type="primary" size="small" loading={busy === 'https'} disabled={!isAdmin || !httpsDirty}
            onClick={saveHTTPS}>保存端口</Button>
        </div>

        <Divider style={{ margin: '16px 0 14px' }} />

        <div className="ll-access-subtitle">
          <Space size={8}><SafetyCertificateOutlined /><span>Web 证书</span></Space>
          <Tag color={st?.cert_source === 'custom' ? 'green' : 'default'}>
            {st?.cert_source === 'custom' ? '自定义证书' : '系统自签证书'}
          </Tag>
        </div>
        <Row gutter={16} align="middle">
          <Col xs={24} md={15}>
            <div className="ll-cert-row"><span>颁发给</span><b>{st?.cert_subject || '-'}</b></div>
            <div className="ll-cert-row"><span>颁发者</span><b>{st?.cert_issuer || '-'}</b></div>
            <div className="ll-cert-row"><span>有效期</span><b>{(st?.cert_not_before || '-') + ' ~ ' + (st?.cert_not_after || '-')}</b></div>
            <div className="ll-cert-row"><span>证书类型</span>
              <b>{st?.cert_self_signed ? '自签（浏览器会提示不受信任）' : '由 CA 签发'}</b>
            </div>
          </Col>
          <Col xs={24} md={9} style={{ display: 'flex', justifyContent: 'flex-end', alignItems: 'center' }}>
            <Space size={8} wrap>
              <Button type="primary" size="small" icon={<CloudUploadOutlined />} style={{ minWidth: 132 }}
                disabled={!isAdmin} onClick={() => setCertOpen(true)}>上传自定义证书</Button>
              <Tooltip title={st?.cert_source === 'custom' ? '丢弃上传的证书，回到安装时生成的自签证书' : '当前已是自签证书'}>
                <Button size="small" icon={<UndoOutlined />} style={{ minWidth: 132 }}
                  loading={busy === 'reset'} disabled={!isAdmin || st?.cert_source !== 'custom'} onClick={resetCert}>
                  恢复自签证书
                </Button>
              </Tooltip>
            </Space>
          </Col>
        </Row>
      </Card>

      <Modal open={certOpen} title="上传自定义证书"
        onCancel={() => setCertOpen(false)} onOk={submitCert}
        okText="上传并启用" cancelText="取消" confirmLoading={busy === 'cert'} width={720} destroyOnClose>
        <Paragraph type="secondary" style={{ fontSize: 12 }}>
          支持 PEM 格式：证书可以是站点证书，也可以是包含中间证书的「全链证书」；私钥需与证书配对（未加密）。
          上传后立即生效，无需重启服务；保存前平台会先校验证书与私钥是否匹配。
        </Paragraph>
        <Row gutter={12}>
          <Col span={12}>
            <div className="ll-cert-file">
              <Space size={6}>
                <FileTextOutlined />
                <span>证书（.crt / .pem）</span>
                <Button size="small" onClick={() => certFile.current?.click()}>选择文件</Button>
                <Text type="secondary" style={{ fontSize: 12 }}>{certName || '未选择'}</Text>
              </Space>
              <input ref={certFile} type="file" accept=".crt,.cer,.pem,.txt" style={{ display: 'none' }}
                onChange={() => pickFile(certFile, 'cert')} />
              <Input.TextArea rows={7} value={certPem} onChange={(e) => setCertPem(e.target.value)}
                placeholder={'-----BEGIN CERTIFICATE-----\n…\n-----END CERTIFICATE-----'} style={{ marginTop: 8, fontSize: 12 }} />
            </div>
          </Col>
          <Col span={12}>
            <div className="ll-cert-file">
              <Space size={6}>
                <FileTextOutlined />
                <span>私钥（.key / .pem）</span>
                <Button size="small" onClick={() => keyFile.current?.click()}>选择文件</Button>
                <Text type="secondary" style={{ fontSize: 12 }}>{keyName || '未选择'}</Text>
              </Space>
              <input ref={keyFile} type="file" accept=".key,.pem,.txt" style={{ display: 'none' }}
                onChange={() => pickFile(keyFile, 'key')} />
              <Input.TextArea rows={7} value={keyPem} onChange={(e) => setKeyPem(e.target.value)}
                placeholder={'-----BEGIN PRIVATE KEY-----\n…\n-----END PRIVATE KEY-----'} style={{ marginTop: 8, fontSize: 12 }} />
            </div>
          </Col>
        </Row>
        <Alert style={{ marginTop: 10 }} type="warning" showIcon
          message="证书文件会保存到平台的配置目录，私钥权限 600，仅服务进程可读。" />
      </Modal>
    </Spin>
  )
}

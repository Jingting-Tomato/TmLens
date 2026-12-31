import React, { useEffect, useMemo, useState } from 'react'
import {
  Card, Row, Col, Button, Space, Typography, Steps, Tag, Form, Input, InputNumber,
  Modal, Select, Alert, App as AntApp
} from 'antd'
import {
  LinuxOutlined, DownloadOutlined, SafetyCertificateOutlined, GlobalOutlined,
  CheckCircleOutlined, CodeOutlined, CloudServerOutlined, ThunderboltOutlined,
  RocketOutlined
} from '@ant-design/icons'
import CLIHints from '../components/CLIHints'
import { BASE, api } from '../api'
import { loadMeta, publicBaseOf } from '../brand'
import HelpTip from '../components/HelpTip'

const { Text } = Typography

// 客户端下载（仅 Linux）：从「Agent 管理」页进入。
// 「一键远程安装」由平台侧 SSH 到目标 Linux 服务器执行安装，不向用户展示脚本文件。
// 分发接口（/install-agent.sh、/download/loglens-agent-linux-*）为公开接口；
// 命令行安装必须使用直连地址 public_base（容器 / 飞牛版带宿主机端口）。
export default function AgentClient({ isAdmin }) {
  const { message } = AntApp.useApp()
  const [meta, setMeta] = useState(null)
  const [remoteOpen, setRemoteOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [result, setResult] = useState(null)
  const [form] = Form.useForm()

  useEffect(() => { loadMeta().then(setMeta).catch(() => {}) }, [])

  const dlBase = window.location.origin + BASE
  const pubBase = publicBaseOf(meta)
  const syslogPort = (meta && meta.syslog_port) || 514
  const directPort = meta && meta.https_port ? meta.https_port : 0
  const canInstall = isAdmin !== false

  const bins = useMemo(() => [
    { file: 'loglens-agent-linux-amd64', label: 'x86_64' },
    { file: 'loglens-agent-linux-arm64', label: 'ARM64' }
  ], [])
  const dl = (name) => window.open(`${dlBase}/download/${name}`, '_blank')

  const openRemote = () => {
    setResult(null)
    form.setFieldsValue({ port: 22, username: 'root', auth_type: 'password' })
    setRemoteOpen(true)
  }

  const submitRemote = async () => {
    try {
      const values = await form.validateFields()
      setSubmitting(true)
      setResult(null)
      try {
        const r = await api('/agent/remote-install', { method: 'POST', body: values })
        setResult({ ok: true, output: r.output || '', hint: r.hint })
        message.success('远程安装已完成')
      } catch (e) {
        setResult({ ok: false, output: e.message || '远程安装失败' })
      } finally {
        setSubmitting(false)
      }
    } catch {
      // 表单校验未通过，Ant Design 已高亮提示
    }
  }

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      <Card className="ll-card" size="small" title={<Space size={6}>接入步骤
        <HelpTip title="一键远程安装后，主机会自动上报日志与性能">
          平台通过 SSH 连接目标 Linux 服务器自动下载安装 Agent、写入本机直连地址和端口并注册 systemd 开机自启；
          装完即可采集 CPU / 内存 / 磁盘 / 网卡 / 进程并实时尾随系统日志，无需在目标机手工下载脚本。
        </HelpTip>
      </Space>}>
        <Steps
          size="small" current={-1}
          items={[
            { title: '一键远程安装', description: '填写目标服务器 SSH 信息，由平台远程执行安装' },
            { title: '自动写入地址并启动', description: '目标机自动注册 systemd 服务，直连上报到本平台' },
            { title: '回到在线主机查看', description: '主机上线后可在「资产管理」补全厂商、位置等台账信息' }
          ]}
        />
      </Card>

      <Card className="ll-card" size="small"
        title={<Space size={8}><LinuxOutlined style={{ color: '#f59e0b' }} /><span>Linux Agent</span>
          <Tag bordered={false} style={{ fontSize: 11 }}>x86_64 / ARM64</Tag></Space>}
        extra={<Text type="secondary" style={{ fontSize: 12 }}>仅提供 Linux 版本</Text>}>
        <Row gutter={[16, 12]} align="middle">
          <Col xs={24} md={14}>
            <Space direction="vertical" size={8}>
              <Text style={{ fontSize: 13, fontWeight: 600 }}>远程一键安装（推荐）</Text>
              <Text type="secondary" style={{ fontSize: 12, lineHeight: 1.7 }}>
                在下方填写目标 Linux 服务器的 IP、SSH 账号与凭据，平台直接 SSH 过去完成安装，
                不需要登录对方机器，也不会弹出脚本文本。目标机需能访问本平台直连地址
                <span className="ll-mono">{pubBase}</span>。
              </Text>
              <Space size={8} wrap>
                <Button type="primary" icon={<RocketOutlined />} disabled={!canInstall} onClick={openRemote}>
                  一键远程安装
                </Button>
                {!canInstall && <Text type="secondary" style={{ fontSize: 12 }}>需运维或管理员权限</Text>}
              </Space>
            </Space>
          </Col>
          <Col xs={24} md={10}>
            <div className="ll-agent-card" style={{ margin: 0 }}>
              <div className="ll-agent-head">
                <span className="ll-agent-icon"><DownloadOutlined style={{ color: '#1677ff' }} /></span>
                <span style={{ fontWeight: 600, fontSize: 14 }}>离线手动安装</span>
              </div>
              <div className="ll-agent-desc">下载对应架构的 Agent 二进制，上传到目标机赋予执行权限即可运行。</div>
              <Space size={8} wrap>
                {bins.map((b) => (
                  <Button key={b.file} icon={<DownloadOutlined />} onClick={() => dl(b.file)}>
                    {b.label} 下载
                  </Button>
                ))}
              </Space>
            </div>
          </Col>
        </Row>
      </Card>

      <Card className="ll-card" size="small" title={<Space><GlobalOutlined />上报与端口信息</Space>}>
        <Row gutter={[16, 10]}>
          <Col xs={24} md={12}>
            <Space direction="vertical" size={6}>
              <Space size={8} wrap>
                <Text type="secondary" style={{ fontSize: 12 }}>Agent 上报地址（含端口）</Text>
                <Text className="ll-mono" copyable style={{ fontSize: 12 }}>{pubBase}</Text>
              </Space>
              <Space size={8} wrap>
                <Text type="secondary" style={{ fontSize: 12 }}>syslog 接收端口</Text>
                <Tag color={syslogPort !== 514 ? 'orange' : 'blue'} style={{ marginInlineEnd: 0 }}>
                  UDP / TCP {syslogPort}
                </Tag>
                {syslogPort !== 514 && (
                  <Text type="secondary" style={{ fontSize: 11 }}>
                    宿主机对外端口（容器内 514 已映射为 {syslogPort}，设备请填 {syslogPort}）
                  </Text>
                )}
              </Space>
            </Space>
          </Col>
          <Col xs={24} md={12}>
            <Space direction="vertical" size={6}>
              <Space size={8} wrap>
                <Text type="secondary" style={{ fontSize: 12 }}>离线包下载入口</Text>
                <Text className="ll-mono" style={{ fontSize: 12 }}>{dlBase}</Text>
              </Space>
              <Space size={8} wrap>
                <SafetyCertificateOutlined style={{ color: '#64748b' }} />
                <Text type="secondary" style={{ fontSize: 12 }}>
                  接入凭据由平台自动生成；主机注册后会拿到各自独立的 Agent Token。
                  {directPort ? ` 当前部署映射端口：${directPort}。` : ''}
                </Text>
              </Space>
            </Space>
          </Col>
        </Row>
      </Card>

      <Card
        className="ll-card" size="small"
        title={<Space size={8}><CodeOutlined /><span>Agent 常用命令</span></Space>}
        styles={{ body: { padding: '6px 14px 10px' } }}
      >
        <CLIHints items={[
          { cmd: 'tmagent status', desc: '运行状态、服务端连通性与生效配置' },
          { cmd: 'tmagent restart', desc: '重启 Agent（改完配置后）' },
          { cmd: 'tmagent logs -f', desc: '持续跟踪 Agent 日志' },
          { cmd: 'tmagent config', desc: '查看采集路径与熔断阈值' },
          { cmd: 'tmagent test', desc: '采集一次指标并打印，不上报' }
        ]} />
        <Text type="secondary" style={{ fontSize: 11, display: 'block', marginTop: 8 }}>
          安装后自动创建命令行入口 <span className="ll-mono">/usr/local/bin/tmagent</span>。
        </Text>
      </Card>

      <Modal
        open={remoteOpen}
        title={<Space size={8}><ThunderboltOutlined />一键远程安装 Linux Agent</Space>}
        width={660}
        okText="开始远程安装"
        cancelText="关闭"
        confirmLoading={submitting}
        onOk={submitRemote}
        onCancel={() => setRemoteOpen(false)}
        destroyOnClose
      >
        <Alert type="info" showIcon style={{ marginBottom: 14, fontSize: 12 }}
          message="由本平台通过 SSH 连接目标服务器并自动执行安装，完成后目标机将在「在线主机」上线。"
          description="凭据仅用于本次连接，不保存、不记录日志；目标机需能访问本平台直连地址，并安装 curl。首次连接内网服务器默认不校验主机指纹。" />
        <Form form={form} layout="vertical" size="small" initialValues={{ port: 22, username: 'root', auth_type: 'password' }}>
          <Row gutter={12}>
            <Col xs={24} sm={16}>
              <Form.Item name="host" label="目标服务器 IP / 域名" rules={[{ required: true, message: '请填写目标服务器地址' }]}>
                <Input placeholder="例如 10.0.0.30" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="port" label="SSH 端口" rules={[{ required: true }]}>
                <InputNumber min={1} max={65535} style={{ width: '100%' }} />
              </Form.Item>
            </Col>
          </Row>
          <Row gutter={12}>
            <Col xs={24} sm={10}>
              <Form.Item name="username" label="SSH 用户名" rules={[{ required: true, message: '请填写 SSH 用户名' }]}>
                <Input placeholder="root" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={14}>
              <Form.Item name="auth_type" label="认证方式" rules={[{ required: true }]}>
                <Select options={[{ value: 'password', label: '密码认证' }, { value: 'key', label: '私钥认证' }]} />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item noStyle shouldUpdate={(prev, cur) => prev.auth_type !== cur.auth_type}>
            {({ getFieldValue }) => getFieldValue('auth_type') === 'key' ? (
              <>
                <Form.Item name="private_key" label="SSH 私钥（PEM 内容）" rules={[{ required: true, message: '请粘贴私钥内容' }]}>
                  <Input.TextArea rows={4} placeholder={'-----BEGIN OPENSSH PRIVATE KEY-----\n...'} />
                </Form.Item>
                <Form.Item name="password" label="私钥口令（无口令留空）">
                  <Input.Password autoComplete="off" placeholder="可选" />
                </Form.Item>
              </>
            ) : (
              <Form.Item name="password" label="SSH 密码" rules={[{ required: true, message: '请填写 SSH 密码' }]}>
                <Input.Password autoComplete="off" placeholder="目标服务器 SSH 密码" />
              </Form.Item>
            )}
          </Form.Item>
          <Form.Item noStyle shouldUpdate={(prev, cur) => prev.username !== cur.username}>
            {({ getFieldValue }) => getFieldValue('username') !== 'root' ? (
              <Form.Item name="sudo_password" label="sudo 密码（非 root 用户需要）"
                extra="root 用户无需填写；若目标机配置了免密 sudo 也可留空。">
                <Input.Password autoComplete="off" placeholder="可选" />
              </Form.Item>
            ) : null}
          </Form.Item>
        </Form>
        {result && (
          <div style={{ marginTop: 12 }}>
            {result.ok ? (
              <Alert type="success" showIcon message="远程安装完成" description={result.hint} style={{ marginBottom: 8 }} />
            ) : (
              <Alert type="error" showIcon message="远程安装失败" description={result.output} style={{ marginBottom: 8 }} />
            )}
            {result.output && (
              <pre style={{
                background: '#0f172a', color: '#e2e8f0', borderRadius: 8, padding: 10,
                fontSize: 11, lineHeight: 1.6, maxHeight: 200, overflow: 'auto',
                fontFamily: 'Consolas, "SFMono-Regular", Menlo, monospace', whiteSpace: 'pre-wrap', wordBreak: 'break-all'
              }}>{result.output}</pre>
            )}
          </div>
        )}
      </Modal>
    </Space>
  )
}

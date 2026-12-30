import React, { useEffect, useMemo, useState } from 'react'
import {
  Card, Row, Col, Button, Space, Typography, Steps, Tag, Collapse, Modal, Tabs, App as AntApp
} from 'antd'
import {
  WindowsOutlined, AppleOutlined, LinuxOutlined, DownloadOutlined,
  SafetyCertificateOutlined, GlobalOutlined, CheckCircleOutlined, CodeOutlined,
  CopyOutlined, CheckOutlined, CloudServerOutlined
} from '@ant-design/icons'
import CLIHints from '../components/CLIHints'
import { BASE } from '../api'
import { loadMeta, publicBaseOf } from '../brand'
import HelpTip from '../components/HelpTip'

const { Text } = Typography

// 客户端（Agent）下载页：Windows / macOS / Linux 三平台，下载安装后默认上报到本服务器。
// 分发接口（/install-agent.sh、/install-agent.ps1、/download/*）是公开的，无需登录态。
// 注意：浏览器下载走当前入口（网关下可带登录会话）；命令行一键安装必须使用服务端返回的
// 直连地址 public_base（容器 / 飞牛版带宿主机端口，如 https://10.0.0.200:20443）。
export default function AgentClient() {
  const { message } = AntApp.useApp()
  const [meta, setMeta] = useState(null)
  const [installKey, setInstallKey] = useState('')
  const [copied, setCopied] = useState('')

  useEffect(() => { loadMeta().then(setMeta).catch(() => {}) }, [])

  // 浏览器点击下载：保持当前入口（飞牛桌面图标走网关时已有平台会话）
  const dlBase = window.location.origin + BASE
  // 命令行 / curl / Agent 上报：必须走直连地址（含宿主机端口），网关子路径会拒绝 curl
  const pubBase = publicBaseOf(meta)
  const syslogPort = (meta && meta.syslog_port) || 514
  const directPort = meta && meta.https_port ? meta.https_port : 0

  const oneClick = (os) => setInstallKey(os)
  const dl = (name) => window.open(`${dlBase}/download/${name}`, '_blank')

  const copyText = async (id, text) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(id)
      setTimeout(() => setCopied(''), 1600)
    } catch {
      message.warning('复制失败，请手动选中命令复制')
    }
  }

  const cmd = (key) => {
    if (key === 'windows') {
      return `powershell -NoProfile -ExecutionPolicy Bypass -Command "[Net.ServicePointManager]::ServerCertificateValidationCallback={$true}; iex (iwr '${pubBase}/install-agent.ps1' -UseBasicParsing).Content"`
    }
    return `curl -fsSLk ${pubBase}/install-agent.sh | sudo bash`
  }

  const platforms = [
    {
      key: 'windows', name: 'Windows', icon: <WindowsOutlined style={{ color: '#0078d4' }} />,
      desc: '下载后以管理员身份运行，自动采集 Security / System / Application 事件日志并注册开机自启',
      script: 'install-agent.ps1',
      bins: [
        { file: 'loglens-agent-windows-amd64.zip', label: 'x64' },
        { file: 'loglens-agent-windows-arm64.zip', label: 'ARM64' }
      ]
    },
    {
      key: 'linux', name: 'Linux', icon: <LinuxOutlined style={{ color: '#f59e0b' }} />,
      desc: '下载后赋予执行权限即可运行，注册 systemd 服务并实时尾随 /var/log 系统日志',
      script: 'install-agent.sh',
      bins: [
        { file: 'loglens-agent-linux-amd64', label: 'x86_64' },
        { file: 'loglens-agent-linux-arm64', label: 'ARM64' }
      ]
    },
    {
      key: 'darwin', name: 'macOS', icon: <AppleOutlined style={{ color: '#334155' }} />,
      desc: 'Apple Silicon 选 ARM64、Intel 选 x86_64，下载后直接运行即可上报',
      script: 'install-agent.sh',
      bins: [
        { file: 'loglens-agent-darwin-amd64', label: 'Intel' },
        { file: 'loglens-agent-darwin-arm64', label: 'Apple Silicon' }
      ]
    }
  ]

  const installModal = useMemo(() => {
    const items = [
      {
        key: 'linux',
        label: 'Linux',
        children: (
          <Space direction="vertical" size={10} style={{ width: '100%' }}>
            <Text type="secondary" style={{ fontSize: 12 }}>
              在目标 Linux 主机上以 root 或 sudo 用户执行（自动识别 x86_64 / arm64，安装到 /opt/loglens 并注册 systemd 开机自启）：
            </Text>
            <CommandBox id="m-linux" text={cmd('linux')} copied={copied} onCopy={copyText} />
            <Text type="secondary" style={{ fontSize: 12 }}>
              平台为自签 HTTPS 证书，命令里的 <span className="ll-mono">-k</span> 用于跳过证书校验，属于正常做法。
            </Text>
          </Space>
        )
      },
      {
        key: 'windows',
        label: 'Windows',
        children: (
          <Space direction="vertical" size={10} style={{ width: '100%' }}>
            <Text type="secondary" style={{ fontSize: 12 }}>
              右键「开始」菜单 → <b>终端(管理员)</b> 或 <b>Windows PowerShell(管理员)</b>，粘贴执行：
            </Text>
            <CommandBox id="m-win" text={cmd('windows')} copied={copied} onCopy={copyText} />
            <Text type="secondary" style={{ fontSize: 12 }}>
              脚本会自动下载 Agent、去掉下载来源标记并注册为开机自启计划任务，不会触发浏览器「不安全下载」拦截。
              若使用下方的 zip 手动安装，解压后请在 PowerShell 里先执行{' '}
              <span className="ll-mono">Unblock-File .\loglens-agent-windows-amd64.exe</span>，右键以管理员身份运行；
              若弹出「Windows 已保护你的电脑」，点「更多信息 → 仍要运行」即可。
            </Text>
          </Space>
        )
      },
      {
        key: 'darwin',
        label: 'macOS',
        children: (
          <Space direction="vertical" size={10} style={{ width: '100%' }}>
            <Text type="secondary" style={{ fontSize: 12 }}>
              在终端执行（脚本会安装到 /opt/loglens 并写入配置）：
            </Text>
            <CommandBox id="m-mac" text={cmd('linux')} copied={copied} onCopy={copyText} />
            <Text type="secondary" style={{ fontSize: 12 }}>
              macOS 没有 systemd，脚本安装完成后按提示手动启动：
              <span className="ll-mono"> sudo /opt/loglens/bin/loglens-agent -config /etc/loglens/agent.json</span>
            </Text>
          </Space>
        )
      }
    ]
    const active = installKey || 'linux'
    return (
      <Tabs
        size="small"
        activeKey={active}
        onChange={setInstallKey}
        items={items.map((it) => ({ ...it, children: installKey === '' && it.key !== active ? null : it.children }))}
      />
    )
  }, [installKey, pubBase, copied])

  const currentPlatform = platforms.find((p) => p.key === installKey)

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      <Card className="ll-card" size="small" title={<Space size={6}>接入步骤
        <HelpTip title="安装 Agent 后，主机会自动上报日志与指标">
          下载客户端并运行后，即可采集 CPU / 内存 / 磁盘 / 网卡 / 进程并实时尾随系统日志，数据默认上报到本服务器，无需再手动填写地址。
        </HelpTip>
      </Space>} >
        <Steps
          size="small" current={-1}
          items={[
            { title: '下载或一键安装', description: '按操作系统选择安装包；Linux / Windows 推荐直接复制一键安装命令' },
            { title: '运行并启动', description: '脚本会自动安装、写入本机地址与端口并注册开机自启' },
            { title: '回到资产管理', description: '主机上线后，可在资产管理里补全厂商、位置等台账信息' }
          ]}
        />
      </Card>

      <Row gutter={[14, 14]}>
        {platforms.map((p) => (
          <Col xs={24} sm={8} key={p.key}>
            <div className="ll-agent-card">
              <div className="ll-agent-head">
                <span className="ll-agent-icon">{p.icon}</span>
                <span style={{ fontWeight: 600, fontSize: 14 }}>{p.name}</span>
                <Tag bordered={false} style={{ marginLeft: 'auto', fontSize: 11 }}>
                  amd64 / arm64
                </Tag>
              </div>
              <div className="ll-agent-desc">{p.desc}</div>
              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                <Space size={8} wrap>
                  {p.bins.map((b) => (
                    <Button key={b.file} type="primary" icon={<DownloadOutlined />}
                      onClick={() => dl(b.file)}>
                      {b.label} 下载
                    </Button>
                  ))}
                </Space>
                <div className="ll-agent-script">
                  <Text type="secondary" style={{ fontSize: 11 }}>免下载，直接安装</Text>
                  <Button type="link" size="small" icon={<CodeOutlined />}
                    style={{ fontSize: 11, padding: '0 2px' }}
                    onClick={() => oneClick(p.key)}>
                    一键安装命令
                  </Button>
                </div>
              </Space>
            </div>
          </Col>
        ))}
      </Row>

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
                <Text type="secondary" style={{ fontSize: 12 }}>浏览器下载入口</Text>
                <Text className="ll-mono" style={{ fontSize: 12 }}>{dlBase}</Text>
              </Space>
              <Space size={8} wrap>
                <SafetyCertificateOutlined style={{ color: '#64748b' }} />
                <Text type="secondary" style={{ fontSize: 12 }}>
                  接入凭据由平台自动生成并写入一键安装脚本；主机注册后会拿到各自独立的 Agent Token。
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
          { cmd: 'tmagent logs -f', desc: '持续跟踪 Agent 日志（Linux）' },
          { cmd: 'tmagent config', desc: '查看采集路径与熔断阈值' },
          { cmd: 'tmagent test', desc: '采集一次指标并打印，不上报' }
        ]} />
        <Text type="secondary" style={{ fontSize: 11, display: 'block', marginTop: 8 }}>
          一键安装会自动创建命令行入口：Linux / macOS 为 /usr/local/bin/tmagent，
          Windows 为 C:\ProgramData\TmLens\tmagent.cmd。
        </Text>
      </Card>

      <Collapse ghost className="ll-agent-faq" defaultActiveKey={[]}
        items={[{
          key: 'compat',
          label: <Text type="secondary" style={{ fontSize: 12 }}>Windows 提示“不安全 / 已保护你的电脑”或下载被拦截？</Text>,
          children: (
            <Text type="secondary" style={{ fontSize: 12, lineHeight: 1.7 }}>
              Agent 为 Go 语言编译的单文件程序，未做商业代码签名，直接运行浏览器下载的 exe 时，
              SmartScreen / 杀毒软件的启发式引擎可能给出「未知发布者」提示。<br />
              推荐改用上面的 <b>Windows 一键安装命令</b>：由 PowerShell 直接下载并去掉来源标记、注册计划任务，不会走浏览器下载拦截。<br />
              如仍手动使用 zip 安装包：解压后在管理员 PowerShell 执行{' '}
              <span className="ll-mono">Unblock-File .\loglens-agent-windows-amd64.exe</span> 再运行；
              弹出「Windows 已保护你的电脑」时点「更多信息 → 仍要运行」；也可把{' '}
              <span className="ll-mono">C:\ProgramData\TmLens</span> 加入安全软件信任区。
            </Text>
          )
        }]}
      />

      <Modal
        open={!!installKey}
        title={<Space size={8}><CloudServerOutlined />一键安装命令{currentPlatform ? ` · ${currentPlatform.name}` : ''}</Space>}
        width={680}
        footer={[
          <Button key="script" icon={<CodeOutlined />}
            onClick={() => window.open(`${dlBase}/${installKey === 'windows' ? 'install-agent.ps1' : 'install-agent.sh'}`, '_blank')}>
            查看安装脚本
          </Button>,
          <Button key="close" type="primary" onClick={() => setInstallKey('')}>关闭</Button>
        ]}
        onCancel={() => setInstallKey('')}
        destroyOnClose
      >
        <div style={{ marginBottom: 10 }}>
          <Text type="secondary" style={{ fontSize: 12 }}>
            命令已自动带上本机直连地址与端口：<span className="ll-mono">{pubBase}</span>
            （容器 / 飞牛版为宿主机映射端口，不要改成统一网关的页面地址）。
          </Text>
        </div>
        {installModal}
      </Modal>
    </Space>
  )
}

function CommandBox({ id, text, copied, onCopy }) {
  return (
    <div style={{
      position: 'relative', background: '#0f172a', color: '#e2e8f0', borderRadius: 8,
      padding: '10px 44px 10px 12px', fontSize: 12, lineHeight: 1.7,
      fontFamily: 'Consolas, "SFMono-Regular", Menlo, monospace', wordBreak: 'break-all'
    }}>
      <span>{text}</span>
      <Button
        size="small" type="text"
        style={{ position: 'absolute', top: 6, right: 6, color: copied === id ? '#4ade80' : '#94a3b8' }}
        icon={copied === id ? <CheckOutlined /> : <CopyOutlined />}
        onClick={() => onCopy(id, text)}
      />
    </div>
  )
}

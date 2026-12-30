import React from 'react'
import {
  Card, Row, Col, Button, Space, Typography, Steps, Tag, Collapse
} from 'antd'
import {
  WindowsOutlined, AppleOutlined, LinuxOutlined, DownloadOutlined,
  SafetyCertificateOutlined, GlobalOutlined, CheckCircleOutlined, CodeOutlined
} from '@ant-design/icons'
import CLIHints from '../components/CLIHints'
import { BASE } from '../api'
import HelpTip from '../components/HelpTip'

const { Text } = Typography

// 客户端（Agent）下载页：Windows / macOS / Linux 三平台，下载安装后默认上报到本服务器。
// 分发接口（/install-agent.sh、/install-agent.ps1、/download/*）是公开的，无需登录态。
export default function AgentClient() {
  const base = window.location.origin + BASE

  const oneClick = (os) => window.open(
    `${base}/${os === 'windows' ? 'install-agent.ps1' : 'install-agent.sh'}`, '_blank')
  const dl = (name) => window.open(`${base}/download/${name}`, '_blank')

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
            { title: '下载客户端', description: '按操作系统与 CPU 架构选择对应安装包' },
            { title: '运行并启动', description: '解压后运行；也可用下方脚本一键安装' },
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
                  {p.bins.map((b, i) => (
                    <Button key={b.file} type="primary" icon={<DownloadOutlined />}
                      onClick={() => dl(b.file)}>
                      {b.label} 下载
                    </Button>
                  ))}
                </Space>
                <div className="ll-agent-script">
                  <Text type="secondary" style={{ fontSize: 11 }}>或使用脚本</Text>
                  <Button type="link" size="small" icon={<CodeOutlined />}
                    style={{ fontSize: 11, padding: '0 2px' }}
                    onClick={() => oneClick(p.key)}>
                    一键安装
                  </Button>
                </div>
              </Space>
            </div>
          </Col>
        ))}
      </Row>

      <Card className="ll-card" size="small" title={<Space><GlobalOutlined />上报信息</Space>}>
        <Space direction="vertical" size={10} style={{ width: '100%' }}>
          <Space size={8} wrap>
            <Text type="secondary" style={{ fontSize: 12 }}>上报服务器</Text>
            <span className="ll-mono" style={{ fontSize: 12 }}>{base}</span>
            <CheckCircleOutlined style={{ color: '#16a34a', fontSize: 12 }} />
          </Space>
          <Space size={8} wrap align="start">
            <SafetyCertificateOutlined style={{ color: '#64748b', marginTop: 2 }} />
            <Text type="secondary" style={{ fontSize: 12, maxWidth: 620 }}>
              接入凭据由平台自动生成并写入一键安装脚本，无需手动填写；主机注册后会拿到各自独立的 Agent Token。
            </Text>
          </Space>
        </Space>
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
          Windows 为 C://ProgramData//TmLens//tmagent.cmd。
        </Text>
      </Card>

      <Collapse ghost className="ll-agent-faq" defaultActiveKey={[]}
        items={[{
          key: 'compat',
          label: <Text type="secondary" style={{ fontSize: 12 }}>下载被安全软件提示风险？</Text>,
          children: (
            <Text type="secondary" style={{ fontSize: 12, lineHeight: 1.7 }}>
              Agent 为 Go 语言编译的单文件程序，未做商业代码签名，个别安全软件的启发式引擎可能给出风险提示。
              可改用一键安装脚本，或将安装目录{' '}
              <span className="ll-mono">C:\ProgramData\TmLens</span> 加入信任区。
            </Text>
          )
        }]}
      />
    </Space>
  )
}

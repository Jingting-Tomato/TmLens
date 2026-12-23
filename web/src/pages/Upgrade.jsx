import React, { useEffect, useState } from 'react'
import {
  Card, Alert, Button, Space, Tag, Table, Descriptions, Upload, Popconfirm,
  Typography, Collapse, App as AntApp
} from 'antd'
import {
  CloudUploadOutlined, ReloadOutlined, DeleteOutlined, CheckCircleOutlined,
  RollbackOutlined, InboxOutlined, InfoCircleOutlined, SafetyCertificateOutlined
} from '@ant-design/icons'
import { api, apiUpload, fmtTime, fmtBytes, fmtAgo } from '../api'
import { RELEASE_CHANNEL } from '../brand'
import HelpTip from '../components/HelpTip'

const { Text, Paragraph } = Typography
const { Dragger } = Upload

const STATUS = {
  uploaded: { label: '待应用', color: 'blue' },
  applied: { label: '已应用', color: 'green' },
  rolled_back: { label: '已回滚', color: 'default' }
}

const PKG_HELP = `loglens-release.tar.gz
├── loglens-server          # 必需：新版服务端（前端已打包进去）
├── VERSION                 # 可选：版本号，如 1.4.0
├── CHANGELOG.md            # 可选：更新说明
├── manifest.json           # 可选：{"version":"1.4.0","changelog":"..."}
└── release/                # 可选：新版 Agent 程序，一并更新客户端下载
    ├── loglens-agent-linux-amd64
    └── loglens-agent-windows-amd64.exe`

export default function Upgrade({ isAdmin }) {
  const { message } = AntApp.useApp()
  const [data, setData] = useState(null)
  const [loading, setLoading] = useState(false)
  const [uploading, setUploading] = useState(false)
  const [busy, setBusy] = useState(false)
  const [countdown, setCountdown] = useState(0)

  const load = async (silent = false) => {
    if (!silent) setLoading(true)
    try {
      const d = await api('/upgrade')
      setData(d)
      return d
    } catch (e) {
      if (!silent) message.error(e.message)
      return null
    } finally {
      if (!silent) setLoading(false)
    }
  }

  useEffect(() => {
    load()
    const timer = setInterval(() => load(true), 15000)
    return () => clearInterval(timer)
  }, [])

  // 升级/回滚后服务会自动重启，倒计时结束自动刷新页面重新登录态。
  useEffect(() => {
    if (!countdown) return
    if (countdown <= 1) {
      const t = setTimeout(() => window.location.reload(), 600)
      return () => clearTimeout(t)
    }
    const t = setTimeout(() => setCountdown(countdown - 1), 1000)
    return () => clearTimeout(t)
  }, [countdown])

  const doUpload = async (file) => {
    setUploading(true)
    try {
      const res = await apiUpload('/upgrade/upload', file)
      message.success(`${res.message}（${res.has_server ? '含服务端程序' : '仅 Agent 程序'}）`)
      await load(true)
    } catch (e) {
      message.error(e.message)
    } finally {
      setUploading(false)
    }
  }

  const apply = async (id) => {
    setBusy(true)
    try {
      const res = await api(`/upgrade/apply/${id}`, { method: 'POST' })
      message.success(`${res.message}：${res.from} → ${res.to}`)
      setCountdown(8)
      await load(true)
    } catch (e) {
      message.error(e.message)
      await load(true)
    } finally {
      setBusy(false)
    }
  }

  const rollback = async () => {
    setBusy(true)
    try {
      const res = await api('/upgrade/rollback', { method: 'POST' })
      message.success(`${res.message}：回到 ${res.to}`)
      setCountdown(8)
      await load(true)
    } catch (e) {
      message.error(e.message)
    } finally {
      setBusy(false)
    }
  }

  const remove = async (id) => {
    try {
      const res = await api(`/upgrade/packages/${id}`, { method: 'DELETE' })
      message.success(res.message)
      await load(true)
    } catch (e) {
      message.error(e.message)
    }
  }

  const pkgs = data?.packages || []
  const hasApplied = pkgs.some((p) => p.status === 'applied')
  const working = busy || uploading || countdown > 0

  const columns = [
    {
      title: '版本', dataIndex: 'version', width: 130,
      render: (v, r) => (
        <Space size={4}>
          <Text style={{ fontWeight: 600 }}>{v}</Text>
          {r.status === 'applied' && <Tag bordered={false} color="green" style={{ marginInlineEnd: 0 }}>当前</Tag>}
        </Space>
      )
    },
    {
      title: '安装包', dataIndex: 'filename',
      render: (v, r) => (
        <div style={{ minWidth: 0 }}>
          <div style={{ fontSize: 12.5, wordBreak: 'break-all' }}>{v}</div>
          <div style={{ fontSize: 11, color: 'var(--ll-text-3)' }}>
            {fmtBytes(r.size_bytes)} · SHA256 {String(r.sha256 || '').slice(0, 12)}…
          </div>
        </div>
      )
    },
    {
      title: '状态', dataIndex: 'status', width: 96,
      render: (v) => <Tag bordered={false} color={(STATUS[v] || {}).color}>{(STATUS[v] || {}).label || v}</Tag>
    },
    {
      title: '上传人', dataIndex: 'uploaded_by', width: 100,
      render: (v) => <Text type="secondary" style={{ fontSize: 12 }}>{v || '-'}</Text>
    },
    {
      title: '上传时间', dataIndex: 'uploaded_at', width: 150,
      render: (v) => <Text type="secondary" style={{ fontSize: 12 }}>{fmtTime(v)}</Text>
    },
    {
      title: '操作', key: 'ops', width: 178, fixed: 'right',
      render: (_, r) => (
        <Space size={2}>
          {isAdmin && r.status === 'uploaded' && (
            <Popconfirm
              title="应用此版本更新？"
              description="将替换服务端程序并自动重启，数据不会丢失；升级前会自动备份当前版本。"
              okText="确认升级" cancelText="取消"
              onConfirm={() => apply(r.id)}
            >
              <Button type="link" size="small" disabled={working} icon={<CheckCircleOutlined />}>应用更新</Button>
            </Popconfirm>
          )}
          {r.changelog && (
            <Tooltip title={r.changelog}>
              <Button type="link" size="small" icon={<InfoCircleOutlined />}>说明</Button>
            </Tooltip>
          )}
          {isAdmin && r.status === 'uploaded' && (
            <Popconfirm title="删除这个安装包？" okText="删除" cancelText="取消" onConfirm={() => remove(r.id)}>
              <Button type="link" size="small" danger disabled={working} icon={<DeleteOutlined />} />
            </Popconfirm>
          )}
        </Space>
      )
    }
  ]

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      {countdown > 0 && (
        <Alert
          type="warning" showIcon
          message={`服务正在重启，${countdown} 秒后自动刷新页面`}
          description="升级已应用。若刷新后提示重新登录，正常登录后版本即可生效。"
        />
      )}

      <Card className="ll-card" size="small"
        title={<Space size={8}><SafetyCertificateOutlined />当前版本与系统信息
          <HelpTip title="前端页面已内置在服务端程序中">
            上传新版服务端安装包并应用后，前后端会一起升级，无需单独上传前端资源；服务重启后自动完成，历史日志与配置不受影响。
          </HelpTip>
        </Space>}
        extra={
          <Space>
            {isAdmin && hasApplied && (
              <Popconfirm
                title="回滚到上一版本？"
                description="会用升级前的备份替换服务端程序并重启，期间数据不会丢失。"
                okText="确认回滚" cancelText="取消" onConfirm={rollback}
              >
                <Button size="small" icon={<RollbackOutlined />} disabled={working}>回滚上一版本</Button>
              </Popconfirm>
            )}
            <Button size="small" icon={<ReloadOutlined />} onClick={() => load()} loading={loading}>刷新</Button>
          </Space>
        }
      >
        <Descriptions size="small" column={{ xs: 1, sm: 2, lg: 3 }} colon={false}
          styles={{ label: { color: 'var(--ll-text-3)' } }}>
          <Descriptions.Item label="运行中版本">
            <Space size={6}>
              <Text strong style={{ fontSize: 16 }}>v{data?.current_version || '-'}</Text>
              <Tag color="orange" style={{ marginInlineEnd: 0 }}>{RELEASE_CHANNEL}</Tag>
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label="系统版本">
            <Text style={{ fontSize: 13 }}>{data?.os_version || '-'}</Text>
          </Descriptions.Item>
          <Descriptions.Item label="系统架构">
            <Space size={6}>
              <Text strong style={{ fontSize: 13 }}>{data?.arch || '-'}</Text>
              {data?.build_arch && (
                <Tag bordered={false} style={{ marginInlineEnd: 0 }}>{data.build_arch}</Tag>
              )}
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label="本次启动">
            {data?.started_at ? fmtAgo(data.started_at) : '-'}
          </Descriptions.Item>
          <Descriptions.Item label="程序文件">
            <Text className="ll-mono" copyable style={{ fontSize: 12 }}>{data?.binary_path || '-'}</Text>
          </Descriptions.Item>
        </Descriptions>
      </Card>

      {isAdmin && (
        <Card className="ll-card" size="small" title={<Space size={8}><CloudUploadOutlined />上传安装包</Space>}>
          <Dragger
            accept=".tar.gz,.tgz,.zip"
            showUploadList={false}
            disabled={working}
            beforeUpload={(file) => { doUpload(file); return false }}
            style={{ background: 'transparent' }}
          >
            <p className="ant-upload-drag-icon"><InboxOutlined /></p>
            <p className="ant-upload-text">{uploading ? '正在上传并校验…' : '点击或拖拽安装包到此处上传'}</p>
            <p className="ant-upload-hint">
              支持 .tar.gz / .tgz / .zip，单个不超过 600MB
            </p>
          </Dragger>
          <Collapse ghost size="small" style={{ marginTop: 8 }}
            items={[{
              key: 'help',
              label: <Text type="secondary" style={{ fontSize: 12 }}><InfoCircleOutlined /> 安装包目录结构（点击展开）</Text>,
              children: (
                <div>
                  <Paragraph>
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      包内必须包含编译好的服务端二进制 <Text code>loglens-server</Text>；
                      可选附带版本号、更新说明和新版 Agent 程序。应用前会自动校验程序能否运行。
                    </Text>
                  </Paragraph>
                  <pre className="ll-mono" style={{
                    background: 'var(--ll-figure)', padding: 12, borderRadius: 6,
                    fontSize: 11.5, overflowX: 'auto', lineHeight: 1.6
                  }}>{PKG_HELP}</pre>
                </div>
              )
            }]} />
        </Card>
      )}

      <Card className="ll-card" size="small" title={<Space size={8}><ReloadOutlined />安装包与升级记录</Space>}>
        <Table
          size="small" rowKey="id" columns={columns} dataSource={pkgs}
          loading={loading} pagination={false} scroll={{ x: 760 }}
          locale={{ emptyText: '还没有上传过安装包' }}
        />
      </Card>
    </Space>
  )
}

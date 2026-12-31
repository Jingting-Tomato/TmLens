package api

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loglens/loglens/internal/alert"
	"github.com/loglens/loglens/internal/archive"
	"github.com/loglens/loglens/internal/auth"
	"github.com/loglens/loglens/internal/collect"
	"github.com/loglens/loglens/internal/event"
	"github.com/loglens/loglens/internal/forward"
	"github.com/loglens/loglens/internal/hoststat"
	"github.com/loglens/loglens/internal/license"
	"github.com/loglens/loglens/internal/metriclog"
	"github.com/loglens/loglens/internal/notify"
	"github.com/loglens/loglens/internal/scan"
	"github.com/loglens/loglens/internal/store"
	"github.com/loglens/loglens/internal/syslogd"
)

type Server struct {
	Store *store.Store
	// Logs 是日志明细的存储接口。默认指向 Store（PostgreSQL 实现），
	// 未来接 ClickHouse 时只需在启动时换成对应实现，API 层无需改动。
	Logs   store.LogStore
	Lic    *license.Manager
	Engine *alert.Engine
	Events *event.Engine
	// Dispatcher 通知外送：策略/渠道 CRUD 后 reload，引擎命中时按它派发到各渠道。
	Dispatcher *notify.Dispatcher
	Scan       *scan.Scanner
	Syslog     *syslogd.Server
	Auth       *auth.Manager
	Host       *hoststat.Sampler
	Arc        *archive.Manager
	Fwd        *forward.Manager
	Col        *collect.KafkaCollector
	API        *collect.APICollector
	// MetricLog 把 Agent 的性能采样按窗口汇总成日志写入日志流，
	// 让指标、日志、事件共用一条时间线；为 nil 表示关闭（不产生采样日志）。
	MetricLog *metriclog.Sink
	WebFS     fs.FS
	Version   string
	DataDir   string
	// StartedAt 是本进程启动时间，版本更新页展示用（升级后会自动重启归零）。
	StartedAt time.Time
	// upgradeBusy 保证同一时刻只有一个升级/回滚流程在跑。
	upgradeBusy atomic.Bool
	// Backend 是当前日志明细后端（postgres / clickhouse），供存储管理页展示。
	Backend string
	// Fnos 表示当前运行在飞牛 fnOS 应用包内：网络/时间/SSH 由飞牛系统接管，
	// 界面隐藏这些入口，服务端也拒绝相应写操作。
	Fnos bool
	// PathPrefix 是统一网关子路径前缀（如 /app/tmlens）。非空时服务端会剥离该前缀、
	// 并改写入口 HTML 中的资源地址与 window.__TM_BASE__，让同一份前端可挂在子路径下。
	PathPrefix string
	scanMu  sync.Mutex
	// enrollMu 串行化「查重 + 授权额度校验 + 落库」，避免并发注册同时读到还有余额而突破上限。
	enrollMu sync.Mutex

	arcMu      sync.Mutex
	arcRunning bool
	arcSince   time.Time
	arcLastAt  time.Time
	arcLast    []archive.Result
	arcErr     string

	// 配置备份：快照写入串行化；自动备份调度防重入。
	cfgBackupMu sync.Mutex
	cfgAutoMu   sync.Mutex
}

type ctxKey string

const (
	ctxUser ctxKey = "user"
	ctxHost ctxKey = "host"
)

// Handler 组装全部路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// ---- 公开 ----
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/login/password-change", s.handleLoginPasswordChange)
	// 登录期间绑定 OTP：只认绑定用途的 challenge，未登录也能用（否则第一次开启就锁死）
	mux.HandleFunc("POST /api/auth/login/2fa/setup", s.handleLoginBindSetup)
	mux.HandleFunc("POST /api/auth/login/2fa/bind", s.handleLoginBindVerify)
	mux.HandleFunc("POST /api/auth/forgot-password", s.handleForgotPassword)
	mux.HandleFunc("POST /api/auth/reset-password", s.handleResetPassword)
	mux.HandleFunc("GET /api/meta", s.handleMeta)

	// ---- Agent 上报 ----
	mux.HandleFunc("POST /api/agent/enroll", s.handleEnroll)
	mux.HandleFunc("POST /api/agent/heartbeat", s.agentAuth(s.handleHeartbeat))
	mux.HandleFunc("POST /api/agent/metrics", s.agentAuth(s.handleAgentMetrics))
	mux.HandleFunc("POST /api/agent/logs", s.agentAuth(s.handleAgentLogs))
	mux.HandleFunc("POST /api/agent/tasks/{id}/ack", s.agentAuth(s.handleAgentTaskAck))

	// ---- API 取日志：外部系统带 token 推送 ----
	mux.HandleFunc("POST /api/collect/ingest/{token}", s.handleCollectIngest)

	// ---- 登录后接口 ----
	wrap := s.userAuth
	mux.HandleFunc("GET /api/auth/me", wrap(s.handleMe))
	mux.HandleFunc("POST /api/auth/profile", wrap(s.handleUpdateProfile))
	mux.HandleFunc("POST /api/auth/password", wrap(s.handleChangePassword))
	mux.HandleFunc("POST /api/auth/2fa/setup", wrap(s.handleTOTPSetup))
	mux.HandleFunc("POST /api/auth/2fa/enable", wrap(s.handleTOTPEnable))
	mux.HandleFunc("POST /api/auth/2fa/disable", wrap(s.handleTOTPDisable))
	mux.HandleFunc("GET /api/security/config", wrap(s.handleSecurityConfigGet))
	mux.HandleFunc("PUT /api/security/config", wrap(s.handleSecurityConfigSave))
	mux.HandleFunc("GET /api/overview", wrap(s.handleOverview))

	mux.HandleFunc("GET /api/hosts", wrap(s.handleHosts))
	mux.HandleFunc("GET /api/hosts/{id}", wrap(s.handleHostDetail))
	mux.HandleFunc("PATCH /api/hosts/{id}", wrap(s.handleHostUpdate))
	mux.HandleFunc("DELETE /api/hosts/{id}", wrap(s.handleHostDelete))
	mux.HandleFunc("PUT /api/hosts/{id}/monitor-defaults", wrap(s.handleHostMonitorDefaults))
	mux.HandleFunc("GET /api/hosts/{id}/metrics", wrap(s.handleHostMetrics))
	mux.HandleFunc("GET /api/hosts/{id}/agent", wrap(s.handleHostAgent))
	mux.HandleFunc("POST /api/hosts/{id}/agent/tasks", wrap(s.handleHostAgentTaskCreate))
	// Agent 采集配置：读取可选分区/网口，保存白名单并下发
	mux.HandleFunc("PUT /api/hosts/{id}/agent/enabled", wrap(s.handleHostAgentEnabled))
	mux.HandleFunc("GET /api/hosts/{id}/agent/tasks/{taskId}", wrap(s.handleHostAgentTaskGet))
	mux.HandleFunc("GET /api/hosts/{id}/agent/collect-config", wrap(s.handleHostAgentCollectConfigGet))
	mux.HandleFunc("PUT /api/hosts/{id}/agent/collect-config", wrap(s.handleHostAgentCollectConfigPut))
	// 系统分区 / 管理网口标签：只存平台侧分类，不下发指令
	mux.HandleFunc("PUT /api/hosts/{id}/agent/collect-roles", wrap(s.handleHostAgentCollectRoles))
	// Agent 默认配置：平台页保存后一键下发到所有 Agent
	mux.HandleFunc("POST /api/agent/defaults/apply", wrap(s.handleAgentDefaultsApply))
	mux.HandleFunc("POST /api/agent/batch", wrap(s.handleAgentBatch))
	mux.HandleFunc("POST /api/agent/remote-install", wrap(s.handleAgentRemoteInstall))

	mux.HandleFunc("GET /api/logs", wrap(s.handleLogs))
	mux.HandleFunc("GET /api/logs/stats", wrap(s.handleLogStats))
	mux.HandleFunc("GET /api/logs/categories", wrap(s.handleLogCategories))
	mux.HandleFunc("GET /api/logs/events", wrap(s.handleLogEventOptions))
	mux.HandleFunc("PUT /api/logs/{id}/fields", wrap(s.handleLogUpdateFields))
	// 日志详情「编辑属性」：按 IP 覆盖日志类型/事件归类/日志等级/用途标签
	mux.HandleFunc("POST /api/logs/attr-override", wrap(s.handleLogAttrOverride))
	mux.HandleFunc("POST /api/logs/import", wrap(s.handleLogImport))
	// 事件等级覆盖：按资产 IP + 事件/规则自定义日志等级，查询时生效
	mux.HandleFunc("GET /api/log-level-overrides", wrap(s.handleLevelOverrides))
	mux.HandleFunc("POST /api/log-level-overrides", wrap(s.handleLevelOverrideUpsert))
	mux.HandleFunc("PUT /api/log-level-overrides/{id}", wrap(s.handleLevelOverrideUpdate))
	mux.HandleFunc("DELETE /api/log-level-overrides/{id}", wrap(s.handleLevelOverrideDelete))
	// 资产规则库调整：等级调整 + 字段映射调整的统一列表/增删改
	mux.HandleFunc("GET /api/asset-rule-adjusts", wrap(s.handleAssetRuleAdjusts))
	mux.HandleFunc("POST /api/asset-rule-adjusts", wrap(s.handleAssetRuleAdjustSave))
	mux.HandleFunc("PUT /api/asset-rule-adjusts/{id}", wrap(s.handleAssetRuleAdjustUpdate))
	mux.HandleFunc("DELETE /api/asset-rule-adjusts/{kind}/{id}", wrap(s.handleAssetRuleAdjustDelete))
	mux.HandleFunc("GET /api/syslog/status", wrap(s.handleSyslogStatus))

	// 规则库（内置 40+ 厂商模板，可热更新）
	mux.HandleFunc("GET /api/parsers", wrap(s.handleParseRules))
	mux.HandleFunc("GET /api/parsers/export", wrap(s.handleParseRuleBundleExport))
	mux.HandleFunc("GET /api/parsers/template", wrap(s.handleParseRuleBundleTemplate))
	mux.HandleFunc("POST /api/parsers/import", wrap(s.handleParseRuleBundleImport))
	mux.HandleFunc("POST /api/parsers", wrap(s.handleParseRuleCreate))
	mux.HandleFunc("PUT /api/parsers/{id}", wrap(s.handleParseRuleUpdate))
	mux.HandleFunc("DELETE /api/parsers/{id}", wrap(s.handleParseRuleDelete))
	mux.HandleFunc("POST /api/parsers/{id}/toggle", wrap(s.handleParseRuleToggle))
	mux.HandleFunc("POST /api/parsers/test", wrap(s.handleParseRuleTest))
	mux.HandleFunc("POST /api/parsers/ai-generate", wrap(s.handleParserAIGenerate))
	mux.HandleFunc("GET /api/parser-fields", wrap(s.handleFieldDict))
	mux.HandleFunc("POST /api/parser-fields", wrap(s.handleFieldDictSave))
	mux.HandleFunc("POST /api/parser-fields/import", wrap(s.handleFieldDictImport))
	mux.HandleFunc("DELETE /api/parser-fields/{key}", wrap(s.handleFieldDictDelete))

	// 资产标识库：系统类型 / 厂商与型号 / 系统 / 数据库（规则与资产页共用）
	mux.HandleFunc("GET /api/catalog", wrap(s.handleCatalogList))
	mux.HandleFunc("POST /api/catalog", wrap(s.handleCatalogCreate))
	mux.HandleFunc("PUT /api/catalog/{id}", wrap(s.handleCatalogUpdate))
	mux.HandleFunc("DELETE /api/catalog/{id}", wrap(s.handleCatalogDelete))
	mux.HandleFunc("POST /api/catalog/{id}/logo", wrap(s.handleCatalogLogoUpload))
	mux.HandleFunc("DELETE /api/catalog/{id}/logo", wrap(s.handleCatalogLogoDelete))

	// 日志转发（syslog / kafka）
	mux.HandleFunc("GET /api/forward/targets", wrap(s.handleForwardList))
	mux.HandleFunc("POST /api/forward/targets", wrap(s.handleForwardCreate))
	mux.HandleFunc("PUT /api/forward/targets/{id}", wrap(s.handleForwardUpdate))
	mux.HandleFunc("DELETE /api/forward/targets/{id}", wrap(s.handleForwardDelete))
	mux.HandleFunc("POST /api/forward/targets/{id}/test", wrap(s.handleForwardTest))

	// 采集管理（syslog 接口 + Kafka 采集源，页面合并展示）
	mux.HandleFunc("GET /api/collect/interfaces", wrap(s.handleCollectList))
	mux.HandleFunc("POST /api/collect/interfaces", wrap(s.handleCollectCreate))
	mux.HandleFunc("PUT /api/collect/interfaces/{id}", wrap(s.handleCollectUpdate))
	mux.HandleFunc("DELETE /api/collect/interfaces/{id}", wrap(s.handleCollectDelete))
	mux.HandleFunc("POST /api/collect/interfaces/{id}/toggle", wrap(s.handleCollectToggle))
	mux.HandleFunc("POST /api/collect/interfaces/{id}/token", wrap(s.handleCollectToken))
	// 资产编辑里的采集项连通性探测（API/Kafka/远程文件）
	mux.HandleFunc("POST /api/collect/probe", wrap(s.handleCollectProbe))

	// Kafka 采集源（保留旧接口，采集管理页继续复用）
	mux.HandleFunc("GET /api/kafka/sources", wrap(s.handleKafkaList))
	mux.HandleFunc("POST /api/kafka/sources", wrap(s.handleKafkaCreate))
	mux.HandleFunc("PUT /api/kafka/sources/{id}", wrap(s.handleKafkaUpdate))
	mux.HandleFunc("DELETE /api/kafka/sources/{id}", wrap(s.handleKafkaDelete))
	mux.HandleFunc("POST /api/kafka/test", wrap(s.handleKafkaTest))

	// ---- syslog 接入管理（设备台账 / 匹配规则）----
	mux.HandleFunc("GET /api/syslog/sources", wrap(s.handleSyslogSources))
	mux.HandleFunc("POST /api/syslog/sources", wrap(s.handleSyslogSourceCreate))
	mux.HandleFunc("POST /api/syslog/sources/import", wrap(s.handleSyslogSourceImport))
	mux.HandleFunc("GET /api/syslog/sources/export", wrap(s.handleSyslogSourceExport))
	mux.HandleFunc("PUT /api/syslog/sources/{id}", wrap(s.handleSyslogSourceUpdate))
	mux.HandleFunc("DELETE /api/syslog/sources/{id}", wrap(s.handleSyslogSourceDelete))
	mux.HandleFunc("POST /api/syslog/sources/bulk", wrap(s.handleSyslogSourcesBulk))
	mux.HandleFunc("PUT /api/syslog/sources/{id}/monitor", wrap(s.handleAssetMonitorSave))
	mux.HandleFunc("POST /api/monitor/test", wrap(s.handleMonitorTest))
	mux.HandleFunc("GET /api/syslog/rules", wrap(s.handleSyslogRules))
	mux.HandleFunc("POST /api/syslog/rules", wrap(s.handleSyslogRuleCreate))
	mux.HandleFunc("POST /api/syslog/rules/import", wrap(s.handleSyslogRuleImport))
	mux.HandleFunc("PUT /api/syslog/rules/{id}", wrap(s.handleSyslogRuleUpdate))
	mux.HandleFunc("DELETE /api/syslog/rules/{id}", wrap(s.handleSyslogRuleDelete))

	mux.HandleFunc("GET /api/alerts", wrap(s.handleAlerts))
	mux.HandleFunc("POST /api/alerts/delete", wrap(s.handleAlertsDelete))
	mux.HandleFunc("GET /api/alerts/{id}", wrap(s.handleAlertDetail))
	mux.HandleFunc("DELETE /api/alerts/{id}", wrap(s.handleAlertDelete))
	mux.HandleFunc("POST /api/alerts/{id}/ack", wrap(s.handleAlertAck))
	mux.HandleFunc("POST /api/alerts/{id}/resolve", wrap(s.handleAlertResolve))
	mux.HandleFunc("GET /api/rules", wrap(s.handleRules))
	mux.HandleFunc("POST /api/rules", wrap(s.handleRuleCreate))
	mux.HandleFunc("PUT /api/rules/{id}", wrap(s.handleRuleUpdate))
	mux.HandleFunc("DELETE /api/rules/{id}", wrap(s.handleRuleDelete))

	// 事件中心：订阅规则 + 事件流
	mux.HandleFunc("GET /api/notify/channels", wrap(s.handleNotifyChannels))
	mux.HandleFunc("POST /api/notify/channels", wrap(s.handleNotifyChannelCreate))
	mux.HandleFunc("PUT /api/notify/channels/{id}", wrap(s.handleNotifyChannelUpdate))
	mux.HandleFunc("DELETE /api/notify/channels/{id}", wrap(s.handleNotifyChannelDelete))
	mux.HandleFunc("GET /api/notify/templates", wrap(s.handleNotifyTemplates))
	mux.HandleFunc("POST /api/notify/templates", wrap(s.handleNotifyTemplateSave))
	mux.HandleFunc("GET /api/notify/policies", wrap(s.handleNotifyPolicies))
	mux.HandleFunc("POST /api/notify/policies", wrap(s.handleNotifyPolicyCreate))
	mux.HandleFunc("PUT /api/notify/policies/{id}", wrap(s.handleNotifyPolicyUpdate))
	mux.HandleFunc("DELETE /api/notify/policies/{id}", wrap(s.handleNotifyPolicyDelete))
	mux.HandleFunc("GET /api/notify/deliveries", wrap(s.handleNotifyDeliveries))

	mux.HandleFunc("GET /api/events", wrap(s.handleEvents))
	mux.HandleFunc("GET /api/events/{id}", wrap(s.handleEventDetail))
	mux.HandleFunc("POST /api/events/delete", wrap(s.handleEventsDelete))
	mux.HandleFunc("POST /api/events/read-all", wrap(s.handleEventsReadAll))
	mux.HandleFunc("POST /api/events/{id}/read", wrap(s.handleEventRead))
	mux.HandleFunc("POST /api/events/{id}/ack", wrap(s.handleEventAck))
	mux.HandleFunc("DELETE /api/events/{id}", wrap(s.handleEventDelete))
	mux.HandleFunc("GET /api/event/subscriptions", wrap(s.handleEventSubs))
	mux.HandleFunc("POST /api/event/subscriptions", wrap(s.handleEventSubCreate))
	mux.HandleFunc("PUT /api/event/subscriptions/{id}", wrap(s.handleEventSubUpdate))
	mux.HandleFunc("DELETE /api/event/subscriptions/{id}", wrap(s.handleEventSubDelete))

	mux.HandleFunc("POST /api/scans", wrap(s.handleScanCreate))
	mux.HandleFunc("GET /api/scans", wrap(s.handleScanList))
	mux.HandleFunc("GET /api/assets", wrap(s.handleAssets))
	// 历史日志：拉取 → 解析暂存（不入库）→ 确认后入库
	mux.HandleFunc("POST /api/assets/history/fetch", wrap(s.handleAssetHistoryFetch))
	mux.HandleFunc("GET /api/assets/history", wrap(s.handleAssetHistoryGet))
	mux.HandleFunc("GET /api/assets/history/pending", wrap(s.handleAssetHistoryPending))
	mux.HandleFunc("POST /api/assets/history/commit", wrap(s.handleAssetHistoryCommit))
	mux.HandleFunc("DELETE /api/assets/history", wrap(s.handleAssetHistoryDelete))
	mux.HandleFunc("GET /api/assets/confirm-rules", wrap(s.handleAssetConfirmRules))
	mux.HandleFunc("POST /api/assets/confirm-rules", wrap(s.handleAssetConfirmRuleCreate))
	mux.HandleFunc("PUT /api/assets/confirm-rules/{id}", wrap(s.handleAssetConfirmRuleUpdate))
	mux.HandleFunc("DELETE /api/assets/confirm-rules/{id}", wrap(s.handleAssetConfirmRuleDelete))
	mux.HandleFunc("GET /api/assets/ignored", wrap(s.handleIgnoredAssets))
	mux.HandleFunc("POST /api/assets/ignored", wrap(s.handleIgnoredAssetAdd))
	mux.HandleFunc("DELETE /api/assets/ignored/{ip}", wrap(s.handleIgnoredAssetDelete))
	mux.HandleFunc("POST /api/assets/auto-confirm", wrap(s.handleAutoConfirm))

	mux.HandleFunc("GET /api/settings", wrap(s.handleSettingsGet))
	mux.HandleFunc("PUT /api/settings", wrap(s.handleSettingsPut))
	mux.HandleFunc("POST /api/settings/logo", wrap(s.handleLogoUpload))
	mux.HandleFunc("DELETE /api/settings/logo", wrap(s.handleLogoDelete))
	mux.HandleFunc("POST /api/settings/background", wrap(s.handleBackgroundUpload))
	mux.HandleFunc("DELETE /api/settings/background", wrap(s.handleBackgroundDelete))
	mux.HandleFunc("POST /api/settings/hero", wrap(s.handleHeroUpload))
	mux.HandleFunc("DELETE /api/settings/hero", wrap(s.handleHeroDelete))

	// ---- 本机资源与日志归档 ----
	mux.HandleFunc("GET /api/system", wrap(s.handleSystem))
	mux.HandleFunc("GET /api/system/health", wrap(s.handleSystemHealth))
	// 服务状态页运维操作：组件重载、一键巡检、服务重启、关机/主机重启
	mux.HandleFunc("POST /api/system/component/reload", wrap(s.handleComponentReload))
	mux.HandleFunc("POST /api/system/inspect", wrap(s.handleQuickInspect))
	mux.HandleFunc("POST /api/system/service/restart", wrap(s.handleServiceRestart))
	mux.HandleFunc("POST /api/system/host/power", wrap(s.handleHostPower))
	// 平台管理「网络设置」与服务状态「时间设置」（均仅管理员）
	mux.HandleFunc("GET /api/system/network", wrap(s.handleNetworkGet))
	mux.HandleFunc("POST /api/system/network", wrap(s.handleNetworkPost))
	mux.HandleFunc("POST /api/system/network/probe", wrap(s.handleNetworkProbe))
	mux.HandleFunc("GET /api/system/time", wrap(s.handleTimeGet))
	mux.HandleFunc("POST /api/system/time", wrap(s.handleTimePost))
	// 平台管理「系统设置 → 访问与安全」：SSH 开关/端口、HTTPS 端口、证书
	mux.HandleFunc("GET /api/system/access", wrap(s.handleAccessGet))
	mux.HandleFunc("POST /api/system/access", wrap(s.handleAccessPost))
	mux.HandleFunc("GET /api/system/storage", wrap(s.handleStorage))
	mux.HandleFunc("GET /api/storage/policies", wrap(s.handleStoragePoliciesGet))
	mux.HandleFunc("PUT /api/storage/policies", wrap(s.handleStoragePoliciesPut))
	mux.HandleFunc("POST /api/storage/policies/apply", wrap(s.handleStoragePoliciesApply))
	mux.HandleFunc("GET /api/archives", wrap(s.handleArchives))
	mux.HandleFunc("GET /api/archives/days", wrap(s.handleArchiveDays))
	mux.HandleFunc("POST /api/archives/run", wrap(s.handleArchiveRun))
	mux.HandleFunc("DELETE /api/archives/{id}", wrap(s.handleArchiveDelete))
	mux.HandleFunc("GET /api/archives/{id}/download", wrap(s.handleArchiveDownload))
	mux.HandleFunc("POST /api/archives/{id}/restore", wrap(s.handleArchiveRestore))

	// ---- 数据管理：清空运行数据 / 恢复出厂设置（仅超级管理员）----
	mux.HandleFunc("POST /api/data/clear", wrap(s.handleDataClear))
	mux.HandleFunc("POST /api/data/factory-reset", wrap(s.handleFactoryReset))

	// ---- 远程备份（商业版；NFS / FTP / FTPS / SFTP）----
	mux.HandleFunc("GET /api/backup/config", wrap(s.handleBackupConfigGet))
	mux.HandleFunc("PUT /api/backup/config", wrap(s.handleBackupConfigPut))
	mux.HandleFunc("POST /api/backup/test", wrap(s.handleBackupTest))
	mux.HandleFunc("GET /api/backup/files", wrap(s.handleBackupFiles))
	mux.HandleFunc("POST /api/backup/upload", wrap(s.handleBackupUpload))
	mux.HandleFunc("POST /api/backup/download", wrap(s.handleBackupDownload))
	mux.HandleFunc("DELETE /api/backup/files/{name}", wrap(s.handleBackupDelete))

	// ---- 平台配置备份（导出/导入全部功能配置，不含网卡；支持自动定时备份与本地快照）----
	mux.HandleFunc("GET /api/config-backup/summary", wrap(s.handleConfigBackupSummary))
	mux.HandleFunc("GET /api/config-backup/export", wrap(s.handleConfigBackupExport))
	mux.HandleFunc("POST /api/config-backup/import", wrap(s.handleConfigBackupImport))
	mux.HandleFunc("GET /api/config-backup/auto", wrap(s.handleConfigAutoGet))
	mux.HandleFunc("PUT /api/config-backup/auto", wrap(s.handleConfigAutoPut))
	mux.HandleFunc("GET /api/config-backup/snapshots", wrap(s.handleConfigBackupSnapshots))
	mux.HandleFunc("POST /api/config-backup/snapshots", wrap(s.handleConfigBackupSnapshotCreate))
	mux.HandleFunc("GET /api/config-backup/snapshots/{name}/download", wrap(s.handleConfigBackupSnapshotDownload))
	mux.HandleFunc("POST /api/config-backup/snapshots/{name}/restore", wrap(s.handleConfigBackupSnapshotRestore))
	mux.HandleFunc("DELETE /api/config-backup/snapshots/{name}", wrap(s.handleConfigBackupSnapshotDelete))

	mux.HandleFunc("GET /api/license", wrap(s.handleLicenseGet))
	mux.HandleFunc("POST /api/license", wrap(s.handleLicenseApply))
	mux.HandleFunc("DELETE /api/license", wrap(s.handleLicenseClear))
	mux.HandleFunc("GET /api/license/request", wrap(s.handleLicenseRequest))

	// 版本更新：上传安装包 → 应用 → 回滚，仅管理员可写。
	mux.HandleFunc("GET /api/upgrade", wrap(s.handleUpgradeList))
	mux.HandleFunc("POST /api/upgrade/upload", wrap(s.handleUpgradeUpload))
	mux.HandleFunc("POST /api/upgrade/apply/{id}", wrap(s.handleUpgradeApply))
	mux.HandleFunc("POST /api/upgrade/rollback", wrap(s.handleUpgradeRollback))
	mux.HandleFunc("DELETE /api/upgrade/packages/{id}", wrap(s.handleUpgradeDelete))
	mux.HandleFunc("GET /api/users", wrap(s.handleUsers))
	mux.HandleFunc("POST /api/users", wrap(s.handleUserCreate))
	mux.HandleFunc("PUT /api/users/{id}", wrap(s.handleUserUpdate))
	mux.HandleFunc("DELETE /api/users/{id}", wrap(s.handleUserDelete))
	mux.HandleFunc("POST /api/users/{id}/unlock", wrap(s.handleUserUnlock))
	mux.HandleFunc("GET /api/roles", wrap(s.handleRoles))
	mux.HandleFunc("POST /api/roles", wrap(s.handleRoleCreate))
	mux.HandleFunc("PUT /api/roles/{id}", wrap(s.handleRoleUpdate))
	mux.HandleFunc("DELETE /api/roles/{id}", wrap(s.handleRoleDelete))

	// ---- 公开（登录页也要显示 logo）----
	mux.HandleFunc("GET /api/ping", s.handlePing)
	mux.HandleFunc("GET /api/brand/logo", s.handleLogoGet)
	mux.HandleFunc("GET /api/brand/bg", s.handleBackgroundGet)
	mux.HandleFunc("GET /api/brand/hero", s.handleHeroGet)
	// 资产标识库图标：<img> 带不了 token，文件名带时间戳不可枚举
	mux.HandleFunc("GET /api/catalog/logo/{file}", s.handleCatalogLogoGet)

	// ---- Agent 分发（公开，仅 Linux）----
	mux.HandleFunc("GET /install-agent.sh", s.handleInstallScript)
	mux.HandleFunc("GET /download/{file}", s.handleDownload)

	// ---- 前端静态资源 ----
	mux.Handle("/", s.static())
	return withPathPrefix(s.PathPrefix, s.recoverer(s.withCORS(mux)))
}

type prefixCtxKey struct{}

// prefixedReq 标记本次请求是从统一网关子路径进来的（需要按前缀渲染前端资源）。
func prefixedReq(r *http.Request) bool {
	v, _ := r.Context().Value(prefixCtxKey{}).(bool)
	return v
}

// withPathPrefix 剥离统一网关前缀。直连端口（无前缀）的请求原样放行，
// 这样同一实例直接访问 20443 仍按根路径工作，桌面图标走网关时自动适配子路径。
func withPathPrefix(prefix string, next http.Handler) http.Handler {
	p := strings.TrimRight(strings.TrimSpace(prefix), "/")
	if p != "" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if p == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == p || strings.HasPrefix(path, p+"/") {
			np := strings.TrimPrefix(path, p)
			if np == "" {
				np = "/"
			}
			r.URL.Path = np
			if r.URL.RawPath != "" {
				if strings.HasPrefix(r.URL.RawPath, p) {
					r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, p)
				} else {
					r.URL.RawPath = ""
				}
			}
			r = r.WithContext(context.WithValue(r.Context(), prefixCtxKey{}, true))
		}
		next.ServeHTTP(w, r)
	})
}

// rewriteCSS 把样式里的绝对资源地址补上子路径前缀（如字体文件）。
func (s *Server) rewriteCSS(raw []byte) []byte {
	p := strings.TrimRight(strings.TrimSpace(s.PathPrefix), "/")
	if p == "" {
		return raw
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	out := strings.ReplaceAll(string(raw), "url(/assets/", "url("+p+"/assets/")
	out = strings.ReplaceAll(out, "url(\"/assets/", "url(\""+p+"/assets/")
	out = strings.ReplaceAll(out, "url('/assets/", "url('"+p+"/assets/")
	return []byte(out)
}

// rewriteIndex 在子路径部署时为入口 HTML 注入前缀：静态资源加上前缀，
// 并写入 window.__TM_BASE__ 供前端 API / 路由使用。
func (s *Server) rewriteIndex(raw []byte) []byte {
	p := strings.TrimRight(strings.TrimSpace(s.PathPrefix), "/")
	if p == "" {
		return raw
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	html := strings.ReplaceAll(string(raw), `"/assets/`, `"`+p+`/assets/`)
	q, _ := json.Marshal(p)
	inject := `<script>window.__TM_BASE__=` + string(q) + `;</script>`
	if i := strings.Index(html, "<head>"); i >= 0 {
		html = html[:i+len("<head>")] + inject + html[i+len("<head>"):]
	} else {
		html = inject + html
	}
	return []byte(html)
}

// currentAssets 从打包的 index.html 中解析当前构建引用的 JS 与 CSS 路径。
var assetRefRE = regexp.MustCompile(`(?:src|href)="(/assets/[^"]+\.(?:js|css))"`)

func currentAssets(fsys fs.FS) (js, css string) {
	b, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return "", ""
	}
	for _, m := range assetRefRE.FindAllStringSubmatch(string(b), -1) {
		ref := strings.TrimPrefix(m[1], "/")
		if strings.HasSuffix(ref, ".js") && js == "" {
			js = ref
		} else if strings.HasSuffix(ref, ".css") && css == "" {
			css = ref
		}
	}
	return js, css
}

// isWebAssetFile 判断一个缺失的路径是否「本该是静态文件」。
// 前端路由可能以 /assets/ 开头（资产管理），不能一律按静态资源处理。
func isWebAssetFile(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".js", ".css", ".map", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico",
		".webp", ".woff", ".woff2", ".ttf", ".eot":
		return true
	}
	return false
}

func (s *Server) static() http.Handler {
	if s.WebFS == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "前端资源未打包", http.StatusNotFound)
		})
	}
	fileServer := http.FileServer(http.FS(s.WebFS))
	// 当前构建引用的 JS/CSS（从 index.html 解析），用于兜底旧缓存页面引用的历史 hash 文件。
	curJS, curCSS := currentAssets(s.WebFS)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		st, err := fs.Stat(s.WebFS, p)
		switch {
		case err != nil:
			// 带 hash 的静态资源缺失：浏览器缓存的旧入口页仍在请求历史 JS/CSS。
			// 回落到当前构建的同类型资源，让旧缓存页也能正常渲染，避免白屏/404；
			// 绝不能回退 index.html（HTML 当 JS 解析会直接白屏）。
			// 注意：前端路由 /assets/manage、/assets/agent 与构建目录 /assets/ 撞名，
			// 只有「看起来像真实静态文件」的路径才走资源兜底；无扩展名的路径一律当 SPA 路由。
			if strings.HasPrefix(p, "assets/") && isWebAssetFile(p) {
				cur := ""
				if strings.HasSuffix(p, ".js") {
					cur = curJS
				} else if strings.HasSuffix(p, ".css") {
					cur = curCSS
				}
				if cur != "" {
					r.URL.Path = "/" + cur
					w.Header().Set("Cache-Control", "no-store")
					fileServer.ServeHTTP(w, r)
					return
				}
				http.NotFound(w, r)
				return
			}
			// 其他路径交给前端路由
			r.URL.Path = "/"
		case st.IsDir():
			// 目录本身不是页面。构建产物目录恰好叫 assets，与前端路由 /assets 撞名，
			// 交给 FileServer 会先 301 补斜杠、再因目录里没有 index.html 而 404。
			// 只有真正带 index.html 的目录才放行，其余一律当 SPA 路由处理。
			if _, e := fs.Stat(s.WebFS, path.Join(p, "index.html")); e != nil {
				r.URL.Path = "/"
			}
		}
		// 入口页不缓存：每次刷新都拿最新的资源引用，避免旧 HTML 指向已删除的 hash 文件。
		if p == "index.html" || r.URL.Path == "/" {
			w.Header().Set("Cache-Control", "no-store")
			b, e := fs.ReadFile(s.WebFS, "index.html")
			if e != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if prefixedReq(r) {
				b = s.rewriteIndex(b)
			}
			_, _ = w.Write(b)
			return
		}
		// 子路径部署时 CSS 里的字体等 url(/assets/...) 也要补前缀。
		if strings.HasSuffix(strings.ToLower(p), ".css") && prefixedReq(r) {
			if b, e := fs.ReadFile(s.WebFS, p); e == nil {
				w.Header().Set("Content-Type", "text/css; charset=utf-8")
				_, _ = w.Write(s.rewriteCSS(b))
				return
			}
		}
		fileServer.ServeHTTP(w, r)
	})
}

// ---------- 中间件 ----------

func (s *Server) userAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			fail(w, http.StatusUnauthorized, "未登录")
			return
		}
		c, err := s.Auth.Parse(strings.TrimPrefix(h, "Bearer "))
		if err != nil || c.Purpose != "" {
			fail(w, http.StatusUnauthorized, "登录状态已失效，请重新登录")
			return
		}
		// 用户被禁用后，已签发的令牌立即失效。
		// 角色也以数据库为准：管理员刚把某人从 operator 改成 viewer 时，
		// 不能让对方继续拿旧 JWT 里的角色操作到令牌过期。
		dbUser, _, e := s.Store.UserByID(r.Context(), c.UserID)
		if e != nil || dbUser == nil || dbUser.Disabled {
			fail(w, http.StatusUnauthorized, "账号已被禁用")
			return
		}
		if dbUser.Role != "" {
			c.Role = dbUser.Role
		}
		if dbUser.Username != "" {
			c.Username = dbUser.Username
		}
		// RBAC：按请求路径与方法映射到权限点；admin 的 '*' 直通。
		if want := routePermission(r.Method, r.URL.Path); want != "" {
			role, err := s.Store.RoleByCode(r.Context(), c.Role)
			perms := []string{}
			if err == nil && role != nil {
				perms = role.Permissions
			}
			if c.Role == "admin" {
				perms = []string{"*"}
			}
			if !hasPermission(perms, want) {
				fail(w, http.StatusForbidden, "权限不足")
				return
			}
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxUser, c)))
	}
}

func (s *Server) agentAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("X-Agent-Token")
		if tok == "" {
			fail(w, http.StatusUnauthorized, "缺少 Agent Token")
			return
		}
		host, err := s.Store.HostByToken(r.Context(), tok)
		if err != nil {
			fail(w, http.StatusUnauthorized, "Agent Token 无效")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxHost, host)))
	}
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization,Content-Type,X-Agent-Token,X-Enroll-Token")
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[api] panic %s %s: %v", r.Method, r.URL.Path, rec)
				fail(w, http.StatusInternalServerError, "服务内部错误")
			}
		}()
		start := time.Now()
		next.ServeHTTP(w, r)
		if d := time.Since(start); d > 2*time.Second && strings.HasPrefix(r.URL.Path, "/api") {
			log.Printf("[api] 慢请求 %s %s 耗时 %s", r.Method, r.URL.Path, d)
		}
	})
}

// ---------- 上下文与响应辅助 ----------

func currentUser(r *http.Request) *auth.Claims {
	c, _ := r.Context().Value(ctxUser).(*auth.Claims)
	return c
}

func currentHost(r *http.Request) *store.Host {
	h, _ := r.Context().Value(ctxHost).(*store.Host)
	return h
}

func requireRole(w http.ResponseWriter, r *http.Request, roles ...string) bool {
	u := currentUser(r)
	if u == nil {
		fail(w, http.StatusUnauthorized, "未登录")
		return false
	}
	if u.Role == "admin" {
		return true
	}
	for _, role := range roles {
		if u.Role == role {
			return true
		}
	}
	fail(w, http.StatusForbidden, "权限不足，需要角色："+strings.Join(roles, "/"))
	return false
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]interface{}{"error": msg})
}

func ok(w http.ResponseWriter, v interface{}) { writeJSON(w, http.StatusOK, v) }

func readJSON(r *http.Request, v interface{}) error {
	defer r.Body.Close()
	var body io.Reader = http.MaxBytesReader(nil, r.Body, 64<<20)
	// Agent 会用 gzip 压缩上报体积
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(body)
		if err != nil {
			return err
		}
		defer gz.Close()
		body = gz
	}
	dec := json.NewDecoder(body)
	return dec.Decode(v)
}

func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// queryBool 解析 1/true/yes/on 为真，其余为假。用于勾选项参数（如 exclude_metric）。
func queryBool(r *http.Request, key string) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// timeWindow 解析 from/to（支持 unix 秒、RFC3339、相对时间 1h/24h/7d）。
func timeWindow(r *http.Request, defDur time.Duration) (time.Time, time.Time) {
	now := time.Now()
	to := now
	if v := r.URL.Query().Get("to"); v != "" {
		if t, err := parseTime(v); err == nil {
			to = t
		}
	}
	from := to.Add(-defDur)
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := parseTime(v); err == nil {
			from = t
		}
	}
	return from, to
}

func parseTime(v string) (time.Time, error) {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n > 1e12 {
			return time.UnixMilli(n), nil
		}
		return time.Unix(n, 0), nil
	}
	if d, err := time.ParseDuration(v); err == nil {
		return time.Now().Add(-d), nil
	}
	for _, l := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(l, v, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("时间格式不正确")
}

func pickStep(from, to time.Time) time.Duration {
	d := to.Sub(from)
	switch {
	case d <= 30*time.Minute:
		return 30 * time.Second
	case d <= 2*time.Hour:
		return time.Minute
	case d <= 12*time.Hour:
		return 5 * time.Minute
	case d <= 48*time.Hour:
		return 15 * time.Minute
	case d <= 8*24*time.Hour:
		return time.Hour
	default:
		return 6 * time.Hour
	}
}

// overviewStep 首页看板的时间分桶粒度：24 小时按小时、7 天按 6 小时、30 天按天，
// 桶数都落在 24-30 个，图表密度稳定；自定义区间按跨度就近取。
func overviewStep(d time.Duration) time.Duration {
	switch {
	case d <= 30*time.Hour:
		return time.Hour
	case d <= 8*24*time.Hour:
		return 6 * time.Hour
	default:
		return 24 * time.Hour
	}
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Real-IP"); v != "" {
		return v
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// agentIP 从请求中推断 Agent 的来源 IP。
func agentIP(r *http.Request) string {
	if v := r.Header.Get("X-Real-IP"); v != "" {
		return v
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

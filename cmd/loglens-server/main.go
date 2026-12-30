package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/loglens/loglens/internal/alert"
	"github.com/loglens/loglens/internal/api"
	"github.com/loglens/loglens/internal/archive"
	"github.com/loglens/loglens/internal/auth"
	"github.com/loglens/loglens/internal/chstore"
	"github.com/loglens/loglens/internal/collect"
	"github.com/loglens/loglens/internal/event"
	"github.com/loglens/loglens/internal/forward"
	"github.com/loglens/loglens/internal/hoststat"
	"github.com/loglens/loglens/internal/license"
	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/metriclog"
	"github.com/loglens/loglens/internal/notify"
	"github.com/loglens/loglens/internal/scan"
	"github.com/loglens/loglens/internal/store"
	"github.com/loglens/loglens/internal/syslogd"
	"github.com/loglens/loglens/web"
)

var version = "1.9.28"

// 默认授权公钥（生产环境请替换为你自己 licensegen 生成的公钥）。
var defaultLicensePubKey = ""

func main() {
	// 命令行（tmlens status / restart / logs / hosts / agent …）优先拦截；
	// 不带子命令时继续按原来的方式前台启动，systemd 的 ExecStart 无需改动。
	if handledCLI(os.Args[1:]) {
		return
	}

	var (
		listen      = flag.String("listen", env("LOGLENS_LISTEN", "0.0.0.0:8080"), "监听地址")
		dsn         = flag.String("db", env("LOGLENS_DB_DSN", ""), "PostgreSQL 连接串")
		dataDir     = flag.String("data", env("LOGLENS_DATA_DIR", "/data/loglens"), "数据目录")
		pubFile     = flag.String("license-pubkey-file", env("LOGLENS_LICENSE_PUBKEY_FILE", "/etc/loglens/license.pub"), "授权公钥文件")
		licFile     = flag.String("license-file", env("LOGLENS_LICENSE_FILE", "/etc/loglens/license.json"), "授权文件路径")
		sysUDP      = flag.String("syslog-udp", env("SYSLOG_UDP", "0.0.0.0:514"), "syslog UDP 监听地址（off 关闭）")
		sysTCP      = flag.String("syslog-tcp", env("SYSLOG_TCP", "0.0.0.0:514"), "syslog TCP 监听地址（off 关闭）")
		metricLogIv = flag.Int("metric-log-interval", envInt("LOGLENS_METRIC_LOG_INTERVAL", 60),
			"Agent 性能采样汇总成日志的窗口秒数（0 关闭）")
		logBackend = flag.String("log-backend", env("LOGLENS_LOG_BACKEND", "postgres"), "日志明细存储后端：postgres（默认）/ clickhouse")
		chURL      = flag.String("clickhouse-url", env("LOGLENS_CLICKHOUSE_URL", "http://127.0.0.1:8123"), "ClickHouse HTTP 地址")
		chDB       = flag.String("clickhouse-db", env("LOGLENS_CLICKHOUSE_DB", "loglens"), "ClickHouse 数据库名")
		tlsListen  = flag.String("tls-listen", env("LOGLENS_TLS_LISTEN", ""), "HTTPS 监听地址（留空不启用，例如 0.0.0.0:8443）")
		tlsCert    = flag.String("tls-cert", env("LOGLENS_TLS_CERT", ""), "HTTPS 证书路径（默认 数据目录/tls/server.crt）")
		tlsKey     = flag.String("tls-key", env("LOGLENS_TLS_KEY", ""), "HTTPS 私钥路径（默认 数据目录/tls/server.key）")
		unixSock   = flag.String("unix-socket", env("LOGLENS_UNIX_SOCKET", ""), "额外监听 Unix Socket 路径（飞牛统一网关转发用，留空不启用）")
		pathPrefix = flag.String("path-prefix", env("LOGLENS_PATH_PREFIX", ""), "HTTP 子路径前缀（飞牛统一网关 /app/xxx，留空为根路径）")
		showVer    = flag.Bool("version", false, "显示版本号")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("loglens-server " + version)
		return
	}
	log.SetFlags(log.LstdFlags)
	log.Printf("TmLens 服务端 v%s 启动中…", version)

	// 授权文件必须写在服务账号有权限的目录：/etc/loglens 默认属 root，
	// 普通用户导入时写入会失败（表现为「导入成功、重启又变社区版」），所以探测一次。
	if *licFile != "" && !dirWritable(filepath.Dir(*licFile)) {
		alt := filepath.Join(*dataDir, "license.json")
		log.Printf("[warn] 许可目录 %s 不可写，改用 %s", filepath.Dir(*licFile), alt)
		*licFile = alt
	}

	if *dsn == "" {
		*dsn = "postgres://loglens:loglens@127.0.0.1:5432/loglens?sslmode=disable"
	}

	// 容器 / 飞牛版直接由服务端提供 HTTPS（宿主机裸机部署则由 Nginx 终止 TLS）。
	// 证书优先用挂载的自定义证书，没有就生成自签证书持久化在数据目录，重启不换证书。
	tlsAddr := strings.TrimSpace(*tlsListen)
	tlsCertPath := strings.TrimSpace(*tlsCert)
	tlsKeyPath := strings.TrimSpace(*tlsKey)
	if tlsCertPath == "" {
		tlsCertPath = filepath.Join(*dataDir, "tls", "server.crt")
	}
	if tlsKeyPath == "" {
		tlsKeyPath = filepath.Join(*dataDir, "tls", "server.key")
	}
	if tlsAddr != "" {
		if err := ensureTLSCert(tlsCertPath, tlsKeyPath); err != nil {
			log.Fatalf("HTTPS 证书准备失败: %v", err)
		}
	}

	ctx := context.Background()
	st, err := store.Open(ctx, *dsn)
	if err != nil {
		log.Fatalf("数据库初始化失败: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		log.Fatalf("建表失败: %v", err)
	}
	if err := st.EnsurePartitions(ctx); err != nil {
		log.Printf("[warn] 创建日志分区失败: %v", err)
	}

	// JWT 密钥：首次启动生成并持久化到 settings
	jwtSecret := ""
	if raw, err := st.GetSetting(ctx, "jwt_secret"); err == nil {
		var v struct {
			V string `json:"v"`
		}
		_ = jsonUnmarshal(raw, &v)
		jwtSecret = v.V
	}
	if jwtSecret == "" {
		jwtSecret = store.NewToken(32)
		_ = st.SetSetting(ctx, "jwt_secret", map[string]interface{}{"v": jwtSecret})
	}

	// 授权：公钥优先级 环境变量 > 文件 > 内置
	pubKeys := []string{}
	if v := env("LOGLENS_LICENSE_PUBKEY", ""); v != "" {
		pubKeys = append(pubKeys, v)
	}
	if b, err := os.ReadFile(*pubFile); err == nil {
		pubKeys = append(pubKeys, strings.TrimSpace(string(b)))
	}
	if defaultLicensePubKey != "" {
		pubKeys = append(pubKeys, defaultLicensePubKey)
	}
	lic := license.New(pubKeys, *licFile)
	log.Printf("授权状态: %s（%s，上限 %d 台）", lic.Current().Edition, lic.Reason, lic.Current().MaxHosts)

	// 归档目录先建好；管理器在日志后端确定后再创建（需要注入 CH 实例）。
	arcDir := filepath.Join(*dataDir, "archive")
	if err := os.MkdirAll(arcDir, 0o755); err != nil {
		log.Printf("[warn] 归档目录 %s 不可写（归档功能将不可用）: %v", arcDir, err)
	}

	rules, err := st.ListRules(ctx)
	if err != nil {
		log.Fatalf("读取告警规则失败: %v", err)
	}
	webhookURL := ""
	if raw, err := st.GetSetting(ctx, "webhook_url"); err == nil {
		var v struct {
			V string `json:"v"`
		}
		_ = jsonUnmarshal(raw, &v)
		webhookURL = v.V
	}
	// 通知外送策略：邮件/短信/企微/钉钉/通用 Webhook，由策略按级别与字段条件挑选渠道。
	dispatcher := notify.NewDispatcher(st)
	dispatcher.Reload(ctx)
	engine := alert.NewEngine(st, rules, notify.New(webhookURL), dispatcher)

	// 事件中心：用户订阅日志条件或行为，命中后留痕。挂在 store 旁路上，
	// 覆盖 syslog / Agent / Kafka 三条日志链路与主机/资产/任务行为。
	eventSubs, err := st.ListEventSubscriptions(ctx)
	if err != nil {
		log.Printf("[warn] 读取事件订阅失败: %v", err)
	}
	evEngine := event.NewEngine(st, eventSubs, notify.New(webhookURL), dispatcher)
	st.SetEventHook(evEngine.Handle)
	log.Printf("事件中心: %d 条订阅已装载", len(eventSubs))

	// 日志明细存储后端：默认 PostgreSQL；选择 clickhouse 时日志写入/检索/统计
	// 走列存，元数据、告警、事件、字段修正仍在 PostgreSQL。
	// 必须在 syslog / Kafka / API 采集之前确定，所有采集链路都用同一个后端写日志，
	// 否则会出现「采集统计有入库、检索页却查不到」（写 PG、读 CH）。
	var logStore store.LogStore
	var chLogs *chstore.Store // 归档模块需要直连 CH 做流式导出/恢复
	switch strings.ToLower(*logBackend) {
	case "postgres", "pg", "":
		logStore = st
		log.Printf("日志明细存储后端: PostgreSQL")
	case "clickhouse", "ch":
		chs := chstore.New(*chURL, *chDB, st)
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		if err := chs.EnsureSchema(c); err != nil {
			cancel()
			log.Fatalf("ClickHouse 初始化失败（%s）: %v", *chURL, err)
		}
		cancel()
		logStore = chs
		chLogs = chs
		log.Printf("日志明细存储后端: ClickHouse（%s/%s）", *chURL, *chDB)
	default:
		log.Fatalf("未知的日志后端 %q（可选：postgres / clickhouse）", *logBackend)
	}

	// 旧版本曾把探测/二进制乱码报文拆行入库并自动登记成以 IP 命名的虚假 syslog 主机，
	// 升级后启动时自动清理这些历史垃圾数据，避免日志页与事件中心继续被旧数据刷屏。
	if n, err := st.CleanupLegacyJunkSyslogHosts(ctx, logStore); err != nil {
		log.Printf("[warn] 清理旧版垃圾 syslog 数据失败: %v", err)
	} else if n > 0 {
		log.Printf("[cleanup] 已清理 %d 台旧版误登记的虚假 syslog 主机及其日志/事件", n)
	}

	// 归档：过期日志先导出成 zstd CSV，再清出在线库，保证「删得掉、找得回」
	arcMgr := &archive.Manager{Store: st, CH: chLogs, Dir: arcDir}
	log.Printf("日志归档目录: %s（%s）", arcDir,
		map[bool]string{true: "zstd / ClickHouse", false: "gzip / PostgreSQL"}[chLogs != nil])

	// syslog 接收：交换机/防火墙/数据库这类装不了 Agent 的设备走这条链路。
	// 监听地址改由「日志管理 → 采集管理」里的接口表驱动；启动参数只用于首次初始化的默认接口。
	var sys *syslogd.Server
	if addrOrOff(*sysUDP) != "" || addrOrOff(*sysTCP) != "" {
		sys = syslogd.New(syslogd.Config{
			MaxHosts: func() int { return lic.Current().MaxHosts },
		}, st, logStore, engine)
	}
	if sys != nil {
		defs := make([]store.DefaultCollectInterface, 0, 2)
		if h, p := parseSyslogAddr(*sysUDP); p > 0 {
			defs = append(defs, store.DefaultCollectInterface{
				Name: "默认 syslog · UDP", Protocol: "udp", ListenHost: h, Port: p,
				Note: "系统默认：RFC3164 / RFC5424 syslog，设备通常配置为 UDP 514",
			})
		}
		if h, p := parseSyslogAddr(*sysTCP); p > 0 {
			defs = append(defs, store.DefaultCollectInterface{
				Name: "默认 syslog · TCP", Protocol: "tcp", ListenHost: h, Port: p,
				Note: "系统默认：支持 RFC6587 换行与 octet-counting 的 TCP syslog",
			})
		}
		if err := st.EnsureDefaultSyslogInterfaces(ctx, defs); err != nil {
			log.Printf("[warn] 初始化默认 syslog 采集接口失败: %v", err)
		}
		if err := sys.Start(ctx); err != nil {
			log.Printf("[warn] syslog 接收启动失败（Web 与 Agent 接入不受影响）: %v", err)
			sys.Stop()
			sys = nil
		} else if ifaces, err := st.ListCollectInterfaces(ctx); err != nil {
			log.Printf("[warn] 读取采集接口失败: %v", err)
		} else {
			n := 0
			for _, it := range ifaces {
				if !it.Enabled {
					continue
				}
				if err := sys.AddListener(it.ID, it.Protocol, it.Addr()); err != nil {
					log.Printf("[warn] 采集接口 %s 启用失败: %v", it.Name, err)
					st.SetCollectInterfaceError(ctx, it.ID, err.Error())
					continue
				}
				st.SetCollectInterfaceError(ctx, it.ID, "")
				n++
			}
			log.Printf("采集管理: %d 条 syslog 接口已启用", n)
		}
	} else {
		log.Println("syslog 接收未启用")
	}

	// RBAC 内置角色：首次写入，之后不覆盖用户在界面上改过的权限。
	if err := st.SeedRoles(ctx, []*store.Role{
		{Code: "admin", Name: "超级管理员", Description: "拥有全部权限，不可删改", Permissions: []string{"*"}, Builtin: true},
		{Code: "operator", Name: "运维工程师", Description: "可查看并进行日常处置，不能管理用户与角色", Permissions: []string{
			"overview.view", "hosts.view", "hosts.operate", "logs.view", "logs.operate",
			"alerts.view", "alerts.operate", "events.view", "events.operate",
			"assets.view", "assets.operate", "ingest.view", "ingest.operate",
			"parsers.view", "parsers.operate", "settings.view",
		}, Builtin: true},
		{Code: "viewer", Name: "只读用户", Description: "仅可查看各模块，不能修改", Permissions: []string{
			"overview.view", "hosts.view", "logs.view", "alerts.view", "events.view",
			"assets.view", "ingest.view", "parsers.view", "settings.view",
		}, Builtin: true},
	}); err != nil {
		log.Printf("[warn] 内置角色初始化失败: %v", err)
	}

	// 规则库：先把内置规则 upsert 进库（只更新内容，不动用户禁用的状态），
	// 再编译进内存。这样升级版本自带的新模板会自动出现，用户改动不会被冲掉。
	seeds := make([]store.ParseRuleSeed, 0, len(logparse.BuiltinRules()))
	for _, r := range logparse.BuiltinRules() {
		seeds = append(seeds, store.ParseRuleSeed{
			Key: r.Key, Name: r.Name, Vendor: r.Vendor, Device: r.Device,
			Model: r.Model, Tags: r.Tags,
			Category: r.Category, Severity: r.Severity, Risk: -1, Event: r.Event,
			Keyword: r.Keyword, Pattern: r.Pattern, SummaryTpl: r.SummaryTpl,
			Note: r.Note, Sample: r.Sample, Priority: r.Priority,
			// 安全日志类型默认开启安全风险判断，让这类日志的详情能显示安全等级；
			// 只在首次插入生效，用户手调过的规则不会被冲掉。
			SecEnabled: r.Category == "security",
		})
	}
	if n, err := st.SeedParseRules(ctx, seeds); err != nil {
		log.Printf("[warn] 内置解析规则写入失败: %v", err)
	} else {
		log.Printf("规则库: %d 条内置规则已同步", n)
	}
	// 程序代码里实现的解析器也登记进规则库：以前它们只在代码里，
	// 日志详情只能说「不在规则库里，搜不到也改不了」。登记后能搜到、能停用、
	// 能调归类与等级；已存在条目只刷新正则说明，不动用户调过的列。
	if n, err := st.SeedInternalRules(ctx, logparse.InternalRules()); err != nil {
		log.Printf("[warn] 内置解析器登记失败: %v", err)
	} else {
		log.Printf("规则库: %d 条解析器已登记（规则库里可直接编辑）", n)
	}
	// 字段别名字典先装载：规则命中写 fields 与 JSON 归一都要用同一份快照。
	if items, err := st.ListFieldDict(ctx); err != nil {
		log.Printf("[warn] 读取字段别名字典失败: %v", err)
	} else {
		aliases := map[string]string{}
		for _, it := range items {
			if it.TargetKey != "" {
				aliases[it.Key] = it.TargetKey
			}
		}
		logparse.SetFieldAliases(aliases)
	}
	if sources, err := st.ListSyslogSources(ctx); err != nil {
		log.Printf("[warn] 读取日志源失败: %v", err)
	} else {
		logparse.SetSources(sources)
	}
	if rules, err := st.ListParseRules(ctx); err != nil {
		log.Printf("[warn] 读取解析规则失败: %v", err)
	} else {
		n, bad := logparse.Load(rules)
		log.Printf("规则库: %d 条正则规则已生效，%d 条解析器可改写", n, logparse.InternalCtlCount())
		for _, b := range bad {
			log.Printf("[warn] 解析规则编译失败，已跳过: %s", b)
		}
	}

	// 日志转发：入库后旁路分发到 syslog / Kafka
	fwdTargets, err := st.ListForwardTargets(ctx)
	if err != nil {
		log.Printf("[warn] 读取转发目标失败: %v", err)
	}
	fwd := forward.New(ctx, st, fwdTargets)
	if len(fwdTargets) > 0 {
		log.Printf("日志转发: %d 个目标已装载", len(fwdTargets))
	}
	st.SetInsertHook(func(entries []*store.LogEntry) { fwd.Push(entries) })

	// Kafka 采集：平台作为 consumer 主动拉业务日志
	kafkaSources, err := st.ListKafkaSources(ctx)
	if err != nil {
		log.Printf("[warn] 读取 Kafka 采集源失败: %v", err)
	}
	col := collect.NewKafka(ctx, st, logStore, kafkaSources)
	if len(kafkaSources) > 0 {
		log.Printf("Kafka 采集: %d 个采集源已装载", len(kafkaSources))
	}

	apiItems, err := st.ListAPIInterfaces(ctx)
	if err != nil {
		log.Printf("[warn] 读取 API 采集接口失败: %v", err)
	}
	apiCol := collect.NewAPICollector(ctx, st, logStore, engine, apiItems)
	if len(apiItems) > 0 {
		log.Printf("API 采集: %d 个拉取接口已装载", len(apiItems))
	}

	fnosMode := env("LOGLENS_FNOS", "") != "" && env("LOGLENS_FNOS", "") != "0" && env("LOGLENS_FNOS", "") != "false"
	gwPrefix := strings.TrimRight(strings.TrimSpace(*pathPrefix), "/")
	if gwPrefix != "" && !strings.HasPrefix(gwPrefix, "/") {
		gwPrefix = "/" + gwPrefix
	}
	srv := &api.Server{
		Store: st, Logs: logStore, Lic: lic, Engine: engine, Events: evEngine, Dispatcher: dispatcher,
		Fnos: fnosMode, PathPrefix: gwPrefix, Scan: scan.New(), Syslog: sys,
		Auth:  auth.New(jwtSecret, 12*time.Hour),
		WebFS: web.FS(), Version: version, DataDir: *dataDir, StartedAt: time.Now(),
		Backend: strings.ToLower(*logBackend),
		Host:    hoststat.New(*dataDir),
		Arc:     arcMgr, Fwd: fwd, Col: col, API: apiCol,
		MetricLog: metriclog.NewSink(time.Duration(*metricLogIv) * time.Second),
	}

	// 解析命中计数每分钟回写一次（解析路径不碰库，靠内存计数）
	go func() {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for range tick.C {
			if hits := logparse.TakeHits(); len(hits) > 0 {
				c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				if err := st.FlushParseRuleHits(c, hits); err != nil {
					log.Printf("[warn] 规则命中计数写库失败: %v", err)
				}
				cancel()
			}
		}
	}()

	// 后台任务
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for range tick.C {
			offlineAfter := 120
			if raw, err := st.GetSetting(ctx, "offline_after"); err == nil {
				var v struct {
					V int `json:"v"`
				}
				_ = jsonUnmarshal(raw, &v)
				if v.V >= 30 {
					offlineAfter = v.V
				}
			}
			hosts, err := st.MarkStaleOffline(ctx, time.Duration(offlineAfter)*time.Second)
			if err == nil && len(hosts) > 0 {
				engine.Offline(ctx, hosts)
			}
			// 运维信号巡检：CPU/内存/磁盘分区使用率、监控失效、网卡异常关闭、
			// 主机状态异常。摊平主机当前状态后交给事件订阅匹配，命中才写事件。
			if allHosts, err := st.ListHostsAllModes(ctx); err == nil {
				evEngine.MonitorOps(ctx, allHosts, event.OpsOptions{
					MetricStale:  5 * time.Minute,
					OfflineAfter: time.Duration(offlineAfter) * time.Second,
				})
			}
		}
	}()

	go func() {
		tick := time.NewTicker(60 * time.Second)
		defer tick.Stop()
		// 启动即检查一次：服务运行期间授权到期时，按社区版口径收敛资产与留存。
		srv.SyncExpiredLicense(ctx)
		for range tick.C {
			srv.SyncExpiredLicense(ctx)
			if rs, err := st.ListRules(ctx); err == nil {
				engine.SetRules(rs)
			}
			if raw, err := st.GetSetting(ctx, "webhook_url"); err == nil {
				var v struct {
					V string `json:"v"`
				}
				_ = jsonUnmarshal(raw, &v)
				engine.SetNotifier(notify.New(v.V))
				evEngine.SetNotifier(notify.New(v.V))
			}
			if subs, err := st.ListEventSubscriptions(ctx); err == nil {
				evEngine.SetSubscriptions(subs)
			}
			// 外送策略/渠道的改动定时重载，和规则热更新同一节奏
			dispatcher.Reload(ctx)
		}
	}()

	go func() {
		// 每小时做一次归档 + retention 清理，每天对齐创建下月分区
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			days := 30
			if raw, err := st.GetSetting(ctx, "retention_days"); err == nil {
				var v struct {
					V int `json:"v"`
				}
				_ = jsonUnmarshal(raw, &v)
				if v.V > 0 {
					days = v.V
				}
			}
			// 社区版在线留存最多 30 天，防止导入高授权后回退时仍按旧配置长期留存。
			days, _ = license.ClampRetention(lic.Current().Edition, days, 0)

			// 归档开启时：先导出再删除，且日志的删除口径不能早于归档口径，
			// 否则「保留 30 天 + 归档 60 天」会把没归档的 30 天直接删掉。
			arcOn, arcAfter := false, 60
			if raw, err := st.GetSetting(ctx, "archive_enabled"); err == nil {
				var v struct {
					V bool `json:"v"`
				}
				_ = jsonUnmarshal(raw, &v)
				arcOn = v.V
			}
			if raw, err := st.GetSetting(ctx, "archive_after_days"); err == nil {
				var v struct {
					V int `json:"v"`
				}
				_ = jsonUnmarshal(raw, &v)
				if v.V > 0 {
					arcAfter = v.V
				}
			}
			// 默认在线/离线共存：归档只生成离线副本，不删在线日志。
			keepOnline := true
			if raw, err := st.GetSetting(ctx, "archive_keep_online"); err == nil {
				var v struct {
					V bool `json:"v"`
				}
				if jsonUnmarshal(raw, &v) == nil {
					keepOnline = v.V
				}
			}
			if arcOn {
				if res, err := arcMgr.Run(ctx, time.Now().AddDate(0, 0, -arcAfter), 30, keepOnline); err != nil {
					log.Printf("[archive] 归档中断: %v", err)
				} else if len(res) > 0 {
					var rows, bytes int64
					for _, r := range res {
						rows += r.Rows
						bytes += r.GzBytes
					}
					log.Printf("[archive] 已归档 %d 天 / %d 条日志 / %.1f MB（阈值 %d 天）",
						len(res), rows, float64(bytes)/(1<<20), arcAfter)
				}
			}

			m, err := st.PruneMetrics(ctx, days)
			if err != nil {
				log.Printf("[retention] 清理指标失败: %v", err)
			}
			// 日志与归档的清理统一交给存储管理策略，按天数或磁盘百分比执行。
			// 这里只保留指标清理与归档，避免两套口径重复删数据。
			res := srv.EnforceStoragePolicies(ctx)
			if m > 0 || res.OnlineRows > 0 || res.OfflineFiles > 0 {
				log.Printf("[storage] 清理采样点 %d 行、在线日志 %d 行、归档文件 %d 个",
					m, res.OnlineRows, res.OfflineFiles)
			}
			for _, note := range res.Notes {
				log.Printf("[storage] %s", note)
			}
			if err := st.EnsurePartitions(ctx); err != nil {
				log.Printf("[warn] 分区维护失败: %v", err)
			}
			<-tick.C
		}
	}()

	// 配置自动备份调度：每 30 秒检查一次是否到达设定时间点；
	// 错过时间点在服务重启后也会补跑一次（按最近计划时间点判断）。
	go func() {
		srv.MaybeRunAutoConfigBackup(ctx)
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for range tick.C {
			c, cancel := context.WithTimeout(context.Background(), 70*time.Second)
			srv.MaybeRunAutoConfigBackup(c)
			cancel()
		}
	}()

	handler := srv.Handler()
	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("HTTP 服务监听 %s（数据目录 %s）", *listen, *dataDir)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP 服务异常退出: %v", err)
		}
	}()

	var httpsSrv *http.Server
	if tlsAddr != "" {
		httpsSrv = &http.Server{
			Addr:              tlsAddr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		go func() {
			log.Printf("HTTPS 服务监听 %s（证书 %s）", tlsAddr, tlsCertPath)
			if err := httpsSrv.ListenAndServeTLS(tlsCertPath, tlsKeyPath); err != nil && err != http.ErrServerClosed {
				log.Fatalf("HTTPS 服务异常退出: %v", err)
			}
		}()
	}

	// 飞牛统一网关：额外监听 Unix Socket（由 fnOS 网关校验登录态后转发），
	// Socket 文件放在应用 target 目录下，权限放开给网关进程连接。
	var unixSrv *http.Server
	if sock := strings.TrimSpace(*unixSock); sock != "" {
		_ = os.MkdirAll(filepath.Dir(sock), 0o755)
		_ = os.Remove(sock)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			log.Fatalf("统一网关 Socket 监听失败（%s）: %v", sock, err)
		}
		_ = os.Chmod(sock, 0o666)
		unixSrv = &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
		go func() {
			log.Printf("统一网关 Socket 监听 %s（路径前缀 %s）", sock, gwPrefix)
			if err := unixSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
				log.Printf("[warn] 统一网关 Socket 服务退出: %v", err)
			}
		}()
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("正在关闭…")
	if sys != nil {
		sys.Stop()
	}
	apiCol.Close()
	col.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	if httpsSrv != nil {
		_ = httpsSrv.Shutdown(shutdownCtx)
	}
	if unixSrv != nil {
		_ = unixSrv.Shutdown(shutdownCtx)
	}
}

// ensureTLSCert 确保 HTTPS 证书/私钥存在；缺失时生成 10 年期的自签 ECDSA 证书。
// 已存在则原样使用（不覆盖用户挂载进去的正式证书）。
func ensureTLSCert(certPath, keyPath string) error {
	if certOK, err := os.Stat(certPath); err == nil && certOK.Size() > 0 {
		if keyOK, err := os.Stat(keyPath); err == nil && keyOK.Size() > 0 {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "TmLens", Organization: []string{"TmLens"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost", "tmlens"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	if hostname, err := os.Hostname(); err == nil && hostname != "" {
		tmpl.DNSNames = append(tmpl.DNSNames, hostname)
	}
	// 把宿主机 / 容器可用网卡地址写进 SAN，用 IP 直接访问时证书主题更贴近实际地址。
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ipNet.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return err
	}
	return nil
}

func jsonUnmarshal(data []byte, v interface{}) error { return json.Unmarshal(data, v) }

// addrOrOff 把 off / none / - / 空 统一视为"关闭该协议监听"。
func addrOrOff(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "off", "none", "false", "0", "-":
		return ""
	}
	return strings.TrimSpace(v)
}

// envInt 读整数型环境变量，解析失败时回退默认值（配置写错不该让进程起不来）。
func envInt(k string, def int) int {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// dirWritable 用「建临时文件再删」判断目录能否写入，
// 比只看权限位可靠（还要考虑 ACL、只读挂载、父目录缺失）。
func dirWritable(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".wtest-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	_ = os.Remove(name)
	return true
}

// parseSyslogAddr 解析 "0.0.0.0:514" 这类启动参数为 host + port，off 返回 0 端口。
func parseSyslogAddr(v string) (string, int) {
	v = addrOrOff(v)
	if v == "" {
		return "0.0.0.0", 0
	}
	i := strings.LastIndex(v, ":")
	if i <= 0 {
		return "0.0.0.0", 0
	}
	host := strings.TrimSpace(v[:i])
	if host == "" || host == "*" {
		host = "0.0.0.0"
	}
	port, err := strconv.Atoi(strings.TrimSpace(v[i+1:]))
	if err != nil || port < 1 || port > 65535 {
		return host, 0
	}
	return host, port
}

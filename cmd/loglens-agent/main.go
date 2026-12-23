package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/loglens/loglens/internal/agent/breaker"
	"github.com/loglens/loglens/internal/agent/client"
	"github.com/loglens/loglens/internal/agent/collector"
	"github.com/loglens/loglens/internal/agent/journald"
	"github.com/loglens/loglens/internal/agent/settings"
	"github.com/loglens/loglens/internal/agent/tailer"
	"github.com/loglens/loglens/internal/agent/winevent"
)

const version = "1.0.5"

// Config 是本地 agent.json 的结构。采集项与平台下发的默认配置共用
// settings.Agent，保证字段名一致；server / token 由安装脚本写入。
type Config struct {
	Server      string `json:"server"`
	EnrollToken string `json:"enroll_token"`
	settings.Agent
	HostID     string `json:"host_id"`
	AgentToken string `json:"agent_token"`
}

func defaultConfigPath() string {
	if runtime.GOOS == "windows" {
		return `C:\ProgramData\TmLens\agent.json`
	}
	return "/etc/loglens/agent.json"
}

func defaultLogPaths() []string {
	switch runtime.GOOS {
	case "windows":
		return nil
	case "darwin":
		return []string{"/var/log/system.log", "/var/log/install.log"}
	default:
		return []string{"/var/log/syslog", "/var/log/auth.log", "/var/log/kern.log", "/var/log/nginx/access.log"}
	}
}

func main() {
	// 命令行（tmagent status / restart / logs / config …）优先拦截；
	// 不带子命令时继续按原来的方式前台启动，systemd / 计划任务无需改动。
	if handledAgentCLI(os.Args[1:]) {
		return
	}

	var (
		cfgPath = flag.String("config", defaultConfigPath(), "配置文件路径")
		server  = flag.String("server", "", "服务端地址，如 http://10.0.0.28:8080")
		token   = flag.String("enroll-token", "", "注册令牌（服务端设置页获取）")
		test    = flag.Bool("test", false, "只采集一次指标并打印，不上报")
		ver     = flag.Bool("version", false, "打印版本号")
	)
	flag.Parse()
	if *ver {
		fmt.Printf("loglens-agent %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return
	}

	cfg := loadConfig(*cfgPath)
	if *server != "" {
		cfg.Server = *server
	}
	if *token != "" {
		cfg.EnrollToken = *token
	}
	if *test {
		s := collector.New().Collect()
		b, _ := json.MarshalIndent(s, "", "  ")
		fmt.Println(string(b))
		return
	}
	if cfg.Server == "" {
		log.Fatalf("缺少 server 配置，请用 -server 指定服务端地址")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := client.New(cfg.Server)
	c.EnrollToken = cfg.EnrollToken
	c.AgentToken = cfg.AgentToken
	c.HostID = cfg.HostID

	if cfg.AgentToken == "" {
		info := collector.HostInfo()
		hostname := info["hostname"]
		if hostname == "" {
			hostname, _ = os.Hostname()
		}
		resp, err := c.Enroll(hostname, info["os_name"], info["arch"], info["kernel"], version)
		if err != nil {
			log.Fatalf("注册失败: %v\n请检查服务端地址、注册令牌，以及平台是否还有可用授权名额", err)
		}
		cfg.HostID, cfg.AgentToken = resp.HostID, resp.AgentToken
		if err := saveConfig(*cfgPath, cfg); err != nil {
			log.Printf("[warn] 保存注册信息失败（重启后需重新注册）: %v", err)
		}
		log.Printf("注册成功：host_id=%s hostname=%s", resp.HostID, resp.Hostname)
	}

	log.Printf("TmLens Agent v%s 启动 | 服务端 %s | 采集间隔 %ds", version, cfg.Server, interval(cfg))
	if cfg.Breaker.Enabled {
		log.Printf("熔断保护已开启：CPU≥%.0f%% / 内存≥%.0f%% / 网络≥%.0f%%（参考带宽 %.0f Mbps），保持 %ds",
			cfg.Breaker.CPUPct, cfg.Breaker.MemPct, cfg.Breaker.NetPct, cfg.Breaker.NetRefMbps, cfg.Breaker.HoldSec)
	}

	// 熔断状态在所有循环间共享：指标循环评估，日志循环据此丢弃，心跳循环上报
	guard := breaker.New(cfg.Breaker)

	// 日志通道：所有来源汇入，由 flush 循环批量上报
	logCh := make(chan tailer.Line, 8192)
	for _, p := range cfg.LogPaths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		t := tailer.New(p, logCh)
		go t.Run(ctx)
		log.Printf("监听日志文件: %s", p)
	}
	if cfg.Journal.Enabled {
		go journald.Stream(ctx, logCh, cfg.Journal.Units)
		log.Printf("监听 systemd journal（units=%v）", cfg.Journal.Units)
	}
	if runtime.GOOS == "windows" && len(cfg.WindowsEvents) > 0 {
		go winevent.Poll(ctx, logCh, cfg.WindowsEvents, 10*time.Second)
		log.Printf("监听 Windows 事件日志: %v", strings.Join(cfg.WindowsEvents, ", "))
	}

	go metricsLoop(ctx, c, cfg, guard)
	go heartbeatLoop(ctx, c, cfg, *cfgPath, guard)
	go flushLoop(ctx, c, logCh, guard)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("Agent 正在退出…")
}

func interval(cfg Config) int {
	if cfg.IntervalSec < 2 {
		return 10
	}
	return cfg.IntervalSec
}

// metricsLoop 采集并上报指标；熔断期间自动降频，避免在高负载主机上继续加压。
func metricsLoop(ctx context.Context, c *client.Client, cfg Config, guard *breaker.Guard) {
	col := collector.New()
	// 分区/网口白名单：空=采集全部。配置任务更新后重启生效。
	col.SetFilter(cfg.DiskMounts, cfg.Interfaces)
	col.Collect() // 预热：让第一次 CPU/网络速率有基线
	iv := time.Duration(interval(cfg)) * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(iv):
		}
		s := col.Collect()
		switch guard.Observe(s.CPUPct, s.MemPct, s.NetRxBps+s.NetTxBps) {
		case "opened":
			st := guard.State()
			log.Printf("[breaker] 触发熔断：%s 使用率 %.0f%% 达到阈值 %.0f%%，暂停日志上报，指标降频至 %ds",
				reasonLabel(st["reason"]), toFloat(st["value"]), toFloat(st["limit"]), cfg.Breaker.SlowSec)
		case "closed":
			log.Printf("[breaker] 负载回落，熔断解除，恢复日志上报")
		}
		if err := c.PushMetrics([]*collector.Sample{s}); err != nil {
			log.Printf("[metrics] 上报失败: %v", err)
		}
		iv = time.Duration(interval(cfg)) * time.Second
		if guard.Open() && cfg.Breaker.SlowSec > interval(cfg) {
			iv = time.Duration(cfg.Breaker.SlowSec) * time.Second
		}
	}
}

// reasonLabel 把熔断原因翻译成中文，日志里一眼能看懂。
func reasonLabel(v any) string {
	switch v {
	case "cpu":
		return "CPU"
	case "mem":
		return "内存"
	case "net":
		return "网络"
	}
	return "指标"
}

func toFloat(v any) float64 {
	f, _ := v.(float64)
	return f
}

func heartbeatLoop(ctx context.Context, c *client.Client, cfg Config, cfgPath string, guard *breaker.Guard) {
	iv := cfg.HeartbeatSec
	if iv < 10 {
		iv = 30
	}
	tick := time.NewTicker(time.Duration(iv) * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			tasks, err := c.Heartbeat(version, guard.State())
			if err != nil {
				log.Printf("[heartbeat] 失败: %v", err)
				continue
			}
			for _, t := range tasks {
				// 先 ack 再执行：config / restart / upgrade 会重启进程，
				// 若等执行完再 ack，重启后这条指令仍是 pending，会被反复拉取导致无限重启。
				_ = c.AckTask(t.ID, true, "")
				res, err := executeTask(c, cfgPath, t)
				if err != nil {
					log.Printf("[task] 指令 %d(%s) 执行失败: %v", t.ID, t.Type, err)
					_ = c.AckTask(t.ID, false, err.Error())
				} else {
					log.Printf("[task] 指令 %d(%s) 执行成功", t.ID, t.Type)
					// probe 会把每个路径的检查结果放在 res 里回传，其它指令没有结果
					if res != "" {
						_ = c.AckTask(t.ID, true, res)
					}
				}
			}
		}
	}
}

func flushLoop(ctx context.Context, c *client.Client, logCh <-chan tailer.Line, guard *breaker.Guard) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	buf := make([]tailer.Line, 0, 500)
	for {
		select {
		case <-ctx.Done():
			if len(buf) > 0 {
				_ = c.PushLogs(buf)
			}
			return
		case l := <-logCh:
			if guard.Open() {
				guard.AddDropped(1)
				continue
			}
			buf = append(buf, l)
			if len(buf) >= 500 {
				flush(c, &buf, guard)
			}
		case <-tick.C:
			if len(buf) > 0 {
				flush(c, &buf, guard)
			}
		}
	}
}

func flush(c *client.Client, buf *[]tailer.Line, guard *breaker.Guard) {
	batch := *buf
	*buf = (*buf)[:0]
	// 熔断在缓冲期间触发：整批丢弃并计数，等恢复后继续采集新日志
	if guard.Open() {
		guard.AddDropped(len(batch))
		return
	}
	// 分批发送，单批最多 500 条
	for start := 0; start < len(batch); start += 500 {
		end := start + 500
		if end > len(batch) {
			end = len(batch)
		}
		if err := c.PushLogs(batch[start:end]); err != nil {
			log.Printf("[logs] 上报失败（丢弃 %d 条）: %v", end-start, err)
		}
	}
}

func loadConfig(path string) Config {
	cfg := Config{Agent: settings.Defaults()}
	cfg.LogPaths = defaultLogPaths()
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			log.Fatalf("配置文件解析失败 %s: %v", path, err)
		}
	} else {
		log.Printf("未找到配置文件 %s，使用默认配置", path)
	}
	if len(cfg.LogPaths) == 0 && runtime.GOOS != "windows" {
		cfg.LogPaths = defaultLogPaths()
	}
	// 老版本 agent.json 没有 breaker 字段，缺失时用默认值补全，不会因此关闭保护
	if cfg.Breaker == (settings.Breaker{}) {
		cfg.Breaker = settings.Defaults().Breaker
	}
	cfg.Agent.Normalize()
	return cfg
}

func saveConfig(path string, cfg Config) error {
	dir := path[:strings.LastIndexAny(path, `/\`)+1]
	if dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// ---------- 远程指令执行 ----------

// executeTask 执行服务端下发的指令，返回 error 表示执行失败（会 ack 为 failed）。
// config / restart / upgrade 成功后进程会重启，正常情况不会走到 ack；这里仍先 ack 再重启，
// 由调用方决定顺序。
func executeTask(c *client.Client, cfgPath string, t client.Task) (string, error) {
	switch t.Type {
	case "config":
		return "", applyConfig(cfgPath, t.Payload)
	case "restart":
		restartSelf()
		return "", nil
	case "uninstall":
		return "", uninstallSelf(cfgPath)
	case "upgrade":
		return "", upgradeSelf(cfgPath, t.Payload)
	case "probe":
		// 平台侧的「测试」按钮：检查日志路径在这台机器上是否真的存在、可读，
		// 结果随 ack 回传，控制台直接显示，不必等下次采集才发现填错。
		return probePaths(t.Payload)
	default:
		return "", fmt.Errorf("未知指令类型: %s", t.Type)
	}
}

// probePaths 逐条检查日志路径：存在性、是文件还是目录、是否可读、大小与最后修改时间。
func probePaths(p map[string]any) (string, error) {
	type item struct {
		Path     string `json:"path"`
		Exists   bool   `json:"exists"`
		IsDir    bool   `json:"is_dir"`
		Readable bool   `json:"readable"`
		Size     int64  `json:"size"`
		Mtime    string `json:"mtime"`
		Error    string `json:"error"`
	}
	raw, _ := p["paths"].([]any)
	out := make([]item, 0, len(raw))
	for _, x := range raw {
		s, _ := x.(string)
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		it := item{Path: s}
		st, err := os.Stat(s)
		if err != nil {
			if os.IsNotExist(err) {
				it.Error = "路径不存在"
			} else {
				it.Error = err.Error()
			}
			out = append(out, it)
			continue
		}
		it.Exists = true
		it.IsDir = st.IsDir()
		it.Size = st.Size()
		it.Mtime = st.ModTime().Format(time.RFC3339)
		f, err := os.Open(s)
		if err != nil {
			it.Error = "无法读取：" + err.Error()
		} else {
			it.Readable = true
			_ = f.Close()
		}
		out = append(out, it)
	}
	b, _ := json.Marshal(map[string]any{"paths": out})
	return string(b), nil
}

// applyConfig 用指令里的字段更新本地配置并写回，然后重启进程让新配置生效。
// 支持的字段：log_paths（自定义日志路径，本次新增）、interval_sec、heartbeat_sec、
// windows_events、journal.enabled、journal.units。
func applyConfig(cfgPath string, p map[string]any) error {
	cfg := loadConfig(cfgPath)

	if v, ok := p["log_paths"].([]any); ok {
		paths := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				paths = append(paths, strings.TrimSpace(s))
			}
		}
		cfg.LogPaths = paths
	}
	if v, ok := p["interval_sec"].(float64); ok && v >= 2 {
		cfg.IntervalSec = int(v)
	}
	if v, ok := p["heartbeat_sec"].(float64); ok && v >= 10 {
		cfg.HeartbeatSec = int(v)
	}
	if v, ok := p["windows_events"].([]any); ok {
		evts := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok && s != "" {
				evts = append(evts, s)
			}
		}
		cfg.WindowsEvents = evts
	}
	if j, ok := p["journal"].(map[string]any); ok {
		if en, ok := j["enabled"].(bool); ok {
			cfg.Journal.Enabled = en
		}
		if units, ok := j["units"].([]any); ok {
			u := make([]string, 0, len(units))
			for _, x := range units {
				if s, ok := x.(string); ok && s != "" {
					u = append(u, s)
				}
			}
			cfg.Journal.Units = u
		}
	}
	// 分区/网口白名单：仅在显式下发时覆盖，空数组=恢复采集全部。
	if v, ok := p["disk_mounts"].([]any); ok {
		mounts := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				mounts = append(mounts, strings.TrimSpace(s))
			}
		}
		cfg.DiskMounts = mounts
	}
	if v, ok := p["interfaces"].([]any); ok {
		ifaces := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				ifaces = append(ifaces, strings.TrimSpace(s))
			}
		}
		cfg.Interfaces = ifaces
	}
	// 熔断参数整块覆盖：平台页面每次都会下发完整的一份，避免只改字段导致其它值被清零
	if raw, ok := p["breaker"]; ok && raw != nil {
		if b, err := json.Marshal(raw); err == nil {
			var br settings.Breaker
			if json.Unmarshal(b, &br) == nil {
				cfg.Breaker = br
			}
		}
	}
	cfg.Agent.Normalize()

	if err := saveConfig(cfgPath, cfg); err != nil {
		return fmt.Errorf("保存配置失败: %w", err)
	}
	log.Printf("[task] 配置已更新（log_paths=%v，分区白名单=%v，网口白名单=%v，熔断=%v），重启生效",
		cfg.LogPaths, cfg.DiskMounts, cfg.Interfaces, cfg.Breaker.Enabled)
	restartSelf()
	return nil
}

// restartSelf 原地重启当前进程；Windows 上 syscall.Exec 不可用，退化为退出、
// 由计划任务/systemd 自动拉起。
func restartSelf() {
	exe, err := os.Executable()
	if err != nil || runtime.GOOS == "windows" {
		log.Println("[task] 退出以便守护进程拉起")
		os.Exit(0)
	}
	args := os.Args
	env := os.Environ()
	_ = syscall.Exec(exe, args, env)
	// 到不了这里
	log.Fatal("restart failed")
}

// uninstallSelf 删除配置与自身二进制后退出。
func uninstallSelf(cfgPath string) error {
	// 删配置
	if cfgPath != "" {
		_ = os.Remove(cfgPath)
	}
	// 删自身（延迟删除：Unix 上先退出，由包装脚本清理更稳妥；这里尽力而为）
	exe, _ := os.Executable()
	log.Printf("[task] 已卸载，退出进程（残留二进制 %s）", exe)
	os.Exit(0)
	return nil
}

// upgradeSelf 从 payload.url 下载新版本，替换自身后重启。
func upgradeSelf(cfgPath string, p map[string]any) error {
	url, _ := p["url"].(string)
	if url == "" {
		return fmt.Errorf("升级指令缺少 url")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	resp, err := http.Get(url)
	if err != nil {
		return fmt.Errorf("下载新版本失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载新版本失败: HTTP %d", resp.StatusCode)
	}
	tmp := exe + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	f.Close()
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("替换二进制失败: %w", err)
	}
	log.Println("[task] 已升级到新版本，重启生效")
	restartSelf()
	return nil
}

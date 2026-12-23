package main

// Agent 命令行（tmagent）。
//
// 现场排障的常见动作（看状态、重启、翻日志、看生效配置）不需要开 Web，
// 也不该要求记住 -config 这类启动参数：装完 Agent 后 /usr/local/bin/tmagent
// 裸跑就先显示运行状态与生效配置，再列出命令菜单；systemd 里的 loglens-agent
// 仍按原方式带 -config 启动。

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/loglens/loglens/internal/agent/collector"
	"github.com/loglens/loglens/internal/cli"
)

const agentUnit = "loglens-agent"

var agentCommands = map[string]func([]string) int{
	"status":  cmdAgentStatus,
	"st":      cmdAgentStatus,
	"start":   func([]string) int { return agentService("start") },
	"stop":    func([]string) int { return agentService("stop") },
	"restart": func([]string) int { return agentService("restart") },
	"logs":    cmdAgentLogs,
	"log":     cmdAgentLogs,
	"config":  cmdAgentConfigEntry,
	"cfg":     cmdAgentConfigEntry,
	"test":    cmdAgentTest,
	"version": cmdAgentVersion,
	"ver":     cmdAgentVersion,
	"help":    func([]string) int { agentUsage(); return 0 },
}

func handledAgentCLI(args []string) bool {
	if len(args) == 0 {
		// 软链 tmagent 裸跑：状态 + 配置 + 菜单；loglens-agent 裸跑（systemd）：照常启动 Agent
		if agentAlias() {
			os.Exit(agentOverview())
		}
		return false
	}
	switch args[0] {
	case "run", "serve", "foreground":
		os.Args = append([]string{os.Args[0]}, args[1:]...)
		return false
	}
	if strings.HasPrefix(args[0], "-") {
		return false
	}
	// tmagent 2 20 这样的数字快捷方式，等价于 tmagent config 2 20
	if _, err := strconv.Atoi(args[0]); err == nil {
		os.Exit(runAgentMenuItem(args, bufio.NewReader(os.Stdin)))
	}
	fn, found := agentCommands[strings.ToLower(args[0])]
	if !found {
		fmt.Fprintf(os.Stderr, "未知命令：%s\n", args[0])
		cli.Note("运行 tmagent help 查看可用命令")
		os.Exit(2)
	}
	os.Exit(fn(args[1:]))
	return true
}

func agentAlias() bool {
	base := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	return strings.EqualFold(base, "tmagent")
}

// agentOverview 是裸跑 tmagent 的默认动作：运行状态 + 可交互的配置菜单。
func agentOverview() int {
	cmdAgentStatus(nil)
	return agentConfigMenu()
}

func agentUsage() {
	cli.Blank()
	cli.Header("TmLens Agent", "tmagent "+version)
	cli.Text("")
	cli.Text("  " + cli.Strong("用法") + "  tmagent <命令> [参数]")
	cli.Text("")
	rows := [][2]string{
		{"status", "运行状态、服务端连通性与生效配置"},
		{"restart", "重启 Agent（改配置后常用）"},
		{"start / stop", "启动 / 停止 Agent 服务"},
		{"logs [-n 100] [-f]", "查看 Agent 日志，-f 持续跟踪"},
		{"config [项] [值]", "进入配置菜单，或直接查看/修改某一项"},
		{"test", "采集一次指标并打印，不上报"},
		{"version", "显示版本号"},
		{"help", "显示本帮助"},
	}
	for _, r := range rows {
		cli.Text("    " + cli.Pad(r[0], 22) + cli.Dim(r[1]))
	}
	cli.Text("")
	cli.Note("配置文件默认 " + defaultConfigPath() + "，可用 -config 指定其它路径。")
	cli.Note("裸跑 tmagent 先显示运行状态，再进入配置菜单（输入编号执行，q 退出）。")
	cli.Note("配置也可带参数直接改：tmagent config server https://10.0.0.28:443，或 tmagent 2 <地址>。")
	cli.Note("systemd / 计划任务调 loglens-agent 并带 -config，仍按 Agent 前台启动。")
	cli.Text("")
}

// ---------- status ----------

func cmdAgentStatus(args []string) int {
	path := defaultConfigPath()
	cfg, cfgErr := readAgentConfig(path)

	cli.Blank()
	cli.Header("TmLens Agent", "v"+version)

	// 服务状态：Linux 看 systemd + 进程，Windows 看计划任务 + 进程
	pid, rssKB, upSec, running := findAgentProcess()
	state, detail := agentServiceState()
	switch {
	case running && (state == "active" || runtime.GOOS == "windows"):
		cli.Line("运行状态", cli.OK("● 运行中")+"  "+cli.Dim(detail))
	case running:
		cli.Line("运行状态", cli.OK("● 运行中")+"  "+cli.Dim("前台进程"))
	case state == "active":
		cli.Line("运行状态", cli.Warn("● 已启动")+"  "+cli.Dim(detail+"，未找到进程"))
	default:
		cli.Line("运行状态", cli.Bad("○ 未运行")+"  "+cli.Dim(detail))
	}
	if running {
		cli.Line("进程信息", fmt.Sprintf("PID %d · 内存 %s · 已运行 %s", pid, cli.Bytes(int64(rssKB)*1024), cli.Age(time.Duration(upSec)*time.Second)))
	}

	if cfgErr != nil {
		cli.Line("配置文件", path+"  "+cli.Bad("○ 读取失败"))
		cli.Note(slimErr(cfgErr))
		cli.Note("重新安装或手动指定：" + cli.Strong("tmagent -config <路径>"))
		cli.Text("")
		return 1
	}
	cli.Line("配置文件", path)

	// 服务端连通：用一个 2 秒的 /api/ping，既能看通不通，也能看服务端版本
	if cfg.Server == "" {
		cli.Line("服务端", cli.Bad("○ 未配置")+"  "+cli.Dim("agent.json 里没有 server 字段"))
	} else {
		info, err := pingServer(cfg.Server)
		if err != nil {
			cli.Line("服务端", cfg.Server+"  "+cli.Bad("○ 连不上")+"  "+cli.Dim(slimErr(err)))
		} else {
			sv, _ := info["version"].(string)
			cli.Line("服务端", cfg.Server+"  "+cli.OK("● 连通正常")+"  "+cli.Dim("服务端 v"+sv))
		}
	}

	hostname, _ := os.Hostname()
	hostID := cfg.HostID
	if hostID == "" {
		hostID = "未注册"
	}
	cli.Line("主机身份", fmt.Sprintf("%s · host_id %s", hostname, shortID(hostID)))

	// 采集项：路径逐一列出，方便确认「是不是只监听了一个不存在的文件」
	logPaths := cfg.LogPaths
	if len(logPaths) == 0 {
		cli.Line("采集日志", cli.Warn("未配置日志路径"))
	} else {
		cli.Line("采集日志", fmt.Sprintf("%d 个路径", len(logPaths)))
		for _, p := range logPaths {
			mark := cli.OK("●")
			if _, err := os.Stat(p); err != nil {
				mark = cli.Dim("○")
			}
			cli.Sub(mark + " " + cli.Dim(p))
		}
	}
	jr := "关闭"
	if cfg.Journal.Enabled {
		jr = fmt.Sprintf("开启（%d 个 unit）", len(cfg.Journal.Units))
	}
	cli.Line("Journal", jr)
	if runtime.GOOS == "windows" {
		we := "未配置"
		if len(cfg.WindowsEvents) > 0 {
			we = strings.Join(cfg.WindowsEvents, ", ")
		}
		cli.Line("Windows 事件", we)
	}
	cli.Line("上报节奏", fmt.Sprintf("指标 %ds · 心跳 %ds", interval(cfg), maxInt(cfg.HeartbeatSec, 10)))

	// 熔断：这是最容易「配置了却没生效」的项，状态里必须能直接看到阈值
	if cfg.Breaker.Enabled {
		cli.Line("熔断保护", cli.OK("开启")+fmt.Sprintf("  CPU≥%.0f%% · 内存≥%.0f%% · 网络≥%.0f%%（参考 %.0f Mbps）",
			cfg.Breaker.CPUPct, cfg.Breaker.MemPct, cfg.Breaker.NetPct, cfg.Breaker.NetRefMbps))
		cli.Sub(cli.Dim(fmt.Sprintf("最短保持 %ds，熔断期间 %ds 采一次；负载回落自动恢复，心跳继续上报",
			cfg.Breaker.HoldSec, cfg.Breaker.SlowSec)))
	} else {
		cli.Line("熔断保护", cli.Dim("关闭（指标超限也不会暂停上报）"))
	}

	cli.Text("")
	cli.Hint("tmagent restart 重启 · tmagent logs -f 跟踪日志 · tmagent config 6 查看完整配置")
	cli.Text("")
	return 0
}

// ---------- start / stop / restart ----------

func agentService(action string) int {
	if action == "restart" {
		cli.Blank()
		cli.Header("TmLens Agent", "v"+version)
	}

	if runtime.GOOS == "windows" {
		return windowsTaskAction(action)
	}

	if !hasCmd("systemctl") {
		fmt.Println("  " + cli.Warn("当前环境没有 systemd"))
		if action == "restart" {
			if pid, _, _, ok := findAgentProcess(); ok {
				if p, err := os.FindProcess(pid); err == nil && p.Signal(syscall.SIGTERM) == nil {
					fmt.Printf("  已向 PID %d 发送退出信号，请用原来的方式重新启动 Agent\n", pid)
					return 0
				}
			}
		}
		cli.Note("前台启动：" + cli.Strong("/opt/loglens/bin/loglens-agent -config "+defaultConfigPath()))
		cli.Text("")
		return 1
	}

	if action == "restart" {
		fmt.Print("  正在重启 loglens-agent … ")
	}
	out, err := exec.Command("systemctl", action, agentUnit).CombinedOutput()

	// 与 tmlens 一致：没有 root 时用进程信号触发重启，systemd 会按 Restart=always 拉起
	if err != nil && action == "restart" && needsRoot(string(out)) {
		if pid, _, _, ok := findAgentProcess(); ok {
			if p, e := os.FindProcess(pid); e == nil && p.Signal(syscall.SIGTERM) == nil {
				fmt.Println(cli.OK("完成") + "  " + cli.Dim("（无 systemd 权限，已改为进程信号 TERM → PID "+strconv.Itoa(pid)+"）"))
				time.Sleep(2 * time.Second)
				if state, _ := agentServiceState(); state == "active" {
					fmt.Println("  " + cli.OK("● Agent 已恢复运行") + pidText(agentPID()))
				} else {
					fmt.Println("  " + cli.Warn("服务未进入 active，请查看 ") + cli.Strong("tmagent logs -n 50"))
				}
				cli.Text("")
				return 0
			}
		}
	}

	if err != nil {
		fmt.Println(cli.Bad("失败"))
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			cli.Note("systemctl: " + firstLine(msg))
		}
		if needsRoot(msg) {
			cli.Note("需要 root 权限，请执行：" + cli.Strong("sudo tmagent "+action))
		}
		cli.Text("")
		return 1
	}
	switch action {
	case "restart":
		fmt.Println(cli.OK("完成"))
		time.Sleep(1500 * time.Millisecond)
		if state, _ := agentServiceState(); state == "active" {
			fmt.Println("  " + cli.OK("● Agent 已恢复运行") + pidText(agentPID()))
		} else {
			fmt.Println("  " + cli.Warn("服务未进入 active，请查看 ") + cli.Strong("tmagent logs -n 50"))
		}
	case "start":
		fmt.Println("  Agent 已启动")
	case "stop":
		fmt.Println("  Agent 已停止")
	}
	cli.Text("")
	return 0
}

// windowsTaskAction 用计划任务起停 Agent：Windows 上没有 systemd，
// 一键安装脚本注册的任务名固定为 LogLensAgent。
func windowsTaskAction(action string) int {
	const task = "LogLensAgent"
	var err error
	switch action {
	case "restart":
		fmt.Print("  正在重启计划任务 LogLensAgent … ")
		_ = exec.Command("schtasks", "/End", "/TN", task).Run()
		err = exec.Command("schtasks", "/Run", "/TN", task).Run()
	case "start":
		err = exec.Command("schtasks", "/Run", "/TN", task).Run()
	case "stop":
		err = exec.Command("schtasks", "/End", "/TN", task).Run()
	}
	if err != nil {
		fmt.Println(cli.Bad("失败"))
		cli.Note(slimErr(err))
		cli.Note("请以管理员身份打开 PowerShell，或用「任务计划程序」手动操作")
		cli.Text("")
		return 1
	}
	if action != "restart" {
		fmt.Println("  已提交")
	} else {
		fmt.Println(cli.OK("完成"))
		time.Sleep(1200 * time.Millisecond)
		if _, _, _, running := findAgentProcess(); running {
			fmt.Println("  " + cli.OK("● Agent 已恢复运行"))
		} else {
			fmt.Println("  " + cli.Warn("未检测到进程，请查看任务计划程序的历史记录"))
		}
	}
	cli.Text("")
	return 0
}

// ---------- logs ----------

func cmdAgentLogs(args []string) int {
	n := 100
	follow := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-n", "--lines":
			if i+1 < len(args) {
				i++
				if v, err := strconv.Atoi(args[i]); err == nil && v > 0 {
					n = v
				}
			}
		case "-f", "--follow":
			follow = true
		default:
			if v, err := strconv.Atoi(args[i]); err == nil && v > 0 {
				n = v
			}
		}
	}

	if runtime.GOOS == "windows" {
		fmt.Println("  " + cli.Dim("Windows 版 Agent 由计划任务启动，输出不进 journal。"))
		cli.Note("排查建议：事件查看器 → 应用程序，或直接运行 " + cli.Strong("tmagent test") + " 看采集结果")
		return 0
	}
	if !hasCmd("journalctl") {
		fmt.Println("  " + cli.Warn("未检测到 journalctl"))
		cli.Note("如果 Agent 是前台运行的，日志直接输出在启动它的终端里")
		return 1
	}
	argv := []string{"-u", agentUnit, "-n", strconv.Itoa(n), "--no-pager", "--output=short-iso"}
	if follow {
		argv = append(argv, "-f")
	}
	cmd := exec.Command("journalctl", argv...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Println(cli.Bad("读取日志失败：") + slimErr(err))
		cli.Note("需要 root 或加入 systemd-journal 组：" + cli.Strong("sudo tmagent logs"))
		return 1
	}
	return 0
}

// ---------- config ----------

func cmdAgentConfig(args []string) int {
	path := defaultConfigPath()
	if len(args) > 0 && (args[0] == "path" || args[0] == "file") {
		fmt.Println(path)
		return 0
	}
	cfg, err := readAgentConfig(path)
	cli.Blank()
	cli.Header("TmLens Agent 配置", "生效值")

	if err != nil {
		cli.Line("配置文件", path+"  "+cli.Bad("○ 读取失败"))
		cli.Note(slimErr(err))
		cli.Text("")
		return 1
	}
	cli.Line("配置文件", path)
	cli.Line("服务端", dash(cfg.Server))
	cli.Line("注册令牌", maskToken(cfg.EnrollToken))
	cli.Line("主机 ID", dash(cfg.HostID))
	cli.Line("Agent Token", maskToken(cfg.AgentToken))
	cli.Line("采集间隔", fmt.Sprintf("%d 秒", interval(cfg)))
	cli.Line("心跳间隔", fmt.Sprintf("%d 秒", maxInt(cfg.HeartbeatSec, 10)))

	if len(cfg.LogPaths) == 0 {
		cli.Line("日志路径", cli.Dim("未配置"))
	} else {
		cli.Line("日志路径", fmt.Sprintf("%d 个", len(cfg.LogPaths)))
		for _, p := range cfg.LogPaths {
			cli.Sub(cli.Dim(p))
		}
	}
	if cfg.Journal.Enabled {
		cli.Line("Journal", "开启："+strings.Join(cfg.Journal.Units, ", "))
	} else {
		cli.Line("Journal", "关闭")
	}
	if len(cfg.WindowsEvents) > 0 {
		cli.Line("Windows 事件", strings.Join(cfg.WindowsEvents, ", "))
	}
	b := cfg.Breaker
	if b.Enabled {
		cli.Line("熔断保护", "开启")
		cli.Line("熔断阈值", fmt.Sprintf("CPU %.0f%% · 内存 %.0f%% · 网络 %.0f%%（参考带宽 %.0f Mbps）",
			b.CPUPct, b.MemPct, b.NetPct, b.NetRefMbps))
		cli.Line("熔断策略", fmt.Sprintf("最短保持 %ds，熔断期间 %ds 采一次", b.HoldSec, b.SlowSec))
	} else {
		cli.Line("熔断保护", "关闭")
	}
	cli.Text("")
	cli.Note("平台下发的配置会覆盖这里的采集项；手工改完记得 " + cli.Strong("tmagent restart"))
	cli.Text("")
	return 0
}

// ---------- test ----------

func cmdAgentTest(args []string) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		cli.Text("用法：tmagent test  —— 采集一次指标并打印，不上报服务端")
		return 0
	}
	s := collector.New().Collect()
	b, _ := json.MarshalIndent(s, "", "  ")
	fmt.Println(string(b))
	return 0
}

func cmdAgentVersion(args []string) int {
	if agentAlias() {
		fmt.Printf("tmagent %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return 0
	}
	fmt.Printf("loglens-agent %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
	return 0
}

// ---------- 共用小工具 ----------

// readAgentConfig 静默读取配置：命令行展示时不希望看到「未找到配置文件」这类
// 启动期日志混进输出。
func readAgentConfig(path string) (Config, error) {
	cfg := Config{}
	cfg.IntervalSec, cfg.HeartbeatSec = 10, 30
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	// 与启动逻辑保持一致：Linux/macOS 上未配置路径时用系统默认日志列表，
	// 否则 status 会误报「未配置日志路径」，而实际 Agent 正在采集。
	if len(cfg.LogPaths) == 0 && runtime.GOOS != "windows" {
		cfg.LogPaths = defaultLogPaths()
	}
	return cfg, nil
}

// agentServiceState 返回 systemd 状态；Windows 用计划任务查询结果近似。
func agentServiceState() (string, string) {
	if runtime.GOOS == "windows" {
		out, err := exec.Command("schtasks", "/Query", "/TN", "LogLensAgent", "/FO", "LIST").Output()
		if err != nil {
			return "", "计划任务 LogLensAgent 未注册"
		}
		if strings.Contains(string(out), "Running") || strings.Contains(string(out), "正在运行") {
			return "active", "计划任务 正在运行"
		}
		return "inactive", "计划任务 已注册（未运行）"
	}
	if !hasCmd("systemctl") {
		return "", "无 systemd"
	}
	out, err := exec.Command("systemctl", "is-active", agentUnit).Output()
	state := strings.TrimSpace(string(out))
	if err != nil && state == "" {
		return "", "systemctl 查询失败"
	}
	detail := "systemd " + state
	if extra, err := exec.Command("systemctl", "show", "-p", "ActiveState,SubState", "--value", agentUnit).Output(); err == nil {
		parts := strings.Fields(string(extra))
		if len(parts) >= 2 {
			detail = "systemd " + parts[0] + " (" + parts[1] + ")"
		}
	}
	return state, detail
}

// findAgentProcess 找本机 Agent 进程（排除当前命令行进程自身）。
func findAgentProcess() (pid, rssKB, upSec int, ok bool) {
	me := os.Getpid()
	if runtime.GOOS == "windows" {
		out, err := exec.Command("tasklist", "/FI", "IMAGENAME eq loglens-agent.exe", "/FO", "CSV", "/NH").Output()
		if err != nil {
			return 0, 0, 0, false
		}
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Split(strings.TrimSpace(line), ",")
			if len(fields) < 5 || !strings.Contains(strings.ToLower(fields[0]), "loglens-agent") {
				continue
			}
			p, _ := strconv.Atoi(strings.Trim(fields[1], `" `))
			// tasklist 的 CSV 里内存写作 "12,345 K"，会被逗号切成多段，这里拼回来
			mem := strings.Join(fields[4:], "")
			kb := 0
			if v, err := strconv.Atoi(strings.NewReplacer(",", "", "K", "", `"`, "").Replace(mem)); err == nil {
				kb = v
			}
			return p, kb, 0, true
		}
		return 0, 0, 0, false
	}
	out, err := exec.Command("ps", "-eo", "pid=,rss=,etimes=,args=").Output()
	if err != nil {
		return 0, 0, 0, false
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		p, err := strconv.Atoi(fields[0])
		if err != nil || p == me {
			continue
		}
		args := strings.Join(fields[3:], " ")
		// 只认「二进制名 + -config」，避免把 `tmagent status` 这类命令行调用当成 Agent 进程
		binary := strings.Contains(args, "/loglens-agent") || strings.HasPrefix(args, "loglens-agent") ||
			strings.Contains(args, "/tmagent ") || strings.HasPrefix(args, "tmagent ")
		if !binary || !strings.Contains(args, "-config") {
			continue
		}
		rss, _ := strconv.Atoi(fields[1])
		et, _ := strconv.Atoi(fields[2])
		return p, rss, et, true
	}
	return 0, 0, 0, false
}

func agentPID() int {
	for i := 0; i < 6; i++ {
		if pid, _, _, ok := findAgentProcess(); ok {
			return pid
		}
		time.Sleep(300 * time.Millisecond)
	}
	return 0
}

// pidText 与 tmlens 一致：拿不到 PID 时不显示半截信息。
func pidText(pid int) string {
	if pid <= 0 {
		return ""
	}
	return "  " + cli.Dim("PID "+strconv.Itoa(pid))
}

// pingServer 访问服务端的公开探活接口，返回版本与授权信息。
func pingServer(server string) (map[string]any, error) {
	base := strings.TrimRight(strings.TrimSpace(server), "/")
	if base == "" {
		return nil, fmt.Errorf("服务端地址为空")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "https://" + base
	}
	c := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
	resp, err := c.Get(base + "/api/ping")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "json") {
		return nil, fmt.Errorf("探活接口不存在（服务端可能是旧版本）")
	}
	out := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func hasCmd(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func needsRoot(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "permission") || strings.Contains(m, "access denied") ||
		strings.Contains(m, "interactive authentication") || strings.Contains(m, "not privileged")
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func slimErr(err error) string {
	if err == nil {
		return ""
	}
	msg := firstLine(err.Error())
	if strings.Contains(msg, "no such host") {
		return "域名解析失败，请检查地址"
	}
	if len(msg) > 140 {
		msg = msg[:140] + "…"
	}
	return msg
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// shortID 把主机 ID 截短显示，末 6 位足以区分。
func shortID(id string) string {
	if id == "" || id == "未注册" {
		return id
	}
	if len(id) <= 8 {
		return id
	}
	return "…" + id[len(id)-6:]
}

// maskToken 只保留末 4 位，避免截图/工单里带出完整凭据。
func maskToken(t string) string {
	if t == "" {
		return cli.Dim("未注册")
	}
	if len(t) <= 8 {
		return "****"
	}
	return "****" + t[len(t)-4:]
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

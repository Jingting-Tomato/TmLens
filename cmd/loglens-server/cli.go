package main

// 服务端命令行（tmlens）。
//
// 设计取舍：
//  1. 二进制仍是 loglens-server，systemd 的 ExecStart 不带参数就直接跑服务，
//     所以只有「第一个参数不是 - 开头且命中子命令」时才走命令行分支；
//     裸跑 tmlens（软链名）时打印帮助，避免运维敲错命令把服务当前台进程起起来。
//  2. 配置一律从环境变量 + /etc/loglens/server.env 取，不要求命令行重复指定，
//     保证 `tmlens status` 看到的就是 systemd 实际生效的那份配置。

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/loglens/loglens/internal/agent/settings"
	"github.com/loglens/loglens/internal/cli"
	"github.com/loglens/loglens/internal/license"
	"github.com/loglens/loglens/internal/store"
)

const serverUnit = "loglens-server"

// serverCommands 子命令表。别名和主名指向同一个实现，减少现场记忆负担。
var serverCommands = map[string]func([]string) int{
	"status":  cmdStatus,
	"st":      cmdStatus,
	"start":   func([]string) int { return serviceAction("start") },
	"stop":    func([]string) int { return serviceAction("stop") },
	"restart": func([]string) int { return serviceAction("restart") },
	"logs":    cmdLogs,
	"log":     cmdLogs,
	"config":  cmdConfigEntry,
	"cfg":     cmdConfigEntry,
	"hosts":   cmdHosts,
	"agent":   cmdAgentTask,
	"version": cmdVersion,
	"ver":     cmdVersion,
	"help":    func([]string) int { serverUsage(); return 0 },
}

// handledCLI 在真正的服务启动逻辑之前拦截命令行调用。
// 返回 true 表示「已经处理完，主流程直接退出」。
func handledCLI(args []string) bool {
	if len(args) == 0 {
		// 通过软链 tmlens 裸调用：一屏给出状态、生效配置和命令菜单；
		// loglens-server 裸调用（systemd 的 ExecStart）：照常以前台方式启动服务。
		if isProgram("tmlens") {
			os.Exit(serverOverview())
		}
		return false
	}
	switch args[0] {
	case "run", "serve", "foreground":
		// tmlens run 显式前台启动，去掉这个占位参数后交回原启动流程
		os.Args = append([]string{os.Args[0]}, args[1:]...)
		return false
	}
	if strings.HasPrefix(args[0], "-") {
		return false // 传统启动参数，交回 flag 解析
	}
	// tmlens 2 8080 这样的数字快捷方式，等价于 tmlens config 2 8080
	if _, err := strconv.Atoi(args[0]); err == nil {
		os.Exit(runServerMenuItem(args, bufio.NewReader(os.Stdin)))
	}
	fn, found := serverCommands[strings.ToLower(args[0])]
	if !found {
		fmt.Fprintf(os.Stderr, "未知命令：%s\n", args[0])
		cli.Note("运行 tmlens help 查看可用命令")
		os.Exit(2)
	}
	os.Exit(fn(args[1:]))
	return true
}

// isProgram 判断当前进程是以哪个名字被调起的（软链/复制都算）。
func isProgram(name string) bool {
	base := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	return strings.EqualFold(base, name)
}

// serverOverview 是裸跑 tmlens 的默认动作：先看服务状态，再看当前生效的配置，
// 最后给出命令菜单。不要在这里 os.Exit，统一由 handledCLI 处理返回码。
func serverOverview() int {
	cmdStatus(nil)
	return serverConfigMenu()
}

func serverUsage() {
	cli.Blank()
	cli.Header("TmLens 服务端", "tmlens "+version)
	cli.Text("")
	cli.Text("  " + cli.Strong("用法") + "  tmlens <命令> [参数]")
	cli.Text("")
	cli.Text("  " + cli.Dim("状态与运维"))
	usageRows([][2]string{
		{"status", "服务状态、版本授权、数据库与主机概况"},
		{"restart", "重启服务（改配置、升级后最常用）"},
		{"start / stop", "启动 / 停止服务"},
		{"logs [-n 100] [-f]", "查看服务日志，-f 持续跟踪"},
		{"config [项] [值]", "进入配置菜单，或直接查看/修改某一项"},
		{"hosts [-a]", "列出已接入主机及在线状态"},
	})
	cli.Text("")
	cli.Text("  " + cli.Dim("Agent 管理"))
	usageRows([][2]string{
		{"agent restart <主机>", "让指定主机的 Agent 重启"},
		{"agent config <主机>", "下发平台默认采集配置并重启生效"},
		{"agent upgrade <主机>", "让 Agent 升级，加 --url 指定安装包地址"},
		{"agent uninstall <主机>", "卸载该主机的 Agent，加 --yes 确认"},
	})
	cli.Text("")
	cli.Text("  " + cli.Dim("其他"))
	usageRows([][2]string{
		{"version", "显示版本号"},
		{"help", "显示本帮助"},
	})
	cli.Text("")
	cli.Note("<主机> 可填主机名、IP 或主机 ID 前缀，例如：tmlens agent restart 10.0.0.31")
	cli.Note("裸跑 tmlens 先显示服务状态，再进入配置菜单（输入编号执行，q 退出）。")
	cli.Note("配置也可带参数直接改：tmlens config port 8080，或 tmlens 2 8080。")
	cli.Note("systemd 的 ExecStart 调 loglens-server（不带参数），仍按服务端前台启动。")
	cli.Text("")
}

// usageRows 打印「命令 + 说明」两列；命令超过列宽时补两个空格，避免和说明粘在一起。
func usageRows(rows [][2]string) {
	const col = 24
	for _, r := range rows {
		label := r[0]
		if cli.Width(label) >= col {
			label += "  "
		} else {
			label = cli.Pad(label, col)
		}
		cli.Text("    " + label + cli.Dim(r[1]))
	}
}

// ---------- status ----------

func cmdStatus(args []string) int {
	env := loadServerEnv()
	listen := env.get("LOGLENS_LISTEN", "0.0.0.0:8080")
	dsn := env.get("LOGLENS_DB_DSN", "postgres://loglens:loglens@127.0.0.1:5432/loglens?sslmode=disable")
	dataDir := env.get("LOGLENS_DATA_DIR", "/data/loglens")

	cli.Blank()
	cli.Header("TmLens 服务端", "v"+version)

	// 服务进程：优先 systemd，其次按进程名兜底（容器/前台运行时也能看到）
	state, detail := systemdState(serverUnit)
	pid, rssKB, upSec, running := findProcess("loglens-server")
	switch {
	case running && state == "active":
		cli.Line("服务状态", cli.OK("● 运行中")+"  "+cli.Dim(detail))
	case running:
		cli.Line("服务状态", cli.OK("● 运行中")+"  "+cli.Dim("非 systemd 托管（前台进程）"))
	case state == "active":
		cli.Line("服务状态", cli.Warn("● 已启动")+"  "+cli.Dim("systemd active，但未找到进程，可能正在重启"))
	default:
		cli.Line("服务状态", cli.Bad("○ 未运行")+"  "+cli.Dim(detail))
	}
	if running {
		cli.Line("进程信息", fmt.Sprintf("PID %d · 内存 %s · 已运行 %s", pid, cli.Bytes(int64(rssKB)*1024), cli.Age(time.Duration(upSec)*time.Second)))
	}

	// HTTP 探活：走真实的 /api/ping，能同时确认服务应答、版本与授权。
	// 管理地址取默认网卡 IP + 对外端口；监听地址单独显示实际绑定，未限制 IP 就写 0.0.0.0。
	info, perr := pingServer(listen)
	manage := manageAddress(env, listen)
	if perr != nil {
		cli.Line("管理地址", manage+"  "+cli.Bad("○ 无应答")+"  "+cli.Dim(perr.Error()))
		cli.Note("服务刚启动时会短暂无应答；持续如此请查看 " + cli.Strong("tmlens logs -n 50"))
	} else {
		v, _ := info["version"].(string)
		cli.Line("管理地址", manage+"  "+cli.OK("● 应答正常")+"  "+cli.Dim("服务端 v"+v))
		ed, _ := info["edition"].(string)
		maxHosts, _ := info["max_hosts"].(float64)
		cli.Line("版本授权", editionName(ed)+fmt.Sprintf(" · 上限 %d 台", int(maxHosts)))
		if st, ok := info["started_at"].(string); ok {
			if t, err := time.Parse(time.RFC3339, st); err == nil {
				cli.Line("启动时间", t.Local().Format("2006-01-02 15:04:05")+" "+cli.Dim("（已运行 "+cli.Age(time.Since(t))+"）"))
			}
		}
	}
	cli.Line("监听地址", listenDisplay(listen))

	// 管理数据库：连得上才有意义，连不上说明服务本身也起不来
	if total, online, err := dbOverview(dsn); err != nil {
		cli.Line("管理数据库", cli.Bad("○ 连接失败")+"  "+cli.Dim(slimErr(err)))
	} else {
		cli.Line("管理数据库", cli.OK("● 连接正常")+fmt.Sprintf(" · 主机 %d 台（在线 %d / 离线 %d）", total, online, total-online))
	}

	// 日志数据库：只报连接状态，不把具体产品名摊在状态页上
	if ok, err := logDBState(env); ok {
		cli.Line("日志数据库", cli.OK("● 连接正常"))
	} else {
		cli.Line("日志数据库", cli.Bad("○ 连接失败")+"  "+cli.Dim(slimErr(err)))
	}

	// 数据目录与日志体积，磁盘涨得快时一眼能看出来
	if fi, err := os.Stat(filepath.Join(dataDir, "server.log")); err == nil {
		cli.Line("数据目录", fmt.Sprintf("%s · server.log %s", dataDir, cli.Bytes(fi.Size())))
	} else {
		cli.Line("数据目录", dataDir+"  "+cli.Dim("（未找到 server.log）"))
	}

	cli.Text("")
	cli.Hint("tmlens restart 重启 · tmlens logs -f 跟踪日志 · tmlens hosts 查看主机")
	cli.Text("")
	return 0
}

func cmdVersion(args []string) int {
	fmt.Printf("tmlens %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
	return 0
}

// ---------- start / stop / restart ----------

// serviceAction 统一起停逻辑；systemctl 不可用时退化为进程信号，
// 让「现场只有二进制、没有 systemd」的场景也能重启。
func serviceAction(action string) int {
	if action == "restart" {
		cli.Blank()
		cli.Header("TmLens 服务端", "v"+version)
	}
	if !hasCommand("systemctl") {
		if action == "restart" {
			if pid, _, _, ok := findProcess("loglens-server"); ok {
				if p, err := os.FindProcess(pid); err == nil && p.Signal(syscall.SIGTERM) == nil {
					fmt.Printf("  已向 PID %d 发送退出信号（%s）\n", pid, cli.Dim("由守护进程/容器策略负责拉起"))
					cli.Text("")
					return 0
				}
			}
			fmt.Println("  " + cli.Warn("未检测到 systemd，也没有正在运行的服务进程"))
			cli.Note("前台启动：" + cli.Strong("/opt/loglens/bin/loglens-server run"))
			cli.Text("")
			return 1
		}
		fmt.Println("  " + cli.Warn("当前环境没有 systemd，无法执行 "+action))
		cli.Note("前台启动：" + cli.Strong("/opt/loglens/bin/loglens-server run"))
		cli.Text("")
		return 1
	}

	if action == "restart" {
		fmt.Print("  正在重启 loglens-server … ")
	}
	out, err := exec.Command("systemctl", action, serverUnit).CombinedOutput()

	// 重启在无 root 时还有一条路：给主进程发 TERM，systemd 的 Restart=always 会拉起来。
	// 走通这条路时不提「失败」，避免现场误以为服务起不来。
	if err != nil && action == "restart" && needsRoot(string(out)) {
		if pid, _, _, ok := findProcess("loglens-server"); ok {
			if p, e := os.FindProcess(pid); e == nil && p.Signal(syscall.SIGTERM) == nil {
				fmt.Println(cli.OK("完成") + "  " + cli.Dim("（无 systemd 权限，已改为进程信号 TERM → PID "+strconv.Itoa(pid)+"）"))
				if waitReady(15 * time.Second) {
					fmt.Println("  " + cli.OK("● 服务已恢复") + pidText(processPID()))
				} else {
					fmt.Println("  " + cli.Warn("服务尚未应答，请查看 ") + cli.Strong("tmlens logs -n 50"))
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
			cli.Note("需要 root 权限，请执行：" + cli.Strong("sudo tmlens "+action))
		}
		cli.Text("")
		return 1
	}

	switch action {
	case "restart":
		fmt.Println(cli.OK("完成"))
		if waitReady(15 * time.Second) {
			fmt.Println("  " + cli.OK("● 服务已恢复") + pidText(processPID()))
		} else {
			fmt.Println("  " + cli.Warn("服务尚未应答，请查看 ") + cli.Strong("tmlens logs -n 50"))
		}
	case "start":
		fmt.Println("  服务已启动")
		waitReady(15 * time.Second)
	case "stop":
		fmt.Println("  服务已停止")
	}
	cli.Text("")
	return 0
}

// waitReady 轮询 /api/ping，直到服务恢复应答或超时。
func waitReady(timeout time.Duration) bool {
	env := loadServerEnv()
	listen := env.get("LOGLENS_LISTEN", "0.0.0.0:8080")
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := pingServer(listen); err == nil {
			return true
		}
		time.Sleep(700 * time.Millisecond)
	}
	return false
}

// ---------- logs ----------

func cmdLogs(args []string) int {
	n := 100
	follow := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-n", "--lines", "-num":
			if i+1 < len(args) {
				i++
				if v, err := strconv.Atoi(args[i]); err == nil && v > 0 {
					n = v
				}
			}
		case "-f", "--follow":
			follow = true
		case "-h", "--help":
			cli.Text("用法：tmlens logs [-n 行数] [-f]")
			return 0
		default:
			if v, err := strconv.Atoi(args[i]); err == nil && v > 0 {
				n = v
			}
		}
	}

	env := loadServerEnv()
	path := filepath.Join(env.get("LOGLENS_DATA_DIR", "/data/loglens"), "server.log")
	f, err := os.Open(path)
	if err != nil {
		fmt.Println(cli.Bad("无法读取日志文件：") + path)
		cli.Note(slimErr(err))
		cli.Note("systemd 环境下也可直接看：" + cli.Strong("journalctl -u loglens-server -n 100"))
		return 1
	}
	defer f.Close()

	lines, _ := tailLines(f, n)
	for _, l := range lines {
		fmt.Println(l)
	}
	if !follow {
		return 0
	}

	fmt.Println(cli.Dim("── 持续跟踪中，Ctrl+C 退出 ──"))
	buf := make([]byte, 32*1024)
	off, _ := f.Seek(0, io.SeekCurrent)
	for {
		time.Sleep(800 * time.Millisecond)
		fi, err := f.Stat()
		if err != nil {
			return 0
		}
		if fi.Size() < off { // 日志轮转/截断，从头读
			off = 0
		}
		if fi.Size() == off {
			continue
		}
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return 0
		}
		for {
			k, err := f.Read(buf)
			if k > 0 {
				os.Stdout.Write(buf[:k])
				off += int64(k)
			}
			if err != nil || k == 0 {
				break
			}
		}
	}
}

// tailLines 从文件尾按块回读，避免大日志文件一次性读进内存。
func tailLines(f *os.File, n int) ([]string, error) {
	const block = 32 * 1024
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	var data []byte
	off := end
	for off > 0 && len(data) < n*200+4096 {
		start := off - block
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, off-start)
		if _, err := f.ReadAt(chunk, start); err != nil && err != io.EOF {
			return nil, err
		}
		data = append(chunk, data...)
		off = start
	}
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return all, nil
}

// ---------- config ----------

func cmdConfig(args []string) int {
	env := loadServerEnv()
	cli.Blank()
	cli.Header("TmLens 服务端配置", "生效值")

	envFile := "/etc/loglens/server.env"
	if _, err := os.Stat(envFile); err == nil {
		cli.Line("配置文件", envFile)
	} else {
		cli.Line("配置文件", envFile+"  "+cli.Dim("（不存在，全部取默认值/环境变量）"))
	}
	listen := env.get("LOGLENS_LISTEN", "0.0.0.0:8080")
	cli.Line("管理地址", manageAddress(env, listen))
	cli.Line("监听地址", listenDisplay(listen))
	cli.Line("管理数据库", maskDSN(env.get("LOGLENS_DB_DSN", "postgres://loglens:loglens@127.0.0.1:5432/loglens?sslmode=disable")))
	cli.Line("数据目录", env.get("LOGLENS_DATA_DIR", "/data/loglens"))

	licFile := env.get("LOGLENS_LICENSE_FILE", "/etc/loglens/license.json")
	pubFile := env.get("LOGLENS_LICENSE_PUBKEY_FILE", "/etc/loglens/license.pub")
	// /etc/loglens 不可写时服务端会改用数据目录下的 license.json，这里同步显示实际生效的那个
	alt := filepath.Join(env.get("LOGLENS_DATA_DIR", "/data/loglens"), "license.json")
	if _, err := os.Stat(licFile); err != nil {
		if _, err2 := os.Stat(alt); err2 == nil {
			cli.Line("授权文件", existMark(alt)+"  "+cli.Dim("（/etc/loglens 不可写，已回退到数据目录）"))
			licFile = alt
		} else {
			cli.Line("授权文件", existMark(licFile))
		}
	} else {
		cli.Line("授权文件", existMark(licFile))
	}
	cli.Line("授权公钥", existMark(pubFile))

	cli.Line("日志数据库", logDBLabel(env))
	cli.Line("syslog UDP", env.get("SYSLOG_UDP", "0.0.0.0:514"))
	cli.Line("syslog TCP", env.get("SYSLOG_TCP", "0.0.0.0:514"))

	cli.Text("")
	cli.Note("修改配置：编辑 " + envFile + " 后执行 " + cli.Strong("tmlens restart"))
	cli.Text("")
	return 0
}

// ---------- hosts ----------

func cmdHosts(args []string) int {
	all := false
	for _, a := range args {
		if a == "-a" || a == "--all" {
			all = true
		}
	}
	env := loadServerEnv()
	dsn := env.get("LOGLENS_DB_DSN", "postgres://loglens:loglens@127.0.0.1:5432/loglens?sslmode=disable")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		fmt.Println(cli.Bad("连接数据库失败：") + slimErr(err))
		return 1
	}
	defer st.Pool.Close()

	hosts, err := st.ListHosts(ctx)
	if err != nil {
		fmt.Println(cli.Bad("读取主机列表失败：") + slimErr(err))
		return 1
	}
	online := 0
	for _, h := range hosts {
		if h.Status == "online" {
			online++
		}
	}

	// 在线优先、最近心跳在前
	sort.SliceStable(hosts, func(i, j int) bool {
		if (hosts[i].Status == "online") != (hosts[j].Status == "online") {
			return hosts[i].Status == "online"
		}
		var ti, tj time.Time
		if hosts[i].LastSeen != nil {
			ti = *hosts[i].LastSeen
		}
		if hosts[j].LastSeen != nil {
			tj = *hosts[j].LastSeen
		}
		return ti.After(tj)
	})

	cli.Blank()
	cli.Header("主机列表", fmt.Sprintf("共 %d 台 · 在线 %d / 离线 %d", len(hosts), online, len(hosts)-online))
	if len(hosts) == 0 {
		cli.Note("还没有主机接入：可在「客户端」页下载 Agent，或用 syslog 把设备日志接入平台。")
		cli.Text("")
		return 0
	}

	limit := len(hosts)
	if !all && limit > 40 {
		limit = 40
	}
	tb := &cli.Table{Head: []string{"主机名", "IP", "状态", "接入", "Agent", "资产编号", "最后心跳"}}
	for _, h := range hosts[:limit] {
		status, tone := "离线", "bad"
		if h.Status == "online" {
			status, tone = "在线", "ok"
		}
		tb.Add(
			cli.C(h.Hostname),
			cli.C(dash(h.IP)),
			cli.T(status, tone),
			cli.T(modeName(h.Mode), "dim"),
			cli.C(dash(h.AgentVersion)),
			cli.C(dash(h.AssetCode)),
			cli.C(cli.Ago(h.LastSeen)),
		)
	}
	tb.Print()
	if limit < len(hosts) {
		cli.Text("")
		cli.Note(fmt.Sprintf("已省略 %d 台，用 tmlens hosts -a 查看全部", len(hosts)-limit))
	}
	cli.Text("")
	cli.Hint("给某台主机下发指令：tmlens agent restart " + hosts[0].Hostname)
	cli.Text("")
	return 0
}

// ---------- agent <主机> <动作> ----------

func cmdAgentTask(args []string) int {
	if len(args) == 0 || args[0] == "list" {
		return cmdHosts(nil)
	}
	if len(args) < 2 {
		cli.Blank()
		cli.Header("Agent 指令", "tmlens agent")
		cli.Note("用法：tmlens agent <restart|config|upgrade|uninstall> <主机>")
		cli.Note("主机可填主机名、IP 或主机 ID 前缀")
		cli.Text("")
		return 2
	}
	action, keyword := strings.ToLower(args[0]), args[1]
	rest := args[2:]
	url, confirmed := "", false
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--url", "-u":
			if i+1 < len(rest) {
				i++
				url = rest[i]
			}
		case "--yes", "-y":
			confirmed = true
		}
	}

	env := loadServerEnv()
	dsn := env.get("LOGLENS_DB_DSN", "postgres://loglens:loglens@127.0.0.1:5432/loglens?sslmode=disable")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		fmt.Println(cli.Bad("连接数据库失败：") + slimErr(err))
		return 1
	}
	defer st.Pool.Close()

	hosts, err := st.ListHosts(ctx)
	if err != nil {
		fmt.Println(cli.Bad("读取主机列表失败：") + slimErr(err))
		return 1
	}
	matched := matchHosts(hosts, keyword)
	if len(matched) == 0 {
		fmt.Printf("%s  没有匹配「%s」的主机\n", cli.Bad("未找到："), keyword)
		cli.Note("用 " + cli.Strong("tmlens hosts") + " 查看全部主机名与 IP")
		return 1
	}
	if len(matched) > 1 {
		fmt.Printf("%s 「%s」匹配到 %d 台主机，请写得更精确：\n", cli.Warn("有歧义："), keyword, len(matched))
		tb := &cli.Table{Head: []string{"主机名", "IP", "主机 ID"}}
		for _, h := range matched {
			tb.Add(cli.C(h.Hostname), cli.C(dash(h.IP)), cli.C(h.ID))
		}
		tb.Print()
		return 2
	}
	host := matched[0]

	var typ string
	var payload map[string]any
	switch action {
	case "restart":
		typ = "restart"
	case "config":
		typ = "config"
		payload = loadAgentDefaults(ctx, st).Payload()
	case "upgrade":
		if url == "" {
			fmt.Println(cli.Bad("缺少升级包地址：") + "tmlens agent upgrade <主机> --url http://…/loglens-agent-linux-amd64")
			cli.Note("也可以先在 Web「版本更新」上传安装包，再从页面给主机下发")
			return 2
		}
		typ = "upgrade"
		payload = map[string]any{"url": url}
	case "uninstall":
		if !confirmed {
			fmt.Printf("%s 卸载会停止采集并删除 %s 上的 agent.json\n", cli.Warn("确认："), host.Hostname)
			cli.Note("确认无误请加 --yes 重新执行：" + cli.Strong("tmlens agent uninstall "+host.Hostname+" --yes"))
			return 2
		}
		typ = "uninstall"
	default:
		fmt.Fprintf(os.Stderr, "未知动作：%s（可用：restart / config / upgrade / uninstall）\n", action)
		return 2
	}

	task, err := st.EnqueueAgentTask(ctx, host.ID, typ, payload, "tmlens")
	if err != nil {
		fmt.Println(cli.Bad("下发失败：") + slimErr(err))
		return 1
	}
	cli.Blank()
	cli.Header("Agent 指令已下发", "#"+strconv.FormatInt(task.ID, 10))
	cli.Line("目标主机", fmt.Sprintf("%s  %s", host.Hostname, cli.Dim(dash(host.IP))))
	cli.Line("指令", actionName(typ))
	cli.Line("执行时机", cli.Dim("Agent 下次心跳时拉取"))
	if host.Status != "online" {
		cli.Line("当前状态", cli.Warn("离线")+"  "+cli.Dim("指令会排队，主机上线后立即执行"))
	}
	cli.Text("")
	cli.Hint("执行结果可在 Web「主机监控 → 该主机 → 远程指令」查看")
	cli.Text("")
	return 0
}

// ---------- 共用小工具 ----------

// serverEnv 是环境变量 + server.env 合并后的配置视图。
type serverEnv map[string]string

func loadServerEnv() serverEnv {
	e := serverEnv{}
	keys := []string{
		"LOGLENS_LISTEN", "LOGLENS_DB_DSN", "LOGLENS_DATA_DIR", "LOGLENS_LOG_BACKEND",
		"LOGLENS_CLICKHOUSE_URL", "LOGLENS_CLICKHOUSE_DB",
		"LOGLENS_LICENSE_FILE", "LOGLENS_LICENSE_PUBKEY_FILE",
		"SYSLOG_UDP", "SYSLOG_TCP", "LOGLENS_RELEASE_DIR",
	}
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			e[k] = v
		}
	}
	if f, err := os.Open("/etc/loglens/server.env"); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, found := strings.Cut(line, "=")
			if !found {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if _, exists := e[k]; !exists {
				e[k] = v
			}
		}
	}
	return e
}

func (e serverEnv) get(k, def string) string {
	if v, found := e[k]; found && v != "" {
		return v
	}
	return def
}

// pingURL 把 0.0.0.0 / :: 这类监听地址换成本机可直连的地址。
func pingURL(listen string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return "http://127.0.0.1:8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func pingServer(listen string) (map[string]any, error) {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(pingURL(listen) + "/api/ping")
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

// systemdState 返回 is-active 的取值与一段可读说明。
func systemdState(unit string) (string, string) {
	if !hasCommand("systemctl") {
		return "", "无 systemd"
	}
	out, err := exec.Command("systemctl", "is-active", unit).Output()
	state := strings.TrimSpace(string(out))
	if err != nil && state == "" {
		return "", "systemctl 查询失败"
	}
	detail := "systemd " + state
	if extra, err := exec.Command("systemctl", "show", "-p", "ActiveState,SubState", "--value", unit).Output(); err == nil {
		parts := strings.Fields(string(extra))
		if len(parts) >= 2 {
			detail = "systemd " + parts[0] + " (" + parts[1] + ")"
		}
	}
	return state, detail
}

// findProcess 在 ps 输出里找目标进程，返回 PID、常驻内存、运行秒数。
// 用 ps 而不是 /proc：macOS / 容器里的发行版差异更小。
func findProcess(name string) (pid, rssKB, upSec int, ok bool) {
	out, err := exec.Command("ps", "-eo", "pid=,rss=,etimes=,args=").Output()
	if err != nil {
		return 0, 0, 0, false
	}
	me := os.Getpid()
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		p, err := strconv.Atoi(fields[0])
		if err != nil || p == me {
			continue
		}
		if !strings.Contains(strings.Join(fields[3:], " "), name) {
			continue
		}
		rss, _ := strconv.Atoi(fields[1])
		et, _ := strconv.Atoi(fields[2])
		return p, rss, et, true
	}
	return 0, 0, 0, false
}

// processPID 刚重启完时 ps 可能还没刷新，重试几次再决定是否显示。
func processPID() int {
	for i := 0; i < 6; i++ {
		if pid, _, _, ok := findProcess("loglens-server"); ok {
			return pid
		}
		time.Sleep(300 * time.Millisecond)
	}
	return 0
}

// pidText 有 PID 时带顿号拼上，没有就返回空串（新进程可能还在初始化）。
func pidText(pid int) string {
	if pid <= 0 {
		return ""
	}
	return "  " + cli.Dim("PID "+strconv.Itoa(pid))
}

// dbOverview 只做只读统计，不跑迁移：命令行不应该在排查问题时改动数据库。
func dbOverview(dsn string) (total, online int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		return 0, 0, err
	}
	defer st.Pool.Close()
	hosts, err := st.ListHosts(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, h := range hosts {
		if h.Status == "online" {
			online++
		}
	}
	return len(hosts), online, nil
}

// loadAgentDefaults 读取平台默认的 Agent 配置（采集项 + 熔断），
// 和 Web 上「下发到全部」用的是同一份数据。
func loadAgentDefaults(ctx context.Context, st *store.Store) settings.Agent {
	cfg := settings.Defaults()
	raw, err := st.GetSetting(ctx, "agent_defaults")
	if err != nil {
		return cfg
	}
	var v struct {
		V settings.Agent `json:"v"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return cfg
	}
	cfg = v.V
	cfg.Normalize()
	return cfg
}

// matchHosts 支持主机名、IP、ID 前缀三种写法；完全相等优先，避免前缀误伤。
func matchHosts(hosts []*store.Host, keyword string) []*store.Host {
	kw := strings.ToLower(strings.TrimSpace(keyword))
	var exact, prefix []*store.Host
	for _, h := range hosts {
		switch {
		case strings.EqualFold(h.Hostname, kw) || h.IP == kw || strings.EqualFold(h.ID, kw):
			exact = append(exact, h)
		case strings.HasPrefix(strings.ToLower(h.Hostname), kw) || strings.HasPrefix(h.IP, kw) || strings.HasPrefix(strings.ToLower(h.ID), kw):
			prefix = append(prefix, h)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return prefix
}

func hasCommand(name string) bool {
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
	if len(msg) > 160 {
		msg = msg[:160] + "…"
	}
	return msg
}

// maskDSN 把连接串里的密码换成 ***，避免排查输出里泄露口令。
func maskDSN(dsn string) string {
	at := strings.LastIndex(dsn, "@")
	scheme := strings.Index(dsn, "://")
	if at < 0 || scheme < 0 || at < scheme {
		return dsn
	}
	cred := dsn[scheme+3 : at]
	if i := strings.Index(cred, ":"); i > 0 {
		cred = cred[:i] + ":***"
	}
	return dsn[:scheme+3] + cred + dsn[at:]
}

func existMark(path string) string {
	if _, err := os.Stat(path); err == nil {
		return path + "  " + cli.OK("● 存在")
	}
	return path + "  " + cli.Dim("○ 不存在")
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func editionName(e string) string {
	if strings.EqualFold(strings.TrimSpace(e), "ultimate") {
		return "旗舰版"
	}
	return license.EditionName(e)
}

func backendName(b string) string {
	switch strings.ToLower(b) {
	case "clickhouse", "ch":
		return "ClickHouse"
	case "postgres", "pg", "":
		return "PostgreSQL"
	}
	return b
}

func modeName(m string) string {
	switch strings.ToLower(m) {
	case "agent":
		return "Agent"
	case "syslog":
		return "Syslog"
	case "snmp":
		return "SNMP"
	case "agentless":
		return "免 Agent"
	}
	return dash(m)
}

func actionName(t string) string {
	switch t {
	case "restart":
		return "重启 Agent"
	case "config":
		return "下发采集配置"
	case "upgrade":
		return "升级 Agent"
	case "uninstall":
		return "卸载 Agent"
	}
	return t
}

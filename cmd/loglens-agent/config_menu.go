package main

// Agent 配置菜单：裸跑 tmagent 时接在状态下面，也支持
// `tmagent config <编号|名称> [值]` 与 `tmagent <编号> [值]` 直接调用。

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/loglens/loglens/internal/cli"
)

type agentMenuItem struct {
	key   string
	title string
	hint  string
	run   func([]string, *bufio.Reader) int
}

func agentMenuItems() []agentMenuItem {
	return []agentMenuItem{
		{"1", "重启 Agent", "改完配置后生效", func(a []string, r *bufio.Reader) int { return agentService("restart") }},
		{"2", "修改服务端地址", "采集数据上报到哪", configAgentServer},
		{"3", "修改采集日志路径", "逗号分隔多个路径", configAgentPaths},
		{"4", "修改指标间隔", "秒", configAgentInterval},
		{"5", "修改心跳间隔", "秒", configAgentHeartbeat},
		{"6", "查看完整配置", "所有生效值", func(a []string, r *bufio.Reader) int { return cmdAgentConfig(nil) }},
		{"7", "退出", "", func(a []string, r *bufio.Reader) int { return -1 }},
	}
}

func findAgentMenu(k string) *agentMenuItem {
	key := strings.ToLower(strings.TrimSpace(k))
	alias := map[string]string{
		"restart": "1", "server": "2", "url": "2", "paths": "3", "path": "3", "log": "3",
		"interval": "4", "metric": "4", "heartbeat": "5", "hb": "5",
		"config": "6", "cfg": "6", "q": "7", "quit": "7", "exit": "7",
	}
	if v, ok := alias[key]; ok {
		key = v
	}
	for _, it := range agentMenuItems() {
		if it.key == key {
			it := it
			return &it
		}
	}
	return nil
}

func agentStdinInteractive() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func agentConfigMenu() int {
	r := bufio.NewReader(os.Stdin)
	for {
		cli.Blank()
		cli.Header("TmLens Agent 配置菜单", "输入编号执行，q 退出")
		for _, it := range agentMenuItems() {
			line := "  " + cli.Pad(it.key, 4) + it.title
			if it.hint != "" {
				line += "  " + cli.Dim(it.hint)
			}
			cli.Text(line)
		}
		cli.Text("")
		if !agentStdinInteractive() {
			cli.Note("非交互终端只显示菜单；执行某项请用 tmagent config <编号|名称> [值]")
			return 0
		}
		fmt.Print("  请选择 > ")
		line, err := r.ReadString('\n')
		if err != nil && strings.TrimSpace(line) == "" {
			return 0
		}
		parts := strings.Fields(strings.TrimSpace(line))
		if len(parts) == 0 {
			continue
		}
		if strings.EqualFold(parts[0], "q") || strings.EqualFold(parts[0], "exit") {
			return 0
		}
		it := findAgentMenu(parts[0])
		if it == nil {
			cli.Note("无效选择：" + parts[0])
			continue
		}
		if it.run(parts[1:], r) == -1 {
			return 0
		}
	}
}

func cmdAgentConfigEntry(args []string) int {
	if len(args) == 0 {
		return agentConfigMenu()
	}
	return runAgentMenuItem(args, bufio.NewReader(os.Stdin))
}

func runAgentMenuItem(args []string, r *bufio.Reader) int {
	it := findAgentMenu(args[0])
	if it == nil {
		cli.Blank()
		cli.Header("TmLens Agent 配置菜单", "未识别的选择："+args[0])
		cli.Note("可用：1 重启 / 2 服务端地址 / 3 采集路径 / 4 指标间隔 / 5 心跳间隔 / 6 完整配置")
		cli.Text("")
		return 2
	}
	return it.run(args[1:], r)
}

func agentReadValue(args []string, r *bufio.Reader, prompt string) string {
	if len(args) > 0 {
		return strings.TrimSpace(strings.Join(args, " "))
	}
	if !agentStdinInteractive() {
		return ""
	}
	fmt.Print("  " + prompt + " > ")
	line, err := r.ReadString('\n')
	if err != nil {
		return ""
	}
	return strings.TrimSpace(line)
}

// saveAgentConfig 写回 agent.json。配置文件通常是 root 所有，
// 没权限时把新内容落到 /tmp 并打印一条可直接复制的 sudo 命令。
func saveAgentConfig(cfg Config, args []string, r *bufio.Reader) int {
	path := defaultConfigPath()
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		cli.Note("序列化配置失败：" + slimErr(err))
		return 1
	}
	if err := os.WriteFile(path, append(b, '\n'), 0644); err == nil {
		cli.Text("  " + cli.OK("已修改") + " " + path)
	} else {
		tmp := "/tmp/loglens-agent.json.new"
		_ = os.WriteFile(tmp, append(b, '\n'), 0600)
		cli.Note("没有写权限，请复制执行：")
		cli.Text("    sudo cp " + tmp + " " + path + " && sudo systemctl restart " + agentUnit)
		cli.Text("")
		return 0
	}
	if len(args) > 0 && (args[len(args)-1] == "--yes" || args[len(args)-1] == "-y") {
		return agentService("restart")
	}
	if agentStdinInteractive() {
		fmt.Print("  立即重启 Agent 生效？[y/N] ")
		line, _ := r.ReadString('\n')
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans == "y" || ans == "yes" {
			return agentService("restart")
		}
	}
	cli.Note("稍后执行 tmagent restart 生效")
	cli.Text("")
	return 0
}

func loadEditableConfig() (Config, error) {
	return readAgentConfig(defaultConfigPath())
}

func configAgentServer(args []string, r *bufio.Reader) int {
	cfg, err := loadEditableConfig()
	if err != nil {
		cli.Note("读取配置失败：" + slimErr(err))
		return 1
	}
	val := agentReadValue(args, r, "新的服务端地址（当前 "+dash(cfg.Server)+"）")
	if val == "" {
		return 0
	}
	// 平台 Web 入口只走 HTTPS；没写协议时按 HTTPS 补齐，避免存成 http:// 连不上。
	if !strings.HasPrefix(val, "http://") && !strings.HasPrefix(val, "https://") {
		val = "https://" + val
	}
	cfg.Server = val
	return saveAgentConfig(cfg, args, r)
}

func configAgentPaths(args []string, r *bufio.Reader) int {
	cfg, err := loadEditableConfig()
	if err != nil {
		cli.Note("读取配置失败：" + slimErr(err))
		return 1
	}
	val := agentReadValue(args, r, "日志路径，逗号分隔（当前 "+strconv.Itoa(len(cfg.LogPaths))+" 个）")
	if val == "" {
		return 0
	}
	var paths []string
	for _, p := range strings.Split(val, ",") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		cli.Note("至少填一个路径")
		return 2
	}
	cfg.LogPaths = paths
	return saveAgentConfig(cfg, args, r)
}

func configAgentInterval(args []string, r *bufio.Reader) int {
	cfg, err := loadEditableConfig()
	if err != nil {
		cli.Note("读取配置失败：" + slimErr(err))
		return 1
	}
	val := agentReadValue(args, r, "指标上报间隔秒数（当前 "+strconv.Itoa(interval(cfg))+"）")
	n, err := strconv.Atoi(val)
	if err != nil || n < 1 || n > 3600 {
		cli.Note("请输入 1-3600 之间的秒数")
		return 2
	}
	cfg.IntervalSec = n
	return saveAgentConfig(cfg, args, r)
}

func configAgentHeartbeat(args []string, r *bufio.Reader) int {
	cfg, err := loadEditableConfig()
	if err != nil {
		cli.Note("读取配置失败：" + slimErr(err))
		return 1
	}
	val := agentReadValue(args, r, "心跳间隔秒数（当前 "+strconv.Itoa(maxInt(cfg.HeartbeatSec, 10))+"）")
	n, err := strconv.Atoi(val)
	if err != nil || n < 1 || n > 3600 {
		cli.Note("请输入 1-3600 之间的秒数")
		return 2
	}
	cfg.HeartbeatSec = n
	return saveAgentConfig(cfg, args, r)
}

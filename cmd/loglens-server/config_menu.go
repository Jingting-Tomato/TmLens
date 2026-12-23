package main

// 服务端配置菜单：裸跑 tmlens 时接在状态下面，也支持
// `tmlens config <编号|名称> [参数]` 与 `tmlens <编号> [参数]` 两种直接调用。

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/auth"
	"github.com/loglens/loglens/internal/cli"
	"github.com/loglens/loglens/internal/store"
)

type serverMenuItem struct {
	key   string
	title string
	hint  string
	run   func([]string, *bufio.Reader) int
}

func serverMenuItems() []serverMenuItem {
	return []serverMenuItem{
		{"1", "重启服务", "改完配置后生效", func(a []string, r *bufio.Reader) int { return serviceAction("restart") }},
		{"2", "修改管理端口", "对外访问端口（nginx）", configManagePort},
		{"3", "修改监听地址", "127.0.0.1 / 0.0.0.0 / 指定 IP", configListenAddr},
		{"4", "重置 admin 密码", "默认 " + store.DefaultPassword + "（首次登录强制改）", configResetPassword},
		{"5", "清除 license", "恢复为未授权状态", configClearLicense},
		{"6", "查看管理数据库", "连接状态与主机概况", showManageDB},
		{"7", "查看日志数据库", "连接状态与库名", showLogDB},
		{"8", "查看完整配置", "所有生效值", func(a []string, r *bufio.Reader) int { return cmdConfig(nil) }},
		{"9", "退出", "", func(a []string, r *bufio.Reader) int { return -1 }},
	}
}

func findServerMenu(k string) *serverMenuItem {
	key := strings.ToLower(strings.TrimSpace(k))
	alias := map[string]string{
		"restart": "1", "port": "2", "listen": "3", "ip": "3",
		"passwd": "4", "password": "4", "pwd": "4",
		"license": "5", "lic": "5", "db": "6", "logdb": "7", "config": "8", "cfg": "8",
		"q": "9", "quit": "9", "exit": "9",
	}
	if v, ok := alias[key]; ok {
		key = v
	}
	for _, it := range serverMenuItems() {
		if it.key == key {
			it := it
			return &it
		}
	}
	return nil
}

func stdinInteractive() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// serverConfigMenu 是裸跑 tmlens / tmlens config 的默认动作。
func serverConfigMenu() int {
	r := bufio.NewReader(os.Stdin)
	for {
		cli.Blank()
		cli.Header("TmLens 配置菜单", "输入编号执行，q 退出")
		for _, it := range serverMenuItems() {
			line := "  " + cli.Pad(it.key, 4) + it.title
			if it.hint != "" {
				line += "  " + cli.Dim(it.hint)
			}
			cli.Text(line)
		}
		cli.Text("")
		if !stdinInteractive() {
			cli.Note("非交互终端只显示菜单；执行某项请用 tmlens config <编号|名称> [参数]")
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
		it := findServerMenu(parts[0])
		if it == nil {
			cli.Note("无效选择：" + parts[0])
			continue
		}
		if it.run(parts[1:], r) == -1 {
			return 0
		}
	}
}

// cmdConfigEntry 替换原来的 config：无参数进菜单，带参数直接执行某一项。
func cmdConfigEntry(args []string) int {
	if len(args) == 0 {
		return serverConfigMenu()
	}
	return runServerMenuItem(args, bufio.NewReader(os.Stdin))
}

func runServerMenuItem(args []string, r *bufio.Reader) int {
	it := findServerMenu(args[0])
	if it == nil {
		cli.Blank()
		cli.Header("TmLens 配置菜单", "未识别的选择："+args[0])
		cli.Note("可用：1 重启 / 2 管理端口 / 3 监听地址 / 4 重置密码 / 5 清除 license / 6 管理数据库 / 7 日志数据库 / 8 完整配置")
		cli.Text("")
		return 2
	}
	return it.run(args[1:], r)
}

// confirmDanger 危险操作的统一确认：命令行加 --yes 可跳过；交互模式读同一个 reader。
func confirmDanger(args []string, r *bufio.Reader, prompt string) bool {
	for _, a := range args {
		if a == "--yes" || a == "-y" {
			return true
		}
	}
	if !stdinInteractive() {
		cli.Note("非交互终端请加 --yes 确认")
		return false
	}
	fmt.Print("  " + prompt + " [y/N] ")
	line, err := r.ReadString('\n')
	if err != nil {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

// readValue 交互取值：已给参数直接用，否则提示输入；回车返回空串表示取消。
func readValue(args []string, r *bufio.Reader, prompt string) string {
	if len(args) > 0 {
		return strings.TrimSpace(strings.Join(args, " "))
	}
	if !stdinInteractive() {
		return ""
	}
	fmt.Print("  " + prompt + " > ")
	line, err := r.ReadString('\n')
	if err != nil {
		return ""
	}
	return strings.TrimSpace(line)
}

// ---------- 2. 管理端口 ----------

func configManagePort(args []string, r *bufio.Reader) int {
	env := loadServerEnv()
	listen := env.get("LOGLENS_LISTEN", "0.0.0.0:8080")
	cur := publicListenPort(env, listen)
	val := readValue(args, r, "新的管理端口（当前 "+cur+"）")
	if val == "" {
		return 0
	}
	port, err := strconv.Atoi(val)
	if err != nil || port < 1 || port > 65535 {
		cli.Note("端口必须是 1-65535 的数字")
		return 2
	}
	newPort := strconv.Itoa(port)
	if port == mustInt(cur) {
		cli.Note("端口没变，无需修改")
		return 0
	}

	const conf = "/etc/nginx/sites-enabled/loglens.conf"
	b, rerr := os.ReadFile(conf)
	if rerr != nil {
		cli.Note("读不到 nginx 配置：" + rerr.Error())
		return 1
	}
	re := regexp.MustCompile(`(?m)^(\s*listen\s+(?:\[::\]:)?)\d+(\s*;)`)
	updated := re.ReplaceAll(b, []byte("${1}"+newPort+"${2}"))
	if string(updated) == string(b) {
		cli.Note("没有找到可修改的 listen 行，未改动文件")
		return 1
	}
	if err := os.WriteFile(conf, updated, 0644); err == nil {
		cli.Text("  " + cli.OK("已修改") + " " + conf + " → " + newPort)
		if out, e := execQuiet("nginx", "-t"); e != nil {
			cli.Note("配置校验未通过：" + firstLine(string(out)))
			return 1
		}
		if out, e := execQuiet("systemctl", "reload", "nginx"); e != nil {
			cli.Note("reload 失败：" + firstLine(string(out)) + "，可执行 sudo systemctl reload nginx")
		} else {
			cli.Text("  " + cli.OK("● nginx 已重新加载"))
		}
	} else {
		tmp := "/tmp/loglens-nginx.conf.new"
		_ = os.WriteFile(tmp, updated, 0644)
		cli.Note("没有写权限，请复制执行：")
		cli.Text("    sudo cp " + tmp + " " + conf + " && sudo nginx -t && sudo systemctl reload nginx")
	}
	cli.Text("")
	cli.Hint("新的管理地址为 " + manageAddress(env, listen))
	cli.Text("")
	return 0
}

func mustInt(s string) int {
	v, _ := strconv.Atoi(s)
	return v
}

// ---------- 3. 监听地址 ----------

func configListenAddr(args []string, r *bufio.Reader) int {
	env := loadServerEnv()
	cur := env.get("LOGLENS_LISTEN", "0.0.0.0:8080")
	val := readValue(args, r, "新的监听地址（当前 "+cur+"）")
	if val == "" {
		return 0
	}
	if _, _, err := net.SplitHostPort(val); err != nil {
		cli.Note("格式应为 地址:端口，例如 0.0.0.0:8080、127.0.0.1:8080")
		return 2
	}
	if val == cur {
		cli.Note("监听地址没变，无需修改")
		return 0
	}
	if err := replaceEnvValue("/etc/loglens/server.env", "LOGLENS_LISTEN", val); err != nil {
		cli.Note("写入失败：" + slimErr(err))
		return 1
	}
	cli.Text("  " + cli.OK("已修改") + " 监听地址 → " + listenDisplay(val))
	if confirmDanger(args, r, "立即重启服务使监听生效？") {
		return serviceAction("restart")
	}
	cli.Note("稍后执行 tmlens restart 生效")
	cli.Text("")
	return 0
}

// ---------- 4. 重置 admin 密码 ----------

func configResetPassword(args []string, r *bufio.Reader) int {
	val := readValue(args, r, "admin 新密码（回车用 "+store.DefaultPassword+"）")
	if val == "" {
		val = store.DefaultPassword
	}
	// 重置成默认密码时保持强制改密标志，让本人下次登录必须改掉。
	forceChange := val == store.DefaultPassword
	if len([]rune(val)) < 4 {
		cli.Note("密码至少 4 位")
		return 2
	}
	if !confirmDanger(args, r, "确认重置 admin 密码？") {
		cli.Note("已取消")
		return 0
	}
	hash, err := auth.HashPassword(val)
	if err != nil {
		cli.Note("生成密码失败：" + slimErr(err))
		return 1
	}
	dsn := loadServerEnv().get("LOGLENS_DB_DSN", "postgres://loglens:loglens@127.0.0.1:5432/loglens?sslmode=disable")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		cli.Note("连接管理数据库失败：" + slimErr(err))
		return 1
	}
	defer st.Pool.Close()
	tag, err := st.Pool.Exec(ctx,
		"UPDATE users SET password_hash=$1, password_changed_at=now(), failed_attempts=0, locked_until=NULL, must_change_password=$2 WHERE username='admin'", hash, forceChange)
	if err != nil {
		cli.Note("重置失败：" + slimErr(err))
		return 1
	}
	cli.Blank()
	cli.Header("admin 密码已重置", "立即生效")
	cli.Line("影响行数", strconv.FormatInt(tag.RowsAffected(), 10))
	cli.Line("新密码", val)
	cli.Text("")
	cli.Note("已有登录会话不会立即失效，必要时让用户重新登录")
	cli.Text("")
	return 0
}

// ---------- 5. 清除 license ----------

func configClearLicense(args []string, r *bufio.Reader) int {
	env := loadServerEnv()
	path := env.get("LOGLENS_LICENSE_FILE", "/data/loglens/license.json")
	if _, err := os.Stat(path); err != nil {
		cli.Note("授权文件不存在：" + path)
		return 0
	}
	if !confirmDanger(args, r, "确认清除 license（"+path+"）？此操作不可恢复") {
		cli.Note("已取消")
		return 0
	}
	backup := path + ".bak"
	if b, err := os.ReadFile(path); err == nil {
		_ = os.WriteFile(backup, b, 0600)
	}
	if err := os.Remove(path); err != nil {
		cli.Note("清除失败：" + slimErr(err))
		return 1
	}
	cli.Blank()
	cli.Header("license 已清除", "重启后生效")
	cli.Line("原文件", path)
	cli.Line("备份", backup)
	cli.Text("")
	cli.Note("服务下次启动将按未授权状态运行；需要恢复时把 .bak 改回原文件名")
	cli.Text("")
	return 0
}

// ---------- 文件与进程小工具 ----------

func replaceEnvValue(path, key, value string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	found := false
	for i, line := range lines {
		k, _, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && k == key {
			lines[i] = key + "=" + value
			found = true
		}
	}
	if !found {
		lines = append(lines, key+"="+value)
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600)
}

func execQuiet(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

func showManageDB(args []string, r *bufio.Reader) int {
	env := loadServerEnv()
	dsn := env.get("LOGLENS_DB_DSN", "postgres://loglens:loglens@127.0.0.1:5432/loglens?sslmode=disable")
	cli.Blank()
	cli.Header("管理数据库", "连接状态")
	cli.Line("地址", maskDSN(dsn))
	if total, online, err := dbOverview(dsn); err != nil {
		cli.Line("连接", cli.Bad("○ 失败")+"  "+cli.Dim(slimErr(err)))
	} else {
		cli.Line("连接", cli.OK("● 正常")+fmt.Sprintf(" · 主机 %d 台（在线 %d / 离线 %d）", total, online, total-online))
	}
	cli.Text("")
	return 0
}

func showLogDB(args []string, r *bufio.Reader) int {
	env := loadServerEnv()
	cli.Blank()
	cli.Header("日志数据库", "连接状态")
	cli.Line("地址", logDBLabel(env))
	if ok, err := logDBState(env); ok {
		cli.Line("连接", cli.OK("● 正常"))
	} else {
		cli.Line("连接", cli.Bad("○ 失败")+"  "+cli.Dim(slimErr(err)))
	}
	cli.Text("")
	return 0
}

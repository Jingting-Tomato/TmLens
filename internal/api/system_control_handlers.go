package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// 服务状态页的运维操作：组件重载/修复、一键巡检、服务重启、关机/主机重启。
// 这些动作都作用于「平台自身所在宿主机」，不是远程 Agent，统一要求管理员权限。

// handleComponentReload 重载单个组件（同进程内重新加载配置，不重启进程）。
// name 与前端服务列表的 name 一一对应；未知组件返回明确错误。
func (s *Server) handleComponentReload(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	ctx := r.Context()
	name := strings.TrimSpace(in.Name)
	detail := ""
	switch name {
	case "接入服务":
		s.reloadSyslogRules()
		detail = "已重新加载 syslog 接入规则"
	case "规则服务":
		s.reloadSyslogRules()
		s.ReloadParsers(ctx)
		detail = "已重新加载解析规则与字段别名"
	case "事件服务":
		s.reloadEventSubs(ctx)
		detail = "已重新加载事件订阅"
	case "告警服务":
		s.reloadRules(ctx)
		detail = "已重新加载告警规则"
	case "中间件服务":
		s.reloadForward(ctx)
		detail = "已重新加载转发目标与调度"
	case "采集服务":
		s.reloadAPI()
		s.reloadKafka(ctx)
		detail = "已重新加载 API / Kafka 采集源"
	case "归档服务":
		if s.Arc == nil {
			fail(w, http.StatusBadRequest, "归档服务未启用，无需重载")
			return
		}
		detail = "归档任务调度正常，无需重载"
	case "Web 服务":
		detail = "Web 服务为无状态组件，无需重载"
	case "管理数据库", "日志数据库":
		target := s.Store
		if name == "日志数据库" {
			target = nil
		}
		if name == "管理数据库" {
			if ok, d := probeHealth(ctx, target); !ok {
				fail(w, http.StatusBadGateway, "数据库仍不可用："+d)
				return
			} else {
				detail = "数据库连接正常：" + d
			}
		} else {
			if ok, d := probeHealth(ctx, s.Logs); !ok {
				fail(w, http.StatusBadGateway, "日志存储仍不可用："+d)
				return
			} else {
				detail = "日志存储连接正常：" + d
			}
		}
	default:
		fail(w, http.StatusBadRequest, "未知组件："+name)
		return
	}
	s.Store.Audit(ctx, currentUser(r).Username, "system.component.reload", clientIP(r),
		map[string]interface{}{"name": name})
	ok(w, map[string]interface{}{"message": name + " 已重载", "detail": detail})
}

// handleQuickInspect 一键巡检：逐项探测所有健康项，返回简明结论。
// 不修改任何状态，只做读取/探测，可频繁调用。
func (s *Server) handleQuickInspect(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "operator") {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	type check struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	checks := []check{}
	add := func(name string, healthy bool, detail string) {
		checks = append(checks, check{Name: name, OK: healthy, Detail: detail})
	}
	// 复用健康页的同一套判定逻辑，保证巡检结论与服务列表一致。
	add("Web 服务", true, "管理控制台可访问")
	if s.Syslog != nil && s.Syslog.Stats().Enabled {
		add("接入服务", true, "日志接收通道已监听")
	} else {
		add("接入服务", false, "日志接收通道未启动")
	}
	if ps, err := s.Store.ParseRuleStats(ctx); err == nil && ps.Enabled > 0 {
		add("规则服务", true, fmt.Sprintf("%d 条规则已生效", ps.Enabled))
	} else {
		add("规则服务", false, "规则引擎未就绪")
	}
	add("事件服务", s.Events != nil, "订阅引擎")
	add("告警服务", s.Engine != nil, "告警引擎")
	add("中间件服务", s.Fwd != nil || s.Events != nil, "内部队列与调度")
	if ok, d := probeHealth(ctx, s.Store); ok {
		add("管理数据库", true, d)
	} else {
		add("管理数据库", false, d)
	}
	if ok, d := probeHealth(ctx, s.Logs); ok {
		add("日志存储", true, d)
	} else {
		add("日志存储", false, d)
	}
	add("归档服务", s.Arc != nil, "归档目录")
	if s.Host != nil {
		st := s.Host.Snapshot()
		add("宿主机资源", st.CPUPct < 90 && st.MemPct < 90,
			fmt.Sprintf("CPU %.0f%% / 内存 %.0f%%", st.CPUPct, st.MemPct))
	}
	pass := 0
	for _, c := range checks {
		if c.OK {
			pass++
		}
	}
	s.Store.Audit(ctx, currentUser(r).Username, "system.inspect", clientIP(r),
		map[string]interface{}{"pass": pass, "total": len(checks)})
	ok(w, map[string]interface{}{
		"checks": checks, "pass": pass, "total": len(checks),
		"all_ok": pass == len(checks), "finished_at": time.Now(),
	})
}

// handleServiceRestart 重启平台服务本身。延迟 3 秒执行，让 HTTP 响应先发出去。
func (s *Server) handleServiceRestart(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	if err := scheduleRestart(); err != nil {
		fail(w, http.StatusInternalServerError, "重启指令下发失败："+err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "system.service.restart", clientIP(r), nil)
	ok(w, map[string]interface{}{"message": "服务将在 3 秒后重启，页面会短暂中断，请稍后刷新"})
}

// handleHostPower 关机 / 主机重启：必须提供系统管理员（sudo）密码，校验通过后才执行。
// 密码只经 stdin 传给 sudo，不写入任何日志；指令延迟 8 秒执行，让响应和确认提示先送达前端。
func (s *Server) handleHostPower(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in struct {
		Action   string `json:"action"`   // shutdown | reboot
		Password string `json:"password"` // 系统管理员密码
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	var shellCmd, word string
	switch in.Action {
	case "shutdown":
		shellCmd, word = "/usr/sbin/shutdown -h now", "关机"
	case "reboot":
		shellCmd, word = "/usr/sbin/reboot", "重启主机"
	default:
		fail(w, http.StatusBadRequest, "不支持的操作")
		return
	}
	if strings.TrimSpace(in.Password) == "" {
		fail(w, http.StatusBadRequest, "请输入系统管理员密码")
		return
	}
	// 在同一个 sudo 会话里完成「校验 + 延迟执行」：密码经 stdin 传入，
	// sudo 校验通过后保持 root，sleep 期间不释放，8 秒后执行关机/重启。
	// 密码错误时 sudo 立即失败，据此拒绝操作。
	if err := schedulePower(shellCmd, in.Password); err != nil {
		fail(w, http.StatusForbidden, "系统管理员密码验证失败或指令下发失败，操作已取消")
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "system.host.power", clientIP(r),
		map[string]interface{}{"action": in.Action})
	ok(w, map[string]interface{}{"message": word + "指令已下发，8 秒后执行，系统将中断"})
}

// schedulePower 后台启动一个 sudo 会话：把密码写到临时管道喂给 sudo -S，
// 校验通过后执行 sleep 8 && 关机/重启。若密码错误，sudo 退出码非 0。
// 密码只走进程 stdin，不落盘、不进命令行参数、不记录日志。
func schedulePower(shellCmd, password string) error {
	script := "sleep 8; " + shellCmd
	cmd := exec.Command("sudo", "-S", "-p", "", "sh", "-c", script)
	cmd.Stdin = strings.NewReader(password + "\n")
	cmd.Stdout, cmd.Stderr = nil, nil
	// Start 只负责拉起；密码对错的校验由前端下一轮状态感知，
	// 但为即时反馈，这里同步等待 sudo 完成密码校验阶段（约 0.2s）。
	// 用 Start + 短暂等待而非 Run，是因为 Run 会阻塞到 8 秒后关机完成。
	if err := cmd.Start(); err != nil {
		return err
	}
	// sudo 在读密码后立即执行 sh -c（含 sleep）。这里短暂等待确认进程没因密码错误退出。
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		// 进程在 sleep 结束前就退出 = 密码错误或命令失败。
		return fmt.Errorf("sudo 会话提前退出: %v", err)
	case <-time.After(600 * time.Millisecond):
		// 仍在运行 = 密码已通过，正在 sleep，指令已排定。
		return nil
	}
}

// scheduleRestart 延迟重启服务：延迟后给本进程发 TERM，由 systemd 的 Restart=always 拉起。
// 这条路径不需要 sudo 密码，与 CLI 的 tmlens restart 无 root 降级策略一致。
func scheduleRestart() error {
	go func() {
		time.Sleep(3 * time.Second)
		p, err := os.FindProcess(os.Getpid())
		if err == nil {
			_ = p.Signal(syscall.SIGTERM)
		}
	}()
	return nil
}

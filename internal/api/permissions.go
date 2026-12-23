package api

import (
	"net/http"
	"strings"
)

// 权限点按页面模块划分，每模块 view / operate 两档。
// 这张表是前后端唯一口径：/api/auth/me 把它原样下发给前端做菜单过滤，
// 后端 wrap 用它把 HTTP 请求映射到权限点，避免两边各写一套出现漂移。
type PermissionModule struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	View     string `json:"view"`
	Operate  string `json:"operate"`
}

var permissionModules = []PermissionModule{
	{Code: "overview", Name: "总览", View: "overview.view", Operate: "overview.operate"},
	{Code: "hosts", Name: "主机监控", View: "hosts.view", Operate: "hosts.operate"},
	{Code: "logs", Name: "日志中心", View: "logs.view", Operate: "logs.operate"},
	{Code: "alerts", Name: "告警中心", View: "alerts.view", Operate: "alerts.operate"},
	{Code: "events", Name: "事件中心", View: "events.view", Operate: "events.operate"},
	{Code: "assets", Name: "资产管理", View: "assets.view", Operate: "assets.operate"},
	{Code: "ingest", Name: "接入管理", View: "ingest.view", Operate: "ingest.operate"},
	{Code: "parsers", Name: "解析规则库", View: "parsers.view", Operate: "parsers.operate"},
	{Code: "settings", Name: "平台管理", View: "settings.view", Operate: "settings.operate"},
	{Code: "users", Name: "用户与认证", View: "users.view", Operate: "users.operate"},
	{Code: "roles", Name: "角色管理", View: "roles.view", Operate: "roles.operate"},
}

var allPermissions = func() []string {
	out := []string{}
	for _, m := range permissionModules {
		out = append(out, m.View, m.Operate)
	}
	return out
}()

// routePermission 把 API 路径与方法映射到权限点。
// 读接口要 view，写接口要 operate；auth/me、meta 等公共接口返回空串不校验。
func routePermission(method, path string) string {
	p := strings.TrimPrefix(path, "/api/")
	// 无需模块权限的接口
	switch {
	case strings.HasPrefix(p, "auth/"), strings.HasPrefix(p, "meta"),
		strings.HasPrefix(p, "brand/"), strings.HasPrefix(p, "agent/"),
		strings.HasPrefix(p, "collect/"):
		return ""
	}
	seg := strings.SplitN(p, "/", 2)[0]
	var code string
	switch seg {
	case "overview":
		code = "overview"
	case "hosts":
		code = "hosts"
	case "logs", "log-level-overrides", "asset-rule-adjusts", "syslog":
		code = "logs"
	case "alerts":
		code = "alerts"
	case "events":
		code = "events"
	case "assets", "catalog", "hoststat":
		code = "assets"
	case "ingest", "collect_interfaces":
		code = "ingest"
	case "parsers", "parser-fields":
		code = "parsers"
	case "settings", "license", "scan", "forward", "archive", "data":
		code = "settings"
	case "users":
		code = "users"
	case "roles":
		code = "roles"
	default:
		return ""
	}
	for _, m := range permissionModules {
		if m.Code == code {
			if method == http.MethodGet || method == http.MethodHead {
				return m.View
			}
			return m.Operate
		}
	}
	return ""
}

// hasPermission 判断权限集合是否包含某权限点。admin 凭 '*' 直通。
func hasPermission(perms []string, want string) bool {
	if want == "" {
		return true
	}
	for _, p := range perms {
		if p == "*" || p == want {
			return true
		}
		// 给某模块 operate 时隐含 view，避免角色配置里必须重复勾两项。
		if strings.HasSuffix(p, ".operate") && strings.HasSuffix(want, ".view") &&
			strings.TrimSuffix(p, ".operate") == strings.TrimSuffix(want, ".view") {
			return true
		}
	}
	return false
}

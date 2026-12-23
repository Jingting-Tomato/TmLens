package api

import "testing"

func TestRoutePermissionMapping(t *testing.T) {
	cases := []struct{ method, path, want string }{
		{"GET", "/api/logs", "logs.view"},
		{"POST", "/api/logs/import", "logs.operate"},
		{"GET", "/api/hosts/abc", "hosts.view"},
		{"DELETE", "/api/hosts/abc", "hosts.operate"},
		{"GET", "/api/users", "users.view"},
		{"PUT", "/api/users/1", "users.operate"},
		{"GET", "/api/roles", "roles.view"},
		{"POST", "/api/auth/login", ""},
		{"GET", "/api/meta", ""},
	}
	for _, c := range cases {
		if got := routePermission(c.method, c.path); got != c.want {
			t.Errorf("%s %s => %q, want %q", c.method, c.path, got, c.want)
		}
	}
}

func TestHasPermission(t *testing.T) {
	if !hasPermission([]string{"*"}, "users.operate") {
		t.Error("admin 通配符应通过")
	}
	if !hasPermission([]string{"logs.operate"}, "logs.view") {
		t.Error("operate 应隐含 view")
	}
	if hasPermission([]string{"logs.view"}, "logs.operate") {
		t.Error("view 不能操作")
	}
	if hasPermission([]string{"logs.view"}, "users.view") {
		t.Error("跨模块不能通过")
	}
}

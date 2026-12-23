package notify

import (
	"strings"
	"testing"

	"github.com/loglens/loglens/internal/store"
)

func TestTemplateForPriority(t *testing.T) {
	globals := map[string]store.NotifyTemplate{
		"email": {Protocol: "email", Template: "全局 {title}", Subject: "全局主题 {title}"},
	}
	p := &store.NotifyPolicy{
		Template:  "旧版 {title}",
		Templates: map[string]string{"email": "策略 {title}"},
	}
	body, subject := TemplateFor(p, "email", globals)
	if body != "策略 {title}" || subject != "全局主题 {title}" {
		t.Fatalf("策略模板应覆盖全局：body=%q subject=%q", body, subject)
	}

	body, subject = TemplateFor(p, "sms", globals)
	if body != "旧版 {title}" || subject != "" {
		t.Fatalf("未配置协议应退回旧版单模板：body=%q subject=%q", body, subject)
	}

	p.Template = ""
	p.Templates = nil
	body, subject = TemplateFor(p, "email", globals)
	if body != "全局 {title}" || subject != "全局主题 {title}" {
		t.Fatalf("策略未配置应使用全局模板：body=%q subject=%q", body, subject)
	}

	body, _ = TemplateFor(&store.NotifyPolicy{}, "webhook", nil)
	if body != "[TmLens][{level}] {title}\n主机：{host}\n{content}" {
		t.Fatalf("应使用内置默认模板：%q", body)
	}
}

func TestRenderPlaceholders(t *testing.T) {
	m := Message{Title: "登录失败", Severity: "high", Level: 5, Host: "fw-01", Content: "admin 失败", Source: "alert", URL: "http://x/alerts/1"}
	out := Render("{title}|{level}|{severity}|{host}|{content}|{source}|{url}", m)
	if !strings.Contains(out, "L5|HIGH|fw-01|admin 失败|alert|http://x/alerts/1") {
		t.Fatalf("占位符渲染错误：%q", out)
	}
}

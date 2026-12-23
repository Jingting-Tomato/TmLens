package notify

import (
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// 外发协议清单，API 校验和前端选项都以此为准。
var Protocols = []string{"email", "sms", "wecom", "dingtalk", "webhook"}

func IsProtocol(s string) bool {
	for _, p := range Protocols {
		if p == s {
			return true
		}
	}
	return false
}

// DefaultTemplate 给每种协议一套合适的默认文案。短信短、机器人分行、
// Webhook 的正文会作为 JSON 的 content 字段，邮件主题单独渲染。
func DefaultTemplate(protocol string) (body, subject string) {
	switch protocol {
	case "sms":
		return "【TmLens】{level} {title}；主机：{host}；{content}", ""
	case "wecom", "dingtalk":
		return "【TmLens {level}】{title}\n主机：{host}\n{content}\n{source} · {time}", ""
	case "webhook":
		return "[TmLens][{level}] {title}\n主机：{host}\n{content}", ""
	case "email":
		return "[TmLens][{level}] {title}\n主机：{host}\n{content}\n{source} · {time}",
			"[TmLens][{level}] {title}"
	default:
		return "[TmLens][{level}] {title}\n主机：{host}\n{content}\n{source} · {time}", ""
	}
}

// TemplateFor 解析一条外送实际用的模板，优先级：
// 策略按协议覆盖 > 策略旧版单模板 > 外发配置的协议默认模板 > 内置默认。
// 邮件主题单独取协议默认主题（策略模板只覆盖正文）。
func TemplateFor(p *store.NotifyPolicy, protocol string, globals map[string]store.NotifyTemplate) (body, subject string) {
	if p != nil {
		body = strings.TrimSpace(p.Templates[protocol])
		if body == "" {
			body = strings.TrimSpace(p.Template)
		}
	}
	if g, ok := globals[protocol]; ok {
		if body == "" {
			body = strings.TrimSpace(g.Template)
		}
		subject = strings.TrimSpace(g.Subject)
	}
	if body == "" {
		body, subject = DefaultTemplate(protocol)
	}
	if subject == "" {
		_, subject = DefaultTemplate(protocol)
	}
	return body, subject
}

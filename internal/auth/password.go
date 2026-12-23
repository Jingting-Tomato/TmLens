package auth

import (
	"regexp"
	"strings"
	"unicode"
)

// PasswordPolicy 密码复杂度策略，全部可在「用户与认证 → 安全策略」里调整。
type PasswordPolicy struct {
	MinLength      int  `json:"min_length"`
	RequireUpper   bool `json:"require_upper"`
	RequireLower   bool `json:"require_lower"`
	RequireDigit   bool `json:"require_digit"`
	RequireSymbol  bool `json:"require_symbol"`
	RejectUserName bool `json:"reject_username"`
}

func DefaultPasswordPolicy() PasswordPolicy {
	return PasswordPolicy{MinLength: 8, RequireDigit: true, RejectUserName: true}
}

var symbolRE = regexp.MustCompile(`[^A-Za-z0-9]`)

// CheckPasswordPolicy 返回中文错误说明，空串表示通过。
func CheckPasswordPolicy(pw, username string, p PasswordPolicy) string {
	if p.MinLength < 4 {
		p.MinLength = 4
	}
	if len([]rune(pw)) < p.MinLength {
		return "密码长度不能少于 " + itoa(p.MinLength) + " 位"
	}
	// bcrypt 只接受 72 字节以内的密码；超出时 GenerateFromPassword 会报错。
	// 提前拦住，避免各调用方拿到空 hash 把账号写成不可登录状态。
	if len([]byte(pw)) > 72 {
		return "密码过长：最多 72 字节（约 24 个汉字或 72 个英文字符）"
	}
	var upper, lower, digit bool
	for _, r := range pw {
		switch {
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsLower(r):
			lower = true
		case unicode.IsDigit(r):
			digit = true
		}
	}
	if p.RequireUpper && !upper {
		return "密码需包含大写字母"
	}
	if p.RequireLower && !lower {
		return "密码需包含小写字母"
	}
	if p.RequireDigit && !digit {
		return "密码需包含数字"
	}
	if p.RequireSymbol && !symbolRE.MatchString(pw) {
		return "密码需包含特殊字符"
	}
	if p.RejectUserName && username != "" && strings.Contains(strings.ToLower(pw), strings.ToLower(username)) {
		return "密码不能包含账号名"
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

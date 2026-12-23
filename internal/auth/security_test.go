package auth

import (
	"testing"
	"time"
)

func TestTOTPCodeMatchesGoogleAuthenticator(t *testing.T) {
	// RFC 6238 附录 B 的标准测试向量（SHA1，30 秒步长；标准是 8 位，这里取 6 位动态口令）
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
	}
	for _, c := range cases {
		got := TOTPCode(secret, time.Unix(c.unix, 0))
		if got != c.want {
			t.Errorf("unix=%d got=%s want=%s", c.unix, got, c.want)
		}
	}
}

func TestVerifyTOTPDrift(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil || len(secret) != 32 {
		t.Fatalf("生成密钥失败: %v len=%d", err, len(secret))
	}
	nowCode := TOTPCode(secret, time.Now())
	if !VerifyTOTP(secret, nowCode) {
		t.Fatal("当前时间窗验证码应通过")
	}
	prev := TOTPCode(secret, time.Now().Add(-30*time.Second))
	if !VerifyTOTP(secret, prev) {
		t.Error("前一个时间窗应允许 30 秒时钟偏差")
	}
	if VerifyTOTP(secret, "0000000") || VerifyTOTP(secret, "abcdef") {
		t.Error("非 6 位数字不应通过")
	}
}

func TestPasswordPolicy(t *testing.T) {
	p := PasswordPolicy{MinLength: 10, RequireUpper: true, RequireLower: true, RequireDigit: true, RequireSymbol: true, RejectUserName: true}
	cases := []struct {
		pw, user, want string
	}{
		{"Abcdef123!", "alice", ""},
		{"abcdef123!", "alice", "大写字母"},
		{"Abcdefghij", "alice", "数字"},
		{"Alice12345!", "alice", "账号名"},
		{"Ab1!", "alice", "长度"},
		{"Abcdef123!" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "alice", "过长"},
	}
	for _, c := range cases {
		msg := CheckPasswordPolicy(c.pw, c.user, p)
		if c.want == "" && msg != "" {
			t.Errorf("%q 应通过，实际 %s", c.pw, msg)
		}
		if c.want != "" && (msg == "" || !contains(msg, c.want)) {
			t.Errorf("%q 应失败含 %q，实际 %q", c.pw, c.want, msg)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

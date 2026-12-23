package syslogd

import (
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestIsJunkPayload(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("<134>Dec 08 10:00:00 fw01 kernel: 管理员登录成功"))
	cases := []struct {
		name string
		in   string
		junk bool
	}{
		{"rfc3164", "<134>Dec 08 10:00:00 host app[123]: hello world", false},
		{"rfc5424", "<34>1 2026-12-08T10:00:00.000Z host app - - - msg", false},
		{"json line", `{"level":"info","msg":"started","addr":"0.0.0.0:8080"}`, false},
		{"gbk legacy", string(gbk), false},
		{"http probe", "HEAD / HTTP/1.0\r\nHost: localhost\r\n\r\n", true},
		{"nul bytes", "\x00\x01\x02abc", true},
		{"binary garbage", "\xef\xbf\xbd\x01\x7f\xc3\x28\x8f\x02HEAD / HTTP/1.0\x00\x11", true},
		{"random bytes", "\xa3\x91\xb2\xc4\xd5\xe6\x01\x0e\x1f\x8a\xff\xfe\x70", true},
	}
	for _, c := range cases {
		if got := IsJunkPayload(c.in); got != c.junk {
			t.Errorf("%s: IsJunkPayload=%v want %v", c.name, got, c.junk)
		}
	}
}

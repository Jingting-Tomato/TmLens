package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// TOTP（RFC 6238）：与 Google Authenticator / 微软验证器 / 1Password 兼容。
// 只用标准库实现，避免为一个 6 位数字引入第三方依赖。

var totpAlphabet = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateTOTPSecret 生成 160bit 密钥，返回 Base32 文本。
func GenerateTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return totpAlphabet.EncodeToString(b), nil
}

// TOTPCode 计算指定时刻的 6 位动态口令。
func TOTPCode(secret string, at time.Time) string {
	key, err := totpAlphabet.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return ""
	}
	counter := uint64(at.Unix() / 30)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(buf[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", bin%1000000)
}

// VerifyTOTP 校验 6 位口令，允许前后各 1 个时间窗（±30 秒）的时间偏差。
func VerifyTOTP(secret, code string) bool {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return false
		}
	}
	now := time.Now()
	for _, drift := range []int{-1, 0, 1} {
		if subtleEqual(TOTPCode(secret, now.Add(time.Duration(drift)*30*time.Second)), code) {
			return true
		}
	}
	return false
}

func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var d byte
	for i := range a {
		d |= a[i] ^ b[i]
	}
	return d == 0
}

// TOTPURI 生成 otpauth:// 链接，前端据此渲染二维码。
func TOTPURI(secret, username, issuer string) string {
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	label := fmt.Sprintf("%s:%s", issuer, username)
	return "otpauth://totp/" + url.PathEscape(label) + "?" + q.Encode()
}

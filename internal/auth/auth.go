package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

type Manager struct {
	secret []byte
	ttl    time.Duration
}

func New(secret string, ttl time.Duration) *Manager {
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	return &Manager{secret: []byte(secret), ttl: ttl}
}

type Claims struct {
	UserID   int64  `json:"uid"`
	Username string `json:"usr"`
	Role     string `json:"role"`
	Purpose  string `json:"purpose,omitempty"` // totp：二阶段验证码令牌，不能当登录令牌用
	jwt.RegisteredClaims
}

// 二阶段令牌的用途。同一枚 challenge 只能用在它被签发的那一步上，
// 避免「拿动态码阶段的令牌去走绑定阶段」这类越权。
const (
	PurposeTOTP       = "totp"        // 已绑定，登录时校验动态口令
	PurposeTOTPBind   = "totp_bind"   // 未绑定，登录时先扫码绑定再放行
	PurposePwdChange  = "pwd_change"  // 出厂默认密码，首次登录先强制改密
)

// IssueChallenge 下发只用于 TOTP 二阶段的短时效令牌（5 分钟）。
func (m *Manager) IssueChallenge(userID int64) (string, error) {
	return m.IssueChallengeFor(userID, PurposeTOTP)
}

// IssueChallengeFor 按用途签发二阶段令牌。
func (m *Manager) IssueChallengeFor(userID int64, purpose string) (string, error) {
	if purpose == "" {
		purpose = PurposeTOTP
	}
	c := Claims{
		UserID: userID, Purpose: purpose,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "loglens",
			// 绑定阶段要开验证器 App、扫码、输码，给 10 分钟；校验动态码只需 5 分钟。
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(challengeTTL(purpose))),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(m.secret)
}

func challengeTTL(purpose string) time.Duration {
	if purpose == PurposeTOTPBind {
		return 10 * time.Minute
	}
	return 5 * time.Minute
}

// ParseChallenge 校验并解析二阶段令牌（仅接受动态码用途，保持旧行为）。
func (m *Manager) ParseChallenge(token string) (*Claims, error) {
	return m.ParseChallengeFor(token, PurposeTOTP)
}

// ParseChallengeFor 校验并解析指定用途的二阶段令牌。
func (m *Manager) ParseChallengeFor(token string, purposes ...string) (*Claims, error) {
	c, err := m.Parse(token)
	if err != nil {
		return nil, err
	}
	for _, p := range purposes {
		if c.Purpose == p {
			return c, nil
		}
	}
	return nil, errors.New("令牌用途不正确")
}

func (m *Manager) Issue(userID int64, username, role string) (string, time.Time, error) {
	exp := time.Now().Add(m.ttl)
	c := Claims{
		UserID: userID, Username: username, Role: role,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   username,
			Issuer:    "loglens",
			ExpiresAt: jwt.NewNumericDate(exp),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(m.secret)
	return tok, exp, err
}

func (m *Manager) Parse(token string) (*Claims, error) {
	c := &Claims{}
	t, err := jwt.ParseWithClaims(token, c, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("签名算法不支持")
		}
		return m.secret, nil
	})
	if err != nil {
		return nil, err
	}
	if !t.Valid {
		return nil, errors.New("token 无效")
	}
	return c, nil
}

func HashPassword(p string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(p), bcrypt.DefaultCost)
	return string(b), err
}

func CheckPassword(hash, p string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(p)) == nil
}

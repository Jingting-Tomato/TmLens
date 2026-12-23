// Package license 实现基于 Ed25519 签名的授权文件校验。
//
// 商业版流程：私钥离线保存（仅授权方持有），用 licensegen 签发 .lic 许可文件；
// 客户把 .lic 文件上传到平台，平台用内置公钥验签，通过后按 claims 放开主机数等限制。
// 没有 .lic 许可文件时自动按社区版运行（50 台资产上限，在线 30 天 / 离线 60 天）。
package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	EditionCommunity  = "community" // 社区版：默认，50 台资产，不开放新增订阅
	EditionDev        = "dev"       // 研发授权：界面只显示「研发授权」，不显示公司名称
	EditionTrial      = "trial"     // 试用授权
	EditionEnterprise = "enterprise" // 企业版
	EditionFlagship   = "flagship"   // 旗舰版
	CommunityMaxHosts = 50

	// 社区版留存上限：在线日志 30 天，离线归档 60 天；其它授权不限制。
	CommunityOnlineMaxDays  = 30
	CommunityOfflineMaxDays = 60

	// 功能位：许可签发时勾选，决定商业能力是否可用。
	FeatureCustomBrand = "custom_brand" // 允许自定义品牌外观（平台名称/Logo/登录图/背景）

	// 技术支持等级：许可里除了授权额度，还要写清包含什么支持服务。
	SupportNone     = "none"     // 不含技术支持
	SupportStandard = "standard" // 标准支持：工作日 5×8 邮件/电话
	SupportPremium  = "premium"  // 优先支持：7×24 响应
	SupportOnsite   = "onsite"   // 现场支持
)

type Claims struct {
	Edition   string   `json:"edition"`
	Customer  string   `json:"customer"`
	MaxHosts  int      `json:"max_hosts"`
	Features  []string `json:"features"`
	IssuedAt  string   `json:"issued_at"`
	ExpiresAt string   `json:"expires_at,omitempty"`
	LicenseID string   `json:"license_id,omitempty"`
	// 序列号与机器码仅作记录：序列号是给客户报的短号，机器码是完整指纹。
	// 用 omitempty 保证老许可（无这两个字段）验签字节不变。
	SerialNumber string `json:"serial_number,omitempty"`
	MachineCode  string `json:"machine_code,omitempty"`
	// 技术支持：等级 + 支持服务截止日（可与授权有效期不同，常见是授权 1 年、支持 1 年）
	SupportLevel string `json:"support_level,omitempty"`
	SupportUntil string `json:"support_until,omitempty"`
	Signature    string `json:"signature"`
}

// payload 是参与签名的部分（不含 signature 字段），字段顺序固定以保证序列化稳定。
type payload struct {
	Edition      string   `json:"edition"`
	Customer     string   `json:"customer"`
	MaxHosts     int      `json:"max_hosts"`
	Features     []string `json:"features"`
	IssuedAt     string   `json:"issued_at"`
	ExpiresAt    string   `json:"expires_at,omitempty"`
	LicenseID    string   `json:"license_id,omitempty"`
	SerialNumber string   `json:"serial_number,omitempty"`
	MachineCode  string   `json:"machine_code,omitempty"`
	SupportLevel string   `json:"support_level,omitempty"`
	SupportUntil string   `json:"support_until,omitempty"`
}

func (c *Claims) payloadBytes() []byte {
	b, _ := json.Marshal(payload{
		Edition: c.Edition, Customer: c.Customer, MaxHosts: c.MaxHosts,
		Features: c.Features, IssuedAt: c.IssuedAt, ExpiresAt: c.ExpiresAt, LicenseID: c.LicenseID,
		SerialNumber: c.SerialNumber, MachineCode: c.MachineCode,
		SupportLevel: c.SupportLevel, SupportUntil: c.SupportUntil,
	})
	return b
}

func (c *Claims) Expired() bool {
	if c.ExpiresAt == "" {
		return false
	}
	t, err := time.Parse("2006-01-02", c.ExpiresAt)
	if err != nil {
		return true
	}
	return time.Now().After(t.Add(24 * time.Hour))
}

// SupportExpired 判断技术支持是否已过期（未填写截止日视为长期）。
func (c *Claims) SupportExpired() bool {
	if c.SupportUntil == "" {
		return false
	}
	t, err := time.Parse("2006-01-02", c.SupportUntil)
	if err != nil {
		return true
	}
	return time.Now().After(t.Add(24 * time.Hour))
}

// SupportActive 判断当前许可是否处在有效期内的服务支持。
// 服务支持覆盖远程协助、规则库与解析适配；版本升级已对社区版开放，不受此限制。
func (m *Manager) SupportActive() (bool, string) {
	c := m.Current()
	if c.SupportLevel == "" || c.SupportLevel == SupportNone {
		return false, "当前许可不含服务支持"
	}
	if c.SupportExpired() {
		return false, fmt.Sprintf("服务支持已于 %s 到期", c.SupportUntil)
	}
	return true, ""
}

// SupportName 返回技术支持等级的中文名，供界面与导出文件共用。
func SupportName(level string) string {
	switch level {
	case SupportStandard:
		return "标准技术支持（工作日 5×8）"
	case SupportPremium:
		return "优先技术支持（7×24）"
	case SupportOnsite:
		return "现场技术支持"
	case SupportNone, "":
		return "不含技术支持"
	default:
		return level
	}
}

func (c *Claims) HasFeature(f string) bool {
	for _, v := range c.Features {
		if v == f || v == "*" {
			return true
		}
	}
	return false
}

// AllowCustomBrand 判断当前许可是否包含「自定义品牌外观」能力。
// 社区版和未勾选该功能的许可都不允许开启品牌编辑开关。
func (m *Manager) AllowCustomBrand() bool {
	return m.Current().HasFeature(FeatureCustomBrand)
}

func Community() *Claims {
	return &Claims{
		Edition:  EditionCommunity,
		Customer: "社区版",
		MaxHosts: CommunityMaxHosts,
		Features: []string{"logs", "metrics", "alerts", "scan", "retention_30d", "offline_retention_60d"},
		IssuedAt: time.Now().Format("2006-01-02"),
		// 社区版不含技术支持，界面显式展示，避免客户以为「免费版也有服务」
		SupportLevel: SupportNone,
	}
}

// SupportNone 等级常量等见下；LegacyLicensePath 是早期部署的许可位置，
// /etc/loglens 属 root 时服务写不进去，现在默认放数据目录，但读的时候要兼容老文件。
const LegacyLicensePath = "/etc/loglens/license.json"

type Manager struct {
	mu      sync.RWMutex
	pubKeys []ed25519.PublicKey
	current *Claims
	licPath string
	// Reason 记录最近一次授权加载的结果，用于界面提示
	Reason string
}

// New 读取公钥与已有授权文件。pubKeys 可来自内置常量或多文件。
func New(pubKeys []string, licPath string) *Manager {
	m := &Manager{current: Community(), licPath: licPath, Reason: "未安装商业授权，当前为社区版"}
	for _, k := range pubKeys {
		if pk, err := parsePubKey(k); err == nil {
			m.pubKeys = append(m.pubKeys, pk)
		}
	}
	if len(m.pubKeys) == 0 {
		m.Reason = "未配置授权公钥，仅支持社区版"
	}
	// 先看当前路径，再兼容早期的 /etc/loglens/license.json
	paths := []string{}
	if licPath != "" {
		paths = append(paths, licPath)
	}
	if licPath != LegacyLicensePath {
		paths = append(paths, LegacyLicensePath)
	}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		c, err := m.Verify(data)
		if err != nil {
			if m.Reason == "未安装商业授权，当前为社区版" {
				m.Reason = "授权文件无效：" + err.Error()
			}
			continue
		}
		m.current = c
		m.Reason = "商业授权校验通过"
		// 老路径读到的许可搬一份到新路径，避免下次还要靠兼容逻辑
		if p != licPath && licPath != "" {
			if err := os.MkdirAll(dirOf(licPath), 0o755); err == nil {
				if err := os.WriteFile(licPath, data, 0o644); err == nil {
					_ = os.Remove(p)
				}
			}
		}
		break
	}
	return m
}

func parsePubKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("空公钥")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return ed25519.PublicKey(b), nil
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return ed25519.PublicKey(b), nil
	}
	return nil, errors.New("公钥格式不正确")
}

func (m *Manager) Verify(data []byte) (*Claims, error) {
	var c Claims
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("不是合法的授权文件: %w", err)
	}
	if c.Signature == "" {
		return nil, errors.New("缺少签名")
	}
	sig, err := base64.StdEncoding.DecodeString(c.Signature)
	if err != nil {
		return nil, errors.New("签名编码错误")
	}
	ok := false
	for _, pk := range m.pubKeys {
		if ed25519.Verify(pk, c.payloadBytes(), sig) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, errors.New("签名校验失败（授权文件可能被篡改或非本平台签发）")
	}
	if c.Expired() {
		return nil, errors.New("授权已过期")
	}
	if c.Edition == "" {
		c.Edition = EditionCommunity
	}
	if c.MaxHosts <= 0 && c.Edition == EditionCommunity {
		c.MaxHosts = CommunityMaxHosts
	}
	if c.Edition == EditionCommunity && c.MaxHosts > CommunityMaxHosts {
		c.MaxHosts = CommunityMaxHosts
	}
	return &c, nil
}

func (m *Manager) Current() *Claims {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := *m.current
	return &c
}

// DowngradeIfExpired 检查当前授权是否已到期：到期则按社区版口径运行（只改内存，
// 不删许可文件——下次重启 Verify 同样会因过期拒绝加载，行为一致）。
// 返回 true 表示本次触发了降级，调用方应据此收敛资产额度与留存配置。
func (m *Manager) DowngradeIfExpired() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current.Edition == EditionCommunity || !m.current.Expired() {
		return false
	}
	m.current = Community()
	m.Reason = "授权已到期，已回退社区版"
	return true
}

func (m *Manager) Apply(data []byte) (*Claims, error) {
	c, err := m.Verify(data)
	if err != nil {
		return nil, err
	}
	// 先落盘再改内存：写失败必须让调用方知道，否则「导入成功、重启又变社区版」
	if m.licPath != "" {
		if err := os.MkdirAll(dirOf(m.licPath), 0o755); err != nil {
			return nil, fmt.Errorf("许可目录不可写: %w", err)
		}
		if err := os.WriteFile(m.licPath, data, 0o644); err != nil {
			return nil, fmt.Errorf("保存许可文件失败: %w", err)
		}
	}
	m.mu.Lock()
	m.current = c
	m.Reason = "授权已更新：" + EditionName(c.Edition)
	m.mu.Unlock()
	return c, nil
}

// Clear 清除已安装的许可并回到社区版。
// 资产数超过社区版上限时也允许清除（降级是客户权利），由调用方负责提示后续影响。
func (m *Manager) Clear() error {
	m.mu.Lock()
	m.current = Community()
	m.Reason = "许可已清除，当前为社区版"
	m.mu.Unlock()
	// 老部署的许可可能放在 /etc/loglens 下，一并删掉，免得重启又被读回来
	for _, p := range []string{m.licPath, LegacyLicensePath} {
		if p == "" {
			continue
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("删除许可文件失败: %w", err)
		}
	}
	return nil
}

func (m *Manager) CanAddHost(current int) (bool, string) {
	c := m.Current()
	if current >= c.MaxHosts {
		hint := "请申请更高额度的许可"
		if c.Edition == EditionCommunity {
			hint = "导入授权可提升上限"
		}
		return false, fmt.Sprintf("当前%s最多支持 %d 台资产（已接入 %d 台），%s",
			EditionName(c.Edition), c.MaxHosts, current, hint)
	}
	return true, ""
}

// EditionName 是授权类型的唯一中文名口径，API / CLI / 提示语共用。
func EditionName(e string) string {
	switch strings.ToLower(strings.TrimSpace(e)) {
	case EditionDev:
		return "研发授权"
	case EditionTrial:
		return "试用授权"
	case EditionEnterprise:
		return "企业版"
	case EditionFlagship:
		return "旗舰版"
	case EditionCommunity, "":
		return "社区版"
	default:
		return e
	}
}

// ShowCustomer 控制界面是否展示许可里的公司名称：研发授权只显示「研发授权」。
func ShowCustomer(e string) bool {
	return strings.ToLower(strings.TrimSpace(e)) != EditionDev
}

// RetentionLimits 返回当前授权的在线/离线留存天数上限，0 表示不受授权限制。
func (m *Manager) RetentionLimits() (int, int) {
	if m.Current().Edition == EditionCommunity {
		return CommunityOnlineMaxDays, CommunityOfflineMaxDays
	}
	return 0, 0
}

// ClampRetention 按授权收紧留存天数：社区版在线最多 30 天、离线最多 60 天，
// 其它授权原样返回。传 0 只用于取上限以外的场景（比如只收紧单项）。
func ClampRetention(edition string, online, offline int) (int, int) {
	if strings.ToLower(strings.TrimSpace(edition)) == EditionCommunity || strings.TrimSpace(edition) == "" {
		if online > CommunityOnlineMaxDays {
			online = CommunityOnlineMaxDays
		}
		if offline > CommunityOfflineMaxDays {
			offline = CommunityOfflineMaxDays
		}
	}
	return online, offline
}

func dirOf(p string) string {
	i := strings.LastIndexAny(p, "/\\")
	if i <= 0 {
		return "."
	}
	return p[:i]
}

// Sign 用于 licensegen：对 claims 计算签名。
func Sign(priv ed25519.PrivateKey, c *Claims) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, c.payloadBytes()))
}

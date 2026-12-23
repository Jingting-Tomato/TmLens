package license

import (
	"testing"
	"time"
)

func TestEditionName(t *testing.T) {
	cases := map[string]string{
		"":           "社区版",
		"community":  "社区版",
		"dev":        "研发授权",
		"trial":      "试用授权",
		"enterprise": "企业版",
		"flagship":   "旗舰版",
	}
	for in, want := range cases {
		if got := EditionName(in); got != want {
			t.Errorf("EditionName(%q) = %q, want %q", in, got, want)
		}
	}
	if ShowCustomer("dev") {
		t.Error("研发授权不应显示公司名称")
	}
	if !ShowCustomer("enterprise") {
		t.Error("企业版应显示公司名称")
	}
}

func TestCommunityQuotaAndRetention(t *testing.T) {
	c := Community()
	if c.MaxHosts != 50 {
		t.Errorf("社区版资产上限 = %d, want 50", c.MaxHosts)
	}
	if c.Edition != EditionCommunity {
		t.Errorf("默认授权 = %q, want community", c.Edition)
	}

	online, offline := ClampRetention(EditionCommunity, 365, 900)
	if online != 30 || offline != 60 {
		t.Errorf("社区版留存上限 = %d/%d, want 30/60", online, offline)
	}
	online, offline = ClampRetention(EditionFlagship, 365, 900)
	if online != 365 || offline != 900 {
		t.Errorf("旗舰版留存不应被收紧，得到 %d/%d", online, offline)
	}
}

// TestDowngradeIfExpired 覆盖运行中的授权到期：到期后按社区版口径运行，
// 只触发一次降级；社区版与未到期授权不受影响。
func TestDowngradeIfExpired(t *testing.T) {
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")

	m := &Manager{current: &Claims{
		Edition: EditionEnterprise, MaxHosts: 500, ExpiresAt: yesterday,
	}, licPath: "/nonexistent/license.json"}
	if !m.DowngradeIfExpired() {
		t.Fatal("到期授权应触发降级")
	}
	if c := m.Current(); c.Edition != EditionCommunity || c.MaxHosts != CommunityMaxHosts {
		t.Errorf("降级后应按社区版运行，得到 %s/%d", c.Edition, c.MaxHosts)
	}
	if m.DowngradeIfExpired() {
		t.Error("降级只应触发一次")
	}

	m2 := &Manager{current: &Claims{Edition: EditionEnterprise, MaxHosts: 500, ExpiresAt: tomorrow}}
	if m2.DowngradeIfExpired() {
		t.Error("未到期授权不应降级")
	}
	m3 := &Manager{current: Community()}
	if m3.DowngradeIfExpired() {
		t.Error("社区版不应重复降级")
	}
}

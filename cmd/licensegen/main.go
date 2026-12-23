// licensegen 是授权签发工具（授权方内部使用，私钥务必离线保存）。
//
//	生成密钥对： loglens-licensegen -genkey -key-dir ./keys
//	签发商业授权：loglens-licensegen -key ./keys/private.pem -customer "某某公司" -max-hosts 200 -days 365 \
//	    -serial TML8F3K2Q7M -machine-code 7FE0-CE3B-4B9C-BC35 -support standard -out license.lic
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/license"
)

func main() {
	var (
		genKey   = flag.Bool("genkey", false, "生成 Ed25519 密钥对")
		keyDir   = flag.String("key-dir", "./keys", "密钥输出目录")
		keyPath  = flag.String("key", "./keys/private.pem", "私钥文件")
		customer = flag.String("customer", "", "客户名称")
		edition  = flag.String("edition", license.EditionEnterprise, "版本：dev（研发授权）/ trial（试用授权）/ enterprise（企业版）/ flagship（旗舰版）")
		maxHosts = flag.Int("max-hosts", 100, "授权主机数上限，0 表示不限")
		days     = flag.Int("days", 365, "有效天数，0 表示永久")
		features = flag.String("features", "*", "功能列表，逗号分隔，* 表示全部")
		customBrand = flag.Bool("custom-brand", false, "允许客户自定义品牌外观（平台名称/Logo/登录图/背景）")
		out      = flag.String("out", "license.lic", "授权文件输出路径")
		licID    = flag.String("license-id", "", "授权编号（可选）")
		serial   = flag.String("serial", "", "客户序列号（可选，从申请文件带入，仅作记录）")
		machine  = flag.String("machine-code", "", "客户机器码（可选，从申请文件带入，仅作记录）")
		support  = flag.String("support", license.SupportStandard,
			"技术支持等级：standard（5×8）/ premium（7×24）/ onsite（现场）/ none（不含）")
		supportUntil = flag.String("support-until", "",
			"技术支持截止日 YYYY-MM-DD（默认与授权到期日一致，永久授权则留空）")
	)
	flag.Parse()

	if *genKey {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			log.Fatalf("生成密钥失败: %v", err)
		}
		if err := os.MkdirAll(*keyDir, 0o700); err != nil {
			log.Fatalf("创建目录失败: %v", err)
		}
		privDER, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			log.Fatalf("编码私钥失败: %v", err)
		}
		privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})
		privFile := filepath.Join(*keyDir, "private.pem")
		pubFile := filepath.Join(*keyDir, "public.txt")
		if err := os.WriteFile(privFile, privPEM, 0o600); err != nil {
			log.Fatalf("写入私钥失败: %v", err)
		}
		pubB64 := base64.StdEncoding.EncodeToString(pub)
		if err := os.WriteFile(pubFile, []byte(pubB64+"\n"), 0o644); err != nil {
			log.Fatalf("写入公钥失败: %v", err)
		}
		fmt.Printf("密钥对已生成：\n  私钥（离线保存，切勿分发）: %s\n  公钥（部署到服务端 /etc/loglens/license.pub）: %s\n  公钥内容: %s\n",
			privFile, pubFile, pubB64)
		return
	}

	// 研发授权界面只显示「研发授权」，不展示公司名称，因此签发时也不强制填。
	if *customer == "" && !strings.EqualFold(strings.TrimSpace(*edition), license.EditionDev) {
		log.Fatal("请用 -customer 指定客户名称")
	}
	priv, err := loadPrivateKey(*keyPath)
	if err != nil {
		log.Fatalf("读取私钥失败: %v", err)
	}

	lv := strings.ToLower(strings.TrimSpace(*support))
	if lv == "" || lv == "none" {
		lv = ""
	}
	feats := splitList(*features)
	// 勾选「自定义品牌外观」时把功能位写进许可；-features * 本来就含全部能力。
	if *customBrand && !containsFeature(feats, license.FeatureCustomBrand) && !containsFeature(feats, "*") {
		feats = append(feats, license.FeatureCustomBrand)
	}
	claims := &license.Claims{
		Edition:      *edition,
		Customer:     *customer,
		MaxHosts:     *maxHosts,
		Features:     feats,
		IssuedAt:     time.Now().Format("2006-01-02"),
		LicenseID:    *licID,
		SerialNumber: strings.TrimSpace(*serial),
		MachineCode:  strings.TrimSpace(*machine),
		SupportLevel: lv,
	}
	if *days > 0 {
		claims.ExpiresAt = time.Now().AddDate(0, 0, *days).Format("2006-01-02")
	}
	// 支持期默认跟授权期走：商业授权的习惯是「授权 1 年、支持也 1 年」。
	if lv != "" {
		claims.SupportUntil = strings.TrimSpace(*supportUntil)
		if claims.SupportUntil == "" {
			claims.SupportUntil = claims.ExpiresAt
		}
	}
	claims.Signature = license.Sign(priv, claims)

	b, _ := json.MarshalIndent(claims, "", "  ")
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		log.Fatalf("写入授权文件失败: %v", err)
	}
	fmt.Printf("授权文件已生成: %s\n  客户: %s\n  版本: %s\n  主机上限: %d\n  到期: %s\n  序列号: %s\n  机器码: %s\n  自定义品牌外观: %s\n  技术支持: %s（%s）\n",
		*out, orNone(claims.Customer), license.EditionName(claims.Edition), claims.MaxHosts, orForever(claims.ExpiresAt),
		orNone(claims.SerialNumber), orNone(claims.MachineCode),
		map[bool]string{true: "允许", false: "不允许"}[claims.HasFeature(license.FeatureCustomBrand)],
		license.SupportName(claims.SupportLevel), orForever(claims.SupportUntil))
}

func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, fmt.Errorf("不是合法的 PEM 文件")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("私钥类型不是 Ed25519")
	}
	return priv, nil
}

func splitList(s string) []string {
	out := []string{}
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func containsFeature(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func orNone(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func orForever(s string) string {
	if s == "" {
		return "永久"
	}
	return s
}

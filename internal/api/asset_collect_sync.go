package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loglens/loglens/internal/store"
)

// 资产台账里配置的 API / Kafka 采集项，保存时必须真正落成「采集管理」里的接口/采集源，
// 否则前端那句「接口在采集管理里真实创建」就是空话，用户拿到的是一个推不进日志的假地址。
// 本文件负责在资产 create/update 时做这件事，并把生成的接口 ID、token、推送地址回写到
// collect_items 的配置里，让重新打开资产时也能看到并复制真实地址。

// jsonInt 从 JSON 解析出来的 map 里取整数（数字通常是 float64）。
func jsonInt(m map[string]interface{}, key string, def int) int {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	case string:
		var i int
		fmt.Sscanf(strings.TrimSpace(n), "%d", &i)
		if i > 0 {
			return i
		}
	}
	return def
}

// jsonStr 取字符串，兼容数字类型的历史脏数据。
func jsonStr(m map[string]interface{}, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	case json.Number:
		return s.String()
	case float64:
		return fmt.Sprintf("%.0f", s)
	}
	return ""
}

// syncAssetCollect 解析资产的 collect_items，逐条把 api / kafka 落成真实接口，
// 回写 ID/token/endpoint 后重新序列化回 source.CollectItems。
// origin 是本次请求的站点根地址，用来拼出可直接复制的完整推送 URL。
func (s *Server) syncAssetCollect(ctx context.Context, source *store.SyslogSource, origin string) error {
	if strings.TrimSpace(source.CollectItems) == "" {
		return nil
	}
	var items []map[string]interface{}
	if err := json.Unmarshal([]byte(source.CollectItems), &items); err != nil || len(items) == 0 {
		return nil // 老数据格式不合法就原样保留，不让同步阻断资产保存
	}
	assetName := strings.TrimSpace(source.Name)
	assetCode := strings.TrimSpace(source.AssetCode)

	for _, item := range items {
		mode := strings.ToLower(jsonStr(item, "mode"))
		if mode != "api" && mode != "kafka" {
			continue
		}
		cfg, _ := item["config"].(map[string]interface{})
		if cfg == nil {
			cfg = map[string]interface{}{}
		}
		cfgName := jsonStr(cfg, "name")

		switch mode {
		case "api":
			m := &store.CollectInterface{
				ID:          int64(jsonInt(cfg, "interface_id", 0)),
				Name:        cfgName,
				Kind:        "api",
				Enabled:     true,
				Note:        "资产「" + assetName + "」的 API 采集" + map[bool]string{true: "（" + assetCode + "）", false: ""}[assetCode != ""],
				Token:       jsonStr(cfg, "token"),
				APIMode:     jsonStr(cfg, "api_mode"),
				URL:         jsonStr(cfg, "url"),
				Headers:     jsonStr(cfg, "headers"),
				IntervalSec: jsonInt(cfg, "interval", 60),
				Format:      jsonStr(cfg, "format"),
				DefaultHost: assetName,
				Category:    strings.TrimSpace(source.Category),
				Encoding:    jsonStr(item, "encoding"),
			}
			if m.Name == "" {
				m.Name = assetName + " · API 采集"
			}
			// 编辑接口时 token 留空表示沿用原值；新建时 normalizeCollectInterface 会自动生成。
			saved, err := s.Store.SaveCollectInterface(ctx, m)
			if err != nil {
				return fmt.Errorf("创建 API 采集接口失败：%w", err)
			}
			cfg["interface_id"] = saved.ID
			cfg["token"] = saved.Token
			endpoint := saved.Endpoint()
			if endpoint != "" && origin != "" {
				endpoint = strings.TrimRight(origin, "/") + endpoint
			}
			cfg["endpoint"] = endpoint
			item["config"] = cfg
		case "kafka":
			m := &store.KafkaSource{
				ID:          int64(jsonInt(cfg, "source_id", 0)),
				Name:        cfgName,
				Brokers:     jsonStr(cfg, "brokers"),
				Topic:       jsonStr(cfg, "topic"),
				GroupID:     jsonStr(cfg, "group"),
				Format:      jsonStr(cfg, "format"),
				DefaultHost: assetName,
				Encoding:    jsonStr(item, "encoding"),
				Category:    strings.TrimSpace(source.Category),
				Enabled:     true,
			}
			if m.Name == "" {
				m.Name = assetName + " · Kafka 采集"
			}
			if err := validateKafka(m); err != nil {
				return fmt.Errorf("创建 Kafka 采集源失败：%w", err)
			}
			var saved *store.KafkaSource
			if m.ID > 0 {
				if err := s.Store.UpdateKafkaSource(ctx, m); err != nil {
					return fmt.Errorf("更新 Kafka 采集源失败：%w", err)
				}
				saved = m
			} else {
				var err error
				saved, err = s.Store.CreateKafkaSource(ctx, m)
				if err != nil {
					return fmt.Errorf("创建 Kafka 采集源失败：%w", err)
				}
			}
			cfg["source_id"] = saved.ID
			item["config"] = cfg
		}
	}

	b, _ := json.Marshal(items)
	source.CollectItems = string(b)
	s.reloadAPI()
	s.reloadKafka(ctx)
	return nil
}

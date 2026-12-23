package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/loglens/loglens/internal/agent/settings"
)

// 每台主机「当前生效的采集配置」。
//
// 之前这份配置只存在于 agent_tasks 里最近一条 config 指令的 payload 上，
// 而指令历史是有长度上限的：一旦那条 config 被挤出列表，页面就按平台默认值
// 回填（日志路径为空），用户随手点一次「保存并下发」，Agent 的采集路径就被清空了。
// 所以在这里落一份权威副本，页面和下发都以它为准。

// GetHostAgentConfig 读取主机当前生效配置；没有记录时 ok=false。
func (s *Store) GetHostAgentConfig(ctx context.Context, hostID string) (settings.Agent, bool, error) {
	var raw []byte
	err := s.Pool.QueryRow(ctx,
		`SELECT config FROM host_agent_config WHERE host_id = $1::uuid`, hostID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return settings.Agent{}, false, nil
	}
	if err != nil {
		return settings.Agent{}, false, err
	}
	var cfg settings.Agent
	if json.Unmarshal(raw, &cfg) != nil {
		return settings.Agent{}, false, nil
	}
	cfg.Normalize()
	return cfg, true, nil
}

// MergeHostAgentConfig 把一次下发合并到当前生效配置上，落库并返回合并结果。
// patch 里只认配置字段（log_paths / breaker / disk_mounts …），动作类参数一律忽略；
// 没出现的字段保持原值，因此「只改分区白名单」不会再顺手把日志路径清空。
func (s *Store) MergeHostAgentConfig(ctx context.Context, hostID string, base settings.Agent, patch map[string]any) (settings.Agent, error) {
	cfg := mergeAgentConfig(base, patch)
	b, _ := json.Marshal(cfg)
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO host_agent_config(host_id, config, updated_at)
		 VALUES($1::uuid, $2::jsonb, now())
		 ON CONFLICT (host_id) DO UPDATE SET config = EXCLUDED.config, updated_at = now()`,
		hostID, string(b))
	return cfg, err
}

// mergeAgentConfig 是纯函数版合并：只覆盖 patch 里出现的已知字段。
func mergeAgentConfig(base settings.Agent, patch map[string]any) settings.Agent {
	sum := map[string]any{}
	if raw, err := json.Marshal(base); err == nil {
		_ = json.Unmarshal(raw, &sum)
	}
	for k, v := range patch {
		if _, ok := sum[k]; ok {
			sum[k] = v
		}
	}
	raw, _ := json.Marshal(sum)
	var cfg settings.Agent
	// 反序列化失败（类型不对）时退回底稿，宁可保持原值也不要清空现场配置。
	if err := json.Unmarshal(raw, &cfg); err != nil {
		cfg = base
	}
	cfg.Normalize()
	return cfg
}

package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// AgentCollectFilter 一台主机要采集的分区/网口白名单，以及这些项在业务上的角色。
// DiskMounts / Interfaces 为空表示采集全部（默认行为）。
// SystemDisks / AdminIfaces 是「系统分区 / 管理网口」标签；RolesSet 表示用户动过标签，
// 为 false 时前端按默认规则推断（/ 是系统分区、第一个非 lo 网口是管理网口）。
type AgentCollectFilter struct {
	HostID      string   `json:"host_id"`
	DiskMounts  []string `json:"disk_mounts"`
	Interfaces  []string `json:"interfaces"`
	SystemDisks []string `json:"system_disks"`
	AdminIfaces []string `json:"admin_ifaces"`
	RolesSet    bool     `json:"roles_set"`
}

// agentRoles 是 roles 列的存储结构。
type agentRoles struct {
	SystemDisks []string `json:"system_disks"`
	AdminIfaces []string `json:"admin_ifaces"`
	Configured  bool     `json:"configured"`
}

// GetAgentCollectFilter 读取主机白名单；没配置过时返回空切片（=采集全部）。
func (s *Store) GetAgentCollectFilter(ctx context.Context, hostID string) (*AgentCollectFilter, error) {
	f := &AgentCollectFilter{
		HostID: hostID, DiskMounts: []string{}, Interfaces: []string{},
		SystemDisks: []string{}, AdminIfaces: []string{},
	}
	var disks, ifaces, roles []byte
	err := s.Pool.QueryRow(ctx,
		`SELECT disk_mounts, interfaces, COALESCE(roles, '{}'::jsonb)
		 FROM agent_collect_filter WHERE host_id = $1::uuid`, hostID).
		Scan(&disks, &ifaces, &roles)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return f, nil
		}
		return nil, err
	}
	f.DiskMounts = decodeStringList(disks)
	f.Interfaces = decodeStringList(ifaces)
	if len(roles) > 0 {
		var r agentRoles
		if json.Unmarshal(roles, &r) == nil {
			if r.SystemDisks != nil {
				f.SystemDisks = r.SystemDisks
			}
			if r.AdminIfaces != nil {
				f.AdminIfaces = r.AdminIfaces
			}
			f.RolesSet = r.Configured
		}
	}
	return f, nil
}

// SaveAgentCollectFilter 保存主机白名单。空切片=采集全部。
func (s *Store) SaveAgentCollectFilter(ctx context.Context, hostID string, disks, ifaces []string) error {
	if disks == nil {
		disks = []string{}
	}
	if ifaces == nil {
		ifaces = []string{}
	}
	db, _ := json.Marshal(disks)
	ib, _ := json.Marshal(ifaces)
	_, err := s.Pool.Exec(ctx, `INSERT INTO agent_collect_filter(host_id, disk_mounts, interfaces, updated_at)
		VALUES($1::uuid, $2::jsonb, $3::jsonb, now())
		ON CONFLICT (host_id) DO UPDATE SET disk_mounts = EXCLUDED.disk_mounts,
			interfaces = EXCLUDED.interfaces, updated_at = now()`,
		hostID, string(db), string(ib))
	return err
}

// SaveAgentCollectRoles 保存「系统分区 / 管理网口」标签。只是平台侧的业务分类，
// 不下发指令，因此改标签不会重启 Agent。
func (s *Store) SaveAgentCollectRoles(ctx context.Context, hostID string, systemDisks, adminIfaces []string) error {
	if systemDisks == nil {
		systemDisks = []string{}
	}
	if adminIfaces == nil {
		adminIfaces = []string{}
	}
	rb, _ := json.Marshal(agentRoles{
		SystemDisks: systemDisks, AdminIfaces: adminIfaces, Configured: true,
	})
	_, err := s.Pool.Exec(ctx, `INSERT INTO agent_collect_filter(host_id, roles, updated_at)
		VALUES($1::uuid, $2::jsonb, now())
		ON CONFLICT (host_id) DO UPDATE SET roles = EXCLUDED.roles, updated_at = now()`,
		hostID, string(rb))
	return err
}

func decodeStringList(raw []byte) []string {
	out := []string{}
	if len(raw) == 0 {
		return out
	}
	var v []string
	if json.Unmarshal(raw, &v) == nil {
		for _, s := range v {
			if s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

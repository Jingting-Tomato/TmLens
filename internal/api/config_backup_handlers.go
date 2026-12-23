package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// 平台设置备份：把「功能配置」类表导出成一份 JSON，导入时整包恢复。
// 明确排除：
//   - 网卡 / 网络配置（collect_interfaces、syslog_sources 的网卡绑定、settings 里的 network*）——用户要求「除了网卡外」；
//   - 运行时数据（logs、host_metrics、events、alerts、audit_logs、agent_tasks、log_archives、notify_deliveries、scan_jobs、upgrade_packages 等）；
//   - 登录会话类（password_resets）。
//
// 用户、角色、资产台账、解析规则、告警/事件订阅规则、通知渠道/策略/模板、转发目标、
// 各类识别/归类覆盖等「功能配置」全部包含在内。

// configBackupTables 备份表清单（导入顺序：被引用方在前）。
var configBackupTables = []string{
	"roles",
	"users",
	"settings",
	"hosts",
	"assets",
	"asset_catalog",
	"asset_confirm_rules",
	"asset_classify_overrides",
	"asset_field_map_overrides",
	"ignored_assets",
	"asset_history_logs",
	"syslog_rules",
	"parse_rules",
	"parse_field_dict",
	"log_field_overrides",
	"event_level_overrides",
	"alert_rules",
	"event_subscriptions",
	"host_monitor_defaults",
	"notify_channels",
	"notify_templates",
	"notify_policies",
	"forward_targets",
	"kafka_sources",
}

// 备份里要剔除的 settings key（网卡相关），恢复时不写回。
var configBackupSkipSettingKeys = []string{"network", "network_roles", "net_interfaces", "ifaces", "interfaces"}

type configBackupFile struct {
	Kind      string                       `json:"kind"`
	Version   int                          `json:"version"`
	CreatedAt string                       `json:"created_at"`
	Tables    map[string]json.RawMessage   `json:"tables"`
}

// buildConfigBackup 导出全部功能配置为一份备份结构（自动/手动备份共用）。
func (s *Server) buildConfigBackup(ctx context.Context) (*configBackupFile, error) {
	out := &configBackupFile{
		Kind:      "tmlens-config-backup",
		Version:   1,
		CreatedAt: time.Now().Format(time.RFC3339),
		Tables:    map[string]json.RawMessage{},
	}
	for _, table := range configBackupTables {
		if !isIdentifier(table) {
			continue
		}
		query := fmt.Sprintf(`SELECT coalesce(jsonb_agg(row_to_json(t)), '[]'::jsonb) FROM (SELECT * FROM %s) t`, table)
		var raw json.RawMessage
		if err := s.Store.Pool.QueryRow(ctx, query).Scan(&raw); err != nil {
			return nil, fmt.Errorf("导出表 %s 失败：%s", table, err.Error())
		}
		// settings 里剔除网卡相关 key。
		if table == "settings" {
			raw = filterNetworkSettings(raw)
		}
		// syslog_sources 不在清单里（含网卡绑定信息），整表跳过。
		out.Tables[table] = raw
	}
	return out, nil
}

// handleConfigBackupExport —— GET /api/config-backup/export
// 返回一份 JSON（前端直接存文件）。
func (s *Server) handleConfigBackupExport(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	out, err := s.buildConfigBackup(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "config_backup.export", clientIP(r), nil)
	ok(w, out)
}

// handleConfigBackupImport —— POST /api/config-backup/import
// body = 导出文件原文。按依赖顺序整包恢复（事务）。
func (s *Server) handleConfigBackupImport(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	var in configBackupFile
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "备份文件格式错误")
		return
	}
	total, code, err := s.importConfigBackup(r.Context(), &in)
	if err != nil {
		fail(w, code, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "config_backup.import", clientIP(r),
		map[string]interface{}{"rows": total})
	ok(w, map[string]interface{}{"rows": total})
}

// importConfigBackup 按白名单顺序用 UPSERT 恢复整包配置，返回恢复行数。
func (s *Server) importConfigBackup(ctx context.Context, in *configBackupFile) (int, int, error) {
	if in.Kind != "tmlens-config-backup" || len(in.Tables) == 0 {
		return 0, http.StatusBadRequest, fmt.Errorf("不是有效的 TmLens 配置备份文件")
	}
	// 校验名单：只允许已知表，防止恶意文件写任意表。
	allowed := map[string]bool{}
	for _, t := range configBackupTables {
		allowed[t] = true
	}
	names := make([]string, 0, len(in.Tables))
	for name := range in.Tables {
		if !allowed[name] || !isIdentifier(name) {
			return 0, http.StatusBadRequest, fmt.Errorf("备份文件包含未知表：%s", name)
		}
		names = append(names, name)
	}
	// 按白名单顺序恢复。
	sort.Slice(names, func(i, j int) bool { return tableOrder(names[i]) < tableOrder(names[j]) })

	tx, err := s.Store.Pool.Begin(ctx)
	if err != nil {
		return 0, http.StatusInternalServerError, err
	}
	defer tx.Rollback(ctx)

	total := 0
	for _, name := range names {
		raw := in.Tables[name]
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return 0, http.StatusBadRequest, fmt.Errorf("表 %s 的数据格式错误", name)
		}
		if len(arr) == 0 {
			continue
		}
		// 用 UPSERT 恢复：已存在的按主键更新，不存在的新增。
		// 不用 TRUNCATE + 全量插入，是为了不级联删掉引用这些配置表的日志数据。
		pk, cols, err := tablePKAndCols(ctx, tx, name)
		if err != nil {
			return 0, http.StatusInternalServerError, fmt.Errorf("读取表 %s 结构失败：%s", name, err.Error())
		}
		query := upsertQuery(name, pk, cols)
		tag, err := tx.Exec(ctx, query, string(raw))
		if err != nil {
			return 0, http.StatusInternalServerError, fmt.Errorf("恢复表 %s 失败：%s", name, err.Error())
		}
		total += int(tag.RowsAffected())
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, http.StatusInternalServerError, err
	}
	return total, http.StatusOK, nil
}

// handleConfigBackupSummary —— GET /api/config-backup/summary
// 平台管理页展示：会备份哪些功能、各表条数。
func (s *Server) handleConfigBackupSummary(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin") {
		return
	}
	type item struct {
		Table string `json:"table"`
		Label string `json:"label"`
		Count int64  `json:"count"`
	}
	items := make([]item, 0, len(configBackupTables))
	for _, table := range configBackupTables {
		var n int64
		if err := s.Store.Pool.QueryRow(r.Context(), fmt.Sprintf(`SELECT count(*) FROM %s`, table)).Scan(&n); err != nil {
			continue
		}
		items = append(items, item{Table: table, Label: configBackupLabels[table], Count: n})
	}
	ok(w, map[string]interface{}{"items": items, "excluded": configBackupExcluded})
}

var configBackupLabels = map[string]string{
	"roles": "角色与权限", "users": "用户账号", "settings": "系统设置",
	"hosts": "主机台账", "assets": "资产台账", "asset_catalog": "资产标识库",
	"asset_confirm_rules": "资产确认规则", "asset_classify_overrides": "资产归类覆盖",
	"asset_field_map_overrides": "字段映射覆盖", "ignored_assets": "忽略资产",
	"asset_history_logs": "资产变更记录", "syslog_rules": "Syslog 规则",
	"parse_rules": "解析规则库", "parse_field_dict": "解析字段字典",
	"log_field_overrides": "日志字段覆盖", "event_level_overrides": "事件等级覆盖",
	"alert_rules": "告警规则", "event_subscriptions": "事件订阅",
	"host_monitor_defaults": "主机监控默认配置", "notify_channels": "通知渠道",
	"notify_templates": "通知模板", "notify_policies": "通知策略",
	"forward_targets": "日志转发目标", "kafka_sources": "Kafka 数据源",
}

var configBackupExcluded = []string{
	"网卡与网络设置", "日志数据", "主机指标", "事件与告警记录", "审计日志", "归档文件", "登录会话",
}

// tablePKAndCols 从系统目录读出主键列名和全部列名，用来拼 UPSERT。
func tablePKAndCols(ctx context.Context, tx pgx.Tx, table string) (pk string, cols []string, err error) {
	err = tx.QueryRow(ctx, `
		SELECT a.attname
		FROM pg_index i
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
		WHERE i.indrelid = $1::regclass AND i.indisprimary
		ORDER BY a.attnum LIMIT 1`, table).Scan(&pk)
	if err != nil {
		return
	}
	rows, err := tx.Query(ctx, `
		SELECT column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1
		ORDER BY ordinal_position`, table)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err = rows.Scan(&c); err != nil {
			return
		}
		cols = append(cols, c)
	}
	return
}

// upsertQuery 生成「按主键 UPSERT」的 INSERT：jsonb 行数组 → 表，冲突就更新全部列。
func upsertQuery(table, pk string, cols []string) string {
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		parts = append(parts, fmt.Sprintf("%s = EXCLUDED.%s", c, c))
	}
	return fmt.Sprintf(`INSERT INTO %s SELECT * FROM jsonb_populate_recordset(NULL::%s, $1::jsonb)
		ON CONFLICT (%s) DO UPDATE SET %s`, table, table, pk, strings.Join(parts, ", "))
}

// isIdentifier 白名单表名校验（防注入）。
func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func tableOrder(name string) int {
	for i, t := range configBackupTables {
		if t == name {
			return i
		}
	}
	return 999
}

// filterNetworkSettings 从 settings 的 jsonb 数组里剔除网卡相关 key。
func filterNetworkSettings(raw json.RawMessage) json.RawMessage {
	var arr []map[string]interface{}
	if json.Unmarshal(raw, &arr) != nil {
		return raw
	}
	skip := map[string]bool{}
	for _, k := range configBackupSkipSettingKeys {
		skip[k] = true
	}
	kept := make([]map[string]interface{}, 0, len(arr))
	for _, row := range arr {
		key, _ := row["key"].(string)
		skipIt := skip[key]
		if !skipIt && strings.HasPrefix(key, "network_") {
			skipIt = true
		}
		if !skipIt {
			kept = append(kept, row)
		}
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return raw
	}
	return out
}

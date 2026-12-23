package store

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// 数据管理页的「清除所有数据」范围：运行期产生的记录全部清掉，
// 但保留用户/角色、解析与告警规则、通知配置、网络接入配置与授权。
// 这些保留项属于「配置」，清空后平台仍可直接登录并继续采集。
var businessDataTables = []string{
	"logs",
	"alerts", "events",
	"host_metrics", "hosts", "host_agent_config", "agent_collect_filter",
	"assets", "ignored_assets", "asset_history_logs", "scan_jobs",
	"agent_tasks", "audit_logs", "notify_deliveries",
	"log_archives", "password_resets",
}

var simpleIdent = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ClearBusinessData 清空日志/告警/事件等运行数据，返回删除的记录总数。
// 日志明细可能在 ClickHouse，调用方负责先清在线日志后端，再调用这里清管理库。
func (s *Store) ClearBusinessData(ctx context.Context) (int64, error) {
	if s == nil || s.Pool == nil {
		return 0, fmt.Errorf("管理数据库未初始化")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	var total int64
	for _, table := range businessDataTables {
		if !simpleIdent.MatchString(table) {
			return 0, fmt.Errorf("非法表名: %s", table)
		}
		var n int64
		if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s`, table)).Scan(&n); err != nil {
			return 0, fmt.Errorf("统计 %s 失败: %w", table, err)
		}
		total += n
	}
	if _, err := tx.Exec(ctx,
		`TRUNCATE TABLE `+strings.Join(businessDataTables, ", ")+` RESTART IDENTITY CASCADE`); err != nil {
		return 0, fmt.Errorf("清空业务数据失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return total, nil
}

// ResetToFactory 把管理库恢复到全新安装状态：所有业务表与配置表清空、序列重置，
// 再写入内置默认数据（admin / Admin@123.、默认设置、内置规则与事件订阅）。
// seed 会把 admin 的 must_change_password 置为 true，恢复出厂后首次登录同样强制改密。
// 网络接口与 HTTPS 端口属于操作系统配置，不在这里动，避免重置后失联。
func (s *Store) ResetToFactory(ctx context.Context) error {
	if s == nil || s.Pool == nil {
		return fmt.Errorf("管理数据库未初始化")
	}
	rows, err := s.Pool.Query(ctx,
		`SELECT tablename FROM pg_tables WHERE schemaname='public' ORDER BY tablename`)
	if err != nil {
		return fmt.Errorf("读取表清单失败: %w", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		if !simpleIdent.MatchString(name) {
			rows.Close()
			return fmt.Errorf("表清单含非法标识符: %s", name)
		}
		tables = append(tables, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(tables) == 0 {
		return fmt.Errorf("未找到可重置的数据表")
	}
	// 一次性 TRUNCATE：有外键的表也带上，CASCADE 只清 public 里这些表，
	// RESTART IDENTITY 让资产编号、日志号等从初始值重新开始。
	if _, err := s.Pool.Exec(ctx,
		`TRUNCATE TABLE `+strings.Join(tables, ", ")+` RESTART IDENTITY CASCADE`); err != nil {
		return fmt.Errorf("重置数据库失败: %w", err)
	}
	// 重新播种默认管理员、设置与内置规则；角色与解析规则由进程重启后的初始化流程补回。
	return s.seed(ctx)
}

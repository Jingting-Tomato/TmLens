package store

import (
	"context"
	"time"
)

// LogStore 把「日志的读写」从具体的 PostgreSQL 实现里隔离出来。
//
// 为什么只抽这四个方法：API 层对 Store 有近九十个方法调用，但真正跟
// 日志明细打交道的只有这四个（写入、检索、统计、字段修正）。把它们
// 收敛成一个窄接口后，未来可以挂 ClickHouse 等列存实现，而不必动
// 资产、告警、事件这些强事务逻辑——那些继续留在 *Store 上。
//
// 注意：接口刻意保持和 *Store 上的方法签名完全一致，*Store 天然满足它，
// 默认仍走 PostgreSQL，行为与改造前没有任何区别。
type LogStore interface {
	// InsertLogs 批量写入日志，返回实际入库条数。
	InsertLogs(ctx context.Context, entries []*LogEntry) (int, error)
	// SearchLogs 按条件检索日志，返回当前页与总数。
	SearchLogs(ctx context.Context, q LogQuery) ([]*LogEntry, int, error)
	// LogStats 按时间窗聚合统计（总量、分类、级别、事件、趋势）。
	LogStats(ctx context.Context, from, to time.Time, step time.Duration) (*LogStats, error)
	// EventOptions 按触发次数列出事件候选，供筛选框按热度优先展示。
	EventOptions(ctx context.Context, from, to time.Time, limit int) ([]EventCount, error)
	// CategoryTimeline 按分类按时间窗聚合，供总览页分类趋势图使用。
	CategoryTimeline(ctx context.Context, from, to time.Time, step time.Duration) (map[string][]TimeBucket, error)
	// UpdateLogFields 修正一条日志的解析字段。
	UpdateLogFields(ctx context.Context, id int64, fields map[string]interface{}) error
	// CountLogsBefore 统计指定时间点之前的日志条数，用于存储策略预览与按容量清理。
	CountLogsBefore(ctx context.Context, before time.Time) (int64, error)
	// DeleteLogsBefore 清理指定时间点之前的日志，返回实际删除条数。
	DeleteLogsBefore(ctx context.Context, before time.Time) (int64, error)
	// LogStorageInfo 返回在线日志的行数、占用字节与最早时间。
	LogStorageInfo(ctx context.Context) (*LogStorageInfo, error)
	// TruncateAll 清空在线日志明细。数据管理页的「清除所有数据 / 恢复出厂设置」调用。
	TruncateAll(ctx context.Context) error
	// CountJunkLogsForHost 统计某台主机里明显是探测/二进制报文的垃圾日志条数，
	// 供启动时清理旧版本误登记的虚假 syslog 资产使用。
	CountJunkLogsForHost(ctx context.Context, hostID, hostname string) (int64, error)
	// DeleteLogsByHost 按主机 ID/主机名删除全部日志明细。
	DeleteLogsByHost(ctx context.Context, hostID, hostname string) (int64, error)
}

// LogStorageInfo 在线日志存储用量，供存储管理页展示。
type LogStorageInfo struct {
	Rows   int64  `json:"rows"`
	Bytes  int64  `json:"bytes"`
	Oldest string `json:"oldest"`
}

// 编译期断言：*Store 必须实现 LogStore，避免接口和实现悄悄漂移。
var _ LogStore = (*Store)(nil)

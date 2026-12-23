package store

import (
	"context"
	"time"
)

// AgentTask 一条下发给 Agent 主机的远程指令。
type AgentTask struct {
	ID        int64          `json:"id"`
	HostID    string         `json:"host_id"`
	Type      string         `json:"type"` // config | restart | upgrade | uninstall
	Payload   map[string]any `json:"payload"`
	Status    string         `json:"status"` // pending | done | failed
	Result    string         `json:"result"`
	CreatedBy string         `json:"created_by"`
	CreatedAt time.Time      `json:"created_at"`
	DoneAt    *time.Time     `json:"done_at"`
}

const agentTaskCols = `id, host_id::text, type, payload, status, result, created_by, created_at, done_at`

func scanAgentTask(row interface{ Scan(...any) error }) (*AgentTask, error) {
	var t AgentTask
	err := row.Scan(&t.ID, &t.HostID, &t.Type, &t.Payload, &t.Status, &t.Result,
		&t.CreatedBy, &t.CreatedAt, &t.DoneAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// EnqueueAgentTask 下发一条指令（pending）。
// config 是「最终状态」型指令：同一主机只保留最新一条，旧的未执行配置直接作废，
// 否则离线主机上线后会把历史配置逐条执行、反复重启。
func (s *Store) EnqueueAgentTask(ctx context.Context, hostID, typ string, payload map[string]any, createdBy string) (*AgentTask, error) {
	// payload 列 NOT NULL：restart 这类无参数指令也要落一个空对象，
	// 否则命令行或第三方调用传 nil 时会被数据库拒绝。
	if payload == nil {
		payload = map[string]any{}
	}
	if typ == "config" {
		_, _ = s.Pool.Exec(ctx, `
			UPDATE agent_tasks SET status = 'done', result = '已被新配置覆盖', done_at = now()
			WHERE host_id = $1 AND type = 'config' AND status IN ('pending','sent')`, hostID)
	}
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO agent_tasks(host_id, type, payload, created_by)
		VALUES($1, $2, $3::jsonb, $4)
		RETURNING `+agentTaskCols,
		hostID, typ, payload, createdBy)
	return scanAgentTask(row)
}

// PullAgentTasks 取主机的待执行指令（pending），并立即标记为 sent（已下发待回报）。
// 这样即使 Agent 执行后进程重启、没来得及 Ack，服务端也不会把同一条指令再发一次
// （config / restart 类指令重复执行会导致 Agent 无限重启）。
func (s *Store) PullAgentTasks(ctx context.Context, hostID string) ([]*AgentTask, error) {
	// 「取 pending → 标记 sent」必须是同一条语句：心跳可能并发（网络重试、
	// Agent 双实例），先 SELECT 再 UPDATE 会让两个请求同时拿到同一批指令，
	// restart/config 被重复执行。FOR UPDATE SKIP LOCKED 让并发者各自领不同的行。
	rows, err := s.Pool.Query(ctx, `
		UPDATE agent_tasks SET status = 'sent'
		WHERE id IN (
			SELECT id FROM agent_tasks
			WHERE host_id = $1 AND status = 'pending'
			ORDER BY id ASC
			LIMIT 10
			FOR UPDATE SKIP LOCKED
		)
		RETURNING `+agentTaskCols, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AgentTask{}
	for rows.Next() {
		t, err := scanAgentTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AckAgentTask 回报指令执行结果，并把 pending 的指令置为 done/failed。
// hostID 必须参与 WHERE：否则任何一台已注册的 Agent 都能拿别人的 task id
// 把指令改成 done/failed，甚至覆盖执行结果。
func (s *Store) AckAgentTask(ctx context.Context, hostID string, id int64, ok bool, result string) error {
	status := "done"
	if !ok {
		status = "failed"
	}
	var taskType, taskHost string
	err := s.Pool.QueryRow(ctx, `
		UPDATE agent_tasks SET status = $1, result = $2, done_at = now()
		WHERE id = $3 AND host_id = $4 AND status IN ('pending','sent','done')
		RETURNING type, host_id::text`,
		status, result, id, hostID).Scan(&taskType, &taskHost)
	if err != nil {
		return err
	}
	s.fireEvent("agent_task", map[string]interface{}{
		"task_id": id, "type": taskType, "host_id": taskHost,
		"status": status, "result": result,
	})
	return nil
}

// GetAgentTask 取单条指令（平台轮询某条 probe / 升级的结果时用）。
func (s *Store) GetAgentTask(ctx context.Context, hostID string, id int64) (*AgentTask, error) {
	row := s.Pool.QueryRow(ctx, `
		SELECT `+agentTaskCols+`
		FROM agent_tasks
		WHERE host_id = $1 AND id = $2`, hostID, id)
	return scanAgentTask(row)
}

// ListAgentTasks 主机的指令历史（最近 50 条）。
func (s *Store) ListAgentTasks(ctx context.Context, hostID string) ([]*AgentTask, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT `+agentTaskCols+`
		FROM agent_tasks
		WHERE host_id = $1
		ORDER BY id DESC
		LIMIT 50`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AgentTask{}
	for rows.Next() {
		t, err := scanAgentTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

package api

import (
	"log"
	"sync"
	"time"
)

// agentDropNote 记录「整批丢弃」的节流时间戳，键是 主机 + 数据类型。
var agentDropNote sync.Map

// noteAgentDrop 记录一次 Agent 上报被整批丢弃。丢弃时接口仍返回 200
// （否则 Agent 会反复重试堆积），调用方从返回值上看不出来，
// 现场就只剩「Agent 明明在线，日志和曲线却是空的」。
// 同一台主机同一类数据 5 分钟只记一次：指标 10 秒一批，不节流会把日志刷爆。
func noteAgentDrop(hostID, kind, why string) {
	key := hostID + "|" + kind
	now := time.Now()
	if v, ok := agentDropNote.Load(key); ok {
		if last, ok := v.(time.Time); ok && now.Sub(last) < 5*time.Minute {
			return
		}
	}
	agentDropNote.Store(key, now)
	log.Printf("[agent] %s 整批丢弃：主机 %s —— %s", kind, hostID, why)
}

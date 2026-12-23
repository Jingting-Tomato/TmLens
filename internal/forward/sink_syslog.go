package forward

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/loglens/loglens/internal/store"
)

// toJSON 输出一行标准日志的 JSON 表示，字段名与 /api/logs 一致，
// 下游拿到不用再对一遍字段含义。
func toJSON(e *store.LogEntry) string {
	m := map[string]interface{}{
		"ts":       e.TS.Format(time.RFC3339Nano),
		"hostname": e.Hostname,
		"source":   e.Source,
		"category": e.Category,
		"severity": e.Severity,
		"level":    e.Level,
		"app":      e.App,
		"event":    e.Event,
		"message":  e.Message,
		"fields":   e.Fields,
	}
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Sprintf(`{"ts":%q,"message":%q}`, e.TS.Format(time.RFC3339Nano), e.Message)
	}
	return string(b)
}

// ---------- syslog 转发（UDP / TCP） ----------

var (
	connMu sync.Mutex
	conns  = map[string]net.Conn{}
)

// sendSyslog 把一批日志合并成一次网络写。UDP 按 60KB 分片，
// 绝大多数 rsyslog / SIEM 都能正确处理「一个包里多行」。
func sendSyslog(ctx context.Context, t *store.ForwardTarget, entries []*store.LogEntry) (int, error) {
	network := "udp"
	if strings.EqualFold(t.Protocol, "tcp") {
		network = "tcp"
	}
	conn, err := getConn(network, t.Addr)
	if err != nil {
		return 0, err
	}

	var buf strings.Builder
	sent := 0
	flush := func() error {
		if buf.Len() == 0 {
			return nil
		}
		if d, ok := ctx.Deadline(); ok {
			_ = conn.SetWriteDeadline(d)
		}
		_, err := conn.Write([]byte(buf.String()))
		buf.Reset()
		return err
	}

	for _, e := range entries {
		line := formatLine(t, e)
		if buf.Len()+len(line)+1 > 60*1024 {
			if err := flush(); err != nil {
				dropConn(network, t.Addr)
				return sent, err
			}
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
		sent++
	}
	if err := flush(); err != nil {
		dropConn(network, t.Addr)
		return 0, err
	}
	return sent, nil
}

func getConn(network, addr string) (net.Conn, error) {
	key := network + "|" + addr
	connMu.Lock()
	defer connMu.Unlock()
	if c, ok := conns[key]; ok {
		return c, nil
	}
	c, err := net.DialTimeout(network, addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	conns[key] = c
	return c, nil
}

func dropConn(network, addr string) {
	key := network + "|" + addr
	connMu.Lock()
	defer connMu.Unlock()
	if c, ok := conns[key]; ok {
		_ = c.Close()
		delete(conns, key)
	}
}

// loggen 批量生成演示日志并直接写入 ClickHouse，用于验证亿级规模下的
// 写入吞吐与检索/统计延迟。不经过服务端 API，避免采集链路成为压测瓶颈。
//
// 用法：
//   go run ./cmd/loggen -url http://127.0.0.1:8123 -db loglens -n 10000000 -hosts 200 -days 7
//
// 参数：
//   -n       总条数（默认 100 万）
//   -hosts   模拟资产数（默认 100）
//   -days    时间跨度天数（默认 7）
//   -batch   每批行数（默认 5000）
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"strings"
	"time"
)

var (
	events   = []string{"ssh.login_failed", "ssh.login_success", "sudo.command", "user.created", "nginx.access", "nginx.error", "service.started", "auth.failure"}
	severity = []string{"info", "notice", "warning", "error", "critical"}
	category = []string{"security", "system", "audit", "app", "network"}
	apps     = []string{"sshd", "sudo", "nginx", "systemd", "kernel", "cron"}
	msgs     = []string{
		"Failed password for root from 10.0.0.9 port 51234 ssh2",
		"Accepted password for admin from 192.168.1.20 port 44321 ssh2",
		"session opened for user deploy by (uid=1000)",
		"nginx: 1.2.3.4 - - [04/Dec/2026:01:00:00 +0800] GET /api/health 200",
		"systemd[1]: Started OpenSSH Daemon.",
		"Out of memory: Killed process 1234 (java)",
	}
)

func main() {
	var (
		url   = flag.String("url", "http://127.0.0.1:8123", "ClickHouse HTTP 地址")
		db    = flag.String("db", "loglens", "ClickHouse 数据库")
		n     = flag.Int64("n", 1000000, "生成条数")
		hosts = flag.Int("hosts", 100, "模拟资产数")
		days  = flag.Int("days", 7, "时间跨度（天）")
		batch = flag.Int("batch", 5000, "每批写入行数")
		seed  = flag.Int64("seed", 42, "随机种子")
	)
	flag.Parse()
	if !strings.HasPrefix(*url, "http") {
		*url = "http://" + *url
	}
	rng := rand.New(rand.NewSource(*seed))
	end := time.Now()
	start := end.Add(-time.Duration(*days) * 24 * time.Hour)
	startMs := start.UnixMilli()
	span := end.Sub(start).Milliseconds()

	client := &http.Client{Timeout: 120 * time.Second}
	total := int64(0)
	written := int64(0)
	begin := time.Now()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	flush := func() error {
		if buf.Len() == 0 {
			return nil
		}
		sql := fmt.Sprintf("INSERT INTO %s.logs (id, ts, host_id, hostname, source, category, severity, level, facility, app, event, message, summary, fields, raw) FORMAT JSONEachRow", *db)
		body := append([]byte(sql+"\n"), buf.Bytes()...)
		req, err := http.NewRequest(http.MethodPost, strings.TrimRight(*url, "/")+"/?database="+*db, bytes.NewReader(body))
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			var b bytes.Buffer
			_, _ = b.ReadFrom(resp.Body)
			return fmt.Errorf("clickhouse %d: %s", resp.StatusCode, b.String())
		}
		buf.Reset()
		return nil
	}

	for total < *n {
		rows := *batch
		if remain := *n - total; int64(rows) > remain {
			rows = int(remain)
		}
		for i := 0; i < rows; i++ {
			hidx := rng.Intn(*hosts)
			ts := time.UnixMilli(startMs + rng.Int63n(span))
			ev := events[rng.Intn(len(events))]
			cat := category[rng.Intn(len(category))]
			sev := severity[rng.Intn(len(severity))]
			app := apps[rng.Intn(len(apps))]
			msg := msgs[rng.Intn(len(msgs))]
			fields := map[string]interface{}{
				"user":   []string{"root", "admin", "deploy", "nginx"}[rng.Intn(4)],
				"src_ip": fmt.Sprintf("10.0.%d.%d", rng.Intn(255), rng.Intn(255)),
				"pid":    fmt.Sprint(rng.Intn(60000) + 100),
			}
			fb, _ := json.Marshal(fields)
			row := map[string]interface{}{
				"id":       written + 1,
				"ts":       ts.UTC().Format("2006-01-02 15:04:05.000"),
				"host_id":  fmt.Sprintf("gen-%04d", hidx),
				"hostname": fmt.Sprintf("gen-host-%04d", hidx),
				"source":   "/var/log/auth.log",
				"category": cat,
				"severity": sev,
				"level":    rng.Intn(8),
				"facility": "authpriv",
				"app":      app,
				"event":    ev,
				"message":  msg,
				"summary":  "演示日志：" + ev,
				"fields":   string(fb),
				"raw":      msg,
			}
			if err := enc.Encode(row); err != nil {
				log.Fatal(err)
			}
			written++
		}
		if err := flush(); err != nil {
			log.Fatalf("写入失败（已写 %d 条）: %v", written, err)
		}
		total += int64(rows)
		if total%(int64(*batch)*20) == 0 || total == *n {
			elapsed := time.Since(begin).Seconds()
			rate := float64(total) / elapsed
			fmt.Printf("\r已写入 %d / %d 条（%.0f 条/秒）", total, *n, rate)
		}
	}
	fmt.Printf("\n完成：%d 条，耗时 %.1fs，平均 %.0f 条/秒\n", *n, time.Since(begin).Seconds(), float64(*n)/time.Since(begin).Seconds())
}

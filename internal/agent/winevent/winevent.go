package winevent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/loglens/loglens/internal/agent/tailer"
)

// Poll 轮询 Windows 事件日志（Security / System / Application），转为 JSON 行上报。
// 通过 PowerShell 的 Get-WinEvent 读取，无需额外依赖。
func Poll(ctx context.Context, out chan<- tailer.Line, channels []string, interval time.Duration) {
	if runtime.GOOS != "windows" || len(channels) == 0 {
		return
	}
	seen := map[string]int64{}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for _, ch := range channels {
				events, err := fetch(ch, 400)
				if err != nil {
					log.Printf("[winevent] 读取 %s 失败: %v", ch, err)
					continue
				}
				for _, raw := range events {
					var m map[string]interface{}
					if json.Unmarshal(raw, &m) != nil {
						continue
					}
					rid := toInt64(m["RecordId"])
					if rid > 0 {
						if last, ok := seen[ch]; ok && rid <= last {
							continue
						}
						seen[ch] = rid
					}
					select {
					case out <- tailer.Line{Source: "winevent:" + ch, Line: string(raw)}:
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}
}

func fetch(channel string, max int) ([][]byte, error) {
	script := fmt.Sprintf(`[Console]::OutputEncoding=[Text.Encoding]::UTF8;
$evts = Get-WinEvent -FilterHashtable @{LogName=%q; StartTime=(Get-Date).AddMinutes(-3)} -MaxEvents %d -ErrorAction SilentlyContinue |
  Select-Object @{n='LogName';e={$_.LogName}}, @{n='RecordId';e={$_.RecordId}}, @{n='EventID';e={$_.EventID}},
    @{n='ProviderName';e={$_.ProviderName}}, @{n='LevelDisplayName';e={$_.LevelDisplayName}},
    @{n='TimeCreated';e={$_.TimeCreated.ToString('o')}}, @{n='MachineName';e={$_.MachineName}}, @{n='Message';e={$_.Message}};
if ($evts) { $evts | ConvertTo-Json -Compress -Depth 3 }`, channel, max)

	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		// Get-WinEvent 在无事件时返回非 0，这里不视为错误
		if out.Len() == 0 {
			return nil, nil
		}
	}
	return splitJSON(&out)
}

func splitJSON(buf *bytes.Buffer) ([][]byte, error) {
	data := bytes.TrimSpace(buf.Bytes())
	if len(data) == 0 {
		return nil, nil
	}
	if data[0] == '[' {
		var arr []json.RawMessage
		if err := json.Unmarshal(data, &arr); err != nil {
			return nil, err
		}
		out := make([][]byte, 0, len(arr))
		for _, v := range arr {
			out = append(out, v)
		}
		return out, nil
	}
	// 单条对象按行流式处理
	var lines [][]byte
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) > 1 && line[0] == '{' {
			cp := make([]byte, len(line))
			copy(cp, line)
			lines = append(lines, cp)
		}
	}
	return lines, sc.Err()
}

func toInt64(v interface{}) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n
	}
	return 0
}

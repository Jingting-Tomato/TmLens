package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/loglens/loglens/internal/logparse"
)

// 临时调试工具：打印一条日志的解析结果（验证完即删）。
func main() {
	for _, line := range os.Args[1:] {
		e := logparse.ParseLine(line, "dev-01", "syslog")
		b, _ := json.MarshalIndent(map[string]interface{}{
			"event":    e.Event,
			"category": e.Category,
			"severity": e.Severity,
			"summary":  e.Summary,
			"fields":   e.Fields,
		}, "", "  ")
		fmt.Printf("---- %s\n%s\n", line, b)
	}
}

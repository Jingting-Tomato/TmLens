package api

import (
	"encoding/json"

	"github.com/loglens/loglens/internal/license"
	"github.com/loglens/loglens/internal/logparse"
	"github.com/loglens/loglens/internal/store"
)

func jsonUnmarshal(data []byte, v interface{}) error { return json.Unmarshal(data, v) }

// isCommunity 判断当前是否社区版（未装许可或许可过期都会回落到社区版）。
// 规则类能力用它做闸门：社区版固定规则集，只允许自定义内置项。
func (s *Server) isCommunity() bool {
	return s.Lic.Current().Edition == license.EditionCommunity
}

func parseLine(line, hostname, source string) *store.LogEntry {
	return logparse.ParseLine(line, hostname, source)
}

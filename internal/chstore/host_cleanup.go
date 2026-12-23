package chstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// CountJunkLogsForHost 在 ClickHouse 日志后端里数某台主机的垃圾日志：
// HTTP 探测行、残余 Host/close 行、带控制字符的乱码行。
func (s *Store) CountJunkLogsForHost(ctx context.Context, hostID, hostname string) (int64, error) {
	where := "host_id = '" + quote(hostID) + "'"
	if hostname != "" {
		where = "(" + where + " OR lower(hostname) = lower('" + quote(hostname) + "'))"
	}
	sql := fmt.Sprintf(`SELECT count() AS c FROM %s.logs WHERE %s AND (
		position(raw, 'HTTP/1.') > 0 OR position(raw, 'HTTP/2') > 0
		OR trimBoth(raw) IN ('localhost', 'close', 'Host: localhost')
		OR match(raw, '[\x00-\x08\x0B\x0C\x0E-\x1F]'))`, s.Database, where)
	data, err := s.query(ctx, sql)
	if err != nil {
		return 0, err
	}
	var row struct {
		C flexInt `json:"c"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &row); err != nil {
		return 0, err
	}
	return int64(row.C), nil
}

// DeleteLogsByHost 删除某台主机的全部日志（同步 mutation），返回删除条数。
func (s *Store) DeleteLogsByHost(ctx context.Context, hostID, hostname string) (int64, error) {
	where := "host_id = '" + quote(hostID) + "'"
	if hostname != "" {
		where = "(" + where + " OR lower(hostname) = lower('" + quote(hostname) + "'))"
	}
	cntSQL := fmt.Sprintf(`SELECT count() AS c FROM %s.logs WHERE %s`, s.Database, where)
	data, err := s.query(ctx, cntSQL)
	if err != nil {
		return 0, err
	}
	var row struct {
		C flexInt `json:"c"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &row); err != nil {
		return 0, err
	}
	if int64(row.C) == 0 {
		return 0, nil
	}
	delSQL := fmt.Sprintf(`ALTER TABLE %s.logs DELETE WHERE %s SETTINGS mutations_sync = 2`, s.Database, where)
	if err := s.exec(ctx, delSQL, nil); err != nil {
		return 0, err
	}
	return int64(row.C), nil
}

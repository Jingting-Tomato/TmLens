package store

import (
	"context"
	"log"
)

// CountJunkLogsForHost 在 PostgreSQL 日志后端里数某台主机的垃圾日志。
// 旧版本 syslog 把端口探测/二进制报文拆行后入库：HTTP 请求行、Host/close 残余行、
// 以及带大量控制字符/替换符的乱码行。
func (s *Store) CountJunkLogsForHost(ctx context.Context, hostID, hostname string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `
		SELECT count(*) FROM logs
		WHERE (($1 <> '' AND host_id = $1::uuid) OR ($2 <> '' AND lower(hostname) = lower($2)))
		  AND (raw ILIKE '%HTTP/1.%' OR raw ILIKE '%HTTP/2%'
		       OR btrim(raw) IN ('localhost', 'close', 'Host: localhost')
		       OR raw ~ '[[:cntrl:]]')`, hostID, hostname).Scan(&n)
	return n, err
}

// DeleteLogsByHost 删除某台主机的全部在线日志，返回删除条数。
func (s *Store) DeleteLogsByHost(ctx context.Context, hostID, hostname string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		DELETE FROM logs
		WHERE ($1 <> '' AND host_id = $1::uuid) OR ($2 <> '' AND lower(hostname) = lower($2))`, hostID, hostname)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// CleanupLegacyJunkSyslogHosts 清理旧版本遗留的虚假 syslog 资产：
// 端口探测/二进制乱码报文被拆行入库，来源 IP 被自动登记成以 IP 命名的 host，
// 随后又被误判离线刷出大量「主机状态异常」。只处理同时满足
// 「mode=syslog、hostname 与 ip 相同、确实存在垃圾日志」的主机，避免误删真实设备。
// 删除范围：垃圾主机的全部日志、事件、告警与主机记录本身。
func (s *Store) CleanupLegacyJunkSyslogHosts(ctx context.Context, logs LogStore) (int, error) {
	if logs == nil {
		return 0, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, hostname, ip FROM hosts
		WHERE mode = 'syslog' AND hostname <> '' AND ip <> '' AND hostname = ip`)
	if err != nil {
		return 0, err
	}
	type cand struct{ id, hostname, ip string }
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.hostname, &c.ip); err == nil {
			cands = append(cands, c)
		}
	}
	rows.Close()
	cleaned := 0
	for _, c := range cands {
		n, err := logs.CountJunkLogsForHost(ctx, c.id, c.hostname)
		if err != nil {
			log.Printf("[cleanup] 检查可疑主机 %s 日志失败: %v", c.hostname, err)
			continue
		}
		if n <= 0 {
			continue
		}
		dn, err := logs.DeleteLogsByHost(ctx, c.id, c.hostname)
		if err != nil {
			log.Printf("[cleanup] 删除主机 %s 垃圾日志失败: %v", c.hostname, err)
			continue
		}
		if _, err := s.Pool.Exec(ctx, `DELETE FROM events WHERE host_id = $1::uuid OR lower(hostname) = lower($2)`, c.id, c.hostname); err != nil {
			log.Printf("[cleanup] 删除主机 %s 事件失败: %v", c.hostname, err)
		}
		if _, err := s.Pool.Exec(ctx, `DELETE FROM alerts WHERE host_id = $1::uuid OR lower(hostname) = lower($2)`, c.id, c.hostname); err != nil {
			log.Printf("[cleanup] 删除主机 %s 告警失败: %v", c.hostname, err)
		}
		if _, err := s.Pool.Exec(ctx, `DELETE FROM hosts WHERE id = $1::uuid`, c.id); err != nil {
			log.Printf("[cleanup] 删除虚假主机 %s 失败: %v", c.hostname, err)
			continue
		}
		cleaned++
		log.Printf("[cleanup] 已清理虚假 syslog 主机 %s（日志 %d 条）", c.hostname, dn)
	}
	return cleaned, nil
}

package store

import (
	"context"
	"time"
)

// UpgradePackage 是一条上传的安装包 / 升级记录。
// FilePath / BackupPath 是服务端内部路径，不会出现在 JSON 响应里。
type UpgradePackage struct {
	ID         int64      `json:"id"`
	Version    string     `json:"version"`
	Filename   string     `json:"filename"`
	SizeBytes  int64      `json:"size_bytes"`
	SHA256     string     `json:"sha256"`
	Changelog  string     `json:"changelog"`
	FilePath   string     `json:"-"`
	Status     string     `json:"status"` // uploaded | applied | rolled_back
	BackupPath string     `json:"-"`
	UploadedBy string     `json:"uploaded_by"`
	UploadedAt time.Time  `json:"uploaded_at"`
	AppliedAt  *time.Time `json:"applied_at"`
}

const upgradeCols = `id, version, filename, size_bytes, sha256, changelog,
	file_path, status, backup_path, uploaded_by, uploaded_at, applied_at`

type rowScanner interface {
	Scan(dest ...interface{}) error
}

func scanUpgrade(row rowScanner) (*UpgradePackage, error) {
	var p UpgradePackage
	err := row.Scan(&p.ID, &p.Version, &p.Filename, &p.SizeBytes, &p.SHA256, &p.Changelog,
		&p.FilePath, &p.Status, &p.BackupPath, &p.UploadedBy, &p.UploadedAt, &p.AppliedAt)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// CreateUpgradePackage 保存一条上传记录。
func (s *Store) CreateUpgradePackage(ctx context.Context, p *UpgradePackage) (*UpgradePackage, error) {
	row := s.Pool.QueryRow(ctx, `INSERT INTO upgrade_packages
		(version, filename, size_bytes, sha256, changelog, file_path, status, backup_path, uploaded_by)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+upgradeCols,
		p.Version, p.Filename, p.SizeBytes, p.SHA256, p.Changelog, p.FilePath, p.Status, p.BackupPath, p.UploadedBy)
	return scanUpgrade(row)
}

// ListUpgradePackages 按上传时间倒序列出全部记录（含已回滚，便于审计追溯）。
func (s *Store) ListUpgradePackages(ctx context.Context) ([]*UpgradePackage, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+upgradeCols+` FROM upgrade_packages ORDER BY uploaded_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*UpgradePackage{}
	for rows.Next() {
		p, err := scanUpgrade(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetUpgradePackage 按 ID 取一条记录。
func (s *Store) GetUpgradePackage(ctx context.Context, id int64) (*UpgradePackage, error) {
	row := s.Pool.QueryRow(ctx, `SELECT `+upgradeCols+` FROM upgrade_packages WHERE id=$1`, id)
	return scanUpgrade(row)
}

// LatestAppliedUpgrade 取最近一次成功应用的版本（回滚用）。
func (s *Store) LatestAppliedUpgrade(ctx context.Context) (*UpgradePackage, error) {
	row := s.Pool.QueryRow(ctx, `SELECT `+upgradeCols+
		` FROM upgrade_packages WHERE status='applied' ORDER BY applied_at DESC NULLS LAST, id DESC LIMIT 1`)
	return scanUpgrade(row)
}

// MarkUpgradeApplied 标记某包已应用，并记录备份文件路径。
func (s *Store) MarkUpgradeApplied(ctx context.Context, id int64, backupPath string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE upgrade_packages SET status='applied', backup_path=$2, applied_at=now() WHERE id=$1`, id, backupPath)
	return err
}

// MarkUpgradeRolledBack 标记某版本已回滚。
func (s *Store) MarkUpgradeRolledBack(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE upgrade_packages SET status='rolled_back' WHERE id=$1`, id)
	return err
}

// DeleteUpgradePackage 删除上传记录。
func (s *Store) DeleteUpgradePackage(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM upgrade_packages WHERE id=$1`, id)
	return err
}

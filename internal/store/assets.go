package store

import (
	"context"
	"encoding/json"
	"time"
)

func (s *Store) CreateScanJob(ctx context.Context, target, ports, args, user string) (*ScanJob, error) {
	j := &ScanJob{}
	err := s.Pool.QueryRow(ctx, `INSERT INTO scan_jobs(target, ports, args, created_by)
		VALUES($1,$2,$3,$4) RETURNING id::text, target, ports, args, status, started_at`,
		target, ports, args, user).Scan(&j.ID, &j.Target, &j.Ports, &j.Args, &j.Status, &j.StartedAt)
	return j, err
}

func (s *Store) FinishScanJob(ctx context.Context, id, status string, hosts, ports int, errMsg string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE scan_jobs SET status=$2, hosts_found=$3, ports_found=$4,
		error=$5, finished_at=now() WHERE id=$1::uuid`, id, status, hosts, ports, errMsg)
	return err
}

func (s *Store) ListScanJobs(ctx context.Context, limit int) ([]*ScanJob, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.Pool.Query(ctx, `SELECT id::text, target, ports, args, status, hosts_found,
		ports_found, error, created_by, started_at, finished_at FROM scan_jobs
		ORDER BY started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ScanJob{}
	for rows.Next() {
		j := &ScanJob{}
		if err := rows.Scan(&j.ID, &j.Target, &j.Ports, &j.Args, &j.Status, &j.HostsFound,
			&j.PortsFound, &j.Error, &j.CreatedBy, &j.StartedAt, &j.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// UpsertAsset 写入扫描结果，返回 (是否新资产, 新增端口列表)。
func (s *Store) UpsertAsset(ctx context.Context, a *Asset, scanID string) (bool, []PortInfo, error) {
	prev, err := s.GetAsset(ctx, a.IP)
	isNew := err != nil
	oldPorts := map[int]bool{}
	if prev != nil {
		for _, p := range prev.Ports {
			oldPorts[p.Port] = true
		}
	}
	newPorts := []PortInfo{}
	for _, p := range a.Ports {
		if !oldPorts[p.Port] {
			newPorts = append(newPorts, p)
		}
	}
	ports, _ := json.Marshal(a.Ports)
	_, err = s.Pool.Exec(ctx, `INSERT INTO assets(ip, hostname, mac, vendor, os_guess, ports, open_count, last_seen, last_scan)
		VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,now(),$8::uuid)
		ON CONFLICT (ip) DO UPDATE SET hostname = EXCLUDED.hostname, mac = EXCLUDED.mac,
			vendor = EXCLUDED.vendor, os_guess = EXCLUDED.os_guess, ports = EXCLUDED.ports,
			open_count = EXCLUDED.open_count, last_seen = now(), last_scan = EXCLUDED.last_scan`,
		a.IP, a.Hostname, a.MAC, a.Vendor, a.OSGuess, string(ports), len(a.Ports), scanID)
	if err != nil {
		return false, nil, err
	}
	if isNew {
		s.fireEvent("asset_found", a)
		return true, a.Ports, nil
	}
	return false, newPorts, nil
}

func (s *Store) GetAsset(ctx context.Context, ip string) (*Asset, error) {
	var a Asset
	var ports []byte
	err := s.Pool.QueryRow(ctx, `SELECT ip, hostname, mac, vendor, os_guess, ports, open_count,
		first_seen, last_seen FROM assets WHERE ip = $1`, ip).
		Scan(&a.IP, &a.Hostname, &a.MAC, &a.Vendor, &a.OSGuess, &ports, &a.OpenCount, &a.FirstSeen, &a.LastSeen)
	if err != nil {
		return nil, err
	}
	a.Ports = []PortInfo{}
	_ = json.Unmarshal(ports, &a.Ports)
	return &a, nil
}

func (s *Store) ListAssets(ctx context.Context) ([]*Asset, error) {
	rows, err := s.Pool.Query(ctx, `SELECT ip, hostname, mac, vendor, os_guess, ports, open_count,
		first_seen, last_seen FROM assets ORDER BY inet_or_zero(ip), ip`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Asset{}
	for rows.Next() {
		var a Asset
		var ports []byte
		if err := rows.Scan(&a.IP, &a.Hostname, &a.MAC, &a.Vendor, &a.OSGuess, &ports,
			&a.OpenCount, &a.FirstSeen, &a.LastSeen); err != nil {
			return nil, err
		}
		a.Ports = []PortInfo{}
		_ = json.Unmarshal(ports, &a.Ports)
		item := a
		out = append(out, &item)
	}
	return out, rows.Err()
}

func (s *Store) CountAssets(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM assets`).Scan(&n)
	return n, err
}

// ---------- 用户 ----------

const userCols = `id, username, password_hash, display_name, role, email, phone, avatar, disabled,
	failed_attempts, locked_until, totp_secret, totp_enabled, must_change_password, password_changed_at, last_login_at, created_at`

func scanUser(s interface{ Scan(...interface{}) error }, u *User, hash *string) error {
	return s.Scan(&u.ID, &u.Username, hash, &u.DisplayName, &u.Role, &u.Email, &u.Phone, &u.Avatar, &u.Disabled,
		&u.FailedAttempts, &u.LockedUntil, &u.TOTPSecret, &u.TOTPEnabled, &u.MustChangePassword,
		&u.PasswordChangedAt, &u.LastLoginAt, &u.CreatedAt)
}

func (s *Store) UserByUsername(ctx context.Context, username string) (*User, string, error) {
	u := &User{}
	var hash string
	err := scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE username = $1`, username), u, &hash)
	if err != nil {
		return nil, "", err
	}
	return u, hash, nil
}

func (s *Store) UserByID(ctx context.Context, id int64) (*User, string, error) {
	u := &User{}
	var hash string
	err := scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, id), u, &hash)
	if err != nil {
		return nil, "", err
	}
	return u, hash, nil
}

// UserByEmail 找回密码用：邮箱必须非空，避免空邮箱匹配到多个账号。
func (s *Store) UserByEmail(ctx context.Context, email string) (*User, error) {
	u := &User{}
	var hash string
	err := scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE lower(email)=lower($1) AND email<>'' LIMIT 1`, email), u, &hash)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) TouchLogin(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET last_login_at=now(), failed_attempts=0, locked_until=NULL WHERE id = $1`, id)
	return err
}

// RecordLoginFailure 登录失败计数；超过阈值时写入 locked_until，返回是否已锁定。
func (s *Store) RecordLoginFailure(ctx context.Context, id int64, maxAttempts, lockMinutes int) (bool, error) {
	var until *time.Time
	err := s.Pool.QueryRow(ctx, `
		UPDATE users SET failed_attempts = failed_attempts + 1,
			locked_until = CASE WHEN failed_attempts + 1 >= $2 THEN now() + ($3::int * interval '1 minute') ELSE locked_until END
		WHERE id=$1 RETURNING locked_until`, id, maxAttempts, lockMinutes).Scan(&until)
	if err != nil {
		return false, err
	}
	return until != nil && until.After(time.Now()), nil
}

func (s *Store) UnlockUser(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET failed_attempts=0, locked_until=NULL WHERE id=$1`, id)
	return err
}

func (s *Store) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*User{}
	for rows.Next() {
		u := &User{}
		var hash string
		if err := scanUser(rows, u, &hash); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) CreateUser(ctx context.Context, u *User, hash string) error {
	return s.Pool.QueryRow(ctx, `INSERT INTO users(username, password_hash, display_name, role, email, phone, avatar)
		VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`, u.Username, hash, u.DisplayName, u.Role, u.Email, u.Phone, u.Avatar).Scan(&u.ID)
}

// UserUpdate 用户可编辑字段。所有资料字段都是指针：
// nil 表示「本次不改」，指向空串表示「清空」。空 Hash 表示不改密码。
//
// 之前这里是普通 string/bool，UpdateUserFull 无条件 SET 全部列；调用方只传
// TOTPSecret 或 Hash 时，display_name/role/email/phone 会被写成空串、disabled 被置回
// false。开启双因子或改密码后账号角色消失、资料被清空，就是这么来的。
type UserUpdate struct {
	DisplayName        *string
	Role               *string
	Email              *string
	Phone              *string
	Avatar             *string
	Disabled           *bool
	Hash               string
	TOTPSecret         *string // 非 nil 时覆盖密钥（指向空串表示清除）
	TOTPEnabled        *bool   // 非 nil 时覆盖开关
	MustChangePassword *bool   // 非 nil 时覆盖「首次登录强制改密」标志
}

func (s *Store) UpdateUserFull(ctx context.Context, id int64, in UserUpdate) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE users SET
			display_name = COALESCE($2::text, display_name),
			role = COALESCE($3::text, role),
			email = COALESCE($4::text, email),
			phone = COALESCE($5::text, phone),
			avatar = COALESCE($6::text, avatar),
			disabled = COALESCE($7::boolean, disabled),
			password_hash = CASE WHEN $8='' THEN password_hash ELSE $8 END,
			password_changed_at = CASE WHEN $8='' THEN password_changed_at ELSE now() END,
			totp_secret = COALESCE($9::text, totp_secret),
			totp_enabled = COALESCE($10::boolean, totp_enabled),
			must_change_password = COALESCE($11::boolean, must_change_password)
		WHERE id=$1`,
		id, in.DisplayName, in.Role, in.Email, in.Phone, in.Avatar, in.Disabled,
		in.Hash, in.TOTPSecret, in.TOTPEnabled, in.MustChangePassword)
	return err
}

// UpdateUser 保留旧签名给修改密码等简单场景：只动密码，不碰个人资料。
// 不能走 UpdateUserFull——那会把 phone/avatar 清成空串，抹掉本人在个人资料里改的内容。
func (s *Store) UpdateUser(ctx context.Context, id int64, displayName, role string, disabled bool, hash string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE users SET password_hash=$2, password_changed_at=now(), must_change_password=FALSE WHERE id=$1`, id, hash)
	return err
}

// ClearMustChange 仅清除首次改密标志（改密成功后调用，不碰密码本身）。
func (s *Store) ClearMustChange(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET must_change_password=FALSE WHERE id=$1`, id)
	return err
}

// UpdateProfile 本人改个人资料：只动姓名/邮箱/手机/头像，不碰角色、启停、密码、双因子。
// 头像允许传空串来清除（恢复姓名首字），因此不做「非空才覆盖」的特殊处理。
func (s *Store) UpdateProfile(ctx context.Context, id int64, displayName, email, phone, avatar string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET display_name=$2, email=$3, phone=$4, avatar=$5 WHERE id=$1`,
		id, displayName, email, phone, avatar)
	return err
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM users WHERE id = $1 AND username <> 'admin'`, id)
	return err
}

// ---------- 设置 ----------

func (s *Store) GetSetting(ctx context.Context, key string) (json.RawMessage, error) {
	var raw []byte
	err := s.Pool.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, key).Scan(&raw)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *Store) SetSetting(ctx context.Context, key string, v interface{}) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO settings(key, value, updated_at) VALUES($1,$2::jsonb,now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, string(b))
	return err
}

func (s *Store) DelSetting(ctx context.Context, key string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM settings WHERE key = $1`, key)
	return err
}

func (s *Store) Audit(ctx context.Context, user, action, ip string, detail map[string]interface{}) {
	b, _ := json.Marshal(orEmpty(detail))
	_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_logs(username, action, detail, ip) VALUES($1,$2,$3::jsonb,$4)`,
		user, action, string(b), ip)
}

var _ = time.Now

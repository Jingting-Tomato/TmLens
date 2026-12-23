package store

import (
	"context"
	"encoding/json"
	"time"
)

// 角色与密码重置令牌的数据访问。权限点定义放在 api 层（与路由表同源），
// 这里只负责把 JSONB 数组读成 []string，不解释含义。

const roleCols = `id, code, name, description, permissions, builtin, created_at, updated_at`

func scanRole(s interface{ Scan(...interface{}) error }) (*Role, error) {
	r := &Role{}
	var raw []byte
	if err := s.Scan(&r.ID, &r.Code, &r.Name, &r.Description, &raw, &r.Builtin, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &r.Permissions)
	}
	if r.Permissions == nil {
		r.Permissions = []string{}
	}
	return r, nil
}

func (s *Store) ListRoles(ctx context.Context) ([]*Role, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+roleCols+` FROM roles ORDER BY builtin DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Role{}
	for rows.Next() {
		r, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) RoleByCode(ctx context.Context, code string) (*Role, error) {
	return scanRole(s.Pool.QueryRow(ctx, `SELECT `+roleCols+` FROM roles WHERE code=$1`, code))
}

func (s *Store) RoleByID(ctx context.Context, id int64) (*Role, error) {
	return scanRole(s.Pool.QueryRow(ctx, `SELECT `+roleCols+` FROM roles WHERE id=$1`, id))
}

func (s *Store) CreateRole(ctx context.Context, r *Role) error {
	b, _ := json.Marshal(r.Permissions)
	return s.Pool.QueryRow(ctx, `
		INSERT INTO roles(code,name,description,permissions,builtin)
		VALUES($1,$2,$3,$4::jsonb,FALSE) RETURNING id,created_at,updated_at`,
		r.Code, r.Name, r.Description, string(b)).Scan(&r.ID, &r.CreatedAt, &r.UpdatedAt)
}

func (s *Store) UpdateRole(ctx context.Context, r *Role) error {
	b, _ := json.Marshal(r.Permissions)
	_, err := s.Pool.Exec(ctx, `
		UPDATE roles SET name=$2, description=$3, permissions=$4::jsonb, updated_at=now()
		WHERE id=$1 AND builtin=FALSE`, r.ID, r.Name, r.Description, string(b))
	return err
}

func (s *Store) DeleteRole(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM roles WHERE id=$1 AND builtin=FALSE`, id)
	return err
}

// CountUsersByRole 删除角色前检查是否仍被用户引用。
func (s *Store) CountUsersByRole(ctx context.Context, code string) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE role=$1`, code).Scan(&n)
	return n, err
}

// SeedRoles 内置角色只在首次写入，之后不覆盖管理员在界面上改过的权限。
func (s *Store) SeedRoles(ctx context.Context, seeds []*Role) error {
	for _, r := range seeds {
		b, _ := json.Marshal(r.Permissions)
		_, err := s.Pool.Exec(ctx, `
			INSERT INTO roles(code,name,description,permissions,builtin)
			VALUES($1,$2,$3,$4::jsonb,TRUE) ON CONFLICT(code) DO NOTHING`,
			r.Code, r.Name, r.Description, string(b))
		if err != nil {
			return err
		}
	}
	return nil
}

// ---------- 密码重置 ----------

func (s *Store) CreatePasswordReset(ctx context.Context, userID int64, token string, ttl time.Duration) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO password_resets(user_id, token, expires_at) VALUES($1,$2,$3)`,
		userID, token, time.Now().Add(ttl))
	return err
}

// LookupPasswordReset 只读校验令牌，不消费。用于先校验新密码策略，
// 避免用户密码不合规时令牌已经被烧掉、只能重新发邮件。
func (s *Store) LookupPasswordReset(ctx context.Context, token string) (int64, error) {
	var userID int64
	err := s.Pool.QueryRow(ctx, `
		SELECT user_id FROM password_resets
		WHERE token=$1 AND used_at IS NULL AND expires_at>now()`, token).Scan(&userID)
	return userID, err
}

// ConsumePasswordReset 校验令牌并置为已用，返回 user_id。一次性令牌，重复消费返回 0。
func (s *Store) ConsumePasswordReset(ctx context.Context, token string) (int64, error) {
	var userID int64
	err := s.Pool.QueryRow(ctx, `
		UPDATE password_resets SET used_at=now()
		WHERE token=$1 AND used_at IS NULL AND expires_at>now()
		RETURNING user_id`, token).Scan(&userID)
	return userID, err
}

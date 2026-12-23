package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// isUniqueViolation 判断是否撞了唯一索引（PG 错误码 23505），用来给现场一句人话。
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}

// CatalogItem 资产标识库的一条记录。
// kind 决定这一行是什么：device_type（设备类型）/ device_node（设备子项，挂在类型下）/
// vendor（厂商）/ model（型号，挂在厂商下）/ os（系统，按 os_type 分组）/ database（数据库）。
type CatalogItem struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	OSType    string    `json:"os_type"`
	ParentID  *int64    `json:"parent_id"`
	Name      string    `json:"name"`
	Alias     string    `json:"alias"`
	Vendor    string    `json:"vendor"`
	Version   string    `json:"version"`
	Note      string    `json:"note"`
	Logo      string    `json:"-"` // 落盘文件名，只在前端拿 logo_url
	LogoURL   string    `json:"logo_url"`
	Builtin   bool      `json:"builtin"`
	Sort      int       `json:"sort"`
	Models    int       `json:"models"` // 仅厂商行返回型号数
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// 系统类型是固定枚举，页面只用来分组筛选，不允许新增。
var CatalogOSTypes = []string{"linux", "windows", "unix", "other"}

var CatalogKinds = map[string]bool{
	"device_type": true, "device_node": true,
	"vendor": true, "model": true, "os": true, "database": true,
}

func catalogOSName(t string) string {
	switch t {
	case "linux":
		return "Linux"
	case "windows":
		return "Windows Server"
	case "unix":
		return "Unix"
	case "other":
		return "其他"
	}
	return t
}

const catalogCols = `id, kind, os_type, parent_id, name, alias, vendor, version, note, logo, logo_ver, builtin, sort, created_at, updated_at`

func (s *Store) scanCatalog(sc interface{ Scan(...interface{}) error }) (*CatalogItem, error) {
	var it CatalogItem
	var logoVer int64
	if err := sc.Scan(&it.ID, &it.Kind, &it.OSType, &it.ParentID, &it.Name, &it.Alias,
		&it.Vendor, &it.Version, &it.Note, &it.Logo, &logoVer, &it.Builtin, &it.Sort,
		&it.CreatedAt, &it.UpdatedAt); err != nil {
		return nil, err
	}
	if it.Logo != "" {
		it.LogoURL = "/api/catalog/logo/" + it.Logo
	}
	return &it, nil
}

// ListCatalog 返回全部条目（量很小，直接全量给前端，前端按 kind 分组）。
// 厂商行附带型号数量，便于表格里直接显示「N 个型号」。
func (s *Store) ListCatalog(ctx context.Context) ([]CatalogItem, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT `+catalogCols+`,
		       (SELECT count(*) FROM asset_catalog m WHERE m.kind='model' AND m.parent_id = asset_catalog.id)
		FROM asset_catalog
		ORDER BY CASE kind WHEN 'device_type' THEN 0 WHEN 'device_node' THEN 1
		                  WHEN 'os' THEN 2 WHEN 'vendor' THEN 3 WHEN 'model' THEN 4 ELSE 5 END,
		         os_type,
		         CASE WHEN kind IN ('device_node','model') THEN COALESCE(parent_id,0) ELSE 0 END,
		         sort, lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CatalogItem{}
	for rows.Next() {
		var it CatalogItem
		var logoVer int64
		if err := rows.Scan(&it.ID, &it.Kind, &it.OSType, &it.ParentID, &it.Name, &it.Alias,
			&it.Vendor, &it.Version, &it.Note, &it.Logo, &logoVer, &it.Builtin, &it.Sort,
			&it.CreatedAt, &it.UpdatedAt, &it.Models); err != nil {
			return nil, err
		}
		if it.Logo != "" {
			it.LogoURL = "/api/catalog/logo/" + it.Logo
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) GetCatalog(ctx context.Context, id int64) (*CatalogItem, error) {
	row := s.Pool.QueryRow(ctx, `SELECT `+catalogCols+` FROM asset_catalog WHERE id=$1`, id)
	it, err := s.scanCatalog(row)
	if err != nil {
		return nil, ErrNotFound
	}
	return it, nil
}

// CreateCatalog 新增一条；同 kind + 同名（同上级）视为重复。
// 设备子项的 sort 由服务端算到同类型末尾，避免现场新增的项乱插到中间。
func (s *Store) CreateCatalog(ctx context.Context, in *CatalogItem) (*CatalogItem, error) {
	if in.Kind == "device_node" && in.ParentID != nil {
		var next int
		if err := s.Pool.QueryRow(ctx, `
			SELECT COALESCE(max(sort), 99) + 1 FROM asset_catalog
			WHERE kind='device_node' AND parent_id=$1`, *in.ParentID).Scan(&next); err == nil {
			in.Sort = next
		}
	}
	row := s.Pool.QueryRow(ctx, `
		INSERT INTO asset_catalog(kind, os_type, parent_id, name, alias, vendor, version, note, builtin, sort)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING `+catalogCols,
		in.Kind, in.OSType, in.ParentID, in.Name, in.Alias, in.Vendor, in.Version, in.Note, in.Builtin, in.Sort)
	it, err := s.scanCatalog(row)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, errors.New("同类型下已有同名条目，换个名字或在原条目上改")
		}
		return nil, err
	}
	return it, nil
}

func (s *Store) UpdateCatalog(ctx context.Context, in *CatalogItem) (*CatalogItem, error) {
	row := s.Pool.QueryRow(ctx, `
		UPDATE asset_catalog SET
			os_type=$2, parent_id=$3, name=$4, alias=$5, vendor=$6, version=$7, note=$8, sort=$9,
			updated_at=now()
		WHERE id=$1
		RETURNING `+catalogCols,
		in.ID, in.OSType, in.ParentID, in.Name, in.Alias, in.Vendor, in.Version, in.Note, in.Sort)
	it, err := s.scanCatalog(row)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, errors.New("同类型下已有同名条目，换个名字或在原条目上改")
		}
		return nil, err
	}
	return it, nil
}

// DeleteCatalog 删除条目：删厂商会连带删掉它的型号（外键 CASCADE）。
// 内置条目同样允许删，删掉就不再随升级回来（种子只跑一次）。
func (s *Store) DeleteCatalog(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM asset_catalog WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetCatalogLogo 记录 logo 文件名与版本号；旧文件由 API 层负责清理。
func (s *Store) SetCatalogLogo(ctx context.Context, id int64, file string, ver int64) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE asset_catalog SET logo=$2, logo_ver=$3, updated_at=now() WHERE id=$1`, id, file, ver)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------- 设备类型（资产分类） ----------------

// DeviceType 一级分类，DeviceNode 是它下面可增删的子项。
type deviceSeed struct {
	name, alias string
	sort        int
	nodes       []struct{ name, alias string }
}

// seedDeviceTypes 首次启动写入设备类型与子项。用独立标记只跑一次：
// 老库升级上来也会补一份，现场删改后不会再被写回。
func (s *Store) seedDeviceTypes(ctx context.Context) error {
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM settings WHERE key='catalog_device_seed'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}

	seeds := []deviceSeed{
		{"安全设备", "Security", 100, []struct{ name, alias string }{
			{"Web应用防火墙", "WAF"}, {"数据库审计", "DBAudit"}, {"入侵检测系统", "IDS"},
			{"入侵防御系统", "IPS"}, {"堡垒机", "Bastion"}, {"VPN 网关", "VPN"},
			{"上网行为管理", "ACG"}, {"防病毒网关", "AV Gateway"}, {"日志审计", "Log Audit"},
			{"漏洞扫描", "Scanner"},
		}},
		{"网络设备", "Network", 110, []struct{ name, alias string }{
			{"路由器", "Router"}, {"交换机", "Switch"}, {"硬件防火墙", "Firewall"},
			{"负载均衡", "SLB"}, {"无线 AP", "AP"}, {"光端机", "Media Converter"}, {"网闸", "GAP"},
		}},
		{"应用系统", "Application", 120, []struct{ name, alias string }{
			{"ERP", "ERP"}, {"CRM", "CRM"}, {"OA", "OA"}, {"Nginx 代理服务", "Nginx"},
			{"Apache", "Apache"}, {"Tomcat", "Tomcat"}, {"中间件", "Middleware"},
			{"Web 应用", "Web"}, {"邮件系统", "Mail"},
		}},
		{"数据库", "Database", 130, []struct{ name, alias string }{
			{"MySQL", "MySQL"}, {"Oracle", "Oracle"}, {"SQL Server", "MSSQL"},
			{"PostgreSQL", "Postgres"}, {"Redis", "Redis"}, {"MongoDB", "MongoDB"},
			{"达梦 DM", "DM8"}, {"人大金仓", "Kingbase"},
		}},
		{"服务器", "Server", 140, []struct{ name, alias string }{
			{"Linux 服务器系统", "Linux Server"}, {"WinSer 服务器系统", "Windows Server"},
			{"Unix 服务器", "Unix Server"}, {"虚拟化平台", "Virtualization"}, {"云主机", "Cloud VM"},
		}},
		{"终端", "Endpoint", 150, []struct{ name, alias string }{
			{"Windows 终端", "Windows"}, {"macOS 终端", "macOS"}, {"Linux 终端", "Linux"},
			{"打印机", "Printer"}, {"扫描仪", "Scanner"}, {"移动终端", "Mobile"},
		}},
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	for _, t := range seeds {
		var id int64
		err := tx.QueryRow(ctx, `
			SELECT id FROM asset_catalog
			WHERE kind='device_type' AND COALESCE(parent_id,0)=0 AND lower(name)=lower($1)`, t.name).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `
				INSERT INTO asset_catalog(kind, name, alias, builtin, sort)
				VALUES('device_type',$1,$2,TRUE,$3) RETURNING id`, t.name, t.alias, t.sort).Scan(&id)
		}
		if err != nil {
			return fmt.Errorf("seed device_type %s: %w", t.name, err)
		}
		for i, nd := range t.nodes {
			if _, err := tx.Exec(ctx, `
				INSERT INTO asset_catalog(kind, parent_id, name, alias, builtin, sort)
				VALUES('device_node',$1,$2,$3,TRUE,$4)
				ON CONFLICT DO NOTHING`, id, nd.name, nd.alias, 100+i); err != nil {
				return fmt.Errorf("seed device_node %s: %w", nd.name, err)
			}
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO settings(key, value) VALUES('catalog_device_seed','{"v":1}'::jsonb)
		ON CONFLICT (key) DO NOTHING`); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Printf("[init] 设备类型已初始化：%d 个一级分类\n", len(seeds))
	return nil
}

// ---------------- 种子数据 ----------------

// seedCatalog 首次启动写入内置清单：系统按 Linux / Windows / Unix 分好，
// 厂商带常见型号，数据库带厂商与版本。用 settings 标记只跑一次，
// 现场删掉内置条目后不会再被写回来。
func (s *Store) seedCatalog(ctx context.Context) error {
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM settings WHERE key='catalog_seed'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}

	// 厂商 -> 型号
	vendors := []struct {
		name, alias string
		models      []string
	}{
		{"华为", "Huawei", []string{"USG6000E", "USG9500", "S5720", "CE6800"}},
		{"新华三", "H3C", []string{"SecPath F1000", "SecPath F5000", "S5130", "S12500"}},
		{"思科", "Cisco", []string{"ASA 5515-X", "Firepower 2110", "Catalyst 9300", "ISR 4331"}},
		{"深信服", "Sangfor", []string{"AF-1000", "AC-1000", "SSL VPN M7"}},
		{"天融信", "Topsec", []string{"NGFW4000", "TopSAG"}},
		{"绿盟", "NSFOCUS", []string{"NF-SI", "NIPS"}},
		{"启明星辰", "Venus", []string{"天清汉马 USG", "天阗 IDS"}},
		{"山石网科", "Hillstone", []string{"SG-6000", "E-3960"}},
		{"锐捷", "Ruijie", []string{"RG-NBS", "RG-S5750"}},
		{"飞塔", "Fortinet", []string{"FortiGate 100F", "FortiGate 600E"}},
		{"派拓网络", "Palo Alto", []string{"PA-3220", "PA-5220"}},
		{"瞻博", "Juniper", []string{"SRX340", "EX4300"}},
		{"F5", "F5 Networks", []string{"BIG-IP i2600", "BIG-IP i5800"}},
		{"微软", "Microsoft", []string{"Windows Server 2016", "Windows Server 2019", "Windows Server 2022"}},
		{"红帽", "Red Hat", []string{"RHEL 7", "RHEL 8", "RHEL 9"}},
		{"Canonical", "Canonical", []string{"Ubuntu 20.04 LTS", "Ubuntu 22.04 LTS", "Ubuntu 24.04 LTS"}},
		{"SUSE", "SUSE", []string{"SLES 12", "SLES 15"}},
		{"甲骨文", "Oracle", []string{"Oracle Linux 8", "Oracle Database 19c"}},
		{"达梦", "Dameng", []string{"DM8"}},
		{"人大金仓", "Kingbase", []string{"KingbaseES V8"}},
		{"中兴", "ZTE", []string{"ZXSEC US"}},
	}

	// 系统：os_type -> 名称（别名，厂商）
	type osRow struct{ typ, name, alias, vendor string }
	osRows := []osRow{
		// Linux 发行版（按基础发行版分类）
		{"linux", "Debian", "Debian", "Debian"},
		{"linux", "Ubuntu", "Ubuntu", "Canonical"},
		{"linux", "Kali Linux", "Kali", "Offensive Security"},
		{"linux", "Linux Mint", "Mint", "Linux Mint"},
		{"linux", "Pop!_OS", "PopOS", "System76"},
		{"linux", "elementary OS", "elementary", "elementary"},
		{"linux", "Zorin OS", "Zorin", "Zorin"},
		{"linux", "Peppermint OS", "Peppermint", "Peppermint"},
		{"linux", "Tails", "Tails", "Tails"},
		{"linux", "Kubuntu", "Kubuntu", "Canonical"},
		{"linux", "Xubuntu", "Xubuntu", "Canonical"},
		{"linux", "Lubuntu", "Lubuntu", "Canonical"},
		{"linux", "Q4OS", "Q4OS", "Q4OS"},
		{"linux", "Arch Linux", "Arch", "Arch"},
		{"linux", "Manjaro", "Manjaro", "Manjaro"},
		{"linux", "EndeavourOS", "Endeavour", "EndeavourOS"},
		{"linux", "ArcoLinux", "Arco", "ArcoLinux"},
		{"linux", "Artix Linux", "Artix", "Artix"},
		{"linux", "CachyOS", "CachyOS", "CachyOS"},
		{"linux", "Garuda Linux", "Garuda", "Garuda"},
		{"linux", "NixOS", "NixOS", "NixOS"},
		{"linux", "Linux Lite", "Lite", "Linux Lite"},
		{"linux", "Clear Linux", "Clear", "Intel"},
		{"linux", "Red Hat Enterprise Linux", "RHEL", "Red Hat"},
		{"linux", "Fedora", "Fedora", "Red Hat"},
		{"linux", "CentOS", "CentOS", "CentOS"},
		{"linux", "Rocky Linux", "Rocky", "Rocky Enterprise Software Foundation"},
		{"linux", "AlmaLinux", "Alma", "AlmaLinux OS Foundation"},
		{"linux", "Nobara", "Nobara", "Nobara"},
		{"linux", "Slackware", "Slackware", "Slackware"},
		{"linux", "Salix", "Salix", "Salix"},
		{"linux", "Porteus", "Porteus", "Porteus"},
		{"linux", "Zenwalk", "Zenwalk", "Zenwalk"},
		{"linux", "Gentoo", "Gentoo", "Gentoo Foundation"},
		{"linux", "Calculate Linux", "Calculate", "Calculate"},
		{"linux", "Sabayon", "Sabayon", "Sabayon"},
		{"linux", "Chromium OS", "ChromiumOS", "Chromium"},
		{"linux", "openSUSE", "openSUSE", "SUSE"},
		{"linux", "SUSE Linux Enterprise", "SLES", "SUSE"},
		{"linux", "Alpine Linux", "Alpine", "Alpine"},
		{"linux", "postmarketOS", "postmarketOS", "postmarketOS"},
		{"linux", "Void Linux", "Void", "Void"},
		{"linux", "Solus", "Solus", "Solus"},
		{"linux", "OpenMandriva", "OpenMandriva", "OpenMandriva"},
		{"linux", "ROSA", "ROSA", "ROSA"},
		{"linux", "PCLinuxOS", "PCLinuxOS", "PCLinuxOS"},
		{"linux", "Puppy Linux", "Puppy", "Puppy"},
		{"linux", "Tiny Core Linux", "TinyCore", "Tiny Core"},
		{"linux", "Android", "Android", "Google"},
		{"linux", "LineageOS", "LineageOS", "LineageOS"},
		// 国产发行版
		{"linux", "统信 UOS", "UOS", "统信软件"},
		{"linux", "银河麒麟", "Kylin", "麒麟软件"},
		{"linux", "中标麒麟", "NeoKylin", "麒麟软件"},
		{"linux", "优麒麟", "Ubuntu Kylin", "麒麟软件"},
		{"linux", "深度 Deepin", "Deepin", "深度科技"},
		{"linux", "openEuler", "openEuler", "开放原子基金会"},
		{"linux", "龙蜥 Anolis OS", "Anolis", "阿里云"},
		{"linux", "Alibaba Cloud Linux", "AliyunLinux", "阿里云"},
		{"linux", "TencentOS Server", "TencentOS", "腾讯云"},
		{"linux", "OpenCloudOS", "OpenCloudOS", "OpenCloudOS"},
		{"linux", "红旗 Linux", "RedFlag", "红旗软件"},
		// Windows
		{"windows", "Windows Server 2008 R2", "WinSer 2008R2", "微软"},
		{"windows", "Windows Server 2012 R2", "WinSer 2012R2", "微软"},
		{"windows", "Windows Server 2016", "WinSer 2016", "微软"},
		{"windows", "Windows Server 2019", "WinSer 2019", "微软"},
		{"windows", "Windows Server 2022", "WinSer 2022", "微软"},
		{"windows", "Windows Server 2025", "WinSer 2025", "微软"},
		{"windows", "Windows 10", "Win10", "微软"},
		{"windows", "Windows 11", "Win11", "微软"},
		// Unix
		{"unix", "AIX", "AIX", "IBM"},
		{"unix", "Solaris", "Solaris", "Oracle"},
		{"unix", "HP-UX", "HPUX", "HPE"},
		{"unix", "FreeBSD", "FreeBSD", "FreeBSD Foundation"},
		{"unix", "macOS", "macOS", "Apple"},
	}

	dbs := []struct{ name, alias, vendor, version string }{
		{"MySQL", "MySQL", "Oracle", "8.0"},
		{"MariaDB", "MariaDB", "MariaDB Foundation", "10.x"},
		{"PostgreSQL", "Postgres", "PostgreSQL", "16"},
		{"Oracle Database", "Oracle", "甲骨文", "19c"},
		{"Microsoft SQL Server", "MSSQL", "微软", "2019"},
		{"Redis", "Redis", "Redis", "7.x"},
		{"MongoDB", "MongoDB", "MongoDB", "6.0"},
		{"ClickHouse", "ClickHouse", "ClickHouse", "24.x"},
		{"Elasticsearch", "ES", "Elastic", "8.x"},
		{"达梦 DM", "DM8", "达梦", "DM8"},
		{"人大金仓 KingbaseES", "Kingbase", "人大金仓", "V8"},
		{"神通 Oscar", "Oscar", "神舟通用", "7"},
		{"瀚高 HighGo", "HighGo", "瀚高", "6"},
		{"南大通用 GBase", "GBase", "南大通用", "8a"},
		{"OceanBase", "OceanBase", "蚂蚁集团", "4.x"},
		{"TiDB", "TiDB", "平凯星辰", "7.x"},
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	ids := map[string]int64{}
	for i, v := range vendors {
		var id int64
		err := tx.QueryRow(ctx, `
			INSERT INTO asset_catalog(kind, name, alias, builtin, sort) VALUES('vendor',$1,$2,TRUE,$3)
			RETURNING id`, v.name, v.alias, 100+i).Scan(&id)
		if err != nil {
			return fmt.Errorf("seed vendor %s: %w", v.name, err)
		}
		ids[v.name] = id
		for j, m := range v.models {
			if _, err := tx.Exec(ctx, `
				INSERT INTO asset_catalog(kind, parent_id, name, vendor, builtin, sort)
				VALUES('model',$1,$2,$3,TRUE,$4)`, id, m, v.name, 100+j); err != nil {
				return fmt.Errorf("seed model %s: %w", m, err)
			}
		}
	}
	for i, o := range osRows {
		if _, err := tx.Exec(ctx, `
			INSERT INTO asset_catalog(kind, os_type, name, alias, vendor, builtin, sort)
			VALUES('os',$1,$2,$3,$4,TRUE,$5)`, o.typ, o.name, o.alias, o.vendor, 100+i); err != nil {
			return fmt.Errorf("seed os %s: %w", o.name, err)
		}
	}
	for i, d := range dbs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO asset_catalog(kind, name, alias, vendor, version, builtin, sort)
			VALUES('database',$1,$2,$3,$4,TRUE,$5)`, d.name, d.alias, d.vendor, d.version, 100+i); err != nil {
			return fmt.Errorf("seed db %s: %w", d.name, err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO settings(key, value) VALUES('catalog_seed','{"v":1}'::jsonb)
		ON CONFLICT (key) DO NOTHING`); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Printf("[init] 资产标识库已初始化：%d 个厂商、%d 个系统、%d 个数据库\n", len(vendors), len(osRows), len(dbs))
	return nil
}

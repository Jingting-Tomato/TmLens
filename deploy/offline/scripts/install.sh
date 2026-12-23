#!/usr/bin/env bash
# TmLens 离线安装：全部依赖随包，目标机不需要联网。
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
PKG_ROOT=$(cd "$SCRIPT_DIR/.." && pwd)
# shellcheck source=common.sh
source "$SCRIPT_DIR/common.sh"

VERSION=$(cat "$PKG_ROOT/version" 2>/dev/null || echo unknown)
export DEBIAN_FRONTEND=noninteractive
# 数据库密码每次安装随机生成（只含字母数字，URL 中无需再转义）。
DB_PASS="${TMLENS_DB_PASS:-$(head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 20)}"
DB_PASS_ENC="$DB_PASS"
ADMIN_PASS='Admin@123.'
BACKUP_DIR=/var/backups/tmlens-sysops
# Web 入口只提供 HTTPS，安装时默认 443；若 443 已被别的站点占用，
# 用 --https-port 20443 指定其它端口（装完可在「系统设置 → 访问与安全」再改）。
HTTPS_PORT=443

ASSUME_YES=0
SKIP_NET=0
SKIP_RENAME=0
INSTALL_DIR=""
DATA_DIR=""
IFACE=""
IP_ADDR=""

usage() {
  cat <<EOF
用法: sudo bash install.sh [选项]
  -y, --yes                 全部使用默认值，不再询问
      --install-dir DIR     程序安装目录（默认 /opt/loglens）
      --data-dir DIR        数据存放目录（默认取可用空间最大的分区下的 loglens）
      --iface IFACE         默认网口（如 eth0）
      --ip CIDR|dhcp        默认网口地址（如 10.0.0.28/24）
      --no-rename           不立即把网卡改成 eth0/eth1（重启才生效）
      --https-port PORT     Web 入口 HTTPS 端口（默认 443；443 被占用时改其它端口）
      --skip-network        完全跳过网络设置
  -h, --help                显示帮助
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    -y|--yes) ASSUME_YES=1 ;;
    --install-dir) INSTALL_DIR="${2:-}"; shift ;;
    --data-dir) DATA_DIR="${2:-}"; shift ;;
    --iface) IFACE="${2:-}"; shift ;;
    --ip) IP_ADDR="${2:-}"; shift ;;
    --no-rename) SKIP_RENAME=1 ;;
    --https-port) HTTPS_PORT="${2:-}"; shift ;;
    --skip-network) SKIP_NET=1 ;;
    -h|--help) usage; exit 0 ;;
    *) die "未知参数: $1（用 --help 查看用法）" ;;
  esac
  shift
done
export ASSUME_YES

banner "TmLens 安装 $VERSION" "Ubuntu 24.04 x86_64 - 全过程无需联网"
require_root
check_arch
check_os

compgen -G "$PKG_ROOT/deps/*.deb" >/dev/null || die "安装包缺少 deps/*.deb，请重新下载完整离线包"
[ -f "$PKG_ROOT/bin/loglens-server" ] || die "安装包缺少程序文件 bin/loglens-server"

mkdir -p "$BACKUP_DIR"
if [ -f /etc/loglens/install-state.env ]; then
  warn "检测到本机已有 TmLens 安装记录"
  if [ "$ASSUME_YES" = 0 ]; then
    confirm "继续覆盖安装？（原位升级建议用 update.sh）" || cancelled "用户取消覆盖安装"
  fi
fi

# ---------------------------------------------------------------- 1 依赖
step "1/9 安装内置系统依赖（离线）"
DEBS=("$PKG_ROOT"/deps/*.deb)
TOTAL_DEBS=${#DEBS[@]}
info "本地依赖包共 $TOTAL_DEBS 个，分批安装并显示进度"
BATCH=8
BATCH_NO=0
DONE_DEBS=0
install_failed=0
while [ "$DONE_DEBS" -lt "$TOTAL_DEBS" ]; do
  BATCH_NO=$((BATCH_NO+1))
  END=$((DONE_DEBS+BATCH))
  [ "$END" -le "$TOTAL_DEBS" ] || END=$TOTAL_DEBS
  BATCH_DEBS=("${DEBS[@]:$DONE_DEBS:$((END-DONE_DEBS))}")
  DONE_DEBS=$END
  if ! dpkg -i "${BATCH_DEBS[@]}" >"$BACKUP_DIR/dpkg-install.log" 2>&1; then
    install_failed=1
    break
  fi
  progress_bar "$DONE_DEBS" "$TOTAL_DEBS" "系统依赖"
done
if [ "$install_failed" = 1 ]; then
  info "分批安装遇到依赖顺序问题，改用整批重试一次"
  if ! dpkg -i "${DEBS[@]}" >"$BACKUP_DIR/dpkg-install.log" 2>&1; then
    tail -n 60 "$BACKUP_DIR/dpkg-install.log" >&2
    die "系统依赖安装失败，详见 $BACKUP_DIR/dpkg-install.log"
  fi
  progress_bar "$TOTAL_DEBS" "$TOTAL_DEBS" "系统依赖"
fi
dpkg --configure -a >>"$BACKUP_DIR/dpkg-install.log" 2>&1 || true
for bin in nginx psql clickhouse netplan ip ethtool nmap; do
  command -v "$bin" >/dev/null 2>&1 || die "系统组件未安装成功，请查看 $BACKUP_DIR/dpkg-install.log"
done
ok "系统依赖安装完成"
systemctl daemon-reload

# ---------------------------------------------------------------- 2 网卡
step "2/9 规范化网卡名（eth0 / eth1 / ...）"
# 映射表先写临时文件：此时 /etc/loglens 还没建好，直接写会先造出真实目录，
# 后面 link_path 只能把它搬到备份目录，留下无谓的 [警告]。
RENAME_MAP_TMP=/tmp/tmlens-netname-map.json
rm -f "$RENAME_MAP_TMP"
rename_nics() {
  TMLENS_NETNAME_MAP="$RENAME_MAP_TMP" bash "$PKG_ROOT/deploy/tmlens-netnames.sh" --apply-now
}
if [ "$SKIP_RENAME" = 1 ]; then
  info "按参数要求跳过网卡改名（udev 规则仍未写入）"
elif [ -n "${SSH_CONNECTION:-}${SSH_TTY:-}" ] && [ "$ASSUME_YES" = 0 ]; then
  warn "当前是 SSH 会话，立即改网卡名会中断连接，建议在本地控制台执行安装"
  if confirm "仍要现在改名并继续？"; then
    rename_nics || warn "网卡立即改名失败，重启后仍会按 udev 规则生效"
  else
    info "跳过立即改名；后续使用当前网卡名完成配置"
  fi
else
  rename_nics || warn "网卡立即改名失败，重启后仍会按 udev 规则生效"
fi

# ---------------------------------------------------------------- 3 目录
step "3/9 选择安装目录与数据目录"

# 不打印分区表；按可用空间自动给出合理默认，用户回车继续或手动指定。
default_install_dir() {
  local src total avail target cand
  while read -r src total avail target; do
    if [ "$target" = "/" ]; then
      [ "${avail:-0}" -ge $((10*1024*1024*1024)) ] 2>/dev/null || continue
      for cand in /opt/loglens /opt/tmlens /usr/local/tmlens; do
        if [ -d "$cand" ] && [ ! -f "$cand/.tmlens-installed" ] && [ -n "$(ls -A "$cand" 2>/dev/null)" ]; then
          continue
        fi
        printf '%s' "$cand"; return 0
      done
    else
      printf '%s/opt/loglens' "${target%/}"; return 0
    fi
  done < <(list_partitions)
  printf '/opt/loglens'
}

# 数据目录：取可用空间最大、与程序目录互不包含、且未被其它文件占用的挂载点。
default_data_for() {
  local inst=${1:-} src total avail target d
  while read -r src total avail target; do
    if [ "$target" = "/" ]; then d=/loglens; else d="${target%/}/loglens"; fi
    [ -n "$inst" ] && {
      case "$d" in "$inst"|"$inst"/*) continue ;; esac
      case "$inst" in "$d"|"$d"/*) continue ;; esac
    }
    if [ -d "$d" ] && [ ! -f "$d/.tmlens-data" ] && [ -n "$(ls -A "$d" 2>/dev/null)" ]; then
      continue
    fi
    printf '%s' "$d"; return 0
  done < <(list_partitions)
  printf '/data/loglens'
}

# 校验目录；失败只重问当前这一题，绝不用失败输入覆盖默认值。
check_install_dir() {
  local d="${1:-}"
  is_abs_path "$d" || { warn "请输入绝对路径且不能是 /：$d"; return 1; }
  if [ -e "$d" ] && [ ! -d "$d" ]; then warn "$d 已存在但不是目录，请重新输入"; return 1; fi
  if [ -d "$d" ] && [ ! -f "$d/.tmlens-installed" ] && [ -n "$(ls -A "$d" 2>/dev/null)" ]; then
    warn "$d 非空且不是 TmLens 安装目录，请换一个目录"; return 1
  fi
  return 0
}
check_data_dir() {
  local d="${1:-}" inst=${2:-}
  is_abs_path "$d" || { warn "请输入绝对路径且不能是 /：$d"; return 1; }
  if [ -e "$d" ] && [ ! -d "$d" ]; then warn "$d 已存在但不是目录，请重新输入"; return 1; fi
  if [ -d "$d" ] && [ ! -f "$d/.tmlens-data" ] && [ -n "$(ls -A "$d" 2>/dev/null)" ]; then
    warn "$d 非空且不是 TmLens 数据目录，请换一个目录"; return 1
  fi
  if [ -n "$inst" ]; then
    case "$d" in "$inst"|"$inst"/*) warn "数据目录不能位于程序安装目录内：$inst"; return 1 ;; esac
    case "$inst" in "$d"|"$d"/*) warn "程序安装目录位于数据目录内，请另选数据目录"; return 1 ;; esac
  fi
  return 0
}

# 第一步：单独询问程序安装路径。
if [ -n "$INSTALL_DIR" ]; then
  check_install_dir "$INSTALL_DIR" || die "程序目录校验失败：$INSTALL_DIR"
else
  def_install=$(default_install_dir)
  tries=0
  while true; do
    tries=$((tries+1))
    [ "$tries" -le 30 ] || die "程序目录输入次数过多，已终止安装"
    info "存放数据库等软件的安装目录，建议放在系统盘（数据盘写满时不会影响软件运行），推荐路径：$def_install（$(dir_space_desc "$def_install")）"
    cand_i=$(ask_value "程序安装目录（回车采用默认，或输入绝对路径）" "$def_install")
    if check_install_dir "$cand_i"; then INSTALL_DIR=$cand_i; break; fi
  done
fi

# 第二步：再单独询问数据存放路径；先展示分区空间大小，再回车确认。
if [ -n "$DATA_DIR" ]; then
  check_data_dir "$DATA_DIR" "$INSTALL_DIR" || die "数据目录校验失败：$DATA_DIR"
else
  def_data=$(default_data_for "$INSTALL_DIR")
  tries=0
  while true; do
    tries=$((tries+1))
    [ "$tries" -le 30 ] || die "数据目录输入次数过多，已终止安装"
    info "存放平台数据与归档备份，按可用空间推荐：$def_data（$(dir_space_desc "$def_data")）"
    cand_d=$(ask_value "数据存放目录（回车采用默认，或输入绝对路径）" "$def_data")
    check_data_dir "$cand_d" "$INSTALL_DIR" || continue
    DATA_DIR=$cand_d
    avail=$(df -B1 -P "$DATA_DIR" 2>/dev/null | awk 'NR==2{print $4}' || true)
    [ -z "$avail" ] && avail=$(df -B1 -P "$(dirname "$DATA_DIR")" 2>/dev/null | awk 'NR==2{print $4}' || true)
    if [ -n "$avail" ] && [ "$avail" -lt $((5*1024*1024*1024)) ] 2>/dev/null; then
      warn "所选目录所在分区可用空间不足 5GiB（当前 $(human "$avail")），建议更换"
    fi
    # 回车采用推荐路径即视为确认，不再重复问一遍；手动输入新路径时才补一次确认。
    if [ "$DATA_DIR" = "$def_data" ]; then break; fi
    info "所选目录 $DATA_DIR 所在分区：$(dir_space_desc "$DATA_DIR")"
    if ask_use_default "确认使用以上数据存放目录？" "回车确认，输入 n 重新指定"; then break; fi
    DATA_DIR=""
  done
fi

avail=$(df -B1 -P "$DATA_DIR" 2>/dev/null | awk 'NR==2{print $4}' || true)
[ -z "$avail" ] && avail=$(df -B1 -P "$(dirname "$DATA_DIR")" 2>/dev/null | awk 'NR==2{print $4}' || true)
if [ -n "$avail" ] && [ "$avail" -lt $((5*1024*1024*1024)) ] 2>/dev/null; then
  warn "数据目录所在分区可用空间不足 5GiB（当前 $(human "$avail")），建议更换"
fi
ok "程序安装目录：$INSTALL_DIR"
ok "数据存放目录：$DATA_DIR（$(dir_space_desc "$DATA_DIR")）"

mkdir -p "$INSTALL_DIR"/{bin,etc,deploy,release,templates} \
         "$DATA_DIR"/{archive,backup,clickhouse,postgresql} "$BACKUP_DIR"
[ "$INSTALL_DIR" = /opt/loglens ] || link_path /opt/loglens "$INSTALL_DIR"
[ "$DATA_DIR" = /data/loglens ] || link_path /data/loglens "$DATA_DIR"
# 平台里的若干历史路径固定写死 /etc/loglens，这里用软链指向实际配置目录。
link_path /etc/loglens "$INSTALL_DIR/etc"
if [ -f "$RENAME_MAP_TMP" ]; then
  cp -f "$RENAME_MAP_TMP" "$INSTALL_DIR/etc/netname-map.json"
  rm -f "$RENAME_MAP_TMP"
fi
ensure_user
chown -R root:tmlens "$INSTALL_DIR"
chmod 750 "$INSTALL_DIR/etc"
chown -R tmlens:tmlens "$DATA_DIR"
# 数据根目录要让 postgres / clickhouse 能穿过；数据库子目录各自 700，归档/备份仍只给 tmlens。
chmod 755 "$DATA_DIR"
chown tmlens:tmlens "$DATA_DIR/archive" "$DATA_DIR/backup"
chmod 750 "$DATA_DIR/archive" "$DATA_DIR/backup"
printf 'version=%s\n' "$VERSION" > "$DATA_DIR/.tmlens-data"

# ---------------------------------------------------------------- 4 文件
step "4/9 安装程序文件"
install -m 0755 "$PKG_ROOT/bin/loglens-server" "$INSTALL_DIR/bin/loglens-server"
install -m 0755 "$PKG_ROOT/bin/loglens-agent"  "$INSTALL_DIR/bin/loglens-agent"
[ ! -f "$PKG_ROOT/bin/loglens-licensegen" ] || install -m 0755 "$PKG_ROOT/bin/loglens-licensegen" "$INSTALL_DIR/bin/loglens-licensegen"
cp -a "$PKG_ROOT/release/." "$INSTALL_DIR/release/"
install -m 0755 "$PKG_ROOT/deploy/tmlens-sysops.sh"   "$INSTALL_DIR/deploy/tmlens-sysops.sh"
install -m 0755 "$PKG_ROOT/deploy/tmlens-netnames.sh" "$INSTALL_DIR/deploy/tmlens-netnames.sh"
cp -a "$PKG_ROOT/templates/." "$INSTALL_DIR/templates/"
ln -sfn "$INSTALL_DIR/bin/loglens-server" /usr/local/bin/tmlens
ln -sfn "$INSTALL_DIR/bin/loglens-agent"  /usr/local/bin/tmagent
ln -sfn "$INSTALL_DIR/deploy/tmlens-sysops.sh"   /usr/local/bin/tmlens-sysops
ln -sfn "$INSTALL_DIR/deploy/tmlens-netnames.sh" /usr/local/bin/tmlens-netnames

# ---------------------------------------------------------------- 5 配置
step "5/9 生成配置"
DATA_ESC=$(esc_sed "$DATA_DIR")
sed -e "s|__PG_PASS__|$DB_PASS_ENC|g" \
    -e "s|__CH_PASS__|$DB_PASS_ENC|g" \
    -e "s|__DATA_DIR__|$DATA_ESC|g" \
    "$PKG_ROOT/templates/server.env" > "$INSTALL_DIR/etc/server.env"
chmod 640 "$INSTALL_DIR/etc/server.env"
chown root:tmlens "$INSTALL_DIR/etc/server.env"
install -m 0644 "$PKG_ROOT/templates/agent.json" "$INSTALL_DIR/etc/agent.json"
# 本机 Agent 走本机 HTTPS 入口；端口可能与默认 443 不同，这里按实际端口改写。
sed -i "s|\"server\": \"https://127.0.0.1:443\"|\"server\": \"https://127.0.0.1:$HTTPS_PORT\"|" "$INSTALL_DIR/etc/agent.json"
install -m 0440 "$PKG_ROOT/templates/sudoers-tmlens" /etc/sudoers.d/tmlens
visudo -cf /etc/sudoers.d/tmlens >/dev/null || die "sudoers 配置校验失败"
write_state "$INSTALL_DIR" "$DATA_DIR" "$IFACE" "$IP_ADDR" "$VERSION"
write_marker "$INSTALL_DIR" "$DATA_DIR" "$VERSION"

# ---------------------------------------------------------------- 6 数据库
step "6/9 初始化管理数据库与日志数据库"
# 所有底层工具报错只写日志，终端只显示业务化提示，不暴露产品名、库名和密码。
SVC_INIT_LOG="$BACKUP_DIR/service-init.log"
: > "$SVC_INIT_LOG"

# 失败时把关键错误行脱敏后打在终端，方便当场看清原因，同时保留完整日志。
show_init_failure() {
  warn "$1，关键错误："
  grep -iE 'error|failed|fatal|denied|permission|could not|cannot|panic|timeout|timed out' "$SVC_INIT_LOG" 2>/dev/null \
    | tail -n 8 \
    | sed -e 's/PostgreSQL/管理数据库/gI' -e 's/postgresql/管理数据库/g' \
          -e 's/\bpgsql\b/管理数据库/gI' -e 's/\bpsql\b/管理数据库客户端/gI' \
          -e 's/\bpg_ctlcluster\b/管理数据库服务/g' -e 's/\bpg_isready\b/管理数据库检测/g' \
          -e 's/ClickHouse/日志数据库/gI' -e 's/clickhouse/日志数据库/g' \
          -e 's/\bclickhouse-client\b/日志数据库客户端/g' \
          -e "s/${DB_PASS_ENC}/***/g" -e "s/${DB_PASS}/***/g" \
          -e 's/^/      /' >&2 || true
  die "完整日志见 $SVC_INIT_LOG"
}

info "1/4 准备管理数据库"
systemctl enable postgresql >>"$SVC_INIT_LOG" 2>&1 || true
PG_VER=$(ls /etc/postgresql 2>/dev/null | sort -V | tail -n 1)
if [ -z "$PG_VER" ]; then
  tail -n 30 "$BACKUP_DIR/dpkg-install.log" >>"$SVC_INIT_LOG" 2>/dev/null || true
  die "管理数据库组件未就绪，详情见 $SVC_INIT_LOG"
fi
PG_CLUSTER=$(pg_lsclusters --no-header 2>/dev/null | awk -v v="$PG_VER" '$1==v{print $2;exit}')
[ -n "$PG_CLUSTER" ] || PG_CLUSTER=main
# postgresql.service 是空的 meta 单元，必须显式操作真正的集群单元。
PG_UNIT="postgresql@${PG_VER}-${PG_CLUSTER}"
systemctl stop "$PG_UNIT" >>"$SVC_INIT_LOG" 2>&1 || true
PGDATA=/var/lib/postgresql/$PG_VER/$PG_CLUSTER
if [ ! -L "$PGDATA" ]; then
  mkdir -p "$DATA_DIR/postgresql/$PG_VER/$PG_CLUSTER"
  if [ -d "$PGDATA" ]; then
    cp -a "$PGDATA/." "$DATA_DIR/postgresql/$PG_VER/$PG_CLUSTER/" >>"$SVC_INIT_LOG" 2>&1 || true
  fi
  mv "$PGDATA" "${PGDATA}.tmlens-orig.$(date +%Y%m%d%H%M%S)" >>"$SVC_INIT_LOG" 2>&1 || true
  ln -s "$DATA_DIR/postgresql/$PG_VER/$PG_CLUSTER" "$PGDATA" >>"$SVC_INIT_LOG" 2>&1 \
    || die "管理数据库目录切换失败，详情见 $SVC_INIT_LOG"
fi
# 服务账号需要穿过数据目录的各级上级目录；自定义数据盘挂载点权限过严会导致启动失败。
pdir=$(dirname "$DATA_DIR")
while [ "$pdir" != "/" ] && [ -n "$pdir" ]; do
  if ! su postgres -c "test -x '$pdir'" >/dev/null 2>&1; then
    warn "数据目录上级 $pdir 不允许服务账号访问，已尝试补充读取权限"
    chmod o+rx "$pdir" >>"$SVC_INIT_LOG" 2>&1 || true
  fi
  pdir=$(dirname "$pdir")
done
chown -R postgres:postgres "$DATA_DIR/postgresql" >>"$SVC_INIT_LOG" 2>&1 || true
chmod 700 "$DATA_DIR/postgresql/$PG_VER/$PG_CLUSTER"
# 上次异常中断可能留下陈旧的 pid 文件，集群已停止时清理掉。
rm -f "$DATA_DIR/postgresql/$PG_VER/$PG_CLUSTER/postmaster.pid" >>"$SVC_INIT_LOG" 2>&1 || true
install -d -m 2775 -o postgres -g postgres /var/run/postgresql >>"$SVC_INIT_LOG" 2>&1 || true
systemctl reset-failed "$PG_UNIT" >>"$SVC_INIT_LOG" 2>&1 || true
systemctl enable "$PG_UNIT" >>"$SVC_INIT_LOG" 2>&1 || true
if ! systemctl restart "$PG_UNIT" >>"$SVC_INIT_LOG" 2>&1; then
  journalctl -u "$PG_UNIT" -n 40 --no-pager >>"$SVC_INIT_LOG" 2>&1 || true
  show_init_failure "管理数据库启动失败"
fi
pg_ready=0
for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
  su postgres -c 'pg_isready -q -h /var/run/postgresql' >/dev/null 2>&1 && { pg_ready=1; break; }
  sleep 1
done
if [ "$pg_ready" != 1 ]; then
  journalctl -u "$PG_UNIT" -n 40 --no-pager >>"$SVC_INIT_LOG" 2>&1 || true
  show_init_failure "管理数据库未就绪"
fi
if ! su postgres -c "psql -tAc \"SELECT 1 FROM pg_roles WHERE rolname='loglens'\"" 2>>"$SVC_INIT_LOG" | grep -q 1; then
  su postgres -c "psql -v ON_ERROR_STOP=1 -c \"CREATE ROLE loglens LOGIN PASSWORD '$DB_PASS'\"" >>"$SVC_INIT_LOG" 2>&1 \
    || die "管理数据库初始化失败，详情见 $SVC_INIT_LOG"
fi
su postgres -c "psql -v ON_ERROR_STOP=1 -c \"ALTER ROLE loglens WITH LOGIN PASSWORD '$DB_PASS'\"" >>"$SVC_INIT_LOG" 2>&1 \
  || die "管理数据库初始化失败，详情见 $SVC_INIT_LOG"
if ! su postgres -c "psql -tAc \"SELECT 1 FROM pg_database WHERE datname='loglens'\"" 2>>"$SVC_INIT_LOG" | grep -q 1; then
  su postgres -c "createdb -O loglens loglens" >>"$SVC_INIT_LOG" 2>&1 \
    || die "管理数据库初始化失败，详情见 $SVC_INIT_LOG"
fi
su postgres -c "psql -d loglens -c 'GRANT ALL ON SCHEMA public TO loglens'" >>"$SVC_INIT_LOG" 2>&1 \
  || die "管理数据库初始化失败，详情见 $SVC_INIT_LOG"
ok "2/4 管理数据库就绪"

info "3/4 准备日志数据库"
systemctl stop clickhouse-server >>"$SVC_INIT_LOG" 2>&1 || true
if [ ! -L /var/lib/clickhouse ]; then
  mkdir -p "$DATA_DIR/clickhouse"
  if [ -d /var/lib/clickhouse ]; then
    cp -a /var/lib/clickhouse/. "$DATA_DIR/clickhouse/" >>"$SVC_INIT_LOG" 2>&1 || true
  fi
  mv /var/lib/clickhouse "/var/lib/clickhouse.tmlens-orig.$(date +%Y%m%d%H%M%S)" >>"$SVC_INIT_LOG" 2>&1 || true
  ln -s "$DATA_DIR/clickhouse" /var/lib/clickhouse >>"$SVC_INIT_LOG" 2>&1 \
    || die "日志数据库目录切换失败，详情见 $SVC_INIT_LOG"
fi
chown -R clickhouse:clickhouse "$DATA_DIR/clickhouse" >>"$SVC_INIT_LOG" 2>&1 || true
mkdir -p /etc/clickhouse-server/users.d >>"$SVC_INIT_LOG" 2>&1 \
  || die "日志数据库配置目录准备失败，详情见 $SVC_INIT_LOG"
sed "s|__CH_PASS__|$DB_PASS_ENC|g" "$PKG_ROOT/templates/users-tmlens.xml" > /etc/clickhouse-server/users.d/tmlens.xml >>"$SVC_INIT_LOG" 2>&1 \
  && chmod 0644 /etc/clickhouse-server/users.d/tmlens.xml \
  || die "日志数据库配置写入失败，详情见 $SVC_INIT_LOG"
systemctl enable clickhouse-server >>"$SVC_INIT_LOG" 2>&1 || true
if ! systemctl restart clickhouse-server >>"$SVC_INIT_LOG" 2>&1; then
  journalctl -u clickhouse-server -n 40 --no-pager >>"$SVC_INIT_LOG" 2>&1 || true
  show_init_failure "日志数据库启动失败"
fi
ch_ready=0
for i in 1 2 3 4 5 6 7 8 9 10; do
  curl -fsS "http://default:${DB_PASS_ENC}@127.0.0.1:8123/ping" >/dev/null 2>&1 && { ch_ready=1; break; }
  sleep 2
done
if [ "$ch_ready" != 1 ] \
   || ! curl -fsS "http://default:${DB_PASS_ENC}@127.0.0.1:8123/?query=SELECT%201" >/dev/null 2>>"$SVC_INIT_LOG"; then
  journalctl -u clickhouse-server -n 40 --no-pager >>"$SVC_INIT_LOG" 2>&1 || true
  show_init_failure "日志数据库初始化失败"
fi
ok "4/4 日志数据库就绪"

# ---------------------------------------------------------------- 7 网络
step "7/9 设置默认网口与网络参数"
if [ "$SKIP_NET" = 1 ]; then
  log "按参数要求跳过网络设置"
else
  mapfile -t IFACES < <(physical_ifaces)
  [ "${#IFACES[@]}" -gt 0 ] || die "没有找到物理网口，无法设置网络"

  # 打印全部网口的详细信息（IP / MAC / 速率 / 状态），并给出推荐默认。
  iface_mac() { cat "/sys/class/net/$1/address" 2>/dev/null || echo '-'; }
  iface_state() { cat "/sys/class/net/$1/operstate" 2>/dev/null || echo 'unknown'; }
  # 推荐规则：已有 IPv4 且状态 up 的优先；否则第一个 up 的；再否则第一个。
  recommend=""
  for n in "${IFACES[@]}"; do
    [ "$(iface_state "$n")" = up ] && { ip=$(iface_ip "$n" || true); [ -n "$ip" ] && { recommend=$n; break; }; }
  done
  [ -n "$recommend" ] || for n in "${IFACES[@]}"; do [ "$(iface_state "$n")" = up ] && { recommend=$n; break; }; done
  [ -n "$recommend" ] || recommend=${IFACES[0]}
  # 命令行 --iface 指定的网口优先作为默认。
  if [ -n "$IFACE" ]; then
    found=0
    for n in "${IFACES[@]}"; do [ "$n" = "$IFACE" ] && found=1; done
    [ "$found" = 1 ] && recommend=$IFACE || IFACE=""
  fi

  log ""
  log "识别到的物理网口（默认：$recommend）："
  log "  序号  网口      IPv4 地址         MAC 地址          速率      状态"
  for idx in "${!IFACES[@]}"; do
    n=${IFACES[$idx]}
    ip=$(iface_ip "$n" || true); [ -n "$ip" ] || ip='未配置'
    mark=" "; [ "$n" = "$recommend" ] && mark='*'
    log "  ${mark}$((idx+1)))   ${n}  ${ip}  $(iface_mac "$n")  $(iface_speed "$n")  $(iface_state "$n")"
  done
  log "  说明：* 为默认网口；IPv4 地址、速率、状态供选择时参考。"
  log ""

  # 第一步：回车采用默认网口，输入 n 进入手动指定。
  tries=0
  if [ "$ASSUME_YES" = 1 ] || ask_use_default "是否使用默认网口 $recommend？"; then
    IFACE=$recommend
  else
    tries=0
    while true; do
      tries=$((tries+1))
      [ "$tries" -le 30 ] || die "网口输入次数过多，已终止安装"
      picked=$(ask_value "  输入网口序号或名称" "$recommend")
      case "$picked" in
        ''|[yY]|[yY][eE][sS]) IFACE=$recommend ;;
        *[!0-9]*) IFACE=$picked ;;
        *) IFACE=${IFACES[$((picked-1))]:-} ;;
      esac
      found=0
      for n in "${IFACES[@]}"; do [ "$n" = "$IFACE" ] && found=1; done
      [ "$found" = 1 ] && break
      warn "网口 $picked 不在识别列表中，请重新输入"
      IFACE=""
    done
  fi
  ok "已选择默认网口：$IFACE"

  # 前缀长度转点分掩码，仅用于把默认配置展示得更直观。
  prefix_to_mask() {
    local p=${1:-24} m='' oct b i
    for ((b=0; b<4; b++)); do
      oct=0
      for ((i=0; i<8; i++)); do
        if [ "$p" -gt 0 ]; then oct=$((oct*2+1)); p=$((p-1)); else oct=$((oct*2)); fi
      done
      [ -z "$m" ] || m="$m."
      m="$m$oct"
    done
    printf '%s' "$m"
  }

  # 第二步：先打印默认 IP / 掩码 / 网关 / DNS，回车采用，输入 n 逐项手动指定。
  cur_ip=$(iface_ip "$IFACE" || true)
  def_cidr=${IP_ADDR:-${cur_ip:-dhcp}}
  def_gw=$(default_gateway || true)
  def_dns=$(awk '/^nameserver[[:space:]]/{printf "%s%s", sep, $2; sep=","}' /etc/resolv.conf 2>/dev/null || true)
  [ -n "$def_dns" ] || def_dns="223.5.5.5,114.114.114.114"
  if is_cidr "$def_cidr"; then
    def_ip=${def_cidr%/*}
    def_prefix=${def_cidr##*/}
    def_mask=$(prefix_to_mask "$def_prefix")
    def_mode=static
  else
    def_ip=""
    def_prefix=24
    def_mask=255.255.255.0
    def_mode=dhcp
  fi
  log ""
  log "默认网络配置（网口 $IFACE）："
  if [ "$def_mode" = dhcp ]; then
    log "  IP 地址      dhcp（自动获取）"
    log "  子网掩码     -（由 DHCP 分配）"
    log "  默认网关     -（由 DHCP 分配）"
    log "  DNS 服务器   -（由 DHCP 分配）"
  else
    log "  IP 地址      $def_ip"
    log "  子网掩码     $def_mask"
    log "  默认网关     ${def_gw:-未设置}"
    log "  DNS 服务器   $def_dns"
  fi
  log ""

  MANUAL_NET=0
  if [ "$ASSUME_YES" = 1 ] || ask_use_default "是否使用以上默认网络配置？"; then
    if [ "$def_mode" = dhcp ]; then
      MGMT_IP=dhcp
      STATIC=0
      IP_LINE="      dhcp4: true"
    else
      MGMT_IP=$def_cidr
      STATIC=1
      GW=$def_gw
      DNS=$def_dns
      if ! DNS_YAML=$(dns_yaml_list "$DNS"); then
        DNS="223.5.5.5,114.114.114.114"
        DNS_YAML=$(dns_yaml_list "$DNS")
      fi
    fi
  else
    MANUAL_NET=1
    tries=0
    while true; do
      tries=$((tries+1))
      [ "$tries" -le 30 ] || die "IP 地址输入次数过多，已终止安装"
      picked_ip=$(ask_value "  IP 地址（输入 dhcp 自动获取）" "$def_ip")
      if [ "$picked_ip" = dhcp ] || [ "$picked_ip" = DHCP ]; then
        MGMT_IP=dhcp
        STATIC=0
        IP_LINE="      dhcp4: true"
        break
      fi
      if is_ipv4 "$picked_ip"; then STATIC=1; break; fi
      warn "IP 地址格式不对：$picked_ip；请填 IPv4 地址或 dhcp"
    done
  fi

  if [ "$MANUAL_NET" = 1 ] && [ "${STATIC:-0}" = 1 ]; then
    while true; do
      tries=$((tries+1))
      [ "$tries" -le 30 ] || die "子网掩码输入次数过多，已终止安装"
      picked_mask=$(ask_value "  子网掩码（如 255.255.255.0 或 24）" "$def_mask")
      if PREFIX=$(mask_to_prefix "$picked_mask"); then break; fi
      warn "子网掩码格式不对：$picked_mask"
    done
    MGMT_IP="$picked_ip/$PREFIX"

    while true; do
      tries=$((tries+1))
      [ "$tries" -le 30 ] || die "网关输入次数过多，已终止安装"
      GW=$(ask_value "  默认网关（不需要可留空）" "$def_gw")
      [ -z "$GW" ] || is_ipv4 "$GW" && break
      warn "网关必须是 IPv4 地址：$GW"
    done

    while true; do
      tries=$((tries+1))
      [ "$tries" -le 30 ] || die "DNS 输入次数过多，已终止安装"
      DNS=$(ask_value "  DNS 服务器（逗号或空格分隔）" "$def_dns")
      if DNS_YAML=$(dns_yaml_list "$DNS"); then break; fi
      warn "DNS 填法不对：$DNS；请填 IP 地址，多个用逗号分隔"
    done
  fi

  if [ "${STATIC:-0}" = 1 ]; then
    IP_LINE="      dhcp4: false
      addresses: ['$MGMT_IP']"
    [ -n "${GW:-}" ] && IP_LINE="$IP_LINE
      routes:
        - to: default
          via: $GW"
    IP_LINE="$IP_LINE
      nameservers:
        addresses: [$DNS_YAML]"
  fi
  ok "网络参数已确认：${MGMT_IP}"

  backup_netplan
  {
    echo "network:"
    echo "  version: 2"
    echo "  renderer: networkd"
    echo "  ethernets:"
    for n in "${IFACES[@]}"; do
      echo "    $n:"
      if [ "$n" = "$IFACE" ]; then
        printf '%s\n' "$IP_LINE"
      else
        echo "      dhcp4: true"
        echo "      optional: true"
      fi
    done
  } > /etc/netplan/99-tmlens.yaml
  chmod 600 /etc/netplan/99-tmlens.yaml
  if ! netplan generate; then
    warn "netplan 校验失败，正在恢复安装前的网络配置"
    restore_netplan
    netplan generate >/dev/null 2>&1 || true
    die "网络配置未生效，已恢复原配置；请检查地址/网关/DNS 后重新执行"
  fi
  if [ -n "${SSH_CONNECTION:-}${SSH_TTY:-}" ] && [ "$ASSUME_YES" = 0 ]; then
    warn "应用网络配置可能短暂中断 SSH；如连接断开，请用新 IP 重新登录"
  fi
  netplan apply || warn "netplan apply 失败，配置已保存但尚未生效，请人工检查"
  write_state "$INSTALL_DIR" "$DATA_DIR" "$IFACE" "$MGMT_IP" "$VERSION"
fi

# ---------------------------------------------------------------- 8 服务
step "8/9 注册并启动服务"
DATA_ESC=$(esc_sed "$DATA_DIR")
sed -e "s|__DATA_DIR__|$DATA_ESC|g" \
    "$PKG_ROOT/templates/loglens-server.service" > /etc/systemd/system/loglens-server.service
install -m 0644 "$PKG_ROOT/templates/loglens-agent.service" /etc/systemd/system/loglens-agent.service
# Web 入口只提供 HTTPS（不再监听 HTTP）：站点文件与自签证书都由受控脚本生成，
# 端口用 --https-port 传入，后续可在「系统设置 → 访问与安全」里改端口或上传证书。
if ! /usr/local/bin/tmlens-sysops access-https-port "$HTTPS_PORT" >/tmp/tmlens-https-init.log 2>&1; then
  warn "HTTPS 入口初始化失败：$(tail -2 /tmp/tmlens-https-init.log | tr '\n' ' ')"
fi
nginx -t >/dev/null 2>&1 || die "nginx 配置校验失败"
info "正在启动平台服务..."
systemctl daemon-reload
systemctl enable --now nginx >/dev/null 2>&1
systemctl enable --now loglens-server >/dev/null 2>&1
systemctl enable --now loglens-agent >/dev/null 2>&1
if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q '^Status: active'; then
  ufw allow "$HTTPS_PORT"/tcp >/dev/null 2>&1 || true
  ufw allow 514/udp >/dev/null 2>&1 || true
  ufw allow 514/tcp >/dev/null 2>&1 || true
fi

# ---------------------------------------------------------------- 9 验证
step "9/9 验证平台可用性"
for i in 1 2 3 4 5 6 7 8 9 10; do
  info "等待服务端就绪（$i/10）..."
  curl -fsS http://127.0.0.1:8080/api/health >/dev/null 2>&1 && break
  sleep 2
done
curl -fsS http://127.0.0.1:8080/api/health >/dev/null 2>&1 || die "服务端健康检查失败，请查看 $DATA_DIR/server.log"
# 自签证书是平台自己生成的，这里用 -k 跳过校验；浏览器首次访问会提示不受信任，属正常。
curl -fsSk "https://127.0.0.1:$HTTPS_PORT/api/health" >/dev/null 2>&1 || die "Web 入口 $HTTPS_PORT（HTTPS）不可用，请检查 nginx"
code=$(curl -s -o /tmp/tmlens-login-check.json -w '%{http_code}' \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"admin\",\"password\":\"$ADMIN_PASS\"}" \
  "https://127.0.0.1:$HTTPS_PORT/api/auth/login" || true)
if [ "$code" != "200" ]; then
  warn "默认管理员登录校验返回 $code，首次使用请检查 admin 密码"
else
  ok "默认管理员登录校验通过"
fi
rm -f /tmp/tmlens-login-check.json

banner "安装完成 - TmLens $VERSION"
log "程序目录：$INSTALL_DIR"
log "数据目录：$DATA_DIR"
log "默认网口：${IFACE:-未设置}  地址：${MGMT_IP:-未设置}"
ACCESS_IP=${MGMT_IP%%/*}
if [ -z "$ACCESS_IP" ] || [ "$ACCESS_IP" = dhcp ]; then
  ACCESS_IP=$(ip -4 -o addr show dev "${IFACE:-eth0}" 2>/dev/null | awk '{split($4,a,"/");print a[1];exit}')
fi
ok "访问地址：https://${ACCESS_IP:-服务器IP}$([ "$HTTPS_PORT" = 443 ] || printf ':%s' "$HTTPS_PORT")"
ok "管理员默认账号：admin / $ADMIN_PASS"
log "首次登录将强制要求修改管理员密码"
log "网络配置备份：$BACKUP_DIR/netplan"

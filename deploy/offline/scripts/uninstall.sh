#!/usr/bin/env bash
# TmLens 卸载：默认保留数据库/归档/备份；--purge 连数据一起删除。
# 无论哪种模式，都会清掉安装脚本改过的系统配置、软链、规则和临时文件。
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=common.sh
source "$SCRIPT_DIR/common.sh"

ASSUME_YES=0
PURGE=0
INSTALL_DIR_OVERRIDE=""
DATA_DIR_OVERRIDE=""
for arg in "$@"; do
  case "$arg" in
    -y|--yes) ASSUME_YES=1 ;;
    --purge) PURGE=1 ;;
    --keep-data) PURGE=0 ;;
    --install-dir) shift; INSTALL_DIR_OVERRIDE="${1:-}" ;;
    --data-dir) shift; DATA_DIR_OVERRIDE="${1:-}" ;;
    -h|--help)
      cat <<EOF
用法: sudo bash uninstall.sh [选项]
  --keep-data          保留平台数据与数据目录（默认）
  --purge              同时清理平台数据与数据目录
  --install-dir DIR    手工指定程序目录（安装中途失败、没有状态文件时用）
  --data-dir DIR       手工指定数据目录（同上）
  -y, --yes            不再询问（默认保留数据）
EOF
      exit 0 ;;
    *) die "未知参数: $arg" ;;
  esac
  shift
done
export ASSUME_YES

banner "卸载 TmLens" "先确认卸载，再确认数据去留；默认保留全部数据"
require_root

# 状态文件可能在 /etc/loglens（软链到程序目录），也可能在备份目录里。
STATE_FILE=/etc/loglens/install-state.env
if [ ! -f "$STATE_FILE" ]; then
  for c in /opt/loglens /opt/tmlens /usr/local/tmlens /var/tmles; do
    [ -f "$c/etc/install-state.env" ] && STATE_FILE="$c/etc/install-state.env" && break
  done
fi
if [ ! -f "$STATE_FILE" ]; then
  for b in /var/backups/tmlens-sysops/loglens.*; do
    [ -f "$b/install-state.env" ] && STATE_FILE="$b/install-state.env" && break
  done
fi
if [ -f "$STATE_FILE" ]; then
  read_state "$STATE_FILE"
else
  log "未找到安装状态文件（上次安装可能中途失败），按 TmLens 文件痕迹扫描"
fi
INSTALL_DIR=${INSTALL_DIR:-}
DATA_DIR=${DATA_DIR:-}

# /opt/loglens 可能是指向真实程序目录的软链，跟随一次拿到真实路径。
if [ -z "$INSTALL_DIR" ] && [ -L /opt/loglens ]; then
  INSTALL_DIR=$(readlink -f /opt/loglens || true)
fi
if [ -z "$INSTALL_DIR" ]; then
  for c in /opt/loglens /opt/tmlens /usr/local/tmlens /var/tmles; do
    if [ -f "$c/.tmlens-installed" ] || [ -f "$c/bin/loglens-server" ] || [ -f "$c/bin/loglens-agent" ]; then
      INSTALL_DIR=$c; break
    fi
  done
fi
[ -n "$INSTALL_DIR_OVERRIDE" ] && INSTALL_DIR=$INSTALL_DIR_OVERRIDE
[ -n "$INSTALL_DIR" ] && [ "$INSTALL_DIR" != / ] || die "找不到 TmLens 程序目录：请用 --install-dir 指定"
[ -d "$INSTALL_DIR" ] || die "程序目录不存在：$INSTALL_DIR"

if [ -z "$DATA_DIR" ] && [ -L /data/loglens ]; then
  DATA_DIR=$(readlink -f /data/loglens || true)
fi
if [ -z "$DATA_DIR" ]; then
  for c in /data/loglens /loglens /var/lib/loglens; do
    [ -f "$c/.tmlens-data" ] && DATA_DIR=$c && break
  done
fi
[ -n "$DATA_DIR_OVERRIDE" ] && DATA_DIR=$DATA_DIR_OVERRIDE
DATA_DIR=${DATA_DIR:-/data/loglens}

# 中途失败的安装没有 .tmlens-installed，但只要目录里有 TmLens 自己的
# 二进制就允许清理；否则拒绝，避免误删无关目录。
PARTIAL=0
if [ ! -f "$INSTALL_DIR/.tmlens-installed" ]; then
  if [ ! -f "$INSTALL_DIR/bin/loglens-server" ] && [ ! -f "$INSTALL_DIR/bin/loglens-agent" ]; then
    die "$INSTALL_DIR 既没有安装标记也没有 TmLens 程序文件，拒绝卸载以免误删"
  fi
  PARTIAL=1
  warn "$INSTALL_DIR 是一次未完成的安装（缺少安装标记），按残留清理"
fi

info "程序目录：$INSTALL_DIR"
info "数据目录：$DATA_DIR"

# 第一步：必须精确输入大写 Y 才继续，其余输入一律取消。
if ! confirm_exact "确认要卸载 TmLens 吗？"; then
  cancelled "未输入大写 Y，已取消卸载"
  exit 0
fi

# 第二步：默认保留数据，只有输入 dataclear 才删除。
if [ "$PURGE" = 1 ]; then
  warn "已通过 --purge 指定清理全部平台数据与 $DATA_DIR（不可恢复）"
elif ask_exact "按回车继续保留数据，或输入 dataclear 清理全部数据" "回车=保留数据" "dataclear"; then
  PURGE=1
  warn "已输入 dataclear：将清理全部平台数据与 $DATA_DIR（不可恢复）"
else
  PURGE=0
  ok "已保留数据：$DATA_DIR（平台运行数据与归档备份均不删除）"
fi

safe_rm_dir() {
  local d="${1:-}"
  [ -n "$d" ] && [ "$d" != "/" ] && [ -d "$d" ] && rm -rf -- "$d"
  return 0
}

restore_orig_dir() {
  local link="$1" pattern="$2" candidates=()
  [ -L "$link" ] || return 0
  rm -f "$link"
  shopt -s nullglob
  candidates=( $pattern )
  shopt -u nullglob
  if [ "${#candidates[@]}" -gt 0 ] && [ -d "${candidates[0]}" ]; then
    mv "${candidates[0]}" "$link"
    log "已恢复原存储位置"
  fi
}

# ---------------------------------------------------------------- 1/6
step "1/6 停止并禁用服务"
for svc in loglens-agent loglens-server; do
  systemctl stop "$svc" >/dev/null 2>&1 || true
  systemctl disable "$svc" >/dev/null 2>&1 || true
done
systemctl daemon-reload
ok "服务已停止并取消开机启动"

# ---------------------------------------------------------------- 2/6
step "2/6 清理 systemd / nginx / sudoers / SSH 配置"
rm -f /etc/systemd/system/loglens-server.service \
      /etc/systemd/system/loglens-agent.service \
      /etc/nginx/sites-enabled/loglens.conf \
      /etc/nginx/sites-available/loglens.conf \
      /etc/sudoers.d/tmlens

# 保护 SSH：卸载全程不重启 sshd / ssh.socket。
# 如果安装或平台设置改过 SSH 端口，保留对应 drop-in，否则端口回退会导致
# 当前连接断开、且无法用原地址重连；只做语法检查，不重启任何 SSH 服务。
SSH_DROPIN=/etc/ssh/sshd_config.d/99-loglens.conf
SSH_SOCKET_DROPIN=/etc/systemd/system/ssh.socket.d/99-loglens.conf
CUSTOM_SSH_PORTS=$(grep -hoE '^[[:space:]]*(Port[[:space:]]+|ListenStream=)[0-9]+' \
  "$SSH_DROPIN" "$SSH_SOCKET_DROPIN" 2>/dev/null \
  | grep -oE '[0-9]+$' | grep -v '^22$' | sort -u || true)
if [ -n "$CUSTOM_SSH_PORTS" ]; then
  info "检测到自定义 SSH 端口（$(printf '%s' "$CUSTOM_SSH_PORTS" | tr '\n' ' ')），保留端口配置以避免断连"
else
  rm -f "$SSH_DROPIN" "$SSH_SOCKET_DROPIN"
  rmdir /etc/systemd/system/ssh.socket.d >/dev/null 2>&1 || true
fi
systemctl daemon-reload
sshd -t >/dev/null 2>&1 || warn "sshd 配置校验未通过，请人工检查 /etc/ssh"
nginx -t >/dev/null 2>&1 && systemctl reload nginx >/dev/null 2>&1 || true
ok "系统配置已清理（未重启 SSH，当前连接保持）"

# ---------------------------------------------------------------- 3/6
step "3/6 恢复网卡命名与网络配置"
rm -f /etc/udev/rules.d/10-tmlens-netnames.rules
restore_netplan
info "网络配置已恢复为安装前文件；未执行 netplan apply，当前 SSH 不受影响，下次重启后生效"
ok "网卡命名规则与网络配置已恢复"

# ---------------------------------------------------------------- 4/6
step "4/6 恢复平台数据原存储位置"
PG_VER=$(ls /etc/postgresql 2>/dev/null | sort -V | tail -n 1 || true)
if [ -n "$PG_VER" ]; then
  restore_orig_dir "/var/lib/postgresql/$PG_VER/main" "/var/lib/postgresql/$PG_VER/main.tmlens-orig.*"
fi
restore_orig_dir /var/lib/clickhouse '/var/lib/clickhouse.tmlens-orig.*'
rm -f /etc/clickhouse-server/users.d/tmlens.xml
rmdir /etc/clickhouse-server/users.d >/dev/null 2>&1 || true
ok "平台运行数据与日志存储位置已恢复"

# ---------------------------------------------------------------- 5/6
step "5/6 移除程序文件与系统软链"
for l in /usr/local/bin/tmlens /usr/local/bin/tmagent \
         /usr/local/bin/tmlens-sysops /usr/local/bin/tmlens-netnames \
         /opt/loglens /etc/loglens /data/loglens; do
  [ -L "$l" ] && rm -f "$l"
done

# /etc/loglens 若是真实目录（老版本），只删 TmLens 自己生成的文件，避免误删 license.pub。
if [ -d /etc/loglens ]; then
  rm -f /etc/loglens/install-state.env /etc/loglens/netname-map.json \
        /etc/loglens/server.env /etc/loglens/agent.json
  if [ -f /etc/loglens/tls/server.crt ] || [ -f /etc/loglens/tls/server.key ]; then
    rm -rf /etc/loglens/tls
  fi
  rmdir /etc/loglens >/dev/null 2>&1 || warn "/etc/loglens 还有其它文件，已保留: $(ls -A /etc/loglens | tr '\n' ' ')"
fi

if [ "$PURGE" = 1 ]; then
  info "清理平台运行数据与日志存储"
  # 错误详情只写日志文件，不在终端暴露数据库产品名、库名或路径。
  ERR_LOG=/tmp/tmlens-uninstall-data.log
  : > "$ERR_LOG"
  if command -v clickhouse-client >/dev/null 2>&1; then
    CH_PASS=$(sed -n 's|^LOGLENS_CLICKHOUSE_URL=http://default://([^@]*//)@.*|//1|p' "$INSTALL_DIR/etc/server.env" 2>/dev/null | head -n 1)
    if [ -n "$CH_PASS" ]; then
      clickhouse-client --user default --password "$CH_PASS" \
        --query "DROP DATABASE IF EXISTS loglens" >/dev/null 2>>"$ERR_LOG" \
        || warn "日志存储清理未完全完成，详情见 $ERR_LOG，可人工处理"
    else
      warn "未读取到日志存储访问凭据，已跳过日志存储清理"
    fi
  fi
  su postgres -c "dropdb --if-exists loglens" >/dev/null 2>>"$ERR_LOG" || true
  su postgres -c "psql -c 'DROP ROLE IF EXISTS loglens'" >/dev/null 2>>"$ERR_LOG" || true
fi

info "删除程序目录 $INSTALL_DIR"
safe_rm_dir "$INSTALL_DIR"

if [ "$PURGE" = 1 ]; then
  looks_ours=0
  [ -f "$DATA_DIR/.tmlens-data" ] && looks_ours=1
  if [ "$PARTIAL" = 1 ] && { [ -d "$DATA_DIR/postgresql" ] || [ -d "$DATA_DIR/clickhouse" ]; }; then
    looks_ours=1
  fi
  if [ "$looks_ours" = 1 ]; then
    info "删除数据目录 $DATA_DIR"
    safe_rm_dir "$DATA_DIR"
  else
    warn "$DATA_DIR 没有 TmLens 数据标记，未删除，请人工确认"
  fi
fi
ok "程序文件与软链已清理"

# ---------------------------------------------------------------- 6/6
step "6/6 清理服务账号、备份和临时文件"
id -u tmlens >/dev/null 2>&1 && userdel tmlens >/dev/null 2>&1 || true
rm -f /tmp/tmlens-*.json /tmp/tmlens-*.log /tmp/tmlens-*.txt
safe_rm_dir /var/backups/tmlens-sysops
ok "残留清理完成"

banner "卸载完成"
if [ "$PURGE" = 1 ]; then
  ok "程序与数据已全部删除"
else
  ok "程序已卸载，数据完整保留在 $DATA_DIR"
  info "需要彻底清除数据时可执行：sudo bash uninstall.sh --purge"
fi

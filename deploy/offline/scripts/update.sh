#!/usr/bin/env bash
# TmLens 原地更新：只替换程序与系统配置模板，保留数据库、归档、备份和已有配置。
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=common.sh
source "$SCRIPT_DIR/common.sh"

ASSUME_YES=0
PKG=""
for arg in "$@"; do
  case "$arg" in
    -y|--yes) ASSUME_YES=1 ;;
    -h|--help)
      cat <<EOF
用法: sudo bash update.sh <新离线包.tar.gz|解压后的目录> [-y]
示例: sudo bash update.sh /tmp/tmlens_install_x86_v1.9.16.tar.gz
EOF
      exit 0 ;;
    -*) die "未知参数: $arg" ;;
    *) [ -z "$PKG" ] && PKG="$arg" || die "只能指定一个安装包路径" ;;
  esac
done
export ASSUME_YES

banner "TmLens 原地更新" "仅替换程序与配置模板，已有数据保持不变"
require_root
read_state
INSTALL_DIR=${INSTALL_DIR:-/opt/loglens}
DATA_DIR=${DATA_DIR:-/data/loglens}
[ -f "$INSTALL_DIR/.tmlens-installed" ] || die "$INSTALL_DIR 没有安装标记，请先执行 install.sh"
[ -n "$PKG" ] || die "请指定新的离线包路径"
[ -e "$PKG" ] || die "找不到 $PKG"

TMP=$(mktemp -d /tmp/tmlens-update.XXXXXX)
cleanup() { rm -rf -- "$TMP"; }
trap cleanup EXIT

if [ -d "$PKG" ]; then
  NEW_ROOT=$PKG
else
  tar -xzf "$PKG" -C "$TMP"
  SUB=$(find "$TMP" -mindepth 1 -maxdepth 1 -type d | head -n 1)
  [ -n "$SUB" ] || die "安装包结构异常：找不到顶层目录"
  NEW_ROOT=$SUB
fi
[ -f "$NEW_ROOT/version" ] || die "$PKG 不是合法的 TmLens 离线包"
NEW_VERSION=$(cat "$NEW_ROOT/version")
info "目标版本：$NEW_VERSION"
confirm "确认更新？更新期间服务会短暂中断，数据不会删除。" || cancelled "用户取消更新"

log "安装内置系统依赖（离线）"
DEBS=("$NEW_ROOT"/deps/*.deb)
[ -e "${DEBS[0]}" ] || die "新离线包缺少 deps/*.deb，无法补齐系统依赖"
export DEBIAN_FRONTEND=noninteractive
mkdir -p /var/backups/tmlens-sysops
if ! dpkg -i "${DEBS[@]}" >/var/backups/tmlens-sysops/dpkg-update.log 2>&1; then
  warn "更新依赖返回非零，按依赖顺序重试一次"
  dpkg -i "${DEBS[@]}" >>/var/backups/tmlens-sysops/dpkg-update.log 2>&1 || {
    tail -n 60 /var/backups/tmlens-sysops/dpkg-update.log >&2
    die "系统依赖更新失败，详见 /var/backups/tmlens-sysops/dpkg-update.log"
  }
fi
dpkg --configure -a >>/var/backups/tmlens-sysops/dpkg-update.log 2>&1 || true
for bin in nginx psql clickhouse netplan ip ethtool nmap; do
  command -v "$bin" >/dev/null 2>&1 || die "系统组件未安装成功，请查看 /var/backups/tmlens-sysops/dpkg-update.log"
done

log "备份旧程序"
ts=$(date +%Y%m%d%H%M%S)
mkdir -p /var/backups/tmlens-sysops
cp -a "$INSTALL_DIR/bin" "/var/backups/tmlens-sysops/bin.$ts" 2>/dev/null || true

log "停止服务"
systemctl stop loglens-agent >/dev/null 2>&1 || true
systemctl stop loglens-server >/dev/null 2>&1 || true

log "替换程序文件"
install -m 0755 "$NEW_ROOT/bin/loglens-server" "$INSTALL_DIR/bin/loglens-server"
install -m 0755 "$NEW_ROOT/bin/loglens-agent"  "$INSTALL_DIR/bin/loglens-agent"
[ ! -f "$NEW_ROOT/bin/loglens-licensegen" ] || install -m 0755 "$NEW_ROOT/bin/loglens-licensegen" "$INSTALL_DIR/bin/loglens-licensegen"
rm -rf -- "$INSTALL_DIR/release"
mkdir -p "$INSTALL_DIR/release"
cp -a "$NEW_ROOT/release/." "$INSTALL_DIR/release/"
install -m 0755 "$NEW_ROOT/deploy/tmlens-sysops.sh"   "$INSTALL_DIR/deploy/tmlens-sysops.sh"
install -m 0755 "$NEW_ROOT/deploy/tmlens-netnames.sh" "$INSTALL_DIR/deploy/tmlens-netnames.sh"
cp -a "$NEW_ROOT/templates/." "$INSTALL_DIR/templates/"

log "更新系统配置（不覆盖已有 server.env / agent.json）"
DATA_ESC=$(esc_sed "$DATA_DIR")
sed -e "s|__DATA_DIR__|$DATA_ESC|g" \
    "$NEW_ROOT/templates/loglens-server.service" > /etc/systemd/system/loglens-server.service
install -m 0644 "$NEW_ROOT/templates/loglens-agent.service" /etc/systemd/system/loglens-agent.service
# Web 站点文件由受控脚本生成（仅 HTTPS）。升级时沿用本机已用的端口，
# 不要用模板覆盖，否则会把已经改过的端口/证书打回默认值。
HTTPS_PORT=$(grep -hoE 'listen[[:space:]]+[0-9]+[[:space:]]+ssl' /etc/nginx/sites-available/loglens.conf 2>/dev/null | head -1 | grep -oE '[0-9]+' || true)
HTTPS_PORT=${HTTPS_PORT:-443}
/usr/local/bin/tmlens-sysops access-https-port "$HTTPS_PORT" >/tmp/tmlens-https-update.log 2>&1 \
  || warn "HTTPS 站点重写失败：$(tail -2 /tmp/tmlens-https-update.log | tr '\n' ' ')"
install -m 0440 "$NEW_ROOT/templates/sudoers-tmlens" /etc/sudoers.d/tmlens
visudo -cf /etc/sudoers.d/tmlens >/dev/null || die "sudoers 配置校验失败"
ln -sfn "$INSTALL_DIR/bin/loglens-server" /usr/local/bin/tmlens
ln -sfn "$INSTALL_DIR/bin/loglens-agent"  /usr/local/bin/tmagent
ln -sfn "$INSTALL_DIR/deploy/tmlens-sysops.sh"   /usr/local/bin/tmlens-sysops
ln -sfn "$INSTALL_DIR/deploy/tmlens-netnames.sh" /usr/local/bin/tmlens-netnames
nginx -t >/dev/null 2>&1 || die "nginx 配置校验失败"

printf 'version=%s\ninstall_dir=%s\ndata_dir=%s\n' "$NEW_VERSION" "$INSTALL_DIR" "$DATA_DIR" > "$INSTALL_DIR/.tmlens-installed"
# 状态文件保留版本号更新，其余字段一律沿用安装时选择的值。
sed -i "s|^VERSION=.*|VERSION=$NEW_VERSION|" /etc/loglens/install-state.env 2>/dev/null || true

systemctl daemon-reload
systemctl enable --now nginx >/dev/null 2>&1
systemctl start loglens-server >/dev/null 2>&1
systemctl start loglens-agent >/dev/null 2>&1 || true

log "验证服务"
for i in 1 2 3 4 5 6 7 8 9 10; do
  curl -fsS http://127.0.0.1:8080/api/health >/dev/null 2>&1 && break
  sleep 2
done
curl -fsSk "https://127.0.0.1:$HTTPS_PORT/api/health" >/dev/null 2>&1 || die "更新后 Web 入口 $HTTPS_PORT（HTTPS）不可用，请查看 $DATA_DIR/server.log"
log "更新完成：$NEW_VERSION（已有数据未改动）"

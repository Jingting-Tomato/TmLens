#!/usr/bin/env bash
# TmLens 网卡命名规范化：把物理网卡按 PCI 插槽顺序命名为 eth0 / eth1 / eth2 ...
#
# 设计原则（改网络是高风险的，宁可保守）：
#   1. 只处理有 PCI device 的物理网卡，跳过 lo / 虚拟网桥 / docker / veth 等；
#   2. 按 PCI BDF（02:01.0、02:02.0 ...）排序，插槽靠前的分到 eth0，稳定可预期；
#   3. 用 /etc/udev/rules.d/10-tmlens-netnames.rules 按 MAC 绑定 NAME，不改 GRUB 内核参数，
#      避免动引导配置；规则放 10- 开头，优先级高于系统自带的可预测命名规则；
#   4. 改名同时把 /etc/netplan/*.yaml 里的旧名替换为新名，否则重启后网络起不来；
#   5. 写映射表 /etc/loglens/netname-map.json（旧名→新名），供平台迁移已保存的网口属性；
#   6. 幂等：已是目标命名且规则存在时直接跳过；每次改名前备份规则与 netplan；
#   7. 支持 --dry-run 只打印计划、不改任何系统文件。
#
# 用法：
#   sudo bash tmlens-netnames.sh             # 写 udev 规则，重启后生效
#   sudo bash tmlens-netnames.sh --apply-now # 写规则并立刻改名（安装离线包时用）
#   sudo bash tmlens-netnames.sh --dry-run   # 只看计划
set -euo pipefail

DRY_RUN=0
APPLY_NOW=0
case "${1:-}" in
  --dry-run) DRY_RUN=1 ;;
  --apply-now) APPLY_NOW=1 ;;
  "") ;;
  *) echo "未知参数: $1" >&2; exit 2 ;;
esac
if [ "$DRY_RUN" = 1 ] && [ "$APPLY_NOW" = 1 ]; then
  echo "--dry-run 与 --apply-now 不能同时使用" >&2
  exit 2
fi

UDEV_RULE=/etc/udev/rules.d/10-tmlens-netnames.rules
# 安装阶段 /etc/loglens 还没建好，可用环境变量把映射表先写到临时位置。
MAP_FILE=${TMLENS_NETNAME_MAP:-/etc/loglens/netname-map.json}
BACKUP_DIR=/var/backups/tmlens-sysops
mkdir -p "$BACKUP_DIR"

log() { printf '%s\n' "$*"; }
run() {
  if [ "$DRY_RUN" = 1 ]; then log "[dry-run] $*"; else "$@"; fi
}

if [ "$EUID" -ne 0 ] && [ "$DRY_RUN" = 0 ]; then
  echo "需要 root 权限（sudo bash $0）" >&2
  exit 1
fi

# ---- 1. 收集物理网卡：BDF|名称|MAC，按 BDF 排序 ----
collect_phys() {
  local d n bdf mac
  for d in /sys/class/net/*; do
    n=$(basename "$d")
    [ "$n" = "lo" ] && continue
    # 没有 device 软链的是虚拟网卡（lo / docker / br / veth / bond ...）
    [ -e "$d/device" ] || continue
    bdf=$(basename "$(readlink -f "$d/device" 2>/dev/null)" 2>/dev/null || true)
    [ -z "$bdf" ] && bdf="zzzz:$n"
    mac=$(cat "$d/address" 2>/dev/null || true)
    [ -z "$mac" ] && continue
    printf '%s|%s|%s\n' "$bdf" "$n" "$mac"
  done | LC_ALL=C sort -t'|' -k1,1
}

PHYS=$(collect_phys)
if [ -z "$PHYS" ]; then
  log "未发现物理网卡，跳过网卡命名规范化"
  exit 0
fi

# ---- 2. 生成 目标名 → 旧名 / 映射 ----
new_idx=0
plan=""      # 每行：新名|旧名|MAC
map_json="{"
first=1
while IFS='|' read -r bdf old mac; do
  [ -z "$old" ] && continue
  new="eth${new_idx}"
  new_idx=$((new_idx + 1))
  plan="${plan}${new}|${old}|${mac}
"
  if [ "$first" = 0 ]; then map_json="${map_json},"; fi
  first=0
  map_json="${map_json}\"${old}\":\"${new}\""
done <<EOF
$PHYS
EOF
map_json="${map_json}}"

# ---- 3. 判断是否已经是目标命名（幂等）----
need_change=0
while IFS='|' read -r new old mac; do
  [ -z "$new" ] && continue
  [ "$old" != "$new" ] && need_change=1
done <<EOF
$plan
EOF

if [ "$need_change" = 0 ]; then
  # 当前名字已经规范：只写映射表供平台迁移属性，绝不写 udev 规则或改 netplan。
  # 旧版会在这时仍写规则并提示「下次重启生效」，既不必要也可能在换网卡后断网。
  if [ "$DRY_RUN" = 0 ]; then
    mkdir -p "$(dirname "$MAP_FILE")"
    printf '%s\n' "$map_json" > "$MAP_FILE"
    chmod 644 "$MAP_FILE"
  fi
  log "网卡已是 eth0/eth1/... 规范命名：不写 udev 规则、不改 netplan，网卡名保持现状"
  exit 0
fi

log "网卡命名计划（按 PCI 插槽顺序）："
log "$plan"
log "映射表: $map_json"

# ---- 4. 写 udev 规则（按 MAC 绑定 NAME）----
rule_tmp=$(mktemp)
{
  echo "# TmLens 自动生成：物理网卡按 PCI 顺序命名为 eth0/eth1/..."
  echo "# 由 tmlens-netnames.sh 生成，重启后生效；不要手工改动"
  while IFS='|' read -r new old mac; do
    [ -z "$new" ] && continue
    printf 'SUBSYSTEM=="net", ACTION=="add", DRIVERS=="?*", ATTR{address}=="%s", NAME="%s"\n' "$mac" "$new"
  done <<EOF
$plan
EOF
} > "$rule_tmp"

if [ "$DRY_RUN" = 1 ]; then
  log "[dry-run] udev 规则内容："
  cat "$rule_tmp"
else
  [ -f "$UDEV_RULE" ] && cp -a "$UDEV_RULE" "$BACKUP_DIR/$(basename "$UDEV_RULE").$(date +%Y%m%d%H%M%S)"
  install -m 644 "$rule_tmp" "$UDEV_RULE"
  log "已写入 $UDEV_RULE"
fi
rm -f "$rule_tmp"

# ---- 5. 同步 netplan 里的网卡名（否则重启后网络起不来）----
if [ "$DRY_RUN" = 0 ]; then
  shopt -s nullglob
  for y in /etc/netplan/*.yaml; do
    cp -a "$y" "$BACKUP_DIR/$(basename "$y").$(date +%Y%m%d%H%M%S)"
    # 逐个替换：只替换完整单词，避免 ens33 命中其它名字的一部分
    while IFS='|' read -r new old mac; do
      if [ -z "$new" ] || [ "$old" = "$new" ]; then continue; fi
      sed -i "s/\b${old}\b/${new}/g" "$y"
    done <<EOF
$plan
EOF
    log "已同步 netplan 网卡名: $y"
  done
  shopt -u nullglob
fi

# ---- 5.1 立即改名（安装时在社会名能马上看到 eth0/eth1，不必等重启）----
# 两阶段改名：先全部改成临时名，再改成目标名，避免 eth0↔eth1 互换时撞名。
if [ "$DRY_RUN" = 0 ] && [ "$APPLY_NOW" = 1 ]; then
  changed=0
  while IFS='|' read -r new old mac; do
    if [ -z "$new" ] || [ "$old" = "$new" ]; then continue; fi
    if ip link show "$old" >/dev/null 2>&1; then
      ip link set "$old" down
      ip link set "$old" name "tmlens_tmp_$new"
      changed=1
    fi
  done <<EOF
$plan
EOF
  while IFS='|' read -r new old mac; do
    if [ -z "$new" ] || [ "$old" = "$new" ]; then continue; fi
    if ip link show "tmlens_tmp_$new" >/dev/null 2>&1; then
      ip link set "tmlens_tmp_$new" name "$new"
      ip link set "$new" up
      log "已立即改名: $old -> $new"
    fi
  done <<EOF
$plan
EOF
  [ "$changed" = 0 ] && log "当前网卡名已是目标命名，无需立即改名"
fi

# ---- 6. 写映射表 ----
if [ "$DRY_RUN" = 0 ]; then
  mkdir -p "$(dirname "$MAP_FILE")"
  printf '%s\n' "$map_json" > "$MAP_FILE"
  chmod 644 "$MAP_FILE"
  log "已写入 $MAP_FILE"
  log "下次重启后生效：旧网卡名 → eth0/eth1/...；平台保存的网口属性会自动按映射迁移"
fi

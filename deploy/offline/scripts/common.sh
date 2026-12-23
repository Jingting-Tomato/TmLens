# TmLens 离线安装包公共函数（由 install/uninstall/update 共同引用）
# 只用 bash + coreutils + iproute2，不依赖联网或 Python。

ASSUME_YES=${ASSUME_YES:-0}
LL_WIDTH=64

# 颜色只在真实终端启用；重定向到日志时保持纯文本，避免 ANSI 污染。
if [ -t 1 ] && [ "${TERM:-}" != dumb ] && [ -z "${NO_COLOR:-}" ]; then
  C_BOLD=$'\033[1m'; C_DIM=$'\033[2m'; C_CYAN=$'\033[36m'
  C_GREEN=$'\033[32m'; C_YELLOW=$'\033[33m'; C_RED=$'\033[31m'; C_RESET=$'\033[0m'
else
  C_BOLD=''; C_DIM=''; C_CYAN=''; C_GREEN=''; C_YELLOW=''; C_RED=''; C_RESET=''
fi

# 全部输出符号只用 ASCII：部分 Windows 终端/字体不支持 box-drawing 与
# 勾叉等 Unicode 字符，会显示成一堆问号。中文文本可正常显示，故保留。
_ll_repeat() {
  local c=${1:--} n=${2:-64} s=''
  while [ "${#s}" -lt "$n" ]; do s+="$c"; done
  printf '%s' "${s:0:$n}"
}

banner() {
  local title=${1:-} sub=${2:-}
  printf '\n%s%s%s\n' "$C_BOLD" "$(_ll_repeat '=' "$LL_WIDTH")" "$C_RESET"
  printf '%s  %s%s\n' "$C_CYAN" "$title" "$C_RESET"
  [ -z "$sub" ] || printf '%s  %s%s\n' "$C_DIM" "$sub" "$C_RESET"
  printf '%s%s%s\n' "$C_BOLD" "$(_ll_repeat '-' "$LL_WIDTH")" "$C_RESET"
}

# 固定宽度进度条：日志重定向下也清晰，不需要光标控制。
progress_bar() {
  local done=${1:-0} total=${2:-1} label=${3:-} bar_w=20 filled i pct
  [ "$total" -gt 0 ] || total=1
  [ "$done" -ge 0 ] || done=0
  filled=$(( done * bar_w / total ))
  [ "$filled" -le "$bar_w" ] || filled=$bar_w
  pct=$(( done * 100 / total ))
  [ "$pct" -le 100 ] || pct=100
  local bar=''
  for ((i=0; i<filled; i++)); do bar+='#'; done
  for ((i=filled; i<bar_w; i++)); do bar+='-'; done
  printf '  %s[%s]%s %s/%s  %3d%%%s\n' \
    "$C_CYAN" "$bar" "$C_RESET" "$done" "$total" "$pct" "${label:+  $label}"
}

log()       { if [ "$#" -eq 0 ]; then printf '\n'; else printf '  %s\n' "$*"; fi; }
ok()        { printf '  %s[OK]%s %s\n' "$C_GREEN" "$C_RESET" "$*"; }
info()      { printf '  %s-%s %s\n' "$C_DIM" "$C_RESET" "$*"; }
warn()      { printf '  %s[!]%s %s\n' "$C_YELLOW" "$C_RESET" "$*" >&2; }
die()       { printf '  %s[X]%s %s\n' "$C_RED" "$C_RESET" "$*" >&2; exit 1; }
cancelled() { printf '  %s-%s %s（未做任何改动）\n' "$C_DIM" "$C_RESET" "$*"; }

# step 兼容 "1/9 标题" 形式，自动输出阶段进度条。
step() {
  local text=$* title=$* idx='' total=''
  if [[ "$text" =~ ^([0-9]+)/([0-9]+)[[:space:]]+(.*)$ ]]; then
    idx=${BASH_REMATCH[1]}; total=${BASH_REMATCH[2]}; title=${BASH_REMATCH[3]}
    printf '\n%s[%s/%s] %s%s\n' "$C_BOLD" "$idx" "$total" "$title" "$C_RESET"
    progress_bar "$idx" "$total"
  else
    printf '\n%s  -- %s%s\n' "$C_BOLD" "$title" "$C_RESET"
  fi
}

confirm() {
  local ans
  [ "$ASSUME_YES" = 1 ] && return 0
  printf '\n  %s%s%s [Y/n]: ' "$C_CYAN" "$1" "$C_RESET" >&2
  IFS= read -r ans || true
  [ -t 0 ] || printf '\n' >&2
  ans=${ans%$'\r'}
  case "$ans" in
    [nN]*) return 1 ;;
    *) return 0 ;;
  esac
}

# 严格确认：必须精确输入大写 Y，其余输入（含 y / yes / 回车）一律取消。
confirm_exact() {
  local ans
  [ "$ASSUME_YES" = 1 ] && return 0
  printf '\n  %s%s%s [输入大写 Y 继续，其它任意输入取消]: ' "$C_CYAN" "$1" "$C_RESET" >&2
  IFS= read -r ans || true
  [ -t 0 ] || printf '\n' >&2
  ans=${ans%$'\r'}
  [ "$ans" = "Y" ]
}

# 精确关键词确认：只有输入 $3 才返回 0，其余按默认（返回 1）处理。
ask_exact() {
  local prompt=$1 def=$2 expect=$3 ans
  [ "$ASSUME_YES" = 1 ] && return 1
  printf '\n  %s%s%s [%s]: ' "$C_CYAN" "$prompt" "$C_RESET" "$def" >&2
  IFS= read -r ans || true
  [ -t 0 ] || printf '\n' >&2
  ans=${ans%$'\r'}
  [ "$ans" = "$expect" ]
}

ask() {
  local prompt="$1" def="${2:-}" ans
  # -y 模式：全部使用默认值，不再读 stdin（避免把后续管道内容误当输入）
  if [ "$ASSUME_YES" = 1 ]; then printf '%s' "$def"; return 0; fi
  printf '  %s%s%s [%s]: ' "$C_CYAN" "$prompt" "$C_RESET" "$def" >&2
  IFS= read -r ans || true
  [ -t 0 ] || printf '\n' >&2
  ans=${ans%$'\r'}
  printf '%s' "${ans:-$def}"
}

# 统一交互入口：提示里明确写出默认值；回车或 y/yes 用默认值；
# 数字可以按下标从 options_var 指定的数组里选；其它输入原样返回。
# -y 模式不读 stdin，直接返回默认值。
ask_value() {
  local prompt="$1" def="${2:-}" options_var="${3:-}" ans
  if [ "$ASSUME_YES" = 1 ]; then printf '%s' "$def"; return 0; fi
  # 提示必须写到 stderr：本函数几乎都在 $(...) 命令替换里调用，
  # 写到 stdout 会被一起捕获进返回值，导致路径/IP 等校验全部失败。
  printf '  %s%s%s [%s]: ' "$C_CYAN" "$prompt" "$C_RESET" "$def" >&2
  IFS= read -r ans || true
  [ -t 0 ] || printf '\n' >&2
  # 去掉粘贴带来的 CR 和首尾空白，避免 "/opt/loglens\r" 这类脏输入
  ans=${ans%$'\r'}
  ans="${ans#"${ans%%[![:space:]]*}"}"
  ans="${ans%"${ans##*[![:space:]]}"}"
  case "$ans" in
    ''|[yY]|[yY][eE][sS]) printf '%s' "$def" ;;
    *)
      if [ -n "$options_var" ] && [[ "$ans" =~ ^[0-9]+$ ]]; then
        local -n __ask_opts="$options_var"
        local n=$((10#$ans))
        if [ "$n" -ge 1 ] && [ "$n" -le "${#__ask_opts[@]}" ]; then
          printf '%s' "${__ask_opts[$((n-1))]}"
          return 0
        fi
      fi
      printf '%s' "$ans" ;;
  esac
}

# 兼容旧调用：提示不带默认值、只区分回车与其它输入。
ask_or_default() {
  ask_value "$1" "${2:-}"
}

is_ipv4() {
  local ip="${1:-}" o
  [[ "$ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || return 1
  local IFS=.
  for o in $ip; do
    [ "$o" -le 255 ] 2>/dev/null || return 1
  done
  return 0
}

is_cidr() {
  local v="${1:-}" ip prefix
  [[ "$v" == */* ]] || return 1
  ip=${v%/*}; prefix=${v##*/}
  is_ipv4 "$ip" && [[ "$prefix" =~ ^[0-9]+$ ]] && [ "$prefix" -le 32 ] 2>/dev/null
}

# 询问是否采用当前展示的默认值：回车采用（返回 0），输入 n 或其它任意内容进入手动设置（返回 1）。
ask_use_default() {
  local ans hint=${2:-回车使用默认，输入 n 手动指定}
  [ "$ASSUME_YES" = 1 ] && return 0
  printf '\n  %s%s%s [%s]: ' "$C_CYAN" "$1" "$C_RESET" "$hint" >&2
  IFS= read -r ans || true
  [ -t 0 ] || printf '\n' >&2
  ans=${ans%$'\r'}
  [ -z "$ans" ]
}

# 子网掩码（点分十进制或前缀长度）转成 CIDR 前缀长度；非法返回 1。
mask_to_prefix() {
  local m=${1:-} o bits=''
  if [[ "$m" =~ ^[0-9]+$ ]]; then
    [ "$m" -le 32 ] 2>/dev/null || return 1
    printf '%s' "$m"; return 0
  fi
  is_ipv4 "$m" || return 1
  for o in ${m//./ }; do
    bits+=$(awk -v v="$o" 'BEGIN{for(i=7;i>=0;i--)printf "%d", int(v/(2^i))%2}')
  done
  [[ "$bits" =~ ^1*0*$ ]] || return 1
  bits=${bits%%0*}
  printf '%s' "${#bits}"
}

# 把用户输入的 DNS 列表规范化为 netplan 的 YAML 数组：逗号/空格分隔均可。
# 对每个地址做校验，避免把多个地址拼成一个非法标量。
dns_yaml_list() {
  local raw="${1:-}" out="" a
  for a in $(printf '%s' "$raw" | tr ',' ' '); do
    is_ipv4 "$a" || is_ipv6 "$a" || return 1
    [ -n "$out" ] && out="$out, "
    out="$out$a"
  done
  [ -n "$out" ] || return 1
  printf '%s' "$out"
}

is_ipv6() {
  local v="${1:-}"
  # 简单判定：含冒号且只由 IPv6 允许的字符组成，具体合法性交给 netplan 校验。
  [[ "$v" == *:* ]] && [[ "$v" =~ ^[0-9A-Fa-f:.]+$ ]]
}

require_root() {
  [ "$(id -u)" -eq 0 ] || die "请用 root 执行（sudo bash $0）"
}

check_os() {
  local id="" ver="" pretty="" key val
  [ -f /etc/os-release ] || die "无法识别系统：缺少 /etc/os-release"
  # 不要 source /etc/os-release：其中的 VERSION 会覆盖安装包版本号，
  # 写进 install-state.env 后带括号导致脚本 source 时报语法错误。
  while IFS='=' read -r key val; do
    val=${val%$'\r'}
    val=${val#\"}; val=${val%\"}
    case "$key" in
      ID) id=$val ;;
      VERSION_ID) ver=$val ;;
      PRETTY_NAME) pretty=${val:-未知系统} ;;
    esac
  done < /etc/os-release
  [ "$id" = "ubuntu" ] || die "此离线包仅支持 Ubuntu，当前系统：$pretty"
  [ "$ver" = "24.04" ] || die "此离线包基于 Ubuntu 24.04 制作，当前系统：$pretty；请使用匹配版本的安装包"
  ok "系统检查通过：$pretty"
}

check_arch() {
  local a
  a=$(uname -m)
  [ "$a" = "x86_64" ] || die "此离线包仅支持 x86_64，当前架构：$a"
  ok "架构检查通过：$a"
}

human() {
  local n="${1:-0}"
  if command -v numfmt >/dev/null 2>&1; then
    numfmt --to=iec-i --suffix=B "$n" 2>/dev/null || printf '%s' "$n"
  else
    awk -v v="$n" 'BEGIN{split("B KB MB GB TB",u," ");i=1;while(v>=1024&&i<5){v/=1024;i++}printf "%.1f%s",v,u[i]}'
  fi
}

# 目录所在分区的容量描述（总容量与可用空间）；目录不存在时向上找最近的已存在父目录。
dir_space_desc() {
  local p=${1:-/}
  local probe=$p line total avail
  while [ ! -e "$probe" ]; do
    [ "$probe" != "/" ] || break
    probe=$(dirname "$probe")
  done
  line=$(df -B1 -P "$probe" 2>/dev/null | awk 'NR==2{print $2, $4}')
  [ -n "$line" ] || { printf '空间未知'; return 0; }
  read -r total avail <<<"$line"
  printf '可用 %s / 总计 %s' "$(human "${avail:-0}")" "$(human "${total:-0}")"
}

esc_sed() {
  # 转义 sed 替换串里的特殊字符（分隔符统一用 |）
  printf '%s' "${1:-}" | sed -e 's/[\\&|]/\\&/g'
}

render_file() {
  local src="$1" dst="$2" install_dir="$3" data_dir="$4" extra="$5"
  local i d e
  i=$(esc_sed "$install_dir"); d=$(esc_sed "$data_dir"); e=$(esc_sed "$extra")
  sed -e "s|__INSTALL_DIR__|$i|g" -e "s|__DATA_DIR__|$d|g" -e "s|__EXTRA__|$e|g" "$src" > "$dst"
}

ensure_user() {
  id -u tmlens >/dev/null 2>&1 || useradd --system --home-dir /nonexistent --shell /usr/sbin/nologin tmlens
  log "服务账号 tmlens 已就绪"
}

is_abs_path() {
  case "${1:-}" in /*) [ "$1" != "/" ] ;; *) return 1 ;; esac
}

link_path() {
  local link="$1" target="$2" ts
  [ -L "$link" ] && [ "$(readlink "$link")" = "$target" ] && return 0
  if [ -e "$link" ] || [ -L "$link" ]; then
    ts=$(date +%Y%m%d%H%M%S)
    warn "$link 已存在，移到备份目录后再建软链"
    mkdir -p /var/backups/tmlens-sysops
    mv -T "$link" "/var/backups/tmlens-sysops/$(basename "$link").$ts" || die "无法备份 $link"
  fi
  mkdir -p "$(dirname "$link")"
  ln -s "$target" "$link"
  log "软链 $link -> $target"
}

# netplan 文件带纳秒时间戳备份，避免同一秒内多次覆盖。
backup_netplan() {
  local dir="${NETPLAN_BACKUP_DIR:-/var/backups/tmlens-sysops/netplan}"
  local y ts
  mkdir -p "$dir"
  shopt -s nullglob
  for y in /etc/netplan/*.yaml /etc/netplan/*.yml; do
    ts=$(date +%Y%m%d%H%M%S%N)
    mv -f "$y" "$dir/$(basename "$y").$ts"
  done
  shopt -u nullglob
}

# 卸载/回滚时恢复安装前的 netplan 配置；只恢复备份里存在的原文件，
# 当前 TmLens 生成的 99-tmlens.yaml 先移除，避免两套配置冲突。
restore_netplan() {
  local dir="${NETPLAN_BACKUP_DIR:-/var/backups/tmlens-sysops/netplan}"
  local b base target
  [ -d "$dir" ] || return 0
  rm -f /etc/netplan/99-tmlens.yaml
  shopt -s nullglob
  for b in "$dir"/*.yaml.* "$dir"/*.yml.*; do
    base=$(basename "$b")
    target="/etc/netplan/${base%.*}"
    # 不再恢复上一版 TmLens 自己生成的配置
    [ "$(basename "$target")" = 99-tmlens.yaml ] && continue
    [ -e "$target" ] || cp -a "$b" "$target"
  done
  shopt -u nullglob
  info "已恢复安装前的 netplan 配置（如有）"
}

write_state() {
  local install_dir="$1" data_dir="$2" iface="$3" ip="$4" version="$5"
  local cfg=/etc/loglens/install-state.env
  mkdir -p /etc/loglens
  cat > "$cfg" <<EOF
INSTALL_DIR=$install_dir
DATA_DIR=$data_dir
MGMT_IFACE=$iface
MGMT_IP=$ip
VERSION=$version
EOF
  chmod 600 "$cfg"
  chown root:root "$cfg"
}

read_state() {
  local cfg="${1:-/etc/loglens/install-state.env}"
  [ -f "$cfg" ] || die "找不到安装状态文件 $cfg；请先执行 install.sh"
  # 旧版本可能把系统版本（含空格和括号）写进 VERSION，直接 source 会语法报错。
  # 这里只按 KEY=VALUE 读取已知字段，不做 shell 解析，兼容旧状态文件。
  local key val
  while IFS='=' read -r key val || [ -n "$key" ]; do
    val=${val%$'\r'}
    case "$key" in
      INSTALL_DIR|DATA_DIR|MGMT_IFACE|MGMT_IP|VERSION)
        val=${val#\"}; val=${val%\"}
        val=${val#\'}; val=${val%\'}
        export "$key=$val"
        ;;
    esac
  done < "$cfg"
}

write_marker() {
  local install_dir="$1" data_dir="$2" version="$3"
  cat > "$install_dir/.tmlens-installed" <<EOF
version=$version
install_dir=$install_dir
data_dir=$data_dir
EOF
  chmod 644 "$install_dir/.tmlens-installed"
}

list_partitions() {
  # 只列真实分区，按可用空间倒序；第一行即建议的数据盘。
  df -B1 --output=source,size,avail,target -x tmpfs -x devtmpfs -x overlay -x squashfs 2>/dev/null \
    | tail -n +2 | awk 'NF>=4' | sort -k3 -nr | head -n 8
}

biggest_mount() {
  list_partitions | head -n 1 | awk '{print $4}'
}

physical_ifaces() {
  local d n
  for d in /sys/class/net/*; do
    n=$(basename "$d")
    [ "$n" = lo ] && continue
    [ -e "$d/device" ] || continue
    printf '%s\n' "$n"
  done | LC_ALL=C sort
}

iface_ip() {
  ip -4 -o addr show dev "${1:-}" 2>/dev/null | awk '{print $4}' | head -n 1
}

iface_speed() {
  local s
  s=$(ethtool "${1:-}" 2>/dev/null | awk -F': ' '/^[[:space:]]*Speed:/{print $2;exit}')
  printf '%s' "${s:-未知}"
}

default_gateway() {
  ip route 2>/dev/null | awk '$1=="default"{print $3;exit}'
}

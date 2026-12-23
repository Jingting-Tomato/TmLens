#!/usr/bin/env bash
# TmLens 系统运维受控入口。
# 服务进程以普通用户运行，通过 sudoers 白名单只允许调用本脚本；脚本内对参数做严格校验，
# 只执行固定的网络/时钟子命令，避免把任意命令执行能力交给 Web 层。
#
# 用法（经 sudo 调用）：
#   tmlens-sysops net-list                       列出物理网卡（名称/MAC/状态/速率/IP）
#   tmlens-sysops net-plan                       读取当前 netplan 配置原文
#   tmlens-sysops net-ip IFACE CIDR [GW] [DNS...] 把单网卡改成静态 IP（整份 netplan 重写）
#   tmlens-sysops net-dhcp IFACE                 把单网卡改回 DHCP
#   tmlens-sysops net-bond-list                  列出已配置的链路聚合（bond）
#   tmlens-sysops net-bond-save NAME MODE MEMBERS [CIDR|dhcp] [GW] [DNS...] 写入/更新 bond
#   tmlens-sysops net-bond-delete NAME           删除 bond，成员网口恢复为 DHCP
#   tmlens-sysops net-apply                      netplan try 校验并应用（失败自动回滚）
#   tmlens-sysops net-probe-ping HOST [N] [SEC]  Ping 探测
#   tmlens-sysops net-probe-telnet HOST PORT [SEC] TCP 端口探测
#   tmlens-sysops net-probe-capture IFACE [N] [SEC] [FILTER] 抓包
#   tmlens-sysops time-show                      系统时间/时区/NTP/硬件时钟状态
#   tmlens-sysops time-set 'YYYY-MM-DD HH:MM:SS' 设置系统时间并可写硬件时钟
#   tmlens-sysops time-ntp on|off                systemd-timesyncd 开关
#   tmlens-sysops time-server HOST               设置 NTP 服务器
#   tmlens-sysops hwclock-save                   系统时间写入硬件时钟
#   tmlens-sysops access-show                    SSH 开关/端口、HTTPS 端口、证书状态
#   tmlens-sysops access-ssh on|off [PORT]        开启/关闭 SSH 管理，可同时改端口
#   tmlens-sysops access-https-port PORT         修改 HTTPS 监听端口（重写 nginx 并 reload）
#   tmlens-sysops access-https-cert CERT KEY     安装自定义证书（校验配对后生效）
#   tmlens-sysops access-https-reset             恢复系统自签证书
set -euo pipefail

NETPLAN=/etc/netplan/99-loglens.yaml
POLICY_ROUTES=/etc/netplan/99-loglens-policy.yaml
# bond 单独成一份 netplan：netplan 里 bonds 与 ethernets 是两个段，
# 混在 99-loglens.yaml 里会和「整份重写 IP」的逻辑互相踩。
BOND_FILE=/etc/netplan/98-loglens-bond.yaml
# bond 注册表，每行：名称|模式|成员(逗号分隔)|地址(dhcp 或 CIDR)|网关|DNS(逗号分隔)
BONDS_CONF=/etc/loglens/bonds.conf
SSH_D=/etc/ssh/sshd_config.d/99-loglens.conf
# 平台 Web 入口只走 HTTPS：站点文件由本脚本生成（改端口/换证书后重写并 reload），
# 手工改这个文件会在下一次变更时被覆盖。
NGINX_AVAIL=/etc/nginx/sites-available/loglens.conf
NGINX_SITE=/etc/nginx/sites-enabled/loglens.conf
TLS_DIR=/etc/loglens/tls
HTTPS_DEFAULT_PORT=443
# Ubuntu 22.10 起 sshd 默认由 ssh.socket 激活，改端口必须动 socket 监听，
# 只改 sshd_config 里的 Port 不会生效（sshd 用的是 systemd 传进来的 fd）。
SSH_SOCKET_DROPIN=/etc/systemd/system/ssh.socket.d/99-loglens.conf
BACKUP_DIR=/var/backups/tmlens-sysops
mkdir -p "$BACKUP_DIR"

out() { printf '%s\n' "$1"; }
die() { printf 'ERROR: %s\n' "$1" >&2; exit 1; }

valid_iface() {
  [[ "$1" =~ ^(eth|ens|eno|enp|enx|wlan|wl|bond|br|vlan)[A-Za-z0-9_.-]{0,20}$ ]] || return 1
  [ -d "/sys/class/net/$1" ] || return 1
  [ "$1" != "lo" ] || return 1
}

# 探测目标：只允许域名 / IPv4，禁止空格、分号、管道等 Shell 元字符。
valid_host() {
  [[ "$1" =~ ^[A-Za-z0-9._-]{1,253}$ ]] || return 1
}

in_range() {
  [[ "$1" =~ ^[0-9]+$ ]] && [ "$1" -ge "$2" ] && [ "$1" -le "$3" ]
}

backup() {
  local f=$1
  [ -f "$f" ] && cp -a "$f" "$BACKUP_DIR/$(basename "$f").$(date +%Y%m%d%H%M%S)" 2>/dev/null || true
}

# ---------- 基础配置接管 ----------

# ensure_base_netplan 保证 99-loglens.yaml 是唯一的网口定义来源。
# Ubuntu 装完机后网口通常写在 50-cloud-init.yaml / 00-installer-config.yaml 里，
# 如果不接管，我们写 99 的 IP 或写 98 的 bond 都会和原文件重复定义同一网口，
# netplan apply 直接报错。接管方式：内容复制到 99，原文件改名禁用，
# cloud-init 场景再补一份禁用网络配置的 drop-in，防止重启后被重新生成。
ensure_base_netplan() {
  [ -f "$NETPLAN" ] && return 0
  for f in /etc/netplan/50-cloud-init.yaml /etc/netplan/00-installer-config.yaml /etc/netplan/01-netcfg.yaml; do
    [ -f "$f" ] || continue
    backup "$f"
    cp -a "$f" "$NETPLAN"
    chmod 600 "$NETPLAN"
    mv -f "$f" "$f.tmlens-bak"
    case "$f" in
      *cloud-init*)
        mkdir -p /etc/cloud/cloud.cfg.d
        printf 'network: {config: disabled}\n' > /etc/cloud/cloud.cfg.d/99-tmlens-disable-netconfig.cfg
        chmod 644 /etc/cloud/cloud.cfg.d/99-tmlens-disable-netconfig.cfg
        ;;
    esac
    out "已接管 $f → $NETPLAN（原文件改名为 $(basename "$f").tmlens-bak，避免重复定义网口）"
    return 0
  done
}

# ---------- bond（链路聚合）辅助 ----------

# bond_get NAME FIELD 取注册表某一列（1=名称 2=模式 3=成员 4=地址 5=网关 6=DNS）
bond_get() {
  [ -f "$BONDS_CONF" ] || return 0
  awk -F'|' -v n="$1" -v f="$2" '$1==n{print $f; exit}' "$BONDS_CONF"
}

is_bond() { [ -n "$(bond_get "$1" 1)" ]; }

# bond_managed 输出所有「已被 bond 接管」的网口名（bond 本身 + 成员）。
# 这些网口不能再出现在 99-loglens.yaml 的 ethernets 里，否则 netplan 会报重复定义。
bond_managed() {
  [ -f "$BONDS_CONF" ] || return 0
  awk -F'|' 'NF>=3 && $1!="" {print $1; n=split($3,a,","); for(i=1;i<=n;i++) print a[i]}' "$BONDS_CONF"
}

# render_bonds 按注册表重建 98-loglens-bond.yaml
render_bonds() {
  if [ ! -s "$BONDS_CONF" ]; then
    backup "$BOND_FILE"
    rm -f "$BOND_FILE"
    return 0
  fi
  backup "$BOND_FILE"
  {
    echo "network:"
    echo "  version: 2"
    # 成员网口必须在同一份文件里声明为空配置：这个 netplan 版本不跨文件解析
    # bond 的成员定义，只在别的文件里声明会报 "interface 'xxx' is not defined"。
    echo "  ethernets:"
    cat "$BONDS_CONF" | while IFS='|' read -r n mode mems addr gw dns; do
      [ -z "$n" ] && continue
      # 末尾要带换行：read 在 EOF 处没有换行符时返回非零，`while read` 会吞掉最后一项
      printf '%s\n' "$mems" | tr ',' '\n' | while read -r m; do
        [ -n "$m" ] && echo "    $m: {}"
      done
    done | sort -u
    echo "  bonds:"
    # 用管道而不是 redirect 进 while：管道会在子进程里跑循环，
    # 循环内的变量（mode/mems/...）不会把调用方的同名变量冲成空值。
    cat "$BONDS_CONF" | while IFS='|' read -r n mode mems addr gw dns; do
      [ -z "$n" ] && continue
      echo "    $n:"
      echo "      interfaces: [$(printf '%s' "$mems" | sed 's/,/, /g')]"
      echo "      parameters:"
      # mode 用引号包起来：802.3ad 这类以数字开头的模式在部分 YAML 解析器里会被当数值
      echo "        mode: \"$mode\""
      # 链路探测：成员网口拔线后 100ms 内切换，主备模式才有意义。
      # 键名必须是 netplan 的 mii-monitor-interval，写 miimon 会被判非法配置。
      echo "        mii-monitor-interval: 100"
      if [ "$addr" = "dhcp" ] || [ -z "$addr" ]; then
        echo "      dhcp4: true"
      else
        echo "      dhcp4: false"
        echo "      addresses: [$addr]"
        if [ -n "$gw" ]; then
          echo "      routes:"
          echo "        - to: default"
          echo "          via: $gw"
        fi
        if [ -n "$dns" ]; then
          echo "      nameservers:"
          echo "        addresses: [$(printf '%s' "$dns" | sed 's/,/, /g')]"
        fi
      fi
    done
  } > "$BOND_FILE"
  chmod 600 "$BOND_FILE"
}

# neutralize_ethernet_stanza FILE MODE NAME...
#   MODE=drop  → 整块删掉（bond 设备本身不能出现在 ethernets 段里）
#   MODE=empty → 换成 `name: {}` 占位：netplan 要求 bond 的成员网口必须先在
#                ethernets 段声明，否则报 "interface 'xxx' is not defined"
# 被处理的原始块写进 $SNAP_FILE（若设置），删除 bond 时按原样还原，
# 避免管理口原来是静态 IP、被 bond 接管后再删除就退化成 DHCP 丢了地址。
neutralize_ethernet_stanza() {
  local f=$1 mode=$2; shift 2
  [ -f "$f" ] || return 0
  awk -v names="$*" -v snap="${SNAP_FILE:-/dev/null}" -v mode="$mode" '
    BEGIN { n=split(names, a, " "); for (i=1; i<=n; i++) drop[a[i]]=1 }
    {
      if ($0 ~ /^    [A-Za-z0-9_.-]+:[[:space:]]*$/) {
        cur=$1; sub(":$", "", cur); skip=(cur in drop)
        if (skip && mode == "empty") printf "    %s: {}\n", cur
      }
      if (skip) { print >> snap; next }
      print
    }' "$f" > "$f.tmp" && mv "$f.tmp" "$f"
  # mv 出来的新文件按 umask 变成 644，netplan 会警告全局可读的配置文件。
  chmod 600 "$f"
  # ethernets 段整体空掉时写成 `ethernets: {}`，避免 `ethernets:` 后直接结束。
  if ! grep -qE '^    [A-Za-z0-9_.-]+:[[:space:]]*(\{\})?[[:space:]]*$' "$f"; then
    sed -i 's/^  ethernets:[[:space:]]*$/  ethernets: {}/' "$f" 2>/dev/null || true
  fi
}

# open_ethernets_block FILE 把 `ethernets: {}` 还原成 `ethernets:`，便于继续追加网口。
open_ethernets_block() {
  local f=$1
  [ -f "$f" ] || return 0
  sed -i 's/^  ethernets: {}[[:space:]]*$/  ethernets:/' "$f" 2>/dev/null || true
}

# ensure_ethernet_dhcp FILE NAME 把网口作为 DHCP 网口补回 99 文件（仅在缺失时）。
ensure_ethernet_dhcp() {
  local f=$1 n=$2
  [ -f "$f" ] || return 0
  grep -q "^    $n:[[:space:]]*$" "$f" && return 0
  sed -i "/^    $n: {}$/d" "$f" 2>/dev/null || true
  open_ethernets_block "$f"
  printf '    %s:\n      dhcp4: true\n' "$n" >> "$f"
}

# restore_members_from SNAP 把 bond 接管时摘掉的网口定义原样写回 99 文件：
# 先清掉 `name: {}` 占位，再把快照里的原始块追加到 ethernets 段末尾。
restore_members_from() {
  local snap=$1
  [ -s "$snap" ] || return 0
  [ -f "$NETPLAN" ] || return 0
  cp -a "$NETPLAN" "$BACKUP_DIR/99-loglens.yaml.before-restore.$(date +%Y%m%d%H%M%S)" 2>/dev/null || true
  local n
  for n in $(grep -oE '^    [A-Za-z0-9_.-]+:' "$snap" | tr -d ' :'); do
    sed -i "/^    $n: {}$/d" "$NETPLAN" 2>/dev/null || true
  done
  open_ethernets_block "$NETPLAN"
  cat "$snap" >> "$NETPLAN"
  chmod 600 "$NETPLAN"
}

# ---------- 访问与安全（SSH / HTTPS / 证书） ----------

valid_port() {
  in_range "${1:-}" 1 65535
}

# 端口是否已被别的进程占用。调用方负责先排除「就是当前监听端口」的情况。
port_busy() {
  local p=$1
  ss -lntH 2>/dev/null | awk '{print $4}' | grep -qE "[:.]$p\$"
}

https_current_port() {
  local p
  p=$(grep -hoE 'listen[[:space:]]+[0-9]+[[:space:]]+ssl' "$NGINX_AVAIL" 2>/dev/null | head -1 | grep -oE '[0-9]+' || true)
  printf '%s\n' "${p:-$HTTPS_DEFAULT_PORT}"
}

# ensure_self_cert 首次生成自签证书并存档为 self.*：之后即使换成自定义证书，
# 「恢复自签证书」也能一键切回来，不必重新生成（避免 SAN 里记录的主机名/地址丢失）。
ensure_self_cert() {
  mkdir -p "$TLS_DIR"
  chmod 700 "$TLS_DIR"
  if [ -s "$TLS_DIR/self.crt" ] && [ -s "$TLS_DIR/self.key" ]; then
    return 0
  fi
  command -v openssl >/dev/null 2>&1 || die "系统缺少 openssl，无法生成证书"
  local cn san
  cn=$(hostname 2>/dev/null || echo tmlens)
  # SAN 里带上主机名、全部本机地址与回环地址：
  # 本机 Agent 按 127.0.0.1 上报，缺了它即使老版本 Agent（严格校验证书）也连不上。
  san="DNS:$cn,DNS:localhost,IP:127.0.0.1"
  local ip
  for ip in $(hostname -I 2>/dev/null || true); do
    [[ "$ip" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] && san="$san,IP:$ip"
  done
  openssl req -x509 -newkey rsa:2048 -nodes -sha256 -days 3650 \
    -subj "/CN=$cn/O=TmLens" -addext "subjectAltName=$san" \
    -keyout "$TLS_DIR/self.key" -out "$TLS_DIR/self.crt" >/dev/null 2>&1 \
    || die "生成自签证书失败"
  chmod 600 "$TLS_DIR/self.key"
  chmod 644 "$TLS_DIR/self.crt"
}

# cert_meta FILE 输出一行「subject|issuer|not_before|not_after」，给 access-show 用。
cert_meta() {
  local f=$1
  [ -s "$f" ] || { printf '||||\n'; return 0; }
  local sub iss nb na
  sub=$(openssl x509 -in "$f" -noout -subject -nameopt utf8,sep_comma_plus 2>/dev/null | sed 's/^subject=//' || true)
  iss=$(openssl x509 -in "$f" -noout -issuer -nameopt utf8,sep_comma_plus 2>/dev/null | sed 's/^issuer=//' || true)
  nb=$(openssl x509 -in "$f" -noout -startdate 2>/dev/null | sed 's/^notBefore=//' || true)
  na=$(openssl x509 -in "$f" -noout -enddate 2>/dev/null | sed 's/^notAfter=//' || true)
  printf '%s|%s|%s|%s\n' "$sub" "$iss" "$nb" "$na"
}

# cert_key_match CRT KEY 校验证书与私钥是一对（否则 nginx 起来后握手全失败）。
cert_key_match() {
  local crt=$1 key=$2 a b
  a=$(openssl x509 -in "$crt" -noout -pubkey 2>/dev/null | openssl sha256 2>/dev/null || true)
  b=$(openssl pkey -in "$key" -pubout 2>/dev/null | openssl sha256 2>/dev/null || true)
  [ -n "$a" ] && [ "$a" = "$b" ]
}

# render_https_conf PORT 重写站点文件：只有 HTTPS，不再监听 HTTP。
render_https_conf() {
  local port=$1
  mkdir -p "$(dirname "$NGINX_AVAIL")"
  cat > "$NGINX_AVAIL" <<EOF
# TmLens Web 控制台（仅 HTTPS，不提供 HTTP 入口）。
# 本文件由 tmlens-sysops 生成：改端口 / 换证书请在「平台管理 → 系统设置」里操作，
# 直接编辑会在下一次变更时被覆盖。

# 提示页/跳转里要显示访问地址：没有 Host 头时 server_name "_" 会拼出 https://_:端口，
# 这里回落到本机实际监听地址。
map \$host \$tmlens_web_host {
    default  \$host;
    "~^_*\$" \$server_addr;
}

server {
    listen $port ssl;
    listen [::]:$port ssl;
    server_name _;

    ssl_certificate     $TLS_DIR/server.crt;
    ssl_certificate_key $TLS_DIR/server.key;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_ciphers         HIGH:!aNULL:!MD5;
    ssl_session_cache   shared:SSL:10m;
    ssl_session_timeout 1h;
    ssl_prefer_server_ciphers off;

    # 不要在错误页/响应头里暴露 nginx 版本（默认会写 nginx/1.24.0 (Ubuntu)）。
    server_tokens off;

    # 浏览器或脚本误用 http:// 打到 HTTPS 端口时，nginx 内部记为 497。
    # 直接 302 到同端口的 https，用户看不到 "400 Bad Request / plain HTTP request was sent to HTTPS port"。
    # Agent 收到 302 会自己换回 https（client.post 里对 3xx 做协议自愈），不会把页面当 JSON。
    error_page 497 =302 https://\$tmlens_web_host:\$server_port\$request_uri;
    # 兜底：其它无法识别的明文/畸形请求给一页中文提示，不显示 nginx 默认错误页。
    error_page 400 405 408 494 495 496 =200 /__tmlens_https_notice.html;

    location = /__tmlens_https_notice.html {
        internal;
        default_type text/html;
        charset utf-8;
        return 200 '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>请使用 HTTPS 访问</title></head><body style="margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#f6f7f9;color:#1f2937;font-family:-apple-system,BlinkMacSystemFont,Segoe UI,PingFang SC,Microsoft YaHei,sans-serif"><div style="width:100%;max-width:520px;padding:26px 30px;background:#fff;border:1px solid #e5e7eb;border-radius:10px;box-sizing:border-box"><div style="font-size:17px;font-weight:600;margin-bottom:10px">请使用 HTTPS 访问</div><div style="font-size:13px;line-height:1.8;color:#4b5563">该端口只接受加密连接，请把地址开头的 http:// 换成 https:// 后重新打开。</div><div style="margin-top:12px;padding:8px 10px;background:#f3f4f6;border-radius:6px;font-size:12px;color:#374151;word-break:break-all">https://\$tmlens_web_host:\$server_port</div></div></body></html>';
    }

    client_max_body_size 650m;
    access_log /var/log/nginx/loglens.access.log;
    error_log  /var/log/nginx/loglens.error.log;

    # Agent 上报可能一次带上千条日志
    proxy_buffering off;
    proxy_read_timeout 180s;
    proxy_send_timeout 180s;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host              \$http_host;
        proxy_set_header X-Real-IP         \$remote_addr;
        proxy_set_header X-Forwarded-For   \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_set_header X-Forwarded-Host  \$http_host;
        proxy_set_header Connection        "";
    }
}
EOF
  chmod 644 "$NGINX_AVAIL"
  ln -sfn "$NGINX_AVAIL" "$NGINX_SITE"
  # 平台只提供 HTTPS：移除 Ubuntu 装 nginx 时自带的默认站点（sites-enabled/default），
  # 它会监听 80 显示 "Welcome to nginx"。这里只删这个 apt 默认软链，
  # 不动用户自己添加的其它站点；已存在的自定义 80 站点由管理员自行决定。
  if [ -L /etc/nginx/sites-enabled/default ] || [ -f /etc/nginx/sites-enabled/default ]; then
    rm -f /etc/nginx/sites-enabled/default
  fi
}

# install_cert CRT KEY SRC 落盘并生效；CRT/KEY 是已校验过的临时文件路径。
install_cert() {
  local crt=$1 key=$2 src=$3
  mkdir -p "$TLS_DIR"
  chmod 700 "$TLS_DIR"
  install -m 644 "$crt" "$TLS_DIR/server.crt"
  install -m 600 "$key" "$TLS_DIR/server.key"
  printf '%s\n' "$src" > "$TLS_DIR/source"
  chmod 644 "$TLS_DIR/source"
}

reload_nginx_or_rollback() {
  local bak=$1 port=${2:-}
  if ! nginx -t >/tmp/tmlens-nginx-test.log 2>&1; then
    [ -n "$bak" ] && [ -f "$bak" ] && cp -a "$bak" "$NGINX_AVAIL"
    die "nginx 配置校验失败：$(head -2 /tmp/tmlens-nginx-test.log | tr '\n' ' ')"
  fi
  systemctl reload nginx 2>/dev/null || systemctl restart nginx 2>/dev/null || die "nginx 重载失败"
  # reload 只换 worker，listen 端口由 master 持有：改端口常常要重启才能真正生效，
  # 这里确认新端口确实在监听，没起来就重启一次（几秒中断，可接受）。
  [ -z "$port" ] && return 0
  local i
  for i in 1 2 3 4 5 6; do
    if ss -lntH 2>/dev/null | awk '{print $4}' | grep -qE "[:.]$port\$"; then
      return 0
    fi
    sleep 0.5
  done
  systemctl restart nginx 2>/dev/null || die "nginx 重启失败"
  sleep 0.5
  ss -lntH 2>/dev/null | awk '{print $4}' | grep -qE "[:.]$port\$" || die "nginx 未能在 $port 端口监听"
}

# ssh_activation：Ubuntu 22.10+ 用 ssh.socket 激活（改端口要动 socket），
# 老系统 / 部分镜像还是 ssh.service 自带监听（改 sshd_config 的 Port 即可）。
ssh_activation() {
  if systemctl cat ssh.socket >/dev/null 2>&1; then
    printf 'socket\n'
  else
    printf 'service\n'
  fi
}

ssh_current_port() {
  local p=''
  # 平台自己写过 drop-in 时以它为准（关闭状态下也保留这个端口）
  if [ -f "$SSH_SOCKET_DROPIN" ]; then
    p=$(grep -hoE 'ListenStream=[^[:space:]]*:[0-9]+' "$SSH_SOCKET_DROPIN" 2>/dev/null | head -1 | grep -oE '[0-9]+$' || true)
  fi
  if ! valid_port "$p"; then
    # 没写过就看 sshd 实际对外监听的端口；127.0.0.1 上的监听多是转发隧道，不当作管理端口。
    p=$(ss -lntpH 2>/dev/null | awk '$4 !~ /^127\./ && $4 !~ /^\[::1\]/ && $0 ~ /sshd|systemd/ {n=split($4,a,":"); print a[n]; exit}' || true)
  fi
  if ! valid_port "$p"; then
    p=$(sshd -T 2>/dev/null | awk 'tolower($1)=="port"{print $2; exit}' || true)
  fi
  printf '%s\n' "${p:-22}"
}

ssh_is_enabled() {
  if [ "$(ssh_activation)" = socket ]; then
    systemctl is-enabled --quiet ssh.socket 2>/dev/null && printf '1\n' || printf '0\n'
  else
    systemctl is-enabled --quiet ssh 2>/dev/null && printf '1\n' || printf '0\n'
  fi
}

# apply_ssh_port PORT 写 socket drop-in 与 sshd 配置，同一端口换端口时不需要重启服务。
apply_ssh_port() {
  local port=$1 act
  act=$(ssh_activation)
  mkdir -p "$(dirname "$SSH_D")"
  backup "$SSH_D"
  printf '# 由 TmLens 平台管理维护：SSH 监听端口。\nPort %s\n' "$port" > "$SSH_D"
  chmod 644 "$SSH_D"
  if [ "$act" = socket ]; then
    mkdir -p "$(dirname "$SSH_SOCKET_DROPIN")"
    backup "$SSH_SOCKET_DROPIN"
    # 先清空默认 ListenStream=22，再写新端口；两行分别管 IPv4 / IPv6。
    cat > "$SSH_SOCKET_DROPIN" <<EOF
# 由 TmLens 平台管理维护：SSH 监听端口。
[Socket]
ListenStream=
ListenStream=0.0.0.0:$port
ListenStream=[::]:$port
EOF
    chmod 644 "$SSH_SOCKET_DROPIN"
  fi
  sshd -t 2>/tmp/tmlens-sshd-test.log || die "sshd 配置校验失败：$(head -2 /tmp/tmlens-sshd-test.log | tr '\n' ' ')"
  systemctl daemon-reload
  if [ "$act" = socket ]; then
    systemctl restart ssh.socket 2>/dev/null || die "重启 ssh.socket 失败"
  else
    systemctl restart ssh 2>/dev/null || die "重启 ssh 服务失败"
  fi
}

case "${1:-}" in
  net-list)
    # 每行：名称|MAC|状态|速率Mbps|IP/CIDR|双工|端口类型
    # 端口类型由 ethtool 判定：TP=电口、FIBRE=光口、DA=直连线(DAC)、其它按原文；
    # 拔线或虚拟网卡 ethtool 读不到时用 Supported ports 兜底，再读不到写 unknown。
    for d in /sys/class/net/*; do
      n=$(basename "$d")
      [ "$n" = "lo" ] && continue
      mac=$(cat "$d/address" 2>/dev/null || echo '-')
      oper=$(cat "$d/operstate" 2>/dev/null || echo unknown)
      speed=$(cat "$d/speed" 2>/dev/null || echo 0)
      [ -z "$speed" ] && speed=0
      duplex=$(cat "$d/duplex" 2>/dev/null || echo '-')
      [ -z "$duplex" ] && duplex='-'
      # 端口类型：优先 ethtool 的 Port 行（链路建立时可靠），否则看 Supported ports
      port='unknown'
      if command -v ethtool >/dev/null 2>&1; then
        et=$(ethtool "$n" 2>/dev/null || true)
        p=$(printf '%s\n' "$et" | awk -F': *' '/^[[:space:]]*Port:/{gsub(/^[[:space:]]+/,"",$2); print $2; exit}')
        sp=$(printf '%s\n' "$et" | awk -F'[][]' '/Supported ports:/{gsub(/^[[:space:]]+/,"",$2); print $2; exit}')
        case "$p" in
          'Twisted Pair') port='电口 (RJ45)' ;;
          'FIBRE')        port='光口 (SFP)' ;;
          'DA')           port='电口 (DAC)' ;;
          'Backplane')    port='背板' ;;
          *) case "$sp" in
               *TP*)    port='电口 (RJ45)' ;;
               *FIBRE*) port='光口 (SFP)' ;;
               *DA*)    port='电口 (DAC)' ;;
             esac ;;
        esac
      fi
      ipstr=$(ip -4 -o addr show dev "$n" 2>/dev/null | awk '{print $4}' | paste -sd, - || true)
      [ -z "$ipstr" ] && ipstr='-'
      out "$n|$mac|$oper|$speed|$ipstr|$duplex|$port"
    done
    ;;

  net-plan)
    cat /etc/netplan/*.yaml 2>/dev/null || true
    ;;

  net-ip)
    # 用法：net-ip IFACE CIDR [GW] [DNS...]
    iface=${2:-}; cidr=${3:-}; gw=${4:-}
    valid_iface "$iface" || die "网卡名不合法: $iface"
    [[ "$cidr" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$ ]] || die "IP 格式不正确（需 CIDR，如 10.0.0.28/24）"
    ip=${cidr%/*}; prefix=${cidr#*/}
    # 先把系统原生的网口定义接管到 99，否则会出现同一网口被两份 netplan 定义。
    ensure_base_netplan
    IFS=. read -r a b c d <<<"$ip"
    for o in "$a" "$b" "$c" "$d"; do
      [[ "$o" =~ ^[0-9]+$ ]] && [ "$o" -le 255 ] || die "IP 段不合法: $ip"
    done
    [ "$prefix" -le 32 ] || die "子网前缀不合法: $prefix"
    if [ -n "$gw" ]; then
      [[ "$gw" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || die "网关格式不正确: $gw"
    fi
    dns_list="${*:5}"
    # bond 的地址不写在 99-loglens.yaml 里（bonds 是独立段），改地址只更新注册表。
    if is_bond "$iface"; then
      dns_csv=$(printf '%s' "$dns_list" | tr ' ' ',')
      backup "$BONDS_CONF"
      awk -F'|' -v n="$iface" -v m="$(bond_get "$iface" 2)" -v mems="$(bond_get "$iface" 3)" \
          -v a="$cidr" -v g="$gw" -v d="$dns_csv" 'BEGIN{OFS="|"}
          $1==n {print n, m, mems, a, g, d; next} {print}' "$BONDS_CONF" > "$BONDS_CONF.tmp"
      mv "$BONDS_CONF.tmp" "$BONDS_CONF"
      chmod 600 "$BONDS_CONF"
      render_bonds
      out "已写入 bond $iface 的地址（$cidr），请执行 net-apply 生效"
      exit 0
    fi
    # 整份重写：保留其它网卡现状（从运行态反推），只让指定网卡静态化。
    # 运行态其他网卡多为 DHCP；若发现已有 99-loglens.yaml 则以其为基线合并。
    # 被 bond 接管的网口（bond 本身与成员）必须跳过，否则 netplan 报重复定义。
    managed=" $(bond_managed | tr '\n' ' ') "
    backup "$NETPLAN"
    {
      echo "network:"
      echo "  version: 2"
      echo "  ethernets:"
      # 先写其它网卡（除 lo 与目标），沿用 DHCP
      for dd in /sys/class/net/*; do
        x=$(basename "$dd")
        [ "$x" = "lo" ] && continue
        [ "$x" = "$iface" ] && continue
        case "$managed" in *" $x "*) continue ;; esac
        echo "    $x:"
        echo "      dhcp4: true"
      done
      echo "    $iface:"
      echo "      dhcp4: false"
      echo "      addresses: [$cidr]"
      if [ -n "$gw" ]; then
        echo "      routes:"
        echo "        - to: default"
        echo "          via: $gw"
        echo "      nameservers:"
        echo "        addresses: [$(printf '%s' "${dns_list:-114.114.114.114}" | tr ' ' ',' | sed 's/,/, /g')]"
      elif [ -n "$dns_list" ]; then
        echo "      nameservers:"
        echo "        addresses: [$(printf '%s' "$dns_list" | tr ' ' ',' | sed 's/,/, /g')]"
      fi
    } > "$NETPLAN"
    chmod 600 "$NETPLAN"
    out "已写入 $NETPLAN，请执行 net-apply 生效"
    ;;

  net-dhcp)
    iface=${2:-}
    valid_iface "$iface" || die "网卡名不合法: $iface"
    ensure_base_netplan
    if is_bond "$iface"; then
      backup "$BONDS_CONF"
      awk -F'|' -v n="$iface" -v m="$(bond_get "$iface" 2)" -v mems="$(bond_get "$iface" 3)" \
          'BEGIN{OFS="|"} $1==n {print n, m, mems, "dhcp", "", ""; next} {print}' \
          "$BONDS_CONF" > "$BONDS_CONF.tmp"
      mv "$BONDS_CONF.tmp" "$BONDS_CONF"
      chmod 600 "$BONDS_CONF"
      render_bonds
      out "bond $iface 已改回 DHCP，请执行 net-apply 生效"
      exit 0
    fi
    managed=" $(bond_managed | tr '\n' ' ') "
    backup "$NETPLAN"
    {
      echo "network:"
      echo "  version: 2"
      echo "  ethernets:"
      for dd in /sys/class/net/*; do
        x=$(basename "$dd")
        [ "$x" = "lo" ] && continue
        case "$managed" in *" $x "*) continue ;; esac
        echo "    $x:"
        echo "      dhcp4: true"
      done
    } > "$NETPLAN"
    chmod 600 "$NETPLAN"
    out "已写入 $NETPLAN（全部 DHCP），请执行 net-apply 生效"
    ;;

  net-bond-list)
    # 每行：名称|模式|成员|地址(dhcp 或 CIDR)|运行状态|当前 IP
    [ -f "$BONDS_CONF" ] || exit 0
    while IFS='|' read -r n mode mems addr gw dns; do
      [ -z "$n" ] && continue
      st=$(cat "/sys/class/net/$n/operstate" 2>/dev/null || echo unknown)
      # 注意结尾的 || true：bond 还没 apply 时设备不存在，ip 命令会失败，
      # 配上 set -e 会让整个脚本提前退出，列表直接变成空的。
      ips=$(ip -4 -o addr show dev "$n" 2>/dev/null | awk '{print $4}' | paste -sd, - || true)
      [ -z "$ips" ] && ips='-'
      out "$n|$mode|$mems|${addr:-dhcp}|$st|$ips"
    done < "$BONDS_CONF"
    ;;

  net-bond-save)
    # 用法：net-bond-save NAME MODE MEMBERS [CIDR|dhcp] [GW] [DNS...]
    name=${2:-}; mode=${3:-}; mems=${4:-}; addr=${5:-dhcp}; gw=${6:-}; dns_list="${*:7}"
    [[ "$name" =~ ^bond[0-9]{1,3}$ ]] || die "bond 名称必须是 bond0~bond999: $name"
    case "$mode" in
      active-backup|802.3ad|balance-rr|balance-xor|balance-tlb|balance-alb|broadcast) ;;
      *) die "不支持的 bond 模式: $mode" ;;
    esac
    [ -n "$mems" ] || die "请至少选择两个成员网口"
    IFS=',' read -r -a arr <<< "$mems"
    [ "${#arr[@]}" -ge 2 ] || die "bond 至少需要两个成员网口"
    clean=''
    for m in "${arr[@]}"; do
      m=$(printf '%s' "$m" | tr -d ' ')
      valid_iface "$m" || die "成员网口不合法或不存在: $m"
      [[ "$m" == bond* ]] && die "成员不能是 bond 设备: $m"
      case ",$clean," in *",$m,"*) die "成员网口重复: $m" ;; esac
      clean="${clean:+$clean,}$m"
    done
    # 一个成员网口只能属于一个 bond
    if [ -f "$BONDS_CONF" ]; then
      while IFS='|' read -r n _ mm _rest; do
        [ -z "$n" ] && continue
        [ "$n" = "$name" ] && continue
        for m in "${arr[@]}"; do
          m=$(printf '%s' "$m" | tr -d ' ')
          case ",$mm," in *",$m,"*) die "网口 $m 已被 $n 占用" ;; esac
        done
      done < "$BONDS_CONF"
    fi
    if [ "$addr" != "dhcp" ]; then
      [[ "$addr" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$ ]] || die "bond 地址格式不正确（dhcp 或 CIDR）: $addr"
    fi
    [ -n "$gw" ] && { [[ "$gw" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || die "网关格式不正确: $gw"; }
    dns_csv=$(printf '%s' "$dns_list" | tr ' ' ',')
    mkdir -p "$(dirname "$BONDS_CONF")"
    backup "$BONDS_CONF"
    if [ -f "$BONDS_CONF" ]; then
      awk -F'|' -v n="$name" '$1!=n' "$BONDS_CONF" > "$BONDS_CONF.tmp"
    else
      : > "$BONDS_CONF.tmp"
    fi
    printf '%s|%s|%s|%s|%s|%s\n' "$name" "$mode" "$clean" "$addr" "$gw" "$dns_csv" >> "$BONDS_CONF.tmp"
    sort -t'|' -k1,1 "$BONDS_CONF.tmp" > "$BONDS_CONF"
    rm -f "$BONDS_CONF.tmp"
    chmod 600 "$BONDS_CONF"
    ensure_base_netplan
    render_bonds
    # 成员网口从 ethernets 里摘掉，避免「同一网口既作 bond 成员又单独配 IP」；
    # 摘下来的原配置留一份快照，删除 bond 时原样还原。
    snap="/etc/loglens/bond-$name-members.yaml"
    mkdir -p /etc/loglens
    # 更新成员前先还原本 bond 的旧快照，再按新成员重新记录
    [ -s "$snap" ] && restore_members_from "$snap"
    : > "$snap"
    # bond 设备本身从 ethernets 段删掉；成员网口留 `name: {}` 占位（netplan 要求）
    # 成员网口整块从 99 里摘掉：它们的空声明由 render_bonds 写进 bond 自己的文件，
    # 否则两份 netplan 都会定义同一网口。摘下来的原始块留在快照里，删除 bond 时还原。
    SNAP_FILE="$snap" neutralize_ethernet_stanza "$NETPLAN" drop "$name"
    SNAP_FILE="$snap" neutralize_ethernet_stanza "$NETPLAN" drop "${arr[@]}"
    chmod 600 "$NETPLAN" "$snap" 2>/dev/null || true
    out "bond $name 已写入（$mode，成员 $clean），请执行 net-apply 生效"
    ;;

  net-bond-delete)
    name=${2:-}
    [ -n "$name" ] || die "请指定要删除的 bond 名称"
    [ -f "$BONDS_CONF" ] || die "当前没有 bond 配置"
    grep -q "^$name|" "$BONDS_CONF" || die "bond 不存在: $name"
    mems=$(bond_get "$name" 3)
    backup "$BONDS_CONF"
    grep -v "^$name|" "$BONDS_CONF" > "$BONDS_CONF.tmp" || true
    mv "$BONDS_CONF.tmp" "$BONDS_CONF"
    chmod 600 "$BONDS_CONF"
    ensure_base_netplan
    render_bonds
    # 成员网口恢复：优先用接管时留下的原配置快照（保留原来的静态 IP），
    # 没有快照（例如旧版本建的 bond）才退回 DHCP。
    snap="/etc/loglens/bond-$name-members.yaml"
    if [ -s "$snap" ]; then
      restore_members_from "$snap"
      rm -f "$snap"
    else
      IFS=',' read -r -a arr <<< "$mems"
      for m in "${arr[@]}"; do
        [ -n "$m" ] && ensure_ethernet_dhcp "$NETPLAN" "$m"
      done
    fi
    # 原来就没有网口定义的成员只剩 `name: {}` 占位，清掉让配置回到接管前的样子
    IFS=',' read -r -a arr <<< "$mems"
    for m in "${arr[@]}"; do
      [ -n "$m" ] || continue
      sed -i "/^    $m: {}$/d" "$NETPLAN" 2>/dev/null || true
    done
    if ! grep -qE '^    [A-Za-z0-9_.-]+:' "$NETPLAN" 2>/dev/null; then
      sed -i 's/^  ethernets:[[:space:]]*$/  ethernets: {}/' "$NETPLAN" 2>/dev/null || true
    fi
    out "bond $name 已删除（成员网口恢复原配置），请执行 net-apply 生效"
    ;;

  net-routes)
    # 用法：net-routes EMPTY | net-routes 'from|to|via|iface|table' [...]
    # 每条路由一个参数，逐条校验后写独立 netplan 文件，不覆盖 99-loglens.yaml 的 IP 配置。
    shift
    backup "$POLICY_ROUTES"
    if [ "${1:-}" = "EMPTY" ] || [ "$#" -eq 0 ]; then
      : > "$POLICY_ROUTES"
      out "策略路由已清空，请执行 net-apply 生效"
      exit 0
    fi
    # 先全部校验，任何一条不合法就整体失败，不写出半成品。
    # 服务器上的 netplan 版本较老，不支持 routing-policy 多路由表；按网卡写普通静态路由，
    # 与 99-loglens.yaml 的同名网卡定义合并，netplan generate 可识别。
    for r in "$@"; do
      IFS='|' read -r from to via iface table <<<"$r"
      [ -n "$from" ] && { [[ "$from" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$ ]] || die "源网段不合法: $from"; }
      [ -n "$to" ] && { [[ "$to" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$ ]] || die "目的网段不合法: $to"; }
      [ -n "$via" ] && { [[ "$via" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || die "下一跳不合法: $via"; }
      valid_iface "$iface" || die "出接口不合法（策略路由必须指定出接口）: $iface"
      [ -z "$via" ] && die "下一跳不能为空"
    done
    {
      echo "network:"
      echo "  version: 2"
      echo "  ethernets:"
      # 按出接口分组：每个接口一节 routes
      current=''
      for r in "$@"; do
        IFS='|' read -r from to via iface table <<<"$r"
        if [ "$iface" != "$current" ]; then
          echo "    $iface:"
          echo "      routes:"
          current="$iface"
        fi
        echo "        - to: ${to:-default}"
        echo "          via: $via"
      done
    } > "$POLICY_ROUTES"
    chmod 600 "$POLICY_ROUTES"
    out "策略路由已写入 $POLICY_ROUTES（$# 条），请执行 net-apply 生效"
    ;;

  net-toggle)
    # 用法：net-toggle IFACE on|off —— 立即启用/停用网口（不写 netplan，重启后按 netplan 恢复）
    iface=${2:-}; mode=${3:-}
    valid_iface "$iface" || die "网卡名不合法: $iface"
    case "$mode" in
      on)  ip link set dev "$iface" up   >/dev/null 2>&1 || die "启用网卡失败: $iface" ;;
      off) ip link set dev "$iface" down >/dev/null 2>&1 || die "停用网卡失败: $iface" ;;
      *) die "参数只能是 on 或 off" ;;
    esac
    out "网卡 $iface 已${mode/#on/启用}${mode/#off/停用}"
    ;;

  net-probe-ping)
    # 用法：net-probe-ping HOST [COUNT] [TIMEOUT]
    # result=ok 表示收到应答；raw 为 ping 原文由后端解析丢包率与平均时延。
    host=${2:-}; count=${3:-4}; sec=${4:-2}
    valid_host "$host" || die "目标地址不合法: $host"
    in_range "$count" 1 10 || die "次数必须在 1-10 之间"
    in_range "$sec" 1 10 || die "超时必须在 1-10 秒之间"
    if raw=$(timeout "$((sec + 3))" ping -4 -n -c "$count" -W "$sec" "$host" 2>&1); then st=ok; else st=fail; fi
    out "result=$st"
    out "$raw"
    ;;

  net-probe-telnet)
    # 用法：net-probe-telnet HOST PORT [TIMEOUT] —— 只做 TCP 连通性探测，不登录。
    host=${2:-}; port=${3:-}; sec=${4:-3}
    valid_host "$host" || die "目标地址不合法: $host"
    in_range "$port" 1 65535 || die "端口必须在 1-65535 之间"
    in_range "$sec" 1 15 || die "超时必须在 1-15 秒之间"
    if nc -z -w "$sec" "$host" "$port" >/dev/null 2>&1; then st=ok; else st=fail; fi
    out "result=$st"
    # 有些服务连上会先吐 banner（SSH / SMTP / FTP），取前 512 字节，换行压成空格。
    banner=''
    if [ "$st" = ok ]; then
      banner=$(timeout 2 nc -w "$sec" "$host" "$port" </dev/null 2>/dev/null | head -c 512 | tr '\n' ' ' || true)
    fi
    out "banner=$banner"
    ;;

  net-probe-capture)
    # 用法：net-probe-capture IFACE [COUNT] [SECONDS] [FILTER]
    # 过滤表达式只允许 tcpdump 常用字符，杜绝 Shell 注入；最多 200 行回传。
    iface=${2:-}; count=${3:-50}; sec=${4:-10}; filter=${5:-}
    valid_iface "$iface" || die "网卡名不合法: $iface"
    in_range "$count" 1 500 || die "抓包数量必须在 1-500 之间"
    in_range "$sec" 1 60 || die "抓包时长必须在 1-60 秒之间"
    # 只放行 tcpdump 常用字符（字母数字、点、下划线、等号、冒号、斜杠、括号、空格、连字符）
    probe_filter_re='^[A-Za-z0-9_.=:/() -]{0,200}$'
    [[ "$filter" =~ $probe_filter_re ]] || die "过滤表达式含有不支持的字符"
    if [ -n "$filter" ]; then
      raw=$(timeout "$sec" tcpdump -nn -tttt -l -i "$iface" -c "$count" "$filter" 2>&1 || true)
    else
      raw=$(timeout "$sec" tcpdump -nn -tttt -l -i "$iface" -c "$count" 2>&1 || true)
    fi
    out "result=ok"
    printf '%s\n' "$raw" | tail -n 200
    ;;

  net-apply)
    # netplan try 会在 120 秒内没确认时自动回滚，避免改 IP 把自己锁在外面
    timeout 15 netplan apply 2>&1 || die "netplan apply 失败，配置可能在 /var/backups/tmlens-sysops 回滚"
    out "网络配置已应用"
    ;;

  time-show)
    # 界面只显示本地时间和时区，不带 +0000 这类偏移
    localtime=$(date '+%Y-%m-%d %H:%M:%S')
    utc=$(date -u '+%Y-%m-%d %H:%M:%S')
    tz=$(timedatectl show -p Timezone --value 2>/dev/null || echo '-')
    ntp=$(timedatectl show -p NTP --value 2>/dev/null || echo 'no')
    sync=$(timedatectl show -p NTPSynchronized --value 2>/dev/null || echo 'no')
    server=$(grep -E '^NTP=' /etc/systemd/timesyncd.conf 2>/dev/null | head -1 | cut -d= -f2- || true)
    rtc=$(/usr/sbin/hwclock --show 2>/dev/null || echo 'unavailable')
    out "local=$localtime"
    out "utc=$utc"
    out "timezone=$tz"
    out "ntp=$ntp"
    out "synchronized=$sync"
    out "server=${server:-system default}"
    out "rtc=$rtc"
    ;;

  time-set)
    ts=${2:-}
    [[ "$ts" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}[[:space:]][0-9]{2}:[0-9]{2}:[0-9]{2}$ ]] || die "时间格式不正确（需 YYYY-MM-DD HH:MM:SS）"
    timedatectl set-ntp false 2>/dev/null || true
    date -s "$ts" >/dev/null 2>&1 || die "设置系统时间失败"
    # 改时间默认同步写硬件时钟，失败只提示不阻断（虚拟机可能无 RTC）
    hwmsg=''
    if /usr/sbin/hwclock --systohc 2>/dev/null; then hwmsg='，已写入硬件时钟'; else hwmsg='，硬件时钟写入跳过'; fi
    out "系统时间已设为 $ts（NTP 已临时关闭${hwmsg}）"
    ;;

  time-tz)
    tz=${2:-}
    [ -n "$tz" ] || die "请填写时区"
    [[ "$tz" =~ ^[A-Za-z0-9_./+-]{1,80}$ ]] || die "时区格式不合法"
    [ -f "/usr/share/zoneinfo/$tz" ] || die "未知时区：$tz"
    backup /etc/localtime
    timedatectl set-timezone "$tz" 2>/dev/null || die "设置时区失败"
    out "时区已设为 $tz"
    ;;

  time-ntp)
    mode=${2:-}
    case "$mode" in
      on|off) timedatectl set-ntp "$mode" 2>/dev/null || die "切换 NTP 失败" ;;
      *) die "参数只能是 on 或 off" ;;
    esac
    out "NTP 已${mode/#on/开启}${mode/#off/关闭}"
    ;;

  time-server)
    host=${2:-}
    [[ "$host" =~ ^[A-Za-z0-9._-]{1,120}$ ]] || die "NTP 服务器地址不合法"
    backup /etc/systemd/timesyncd.conf
    if grep -q '^NTP=' /etc/systemd/timesyncd.conf 2>/dev/null; then
      sed -i "s|^NTP=.*|NTP=$host|" /etc/systemd/timesyncd.conf
    else
      # [Time] 段后插入；没有就追加
      if grep -q '^\[Time\]' /etc/systemd/timesyncd.conf 2>/dev/null; then
        sed -i "/^\[Time\]/a NTP=$host" /etc/systemd/timesyncd.conf
      else
        printf '\n[Time]\nNTP=%s\n' "$host" >> /etc/systemd/timesyncd.conf
      fi
    fi
    systemctl restart systemd-timesyncd 2>/dev/null || true
    out "NTP 服务器已设为 $host"
    ;;

  hwclock-save)
    if /usr/sbin/hwclock --systohc 2>/tmp/tmlens-hwclock.err; then
      out "系统时间已写入硬件时钟（RTC）"
    else
      die "硬件时钟写入失败（虚拟机可能无可用 RTC）：$(cat /tmp/tmlens-hwclock.err | head -1)"
    fi
    ;;

  access-show)
    # 供「平台管理 → 系统设置 → 访问与安全」读取当前状态。输出 key=value，一行一项。
    ensure_self_cert
    port=$(https_current_port)
    [ -s "$TLS_DIR/server.crt" ] || install_cert "$TLS_DIR/self.crt" "$TLS_DIR/self.key" self
    src=$(cat "$TLS_DIR/source" 2>/dev/null || echo self)
    meta=$(cert_meta "$TLS_DIR/server.crt")
    IFS='|' read -r sub iss nb na <<< "$meta" || true
    selfsig=1
    [ "$sub" = "$iss" ] && selfsig=1 || selfsig=0
    out "https_port=$port"
    out "cert_source=$src"
    out "cert_subject=$sub"
    out "cert_issuer=$iss"
    out "cert_not_before=$nb"
    out "cert_not_after=$na"
    out "cert_self_signed=$selfsig"
    out "ssh_enabled=$(ssh_is_enabled)"
    out "ssh_port=$(ssh_current_port)"
    out "ssh_activation=$(ssh_activation)"
    ;;

  access-https-port)
    port=${2:-}
    valid_port "$port" || die "端口需为 1-65535 之间的数字"
    cur=$(https_current_port)
    if [ "$port" != "$cur" ] && port_busy "$port"; then
      die "端口 $port 已被其它服务占用，请换一个端口"
    fi
    ensure_self_cert
    [ -s "$TLS_DIR/server.crt" ] || install_cert "$TLS_DIR/self.crt" "$TLS_DIR/self.key" self
    snap=/tmp/tmlens-nginx-prev.conf
    cp -a "$NGINX_AVAIL" "$snap" 2>/dev/null || true
    render_https_conf "$port"
    reload_nginx_or_rollback "$snap" "$port"
    rm -f "$snap"
    out "HTTPS 端口已改为 $port"
    ;;

  access-https-cert)
    crt=${2:-}
    key=${3:-}
    [ -f "$crt" ] || die "证书文件不存在"
    [ -f "$key" ] || die "私钥文件不存在"
    openssl x509 -in "$crt" -noout >/dev/null 2>&1 || die "证书不是合法的 PEM/X.509 文件（请上传证书或全链证书）"
    openssl pkey -in "$key" -noout >/dev/null 2>&1 || die "私钥不是合法的 PEM 文件"
    cert_key_match "$crt" "$key" || die "证书与私钥不匹配，请确认两者是同一对"
    install_cert "$crt" "$key" custom
    snap=/tmp/tmlens-nginx-prev.conf
    cp -a "$NGINX_AVAIL" "$snap" 2>/dev/null || true
    render_https_conf "$(https_current_port)"
    reload_nginx_or_rollback "$snap"
    rm -f "$snap"
    out "证书已更新：$(cert_meta "$TLS_DIR/server.crt" | cut -d'|' -f1)"
    ;;

  access-https-reset)
    ensure_self_cert
    install_cert "$TLS_DIR/self.crt" "$TLS_DIR/self.key" self
    snap=/tmp/tmlens-nginx-prev.conf
    cp -a "$NGINX_AVAIL" "$snap" 2>/dev/null || true
    render_https_conf "$(https_current_port)"
    reload_nginx_or_rollback "$snap"
    rm -f "$snap"
    out "已恢复为系统自签证书"
    ;;

  access-ssh)
    mode=${2:-}
    case "$mode" in
      on|off) ;;
      *) die "参数只能是 on 或 off" ;;
    esac
    cur=$(ssh_current_port)
    port=${3:-$cur}
    valid_port "$port" || die "SSH 端口需为 1-65535 之间的数字"
    if [ "$port" != "$cur" ] && port_busy "$port"; then
      die "端口 $port 已被其它服务占用，请换一个端口"
    fi
    # 端口配置先落盘：即使当前是关闭状态，之后重新开启也会用新端口。
    if [ "$port" != "$cur" ]; then
      apply_ssh_port "$port"
    fi
    act=$(ssh_activation)
    if [ "$mode" = on ]; then
      if [ "$act" = socket ]; then
        systemctl enable --now ssh.socket 2>/dev/null || systemctl enable --now ssh 2>/dev/null || die "启动 SSH 失败"
      else
        systemctl enable --now ssh 2>/dev/null || die "启动 SSH 失败"
      fi
      out "SSH 已开启（端口 $port）"
    else
      if [ "$act" = socket ]; then
        systemctl disable --now ssh.socket 2>/dev/null || true
        systemctl disable --now ssh.service 2>/dev/null || true
      else
        systemctl disable --now ssh 2>/dev/null || true
      fi
      out "SSH 已关闭（端口 $port 已保留，重新开启时生效）"
    fi
    ;;

  *)
    die "未知子命令: ${1:-<empty>}"
    ;;
esac

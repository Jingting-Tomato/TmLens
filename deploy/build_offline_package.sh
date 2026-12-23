#!/usr/bin/env bash
# 构建 TmLens 离线安装包：程序、前端、Agent 六平台包、系统依赖 deb 全部打进一个 tar.gz。
# 需在 Ubuntu 24.04 x86_64 构建机上执行（有 Go / node / 联网），目标机不需要联网。
set -euo pipefail

SRC_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
VERSION=${VERSION:-"1.0.0-$(date +%Y%m%d)"}
OUT_DIR=${OUT_DIR:-/data/tmlens-packages}
PKG_DIR=tmlens_install_x86_v${VERSION}
STAGE=$OUT_DIR/build/$PKG_DIR
DEB_CACHE=$OUT_DIR/.deb-cache
TARBALL=$OUT_DIR/tmlens_install_x86_v${VERSION}.tar.gz
CH_VER=24.8.14.39

export GOFLAGS=-mod=mod
export GOPROXY=${GOPROXY:-https://goproxy.cn,direct}
export GOTOOLCHAIN=local
export DEBIAN_FRONTEND=noninteractive

# shellcheck source=offline/scripts/common.sh
source "$SRC_DIR/deploy/offline/scripts/common.sh"

step "准备目录"
mkdir -p "$OUT_DIR/build" "$DEB_CACHE/partial"
rm -rf -- "$STAGE"
mkdir -p "$STAGE"/{bin,release,deploy,templates,scripts,deps}

step "构建前端（产物会内嵌进服务端二进制）"
cd "$SRC_DIR/web"
[ -d node_modules ] || npm install --no-audit --no-fund
npm run build

step "构建服务端 / Agent / 授权工具"
cd "$SRC_DIR"
go build -trimpath -ldflags "-s -w" -o "$STAGE/bin/loglens-server" ./cmd/loglens-server
go build -trimpath -ldflags "-s -w" -o "$STAGE/bin/loglens-agent"  ./cmd/loglens-agent
go build -trimpath -ldflags "-s -w" -o "$STAGE/bin/loglens-licensegen" ./cmd/licensegen

step "交叉编译 Agent 六平台包"
build_agent() {
  local goos=$1 goarch=$2 out=$3
  log "  - $goos/$goarch"
  GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 \
    go build -trimpath -o "$STAGE/release/$out" ./cmd/loglens-agent
}
build_agent linux   amd64 loglens-agent-linux-amd64
build_agent linux   arm64 loglens-agent-linux-arm64
build_agent windows amd64 loglens-agent-windows-amd64.exe
build_agent windows arm64 loglens-agent-windows-arm64.exe
build_agent darwin  amd64 loglens-agent-darwin-amd64
build_agent darwin  arm64 loglens-agent-darwin-arm64
for a in amd64 arm64; do
  python3 - "$STAGE/release/loglens-agent-windows-$a.zip" "$STAGE/release/loglens-agent-windows-$a.exe" <<'PYEOF'
import sys, zipfile, os
zip_path, exe_path = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(zip_path, 'w', zipfile.ZIP_DEFLATED) as z:
    z.write(exe_path, arcname=os.path.basename(exe_path))
PYEOF
done
(cd "$STAGE/release" && sha256sum loglens-agent-* > SHA256SUMS)

step "收集系统依赖（离线 deb）"
# apt-get download 只取包不安装，也不会因为构建机上已装而漏掉 postgresql-16 / nginx-common。
TOP_PKGS="nginx postgresql postgresql-client ethtool netplan.io sudo curl ca-certificates libcap2-bin iputils-ping netcat-openbsd tcpdump nmap"
BASE_PKGS="ubuntu-minimal ubuntu-standard"
DEP_OPTS="--recurse --no-recommends --no-suggests --no-conflicts --no-breaks --no-replaces --no-enhances"
apt-cache depends $DEP_OPTS $TOP_PKGS 2>/dev/null \
  | grep -E '^[a-zA-Z0-9][a-zA-Z0-9.+-]*$' | sort -u > "$DEB_CACHE/all.txt"
apt-cache depends $DEP_OPTS $BASE_PKGS 2>/dev/null \
  | grep -E '^[a-zA-Z0-9][a-zA-Z0-9.+-]*$' | sort -u > "$DEB_CACHE/base.txt"
# 排除最小化 Ubuntu 已有的基础包，但顶层包与 netplan/postgres/nginx 的关键依赖始终带上。
PKGS=$( { comm -23 "$DEB_CACHE/all.txt" "$DEB_CACHE/base.txt";
          printf '%s\n' $TOP_PKGS libnetplan1 netplan-generator python3-netplan \
            libpq5 ssl-cert nginx-common postgresql-16 postgresql-client-16 \
            postgresql-common postgresql-client-common ucf openssl perl \
            nmap nmap-common liblinear4 liblua5.4-0 libssh2-1t64 libpcap0.8t64; } | sort -u)
cd "$DEB_CACHE"
for p in $PKGS; do
  if ! compgen -G "${p}_*.deb" >/dev/null; then
    log "下载 $p"
    apt-get download "$p" >/dev/null || die "依赖包 $p 下载失败"
  fi
done
cd "$SRC_DIR"
CH_BASE=https://packages.clickhouse.com/deb/pool/main/c/clickhouse
for p in clickhouse-common-static clickhouse-server clickhouse-client; do
  f="$DEB_CACHE/${p}_${CH_VER}_amd64.deb"
  if [ ! -s "$f" ]; then
    log "下载 $p $CH_VER"
    curl -fsSL --retry 3 -o "$f" "$CH_BASE/${p}_${CH_VER}_amd64.deb"
  fi
done
cp "$DEB_CACHE"/*.deb "$STAGE/deps/"
log "deb 包数量：$(find "$STAGE/deps" -name '*.deb' | wc -l)"

step "组装安装包"
cp "$SRC_DIR/deploy/tmlens-sysops.sh"   "$STAGE/deploy/tmlens-sysops.sh"
cp "$SRC_DIR/deploy/tmlens-netnames.sh" "$STAGE/deploy/tmlens-netnames.sh"
cp -a "$SRC_DIR/deploy/offline/templates/." "$STAGE/templates/"
cp -a "$SRC_DIR/deploy/offline/scripts/."   "$STAGE/scripts/"
chmod 0755 "$STAGE/scripts/"*.sh "$STAGE/deploy/"*.sh
echo "$VERSION" > "$STAGE/version"
for name in install uninstall update; do
  cat > "$STAGE/$name.sh" <<EOF
#!/usr/bin/env bash
exec bash "\$(cd "\$(dirname "\${BASH_SOURCE[0]}")" && pwd)/scripts/$name.sh" "\$@"
EOF
  chmod 0755 "$STAGE/$name.sh"
done
cat > "$STAGE/README.txt" <<EOF
TmLens 安装包 $VERSION（Ubuntu 24.04 x86_64）

1. 拷贝到目标服务器并解压：
   tar -xzf tmlens_install_x86_v${VERSION}.tar.gz
   cd tmlens_install_x86_v${VERSION}

2. 安装（全过程不联网）：
   sudo bash install.sh
   - 自动按可用空间推荐程序目录，回车继续或手动指定
   - 再单独推荐数据目录，回车继续或手动指定
   - 展示识别到的网口与默认网络参数，回车采用默认，输入 n 手动指定
   - 非交互示例：sudo bash install.sh -y --iface eth0 --ip 10.0.0.28/24

3. 原地更新（保留已有数据）：
   sudo bash update.sh /path/to/tmlens_install_x86_v<新版本>.tar.gz
   平台「版本更新」上传的升级包命名为 tmlens_upgrade_x86_v<版本号>.tar.gz

4. 卸载（先输入大写 Y 确认，再确认数据；回车保留，输入 dataclear 清理全部数据）：
   sudo bash uninstall.sh

安装后：
  Web 地址  https://<管理网口IP>（默认 443；443 被占用时安装加 --https-port 20443）
  管理员    admin / Admin@123.（首次登录强制改密）
EOF

cd "$OUT_DIR/build"
rm -f "$TARBALL"
tar -czf "$TARBALL" "$PKG_DIR"
sha256sum "$TARBALL" > "$TARBALL.sha256"
banner "安装包构建完成"
ok "解压目录：$PKG_DIR"
ok "安装包：$TARBALL"
log "校验文件：$TARBALL.sha256"
ls -lh "$TARBALL"

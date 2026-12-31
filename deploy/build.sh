#!/usr/bin/env bash
# 构建 TmLens：前端产物 + 服务端 + 各平台 Agent，并放入 release 目录供下载
set -euo pipefail
cd /opt/loglens/src
export GOPROXY=https://goproxy.cn,direct
export GOTOOLCHAIN=local
export GOFLAGS=-mod=mod
# 服务端要跑在 alpine（musl）镜像里，必须静态编译，不能动态链接 glibc。
export CGO_ENABLED=0

echo "==> 1/3 构建前端"
cd web
if [ ! -d node_modules ]; then npm install --no-audit --no-fund; fi
npm run build
cd ..

echo "==> 2/3 构建服务端"
go build -trimpath -ldflags "-s -w" -o /opt/loglens/bin/loglens-server.new ./cmd/loglens-server
mv -f /opt/loglens/bin/loglens-server.new /opt/loglens/bin/loglens-server
go build -trimpath -ldflags "-s -w" -o /opt/loglens/bin/loglens-licensegen ./cmd/licensegen

echo "==> 3/3 交叉编译 Agent（仅 Linux）"
RELEASE=/opt/loglens/release
mkdir -p "$RELEASE"
# 产品只提供 Linux 客户端（x86_64 / ARM64）；清理历史多平台包避免继续分发。
find "$RELEASE" -maxdepth 1 -name 'loglens-agent-*' -delete
build_agent() {
  local goos=$1 goarch=$2 out=$3
  echo "   - $goos/$goarch"
  GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 \
    go build -trimpath -o "$RELEASE/$out" ./cmd/loglens-agent
}
build_agent linux amd64 loglens-agent-linux-amd64
build_agent linux arm64 loglens-agent-linux-arm64
cp "$RELEASE/loglens-agent-linux-amd64" /opt/loglens/bin/loglens-agent.new
mv -f /opt/loglens/bin/loglens-agent.new /opt/loglens/bin/loglens-agent

cd "$RELEASE" && sha256sum loglens-agent-* > SHA256SUMS
ls -lh "$RELEASE"

# 命令行别名：tmlens / tmagent。软链而不是复制，升级时自动跟着新二进制走。
if [ -w /usr/local/bin ] || [ -n "${SUDO_USER:-}" ]; then
  ln -sf /opt/loglens/bin/loglens-server /usr/local/bin/tmlens
  ln -sf /opt/loglens/bin/loglens-agent  /usr/local/bin/tmagent
  echo "==> 命令行入口：$(command -v tmlens || echo /usr/local/bin/tmlens) / tmagent"
fi
echo "==> 完成"

#!/usr/bin/env bash
# 构建 TmLens：前端产物 + 服务端 + 各平台 Agent，并放入 release 目录供下载
set -euo pipefail
cd /opt/loglens/src
export GOPROXY=https://goproxy.cn,direct
export GOTOOLCHAIN=local
export GOFLAGS=-mod=mod

echo "==> 1/3 构建前端"
cd web
if [ ! -d node_modules ]; then npm install --no-audit --no-fund; fi
npm run build
cd ..

echo "==> 2/3 构建服务端"
go build -trimpath -ldflags "-s -w" -o /opt/loglens/bin/loglens-server.new ./cmd/loglens-server
mv -f /opt/loglens/bin/loglens-server.new /opt/loglens/bin/loglens-server
go build -trimpath -ldflags "-s -w" -o /opt/loglens/bin/loglens-licensegen ./cmd/licensegen

echo "==> 3/3 交叉编译 Agent"
RELEASE=/opt/loglens/release
mkdir -p "$RELEASE"
# 说明：Agent 二进制不压缩壳（UPX 会触发火绒/360 的 HEUR:VirTool/Obfuscator 误报）。
# 同时保留符号表（不加 -s -w），让杀软启发式引擎更容易识别为正常程序，显著降低误报。
build_agent() {
  local goos=$1 goarch=$2 out=$3
  echo "   - $goos/$goarch"
  GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 \
    go build -trimpath -o "$RELEASE/$out" ./cmd/loglens-agent
}
build_agent linux  amd64 loglens-agent-linux-amd64
build_agent linux  arm64 loglens-agent-linux-arm64
build_agent windows amd64 loglens-agent-windows-amd64.exe
build_agent windows arm64 loglens-agent-windows-arm64.exe
build_agent darwin amd64 loglens-agent-darwin-amd64
build_agent darwin arm64 loglens-agent-darwin-arm64
cp "$RELEASE/loglens-agent-linux-amd64" /opt/loglens/bin/loglens-agent.new
mv -f /opt/loglens/bin/loglens-agent.new /opt/loglens/bin/loglens-agent

# Windows 额外打 zip 包：裸 exe 直接下载最易被启发式拦截，zip + 校验是更常规的分发方式。
# zip 文件名仍以 loglens-agent- 开头，复用现有 /download 接口分发。
# 用 python3 打包，避免依赖系统 zip 命令。
for a in amd64 arm64; do
  python3 - "$RELEASE/loglens-agent-windows-$a.zip" "$RELEASE/loglens-agent-windows-$a.exe" <<'PYEOF'
import sys, zipfile, os
zip_path, exe_path = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(zip_path, 'w', zipfile.ZIP_DEFLATED) as z:
    z.write(exe_path, arcname=os.path.basename(exe_path))
print("  zip ->", os.path.basename(zip_path))
PYEOF
done

cd "$RELEASE" && sha256sum loglens-agent-* > SHA256SUMS
ls -lh "$RELEASE"

# 命令行别名：tmlens / tmagent。软链而不是复制，升级时自动跟着新二进制走。
if [ -w /usr/local/bin ] || [ -n "${SUDO_USER:-}" ]; then
  ln -sf /opt/loglens/bin/loglens-server /usr/local/bin/tmlens
  ln -sf /opt/loglens/bin/loglens-agent  /usr/local/bin/tmagent
  echo "==> 命令行入口：$(command -v tmlens || echo /usr/local/bin/tmlens) / tmagent"
fi
echo "==> 完成"

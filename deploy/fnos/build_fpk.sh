#!/usr/bin/env bash
# 构建飞牛 fnOS 离线完整版应用包（无签名，本地手动安装用）
# 前置：app/docker/ 下已放入三个内置镜像 tar.gz（tmlens / postgres / clickhouse）
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT/tmlens"

for img in tmlens-image.tar.gz postgres-image.tar.gz clickhouse-image.tar.gz; do
  IMG="app/docker/$img"
  if [ ! -f "$IMG" ]; then
    echo "缺少内置镜像包 $IMG" >&2
    exit 1
  fi
done

chmod +x cmd/*

FNPACK=${FNPACK:-fnpack}
if ! command -v "$FNPACK" >/dev/null 2>&1; then
  if [ -x "$ROOT/../../tools/bin/fnpack.exe" ]; then
    FNPACK="$ROOT/../../tools/bin/fnpack.exe"
  else
    echo "找不到 fnpack，请使用 FNPACK 指定或下载 https://developer.fnnas.com/docs/cli/fnpack/" >&2
    exit 1
  fi
fi

# 软件版本统一取自镜像 tag：manifest 版本、fpk 文件名都跟随它，避免安装包与飞牛显示版本不一致。
SOFT_VER="$(grep -E 'image: tmlens/tmlens:' app/docker/docker-compose.yaml | sed -E 's/.*:([0-9]+\.[0-9]+\.[0-9]+).*/\1/')"
[ -n "$SOFT_VER" ] || { echo "无法从 docker-compose.yaml 解析 TmLens 镜像版本" >&2; exit 1; }
sed -i -E "s/^version[[:space:]]*=.*/version               = ${SOFT_VER}/" manifest

"$FNPACK" build --nosign

# 交付文件名与 manifest 版本一致
OUT="$ROOT/../../dist-packages/tmlens_fnos_x86_v${SOFT_VER}.fpk"
mkdir -p "$(dirname "$OUT")"
cp -f tmlens.fpk "$OUT"
ls -lh "$OUT"
sha256sum "$OUT"

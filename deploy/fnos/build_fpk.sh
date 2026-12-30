#!/usr/bin/env bash
# 构建飞牛 fnOS 应用包
#
# 默认使用开发者证书签名（上传到开发者中心 / 上架应用中心必须签名）：
#   1. 在飞牛开发者中心「开发者证书」申请，得到 developer.key（本地生成的私钥）与 developer.crt（平台签发）
#   2. 方式一：fnpack cert import -key developer.key -crt developer.crt（之后自动启用）
#      方式二：FPK_KEY=/path/developer.key FPK_CERT=/path/developer.crt bash build_fpk.sh
# 本地手动安装自测可显式跳过签名：bash build_fpk.sh --nosign
#
# 前置：app/docker/ 下已放入三个内置镜像 tar.gz（tmlens / postgres / clickhouse）
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT/tmlens"

SIGN=1
for arg in "$@"; do
  case "$arg" in
    --nosign) SIGN=0 ;;
    -h|--help) sed -n '2,10p' "$0"; exit 0 ;;
    *) echo "未知参数：$arg" >&2; exit 2 ;;
  esac
done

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

# fnpack 的输出文件名由 manifest 的 appname 决定（现为注册包名 com.jingting.tmlens）
APPNAME="$(grep -E '^appname[[:space:]]*=' manifest | sed -E 's/^appname[[:space:]]*=[[:space:]]*//' | tr -d '\r[:space:]')"
[ -n "$APPNAME" ] || { echo "无法从 manifest 解析 appname" >&2; exit 1; }
rm -f "${APPNAME}.fpk"

if [ "$SIGN" = "1" ]; then
  KEY="${FPK_KEY:-}"
  CERT="${FPK_CERT:-}"
  if [ -n "$KEY" ] || [ -n "$CERT" ]; then
    [ -f "$KEY" ] || { echo "FPK_KEY 指向的私钥不存在：$KEY" >&2; exit 1; }
    [ -f "$CERT" ] || { echo "FPK_CERT 指向的证书不存在：$CERT" >&2; exit 1; }
    "$FNPACK" build --key "$KEY" --cert "$CERT"
  else
    # fnpack 1.3.x 默认使用 cert import 导入的证书；未导入会报错并提示
    "$FNPACK" build
  fi
else
  echo "== 跳过签名（--nosign，仅用于本地手动安装测试）" >&2
  "$FNPACK" build --nosign
fi

# 交付文件名与 manifest 版本一致
OUT="$ROOT/../../dist-packages/tmlens_fnos_x86_v${SOFT_VER}.fpk"
mkdir -p "$(dirname "$OUT")"
cp -f "${APPNAME}.fpk" "$OUT"
ls -lh "$OUT"
sha256sum "$OUT"

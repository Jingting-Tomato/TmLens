#!/usr/bin/env bash
# 在服务器上生成平台「版本更新」可直接上传的安装包。
# 用法（本地）：python tools/sh.py tools/make_upgrade_pkg.sh
# 新二进制路径可用环境变量 BIN 覆盖，例如：
#   BIN=/opt/loglens/bin/loglens-server.new python tools/sh.py tools/make_upgrade_pkg.sh
set -eu

BIN=${BIN:-/opt/loglens/bin/loglens-server}
VER=$("$BIN" -version | awk '{print $2}')
OUT=${OUT:-/tmp/tmlens_upgrade_x86_v${VER#v}.tar.gz}

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

cp "$BIN" "$TMP/loglens-server"
printf '%s\n' "$VER" > "$TMP/VERSION"
printf '版本 %s 安装包\n' "$VER" > "$TMP/CHANGELOG.md"

# 可选：把当前 Agent 程序一并打进去，应用更新时同步替换客户端下载
if [ -d /opt/loglens/release ]; then
  mkdir -p "$TMP/release"
  cp -a /opt/loglens/release/loglens-agent-* "$TMP/release/" 2>/dev/null || true
fi

tar czf "$OUT" -C "$TMP" .
echo "安装包已生成：$OUT"
ls -lh "$OUT"
echo "下载到本地后在平台「平台管理 -> 版本更新」上传：$OUT"

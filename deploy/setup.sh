#!/usr/bin/env bash
# TmLens 服务端初始化：数据库、目录、专用系统用户
set -euo pipefail

DB_NAME=${DB_NAME:-loglens}
DB_USER=${DB_USER:-loglens}
DB_PASS=${DB_PASS:-}
LIC_DIR=/etc/loglens
DATA_DIR=/data/loglens
SERVICE_USER=${SERVICE_USER:-tmlens}

if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
  useradd --system --home-dir /nonexistent --shell /usr/sbin/nologin "$SERVICE_USER"
fi

if [ -z "$DB_PASS" ]; then
  DB_PASS=$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)
fi

echo "== 1. 目录 =="
mkdir -p "$LIC_DIR" "$DATA_DIR" /opt/loglens/bin
chown -R "$SERVICE_USER:$SERVICE_USER" /opt/loglens "$DATA_DIR"

echo "== 2. 数据库 =="
if ! sudo -u postgres psql -tAc "SELECT 1 FROM pg_roles WHERE rolname='$DB_USER'" | grep -q 1; then
  sudo -u postgres psql -c "CREATE ROLE $DB_USER LOGIN PASSWORD '$DB_PASS'"
else
  sudo -u postgres psql -c "ALTER ROLE $DB_USER LOGIN PASSWORD '$DB_PASS'"
fi
if ! sudo -u postgres psql -tAc "SELECT 1 FROM pg_database WHERE datname='$DB_NAME'" | grep -q 1; then
  sudo -u postgres createdb -O "$DB_USER" "$DB_NAME"
fi
sudo -u postgres psql -d "$DB_NAME" -c "GRANT ALL ON SCHEMA public TO $DB_USER" >/dev/null

echo "== 3. 环境变量文件 =="
cat > "$LIC_DIR/server.env" <<EOF
LOGLENS_LISTEN=127.0.0.1:8080
LOGLENS_DB_DSN=postgres://$DB_USER:$DB_PASS@127.0.0.1:5432/$DB_NAME?sslmode=disable
LOGLENS_DATA_DIR=$DATA_DIR
LOGLENS_LICENSE_FILE=$LIC_DIR/license.json
LOGLENS_LICENSE_PUBKEY_FILE=$LIC_DIR/license.pub
EOF
chmod 600 "$LIC_DIR/server.env"

echo "== 4. 网卡命名规范化（eth0 / eth1 / …）=="
# 把物理网卡按 PCI 插槽顺序命名为 eth0/eth1/...，udev 规则按 MAC 绑定，重启后生效。
# 失败只告警不中断安装（虚拟机 / 容器 / 无物理网卡的环境可能跳过）。
NETNAMES=/opt/loglens/src/deploy/tmlens-netnames.sh
if [ -f "$NETNAMES" ]; then
  if command -v sudo >/dev/null 2>&1; then
    sudo bash "$NETNAMES" || echo "[warn] 网卡命名规范化未完成，可稍后手动执行: sudo bash $NETNAMES"
  else
    bash "$NETNAMES" || echo "[warn] 网卡命名规范化未完成"
  fi
else
  echo "[warn] 未找到 $NETNAMES，跳过网卡命名规范化"
fi

echo "== 完成 =="
echo "DSN: postgres://$DB_USER:***@127.0.0.1:5432/$DB_NAME"

#!/usr/bin/env bash
# TmLens 离线安装脚本自检：只读本地函数与源码，不改动系统。
# 用法：bash scripts/selftest.sh
set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd) || exit 1
PKG_ROOT=$(cd "$HERE/../../.." && pwd) || exit 1
# shellcheck source=common.sh
source "$HERE/common.sh"

fail=0

ok()   { printf '  PASS %s\n' "$*"; }
bad()  { printf '  FAIL %s\n' "$*"; fail=1; }

case_value() {
  local name="$1" input="$2" expect="$3" errf out
  errf=$(mktemp)
  out=$(printf '%b' "$input" | ask_value "  程序安装目录" "/opt/loglens" 2>"$errf")
  if [ "$out" = "$expect" ] && grep -q '安装目录' "$errf"; then
    ok "$name -> [$out]"
  else
    bad "$name -> 得到 [$out]，期望 [$expect]；stderr=$(cat "$errf")"
  fi
  rm -f "$errf"
}

case_exact() {
  local name="$1" input="$2" fn="$3" expect="$4" errf rc
  errf=$(mktemp)
  if [ "$fn" = ask_exact ]; then
    printf '%b' "$input" | "$fn" "测试确认" "默认保留" "dataclear" >/dev/null 2>"$errf" && rc=0 || rc=1
  else
    printf '%b' "$input" | "$fn" "测试确认" >/dev/null 2>"$errf" && rc=0 || rc=1
  fi
  if [ "$rc" -eq "$expect" ]; then
    ok "$name -> 返回 $rc"
  else
    bad "$name -> 返回 $rc，期望 $expect；stderr=$(cat "$errf")"
  fi
  rm -f "$errf"
}

printf '== 交互返回值 ==\n'
case_value '回车用默认'        '\n'              '/opt/loglens'
case_value 'y 用默认'          'y\n'             '/opt/loglens'
case_value '手动绝对路径'      '/opt/tmlens\n'   '/opt/tmlens'
case_value '带 CR 的输入'      '/mnt/db\r\n'     '/mnt/db'
case_value '带首尾空格的输入'  '  /mnt/db  \n'   '/mnt/db'

printf '== 卸载严格确认（仅大写 Y） ==\n'
case_exact '大写 Y 通过'       'Y\n'    confirm_exact 0
case_exact '小写 y 拒绝'       'y\n'    confirm_exact 1
case_exact 'yes 拒绝'          'yes\n'  confirm_exact 1
case_exact '回车拒绝'          '\n'     confirm_exact 1

printf '== 数据删除确认（仅 dataclear） ==\n'
case_exact 'dataclear 通过'    'dataclear\n' ask_exact 0
case_exact '大写 Y 拒绝'       'Y\n'         ask_exact 1
case_exact '小写 y 拒绝'       'y\n'         ask_exact 1
case_exact '回车拒绝'          '\n'          ask_exact 1
case_exact 'clear 拒绝'        'clear\n'     ask_exact 1

printf '== 校验函数 ==\n'
[ "$(dns_yaml_list '223.5.5.5,114.114.114.114')" = '223.5.5.5, 114.114.114.114' ] \
  && ok 'DNS 列表生成' || bad 'DNS 列表生成'
is_cidr 10.0.0.37/24 && ok 'CIDR 合法' || bad 'CIDR 合法'
! is_cidr 10.0.0.37 && ok '非 CIDR 被拒绝' || bad '非 CIDR 被拒绝'
[ "$(mask_to_prefix 255.255.255.0)" = '24' ] && ok '点分掩码转换' || bad '点分掩码转换'
[ "$(mask_to_prefix 255.255.240.0)" = '20' ] && ok '非字节对齐掩码转换' || bad '非字节对齐掩码转换'
[ "$(mask_to_prefix 24)" = '24' ] && ok '前缀长度直通' || bad '前缀长度直通'
! mask_to_prefix 255.0.255.0 && ok '非法掩码被拒绝' || bad '非法掩码被拒绝'
! is_ipv4 999.1.1.1 && ok '非法 IPv4 被拒绝' || bad '非法 IPv4 被拒绝'
is_abs_path /opt/loglens && ok '绝对路径合法' || bad '绝对路径合法'
! is_abs_path / && ok '根目录被拒绝' || bad '根目录被拒绝'

printf '== 脚本回归约束 ==\n'
! grep -q '本机分区（按可用空间从大到小）' "$HERE/install.sh" \
  && ok '安装不打印分区表' || bad '安装仍在打印分区表'
grep -q 'confirm_exact "确认要卸载 TmLens 吗？"' "$HERE/uninstall.sh" \
  && ok '卸载使用大写 Y 确认' || bad '卸载缺少大写 Y 确认'
grep -q '"dataclear"' "$HERE/uninstall.sh" \
  && ok '卸载使用 dataclear 删数据' || bad '卸载缺少 dataclear 分支'
! grep -qE 'systemctl restart (ssh|ssh\.socket)' "$HERE/uninstall.sh" \
  && ok '卸载不重启 SSH 服务' || bad '卸载仍在重启 SSH'
! grep -qE '^[[:space:]]*netplan apply' "$HERE/uninstall.sh" \
  && ok '卸载不主动应用网络配置' || bad '卸载仍在应用网络配置'
# 输出符号只用 ASCII（中文与中文标点除外），避免终端显示问号；跳过注释和自检自身。
SYMBOLS='·✓✗█░═─…→'
CHECK_FILES=()
for f in "$HERE"/*.sh; do
  [ "$(basename "$f")" = selftest.sh ] || CHECK_FILES+=("$f")
done
if grep -hE '^[[:space:]]*[^#]' "${CHECK_FILES[@]}" | grep -q "[$SYMBOLS]"; then
  bad '终端输出含不被字体支持的 Unicode 符号'
else
  ok '终端输出符号均为 ASCII'
fi

# 用户可见文案不出现数据库产品名与数据库密码。
if grep -hE '^[[:space:]]*(info|ok|log|warn|die|banner|step)[[:space:]]' "$HERE"/*.sh \
  | grep -qE 'PostgreSQL|ClickHouse|DB_PASS'; then
  bad '用户可见文案仍含数据库产品名或密码'
else
  ok '安装/卸载文案无数据库产品名与密码'
fi
# 交互提示不使用问号符号（部分终端下会被误认为乱码）。
if grep -hE 'printf .*%s\?%s' "$HERE"/common.sh; then
  bad '交互提示仍带问号符号'
else
  ok '交互提示无问号符号'
fi
# 管理层数据库用词统一为「管理数据库」「日志数据库」，不出现旧措辞。
if grep -hE '^[[:space:]]*(info|ok|log|warn|die|banner|step)[[:space:]]' "$HERE"/*.sh \
  | grep -qE '程序运行数据库|日志数据存储'; then
  bad '用户可见文案仍含旧数据库措辞'
else
  ok '用户可见数据库措辞统一'
fi
grep -q 'postgresql@\${PG_VER}' "$HERE/install.sh" \
  && ok '按真实服务单元启动运行数据服务' || bad '未启动真实集群单元'
grep -q 'dir_space_desc "\$def_data"' "$HERE/install.sh" \
  && ok '数据目录提示包含空间大小' || bad '数据目录缺少空间大小提示'
grep -q '存放数据库等软件的安装目录，建议放在系统盘（数据盘写满时不会影响软件运行）' "$HERE/install.sh" \
  && ok '程序目录提示说明用途与系统盘建议' || bad '程序目录提示仍含二进制等字样'
grep -q 'dir_space_desc "\$def_install"' "$HERE/install.sh" \
  && ok '程序目录推荐路径包含空间大小' || bad '程序目录推荐路径缺少空间大小'
( set -u; dir_space_desc /opt/loglens >/dev/null 2>&1 ) \
  && ok '空间描述函数在 set -u 下正常' || bad '空间描述函数存在未绑定变量'
grep -q 'show_init_failure' "$HERE/install.sh" \
  && ok '初始化失败时输出脱敏关键错误' || bad '初始化失败缺少错误诊断输出'

grep -q '按回车继续保留数据，或输入 dataclear 清理全部数据' "$HERE/uninstall.sh" \
  && ok '卸载数据确认提示明确' || bad '卸载数据确认提示未优化'
grep -q 'ask_use_default "是否使用默认网口' "$HERE/install.sh" \
  && ok '网口使用默认确认交互' || bad '网口缺少默认确认交互'
grep -q 'ask_use_default "是否使用以上默认网络配置' "$HERE/install.sh" \
  && ok '网络参数使用默认确认交互' || bad '网络参数缺少默认确认交互'

BUILD_SCRIPT="$PKG_ROOT/deploy/build_offline_package.sh"
if [ -f "$BUILD_SCRIPT" ]; then
  grep -q 'PKG_DIR=tmlens_install_x86_v${VERSION}' "$BUILD_SCRIPT" \
    && ok '解压目录与压缩包名一致' || bad '解压目录未与压缩包名一致'
  grep -q 'TARBALL=$OUT_DIR/tmlens_install_x86_v${VERSION}.tar.gz' "$BUILD_SCRIPT" \
    && ok '整机包命名为 tmlens_install_x86_v<版本>' || bad '整机包命名未更新'
  bash -n "$BUILD_SCRIPT" 2>/dev/null \
    && ok '语法检查 build_offline_package.sh' || bad '语法检查 build_offline_package.sh'
else
  grep -q 'cd tmlens_install_x86_v' "$HERE/../README.txt" \
    && ok '包内说明使用 tmlens_install_x86_v<版本> 目录' || bad '包内说明仍指向旧解压目录'
  grep -q 'tmlens_install_x86_v' "$HERE/../README.txt" \
    && ok '包内说明使用新压缩包名' || bad '包内说明仍指向旧压缩包名'
fi

for f in "$HERE"/*.sh; do
  bash -n "$f" 2>/dev/null && ok "语法检查 $(basename "$f")" || bad "语法检查 $(basename "$f")"
done

if [ "$fail" = 0 ]; then printf '\n全部自检通过\n'; else printf '\n自检失败\n'; exit 1; fi

#!/bin/sh
# scripts/router/stand-cover.sh — управление сбором Go-покрытия на стенде по SSH (RTR-10, D-25, D-26).
#
# Использование:
#   stand-cover.sh <id> reset <unit>
#   stand-cover.sh <id> dump <unit>
#   stand-cover.sh <id> dump-reset <unit> [<next-unit>]
#   stand-cover.sh <id> baseline-start <core>
#   stand-cover.sh <id> baseline-stop <core>
#   stand-cover.sh <id> pull <local-dir>
#   stand-cover.sh <id> clean
#   stand-cover.sh <id> vmhwm
#
# Коды выхода:
#   0 — успех
#   1 — ошибка на устройстве, таймаут ack, ack=err или процесс xcp не найден
#   2 — неверные аргументы или невалидный RT_COV_DIR (до обращения к SSH)
#   3 — нет связи по SSH (проброс кода rt_ssh)

set -eu

_INPUT_COV_DIR=${RT_COV_DIR:-}

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
# shellcheck disable=SC1091
. "$SCRIPT_DIR/lib.sh"

usage() {
  cat >&2 <<'EOF'
usage: stand-cover.sh <id> reset <unit>
       stand-cover.sh <id> dump <unit>
       stand-cover.sh <id> dump-reset <unit> [<next-unit>]
       stand-cover.sh <id> baseline-start <core>
       stand-cover.sh <id> baseline-stop <core>
       stand-cover.sh <id> pull <local-dir>
       stand-cover.sh <id> clean
       stand-cover.sh <id> vmhwm
EOF
  exit 2
}

valid_id() {
  case "${1:-}" in
    '' | *[!a-z0-9]*) return 1 ;;
  esac
  return 0
}

valid_unit() {
  _u=${1:-}
  case "$_u" in
    '' | .* | *..* | */* | *[!A-Za-z0-9._-]*) return 1 ;;
  esac
  [ "${#_u}" -le 180 ] || return 1
  return 0
}

valid_core() {
  case "${1:-}" in
    xray | mihomo) return 0 ;;
    *) return 1 ;;
  esac
}

valid_local_dir() {
  _d=${1:-}
  _nl='
'
  case "$_d" in
    '' | -* | *..* | *"$_nl"*) return 1 ;;
  esac
  return 0
}

valid_cov_dir() {
  _c=${1:-}
  case "$_c" in
    /opt/tmp/*) _base=${_c#/opt/tmp/} ;;
    *) return 1 ;;
  esac
  case "$_base" in
    '' | '.' | '..' | .* | *..* | */* | *[!A-Za-z0-9._-]*) return 1 ;;
  esac
  return 0
}

[ $# -ge 2 ] || usage
ID=$1
CMD=$2
shift 2

valid_id "$ID" || usage

COV=${_INPUT_COV_DIR:-${RT_COV_DIR:-/opt/tmp/xcp-cov}}
if ! valid_cov_dir "$COV"; then
  echo "stand-cover: недопустимый RT_COV_DIR: $COV" >&2
  exit 2
fi

UNIT=""
NEXT_UNIT=""
DEST=""

case "$CMD" in
  reset | dump)
    [ $# -eq 1 ] || usage
    UNIT=$1
    valid_unit "$UNIT" || usage
    ;;
  dump-reset)
    [ $# -eq 1 ] || [ $# -eq 2 ] || usage
    UNIT=$1
    valid_unit "$UNIT" || usage
    if [ $# -eq 2 ]; then
      NEXT_UNIT=$2
      valid_unit "$NEXT_UNIT" || usage
    fi
    ;;
  baseline-start)
    [ $# -eq 1 ] || usage
    valid_core "$1" || usage
    CMD=reset
    UNIT="baseline.$1"
    ;;
  baseline-stop)
    [ $# -eq 1 ] || usage
    valid_core "$1" || usage
    CMD=dump
    UNIT="baseline.$1"
    ;;
  pull)
    [ $# -eq 1 ] || usage
    DEST=$1
    valid_local_dir "$DEST" || usage
    ;;
  clean | vmhwm)
    [ $# -eq 0 ] || usage
    ;;
  *)
    usage
    ;;
esac

cd "$SCRIPT_DIR"
cd "$(rt_repo_root)"
ROUTERS=$ID
export ROUTERS
rt_load_targets >/dev/null || exit 1

# Общий фрагмент удалённого скрипта: поиск PID демона xcp (исключая xcp -v)
# и отправка сигнала с атомарным ожиданием ack.
remote_signal_lib() {
  cat <<EOF
COV='$COV'
find_xcp_pid() {
  for _p in \$(pidof xcp 2>/dev/null || true); do
    if [ -r "/proc/\$_p/cmdline" ] && tr '\0' '\n' <"/proc/\$_p/cmdline" 2>/dev/null | grep -qx -- '-config'; then
      printf '%s\n' "\$_p"
      return 0
    fi
  done
  return 1
}
send_cov_op() {
  _seq=\$1
  _unit=\$2
  _sig=\$3
  _xcp_pid=\$(find_xcp_pid) || {
    echo "stand-cover: процесс демона xcp (-config) не найден" >&2
    return 1
  }
  if [ ! -d "\$COV" ]; then
    echo "stand-cover: каталог покрытия отсутствует: \$COV" >&2
    return 1
  fi
  if [ ! -r "/proc/\$_xcp_pid/environ" ] || ! tr '\0' '\n' <"/proc/\$_xcp_pid/environ" 2>/dev/null | grep -qxF "XCP_RT_COVDIR=\$COV"; then
    echo "stand-cover: rtcover-inactive (PID \$_xcp_pid запущен без XCP_RT_COVDIR=\$COV)" >&2
    return 1
  fi
  _tmp="\$COV/.unit.tmp.\$\$"
  if ! printf '%s\t%s\n' "\$_seq" "\$_unit" >"\$_tmp" || ! mv -f "\$_tmp" "\$COV/unit"; then
    rm -f "\$_tmp"
    echo "stand-cover: не удалось записать \$COV/unit" >&2
    return 1
  fi
  if ! kill "-\$_sig" "\$_xcp_pid" 2>/dev/null; then
    echo "stand-cover: не удалось отправить SIG\$_sig процессу \$_xcp_pid" >&2
    return 1
  fi
  _tab=\$(printf '\t')
  _has_usleep=0
  if command -v usleep >/dev/null 2>&1; then
    _has_usleep=1
  fi
  _deadline=\$((\$(date +%s) + 10))
  while :; do
    if [ -f "\$COV/ack" ]; then
      _line=\$(cat "\$COV/ack" 2>/dev/null || true)
      case "\$_line" in
        "\${_seq}\${_tab}ok\${_tab}"*)
          return 0
          ;;
        "\${_seq}\${_tab}err\${_tab}"*)
          _reason=\${_line#"\${_seq}\${_tab}err\${_tab}"}
          echo "stand-cover: ошибка rtcover (\$_sig \$_unit): \$_reason" >&2
          return 1
          ;;
        "\${_seq}\${_tab}"*)
          echo "stand-cover: неожиданный ответ ack (\$_sig \$_unit): \$_line" >&2
          return 1
          ;;
      esac
    fi
    if [ "\$(date +%s)" -ge "\$_deadline" ]; then
      echo "stand-cover: таймаут ожидания ack (10 с) для \$_sig \$_unit" >&2
      return 1
    fi
    if [ "\$_has_usleep" = 1 ]; then
      usleep 50000 2>/dev/null || sleep 1
    else
      sleep 1
    fi
  done
}
EOF
}

remote_vmhwm_script() {
  cat <<EOF
COV='$COV'
_xcp_pid=""
for _p in \$(pidof xcp 2>/dev/null || true); do
  if [ -r "/proc/\$_p/cmdline" ] && tr '\0' '\n' <"/proc/\$_p/cmdline" 2>/dev/null | grep -qx -- '-config'; then
    _xcp_pid="\$_p"
    break
  fi
done
_vmhwm=0
if [ -n "\$_xcp_pid" ] && [ -r "/proc/\$_xcp_pid/status" ]; then
  _v=\$(awk '/^VmHWM:/ { print \$2; exit }' "/proc/\$_xcp_pid/status" 2>/dev/null || true)
  case "\$_v" in '' | *[!0-9]*) _vmhwm=0 ;; *) _vmhwm=\$_v ;; esac
fi
_covkb=0
if [ -d "\$COV" ]; then
  _c=\$(du -sk "\$COV" 2>/dev/null | awk '{ print \$1; exit }' || true)
  case "\$_c" in '' | *[!0-9]*) _covkb=0 ;; *) _covkb=\$_c ;; esac
fi
_avail=-1
_a=\$(df -Pk /opt/tmp 2>/dev/null | awk 'NR == 2 { print \$4; exit }' || true)
case "\$_a" in '' | *[!0-9]*) _avail=-1 ;; *) _avail=\$_a ;; esac
printf 'vmhwm_kb=%s\ncovdir_kb=%s\ntmp_avail_kb=%s\n' "\$_vmhwm" "\$_covkb" "\$_avail"
EOF
}

SEQ="$(date +%s)-$$"

case "$CMD" in
  reset)
    _scr="$(remote_signal_lib)
send_cov_op '${SEQ}-r' '$UNIT' USR1"
    rc=0
    rt_ssh "$ID" "$_scr" || rc=$?
    exit "$rc"
    ;;
  dump)
    _scr="$(remote_signal_lib)
send_cov_op '${SEQ}-d' '$UNIT' USR2"
    rc=0
    rt_ssh "$ID" "$_scr" || rc=$?
    exit "$rc"
    ;;
  dump-reset)
    _scr="$(remote_signal_lib)
send_cov_op '${SEQ}-d' '$UNIT' USR2"
    if [ -n "$NEXT_UNIT" ]; then
      _scr="$_scr
send_cov_op '${SEQ}-r' '$NEXT_UNIT' USR1"
    fi
    rc=0
    rt_ssh "$ID" "$_scr" || rc=$?
    exit "$rc"
    ;;
  vmhwm)
    _scr=$(remote_vmhwm_script)
    rc=0
    rt_ssh "$ID" "$_scr" || rc=$?
    exit "$rc"
    ;;
  pull)
    mkdir -p -- "$DEST"
    _pull_scr=$(
      cat <<EOF
COV='$COV'
if [ ! -d "\$COV" ]; then
  echo "stand-cover: каталог покрытия отсутствует: \$COV" >&2
  exit 1
fi
_items=""
[ -d "\$COV/meta" ] && _items="\$_items meta"
[ -d "\$COV/units" ] && _items="\$_items units"
if [ -z "\$_items" ]; then
  echo "stand-cover: в \$COV нет meta и units" >&2
  exit 1
fi
_tar=tar
[ -x /opt/bin/tar ] && _tar=/opt/bin/tar
exec "\$_tar" -C "\$COV" -czf - \$_items
EOF
    )
    _rc_file="$DEST/.stand-cover-pull.rc.$$"
    rm -f -- "$_rc_file"
    _tar_rc=0
    (
      _prc=0
      rt_ssh "$ID" "$_pull_scr" || _prc=$?
      printf '%s\n' "$_prc" >"$_rc_file"
    ) | tar -C "$DEST" -xzf - || _tar_rc=$?
    _ssh_rc=$(cat "$_rc_file" 2>/dev/null || echo 1)
    rm -f -- "$_rc_file"
    _pull_rc=0
    if [ "$_ssh_rc" -ne 0 ]; then
      _pull_rc=$_ssh_rc
    elif [ "$_tar_rc" -ne 0 ]; then
      echo "stand-cover: ошибка распаковки архива покрытия в $DEST" >&2
      _pull_rc=1
    fi
    if [ "$_ssh_rc" -ne 3 ]; then
      _vm_scr=$(remote_vmhwm_script)
      _vm_rc=0
      _vm_out=$(rt_ssh "$ID" "$_vm_scr") || _vm_rc=$?
      if [ "$_vm_rc" -eq 0 ] && [ -n "$_vm_out" ]; then
        printf '%s\n' "$_vm_out" >"$DEST/stats.txt"
      elif [ "$_pull_rc" -eq 0 ]; then
        _pull_rc=${_vm_rc:-1}
        [ "$_pull_rc" -ne 0 ] || _pull_rc=1
      fi
    fi
    exit "$_pull_rc"
    ;;
  clean)
    rc=0
    rt_ssh "$ID" "rm -rf '$COV'" || rc=$?
    exit "$rc"
    ;;
esac

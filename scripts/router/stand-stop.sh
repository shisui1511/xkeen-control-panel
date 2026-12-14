#!/bin/sh
# scripts/router/stand-stop.sh <id цели> — записать файл-флаг мягкой остановки сессии
# /opt/tmp/xcp-rt/stop на целевом устройстве (D-14).
#
# При появлении флага текущий Go-тест дорабатывает вместе со своим t.Cleanup, следующие
# TestRouter* пропускаются через t.Skip("сессия остановлена"), а завершающий
# TestRouterZZFamilyCleanup снимает общую подготовку семейств.
#
# Коды: 0 — команда выполнена, 1 — цели не загружены или сбой ssh, 2 — неверный вызов,
# 3 — нет связи (код rt_ssh).

set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
# shellcheck disable=SC1091
. "$SCRIPT_DIR/lib.sh"

usage() {
  echo "usage: stand-stop.sh <id цели>" >&2
  exit 2
}

[ $# -eq 1 ] || usage
ID=$1
case "$ID" in
  '' | *[!a-z0-9]*) usage ;;
esac

cd "$SCRIPT_DIR"
cd "$(rt_repo_root)"
ROUTERS=$ID
export ROUTERS
rt_load_targets >/dev/null || exit 1

rc=0
rt_ssh_retry "$ID" 'for d in /tmp/xcp-rt /opt/tmp/xcp-rt; do if [ -d "$d" ]; then : > "$d/stop"; fi; done' || rc=$?
exit "$rc"

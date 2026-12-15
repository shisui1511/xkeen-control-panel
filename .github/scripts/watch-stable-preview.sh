#!/bin/sh
# .github/scripts/watch-stable-preview.sh — фоновое ожидание публикации стабильного релиза
# vX.Y.Z на GitHub и автоматический запуск preview-release.sh --release <тег>.
#
# Использование:
#   sh .github/scripts/watch-stable-preview.sh <vX.Y.Z>

set -eu

TAG=${1:-}
if ! printf '%s\n' "$TAG" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'; then
  echo "watch-stable-preview: требуется стабильный тег вида vX.Y.Z (получено: '$TAG')" >&2
  exit 2
fi

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)
# shellcheck disable=SC1091
. "$ROOT/scripts/router/lib.sh"

MAIN_ROOT=$(rt_main_root)
COMMON_DIR=$(rt_common_dir)

LOCK_FILE="$COMMON_DIR/preview-watch-$TAG.lock"
exec 8>"$LOCK_FILE"
if ! flock -n 8; then
  exit 0
fi

LOG_DIR="$MAIN_ROOT/build/router"
mkdir -p "$LOG_DIR"
LOG_FILE="$LOG_DIR/preview-watch-$TAG.log"
exec >>"$LOG_FILE" 2>&1

echo "[$(date '+%Y-%m-%d %H:%M:%S')] watch-stable-preview: старт ожидания $TAG"

has_release_assets() {
  _assets=$(gh release view "$TAG" --json isPrerelease,assets -q 'select(.isPrerelease == false) | [.assets[].name] | join("\n")' 2>/dev/null || true)
  [ -n "$_assets" ] || return 1
  printf '%s\n' "$_assets" | grep -qxF "xcp_${TAG}_arm64" || return 1
  printf '%s\n' "$_assets" | grep -qxF "xcp_${TAG}_arm64.sha256" || return 1
  return 0
}

READY=0
ATTEMPT=0
while [ "$ATTEMPT" -lt 80 ]; do
  if has_release_assets; then
    READY=1
    break
  fi
  ATTEMPT=$((ATTEMPT + 1))
  sleep 15
done

if [ "$READY" != 1 ]; then
  echo "[$(date '+%Y-%m-%d %H:%M:%S')] watch-stable-preview: ассеты $TAG не появились за 20 мин"
  exit 1
fi

git -C "$MAIN_ROOT" fetch origin main --tags --quiet 2>/dev/null || true
RECORDED=$(git -C "$MAIN_ROOT" show origin/main:.github/assets/.preview-release 2>/dev/null | tr -d '\r\n' || true)
if [ "$RECORDED" = "$TAG" ]; then
  echo "[$(date '+%Y-%m-%d %H:%M:%S')] watch-stable-preview: превью для $TAG уже в origin/main"
  exit 0
fi

OPEN_PR=$(gh pr list --head "docs/preview-$TAG" --base main --state open --json number -q '.[0].number' 2>/dev/null || true)
if [ -n "$OPEN_PR" ]; then
  echo "[$(date '+%Y-%m-%d %H:%M:%S')] watch-stable-preview: PR #$OPEN_PR для $TAG уже открыт"
  exit 0
fi

echo "[$(date '+%Y-%m-%d %H:%M:%S')] watch-stable-preview: ассеты $TAG готовы, запуск preview-release.sh"
exec sh "$MAIN_ROOT/.github/scripts/preview-release.sh" --release "$TAG"

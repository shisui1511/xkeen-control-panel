#!/bin/sh
# .github/scripts/preview-release.sh — пересъёмка скриншотов, витрин, preview.webp и social-preview.png
# под общей блокировкой стенда (rt_lock из scripts/router/lib.sh).
#
# Использование:
#   sh .github/scripts/preview-release.sh [--release <тег|latest>] [--target <id>] [--local] [--already-deployed] [--dry-run] [--check]

set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)

REL_TAG=""
REQ_TARGET=""
LOCAL_MODE=0
ALREADY_DEPLOYED=0
DRY_RUN=0
CHECK_MODE=0

while [ $# -gt 0 ]; do
  case "$1" in
    --release)
      [ $# -ge 2 ] || {
        echo "preview-release: --release требует тег или latest" >&2
        exit 2
      }
      REL_TAG=$2
      shift 2
      ;;
    --target)
      [ $# -ge 2 ] || {
        echo "preview-release: --target требует идентификатор цели" >&2
        exit 2
      }
      REQ_TARGET=$2
      shift 2
      ;;
    --local)
      LOCAL_MODE=1
      shift
      ;;
    --already-deployed)
      ALREADY_DEPLOYED=1
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --check)
      CHECK_MODE=1
      shift
      ;;
    -h | --help)
      sed -n '2,6p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "preview-release: неизвестный аргумент: $1" >&2
      exit 2
      ;;
  esac
done

if [ "$CHECK_MODE" = 1 ]; then
  exec node "$ROOT/.github/scripts/update-preview-pr.mjs" --check
fi

# shellcheck disable=SC1091
. "$ROOT/scripts/router/lib.sh"

cd "$ROOT"

if [ -n "$REQ_TARGET" ]; then
  ROUTERS=$REQ_TARGET
  export ROUTERS
fi
rt_load_targets

TARGET_ID=""
for _t in $RT_TARGETS; do
  _arch=$(rt_get "$_t" ARCH)
  if [ "$_arch" = arm64 ]; then
    TARGET_ID=$_t
    break
  fi
  [ -n "$TARGET_ID" ] || TARGET_ID=$_t
done

if [ -z "$TARGET_ID" ]; then
  echo "preview-release: не удалось выбрать цель стенда" >&2
  exit 1
fi

SUITE=preview
export SUITE
rt_lock

if [ -n "$REL_TAG" ]; then
  if [ "$REL_TAG" = latest ]; then
    command -v gh >/dev/null 2>&1 || {
      echo "preview-release: для RELEASE=latest нужен gh" >&2
      exit 1
    }
    REL_TAG=$(gh release list --exclude-drafts --exclude-pre-releases --limit 1 --json tagName -q '.[0].tagName')
    if [ -z "$REL_TAG" ]; then
      echo "preview-release: не найден ни один опубликованный стабильный релиз" >&2
      exit 1
    fi
  fi
  if [ "$ALREADY_DEPLOYED" != 1 ]; then
    sh "$ROOT/scripts/router/deploy.sh" --target "$TARGET_ID" --release "$REL_TAG"
  fi
fi

set -- --target "$TARGET_ID"
[ -z "$REL_TAG" ] || set -- "$@" --release "$REL_TAG"
[ "$LOCAL_MODE" != 1 ] || set -- "$@" --local
[ "$DRY_RUN" != 1 ] || set -- "$@" --dry-run

exec node "$ROOT/.github/scripts/update-preview-pr.mjs" "$@"

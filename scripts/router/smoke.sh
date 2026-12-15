#!/bin/sh
# scripts/router/smoke.sh <id цели> <ожидаемая версия xcp> [--no-observe | --observe-only] [--from-line <n> [--from-inode <i> [--from-fp <md5>]]] — смоук цели после деплоя.
#
# Части (D-07): смоук делится на проверки без окна и наблюдение окна, чтобы окно шло фоном
# параллельно обходу страниц (только чтение), а не простоем.
#   --no-observe    проверки без окна: kernel-running, iptables-rules, version, xcp-pid,
#                   api-version, api-me, api-service-status; обнаруженное ядро записывается
#                   в <отчёт>/<id>/core и <отчёт>/<id>/core.detected (ядро не найдено — файла
#                   нет). Проверок kernel-restart и log-* в этой части нет.
#   --observe-only  только наблюдение: ядро берётся из <отчёт>/<id>/core.detected (нет файла —
#                   SKIP kernel-restart; файл core оркестратор подменяет ядром ветви), smoke-settle (один PID 30 с, не дольше 120 с),
#                   окно RT_SMOKE_WINDOW, вердикт kernel-restart по PID начала и конца окна и
#                   правила логов по строкам от начала ветви до конца окна. Буфер — отдельный
#                   smoke-observe.buf; рабочий каталог устройства и файл core не трогаются.
#   (без флага)     обе части подряд, как раньше.
#
# Проверки (каждая пишет строку в <отчёт>/<id>/results.tsv; D-34):
#   kernel-running       xkeen -status сообщает «запущен в режиме …», процесс ядра жив;
#                        ядро записывается в <отчёт>/<id>/core
#   iptables-rules       при запущенном XKeen есть его правила TPROXY (mangle) и/или
#                        REDIRECT (nat) — по режиму XKeen; XKeen ставит правила в
#                        фоне уже после запуска, поэтому проверка ждёт их до
#                        RT_SMOKE_IPT_WAIT с (по умолчанию 120) и только потом краснеет
#   version              /opt/sbin/xcp -v равна ожидаемой версии
#   xcp-pid              у pidof xcp ровно один процесс
#   api-version          GET <панель>/api/version с ПК отвечает 200
#   gzip-static          сжатие статики настоящей панели (порог gzipMinSize 1024 байта): GET / —
#                        200 text/html; первый ассет assets/*.js из index.html больше порога с
#                        Accept-Encoding: gzip приходит с Content-Encoding: gzip, проходит gzip -t,
#                        распакованное тело байт в байт равно ответу без заголовка, тип тот же, без
#                        заголовка — без сжатия; с gzip;q=0, отсутствующий ассет (404) и картинка PNG
#                        из index.html (если есть) — без сжатия. В detail — размеры и тип
#   gzip-json            сжатие JSON API (порог gzipJSONMinSize 1400 байт), в сессии api-me до
#                        выхода: GET /api/assets/definition (встроенное определение ассетов, около
#                        22 КБ) с Accept-Encoding: gzip сжат, проходит gzip -t и распаковывается в то
#                        же тело, что без заголовка; маленький /api/version и поток /api/update/events
#                        (text/event-stream, curl --max-time 3) с тем же заголовком — без сжатия. Нет
#                        сессии — SKIP. Тела ответов в отчёт не пишутся, временные файлы удаляются
#   api-me              вход с ПК и GET /api/auth/me = 200, затем выход; в detail время
#                        входа, в timings.tsv этап smoke-login. Вход, не ответивший за
#                        LOGIN_WAIT с (код 000), — FAIL с диагностикой: ответ /api/version,
#                        Dirty/Writeback носителя и loadavg устройства
#   api-service-status   GET /api/service/status = 200
#   rt-env               блок сокращённых сроков xcp-rt (lib.sh, D-22, D-23): одна команда ssh читает
#                        строки блока в /opt/etc/xcp/xcp.env и строки `xcp-rt:` журнала после последнего
#                        баннера старта (xcp.log.2, .1 и xcp.log подряд). Без RT_EXPECT_RT_ENV=1 — FAIL,
#                        если блок есть или есть строка `xcp-rt:` (блок остался после прерванного
#                        прогона); с RT_EXPECT_RT_ENV=1 (смоук ветви после записи блока, run.sh) — FAIL,
#                        если блока нет или для какой-то его переменной нет строки `xcp-rt:`. Сборка,
#                        которая строк `xcp-rt:` не печатает вовсе (тег до чтения XCP_RT_*), — PASS с
#                        пометкой: блок есть, сроки у неё по умолчанию
#   kernel-restart      PID ядра в начале и в конце окна RT_SMOKE_WINDOW (по умолчанию
#                        120 с) один и тот же: ни один PID начала окна не дожил до конца —
#                        перезапуск без команды, падение
#   log-panic            в xcp.log после последнего баннера запуска нет panic
#   log-error            в xcp.log после баннера нет слов ERROR и fatal
#   log-repeat:<префикс> сообщение, повторившееся не менее 3 раз и чаще раза в минуту
#                        (строки «[dedup] previous message repeated N time(s)» учтены;
#                        вход и выход самого смоука в счёт не идут; успешные GET /api/...
#                        и опросы Mihomo при ядре Xray — GET /api/traffic/limits/alerts
#                        с ответом 409 и отладочная строка ProxyProviders о недоступном
#                        Clash API — не повтор: обход страниц идёт параллельно окну)
#
# RT_SMOKE_IPT_WAIT — верхний предел ожидания правил iptables, не зависит от длины окна
# RT_SMOKE_WINDOW: короткое окно не сокращает предел ожидания правил (D-07, D-16).
#
# --from-line <n>: правила логов смотрят строки xcp.log после строки n, а не после
# последнего баннера запуска (для следующих ветвей матрицы).
# --from-inode <i> (только вместе с --from-line): inode xcp.log на момент строки n. xcp.log
# ротируется при 1 МБ (xcp.log -> xcp.log.1 -> xcp.log.2): смоук находит файл ветви по inode
# среди xcp.log, xcp.log.1, xcp.log.2, берёт его хвост после строки n и целиком все более
# новые файлы. Файл не найден или короче строки n — окно ветви не восстановлено: FAIL
# log-error (не PASS), log-panic и log-repeat — SKIP.
# --from-fp <md5> (только вместе с --from-inode): md5 первой строки файла на момент строки n.
# Номер inode освобождается после третьей ротации и может достаться новому xcp.log, поэтому
# найденный по inode файл принимается, только если его первая строка даёт тот же отпечаток;
# иначе окно не восстановлено. Файл читается одним открытием: число строк и хвост берутся
# из одного дескриптора, ротация между ними не подменяет файл.
#
# Известные падения (D-12): FAIL, совпавший с записью scripts/router/known-failures
# (smoke:<проверка или префикс>, селектор цели, slug todo), записывается как KNOWN;
# применимая запись без совпавшего FAIL — XPASS (метка больше не нужна), прогон красный.
#
# Чистка в начале: рабочий каталог Go-тестов на устройстве (/opt/tmp/xcp-rt, в нём session.env
# и subscription.url) удаляется, если остался от прерванного прогона (kill -9, обрыв связи).
# Удаляется ровно этот путь, без шаблонов; каталог снимка стенда не затрагивается. В матрице
# безопасно: go-suite ветви идёт после смоука и создаёт каталог заново.
#
# Хвосты логов в отчёте проходят rt_redact (адреса и токены скрыты).
#
# Код выхода: 0 — нет FAIL и XPASS, 3 — цель недоступна (reachable), иначе 1.

set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
# shellcheck disable=SC1091
. "$SCRIPT_DIR/lib.sh"

usage() {
  echo "usage: smoke.sh <id цели> <ожидаемая версия> [--no-observe | --observe-only] [--from-line <n> [--from-inode <i> [--from-fp <md5>]]]" >&2
  exit 2
}

[ $# -ge 2 ] || usage
ID=$1
EXPECT=$2
shift 2
FROM_LINE=""
FROM_INODE=""
FROM_FP=""
NO_OBSERVE=0
OBSERVE_ONLY=0
while [ $# -gt 0 ]; do
  case "$1" in
    --no-observe)
      NO_OBSERVE=1
      shift
      ;;
    --observe-only)
      OBSERVE_ONLY=1
      shift
      ;;
    --from-line)
      [ $# -ge 2 ] || usage
      FROM_LINE=$2
      case "$FROM_LINE" in
        '' | *[!0-9]*) usage ;;
      esac
      shift 2
      ;;
    --from-inode)
      [ $# -ge 2 ] || usage
      FROM_INODE=$2
      case "$FROM_INODE" in
        '' | *[!0-9]*) usage ;;
      esac
      shift 2
      ;;
    --from-fp)
      [ $# -ge 2 ] || usage
      FROM_FP=$2
      case "$FROM_FP" in
        '' | *[!0-9a-f]*) usage ;;
      esac
      shift 2
      ;;
    *) usage ;;
  esac
done
[ -z "$FROM_INODE" ] || [ -n "$FROM_LINE" ] || usage
[ -z "$FROM_FP" ] || [ -n "$FROM_INODE" ] || usage
[ "$NO_OBSERVE$OBSERVE_ONLY" != 11 ] || usage

cd "$(rt_repo_root)"
ROUTERS=$ID
export ROUTERS
rt_load_targets
rt_report_use
mkdir -p "$RT_REPORT/$ID"

ARCH=$(rt_get "$ID" ARCH)
TAB=$(printf '\t')
ESC=$(printf '\033')
WINDOW=${RT_SMOKE_WINDOW:-120}
LOG_PATH=/opt/var/log/xcp.log
KNOWN_FILE="$SCRIPT_DIR/known-failures"
# Часть наблюдения (--observe-only) идёт параллельно другим этапам ветви и пишет свои файлы.
SUF=""
[ "$OBSERVE_ONLY" != 1 ] || SUF="-observe"
BUF="$RT_REPORT/$ID/smoke${SUF}.buf"
: >"$BUF"
[ "$OBSERVE_ONLY" = 1 ] || rm -f "$RT_REPORT/$ID/core" "$RT_REPORT/$ID/core.detected"
UNREACH=0
# Проверки, которые выносит эта часть: метки известных падений других частей не оцениваются
# (иначе метка проверки окна дала бы XPASS в части без окна). Пусто — все проверки.
PART_CHECKS=""
if [ "$NO_OBSERVE" = 1 ]; then
  # reachable общая для обеих частей, метка smoke:reachable оценивается здесь
  PART_CHECKS="reachable kernel-running iptables-rules version xcp-pid api-version gzip-static api-me api-service-status gzip-json rt-env"
elif [ "$OBSERVE_ONLY" = 1 ]; then
  PART_CHECKS="kernel-restart log-panic log-error log-repeat"
fi

# Строка результата в буфер; в results.tsv она попадает через finalize (метки известных падений).
chk() {
  printf '%s\t%s\t%s\n' "$1" "$2" "$(printf '%s' "${3:-}" | tr '\t\n' '  ')" >>"$BUF"
}

# Проверки сжатия (gzip-static, gzip-json): ответы панели — во временных файлах $GZ.<имя>.h
# (заголовки) и $GZ.<имя>.b (тело) в каталоге отчёта цели; после проверки удаляются.
GZ="$RT_REPORT/$ID/.gz"
# gz_get <имя> <путь> [опции curl…] — GET <панель><путь> с ПК; печатает код ответа (000 — нет
# связи). Опции идут после общих: --max-time из них перекрывает общий предел.
gz_get() {
  _gn=$1
  _gp=$2
  shift 2
  curl -sk --connect-timeout 10 --max-time 30 "$@" -D "$GZ.$_gn.h" -o "$GZ.$_gn.b" -w '%{http_code}' "$url$_gp" || true
}
# gz_hdr <имя> <заголовок> — значение заголовка ответа (последнее вхождение) без CR и краевых пробелов.
gz_hdr() {
  { grep -i "^$2:" "$GZ.$1.h" 2>/dev/null || true; } | tail -n 1 | cut -d: -f2- | tr -d '\r' | sed 's/^ *//; s/ *$//'
}
# gz_size <имя> — размер тела в байтах (нет файла — 0).
gz_size() {
  if [ -f "$GZ.$1.b" ]; then wc -c <"$GZ.$1.b" | tr -d ' '; else echo 0; fi
}
# gz_same <сжатое имя> <несжатое имя> — код 0, если сжатое тело — целый gzip и распаковывается
# байт в байт в несжатое.
gz_same() {
  gzip -t "$GZ.$1.b" 2>/dev/null && gzip -dc "$GZ.$1.b" 2>/dev/null | cmp -s - "$GZ.$2.b"
}

# ssh с учётом потери связи: rc 3 -> FAIL reachable, остальное пропущено.
lost() {
  UNREACH=1
  chk FAIL reachable "нет связи по ssh"
  exit 3
}

# Итог: метки известных падений -> results.tsv, код выхода.
finalize() {
  _rc=$?
  trap - EXIT
  # Файл cookie остаётся, только если прогон прервали между входом и выходом из панели:
  # best-effort выход (лимит 20 сессий) и удаление файла на ПК.
  _jar="$RT_REPORT/$ID/.cookies"
  if [ -f "$_jar" ]; then
    if [ -n "${csrf:-}" ] && [ -n "${url:-}" ]; then
      curl -sk --connect-timeout 10 --max-time 20 -b "$_jar" -X POST -H "X-CSRF-Token: $csrf" -o /dev/null "$url/api/auth/logout" || true
    fi
    rm -f "$_jar"
  fi
  # временные ответы проверок сжатия (gzip-static, gzip-json), если прогон прервали посреди них
  rm -f "$RT_REPORT/$ID"/.gz.*
  if [ "$UNREACH" = 1 ]; then
    _unr="kernel-running iptables-rules version xcp-pid api-version gzip-static api-me api-service-status gzip-json rt-env kernel-restart log-panic log-error"
    [ "$OBSERVE_ONLY" != 1 ] || _unr="kernel-restart log-panic log-error"
    for _c in $_unr; do
      grep -q "^[A-Z]*${TAB}${_c}${TAB}" "$BUF" || chk SKIP "$_c" "нет связи"
    done
  fi
  _core="-"
  [ -f "$RT_REPORT/$ID/core" ] && _core=$(cat "$RT_REPORT/$ID/core")
  _lab="$RT_REPORT/$ID/smoke${SUF}.labels"
  : >"$_lab"
  if [ -f "$KNOWN_FILE" ]; then
    while IFS="$TAB" read -r _lchk _lsel _lslug || [ -n "$_lchk" ]; do
      case "$_lchk" in smoke:?*) ;; *) continue ;; esac
      [ -n "$_lsel" ] && [ -n "$_lslug" ] || continue
      rt_selector_match "$_lsel" "$ARCH" "$_core" || continue
      printf '%s\t%s\n' "${_lchk#smoke:}" "$_lslug" >>"$_lab"
    done <"$KNOWN_FILE"
  fi
  # FAIL, совпавший с применимой меткой (точно или по префиксу), -> KNOWN; метка без
  # совпавшего FAIL -> XPASS, но только если её проверка выполнилась и прошла (PASS самой
  # проверки — log-repeat для метки log-repeat:<сообщение> — или строки с префиксом метки),
  # как у меток reboot:* в run.sh.
  _fin="$RT_REPORT/$ID/smoke${SUF}.final"
  # Проверка не выполнялась — SKIP (нет связи, окно лога потеряно), строки нет совсем (нет файла
  # лога) или смоук прерван (код >= 128): XPASS по метке был бы ложным.
  _intr=0
  [ "$_rc" -lt 128 ] || _intr=1
  awk -F'\t' -v OFS='\t' -v lf="$_lab" -v part="$PART_CHECKS" -v intr="$_intr" '
    BEGIN { n = 0; np = split(part, pc, " ") }
    FILENAME == lf {
      # метка другой части смоука не оценивается: ни KNOWN, ни XPASS
      rel = (np == 0)
      for (j = 1; j <= np; j++)
        if (index(pc[j], $1) == 1 || index($1, pc[j]) == 1) rel = 1
      if (rel) { lp[n] = $1; ls[n] = $2; lb[n] = $1; sub(/:.*/, "", lb[n]); n++ }
      next
    }
    {
      st = $1; det = $3
      if (st == "PASS") {
        for (i = 0; i < n; i++)
          if ($2 == lb[i] || index($2, lp[i]) == 1) ok[i] = 1
      }
      if (st == "FAIL") {
        for (i = 0; i < n; i++) {
          if (index($2, lp[i]) == 1) {
            st = "KNOWN"; det = det " [известное падение: " ls[i] "]"; m[i] = 1; break
          }
        }
      }
      print st, $2, det
    }
    END {
      for (i = 0; i < n && !intr; i++)
        if (!m[i] && ok[i]) print "XPASS", "known:" lp[i], "метка больше не нужна: снять и закрыть todo " ls[i]
    }
  ' "$_lab" "$BUF" >"$_fin"
  while IFS="$TAB" read -r _st _chk _det || [ -n "$_st" ]; do
    rt_result "$ID" "$_st" "$_chk" "$_det"
  done <"$_fin"
  _bad=$(awk -F'\t' '$1 == "FAIL" || $1 == "XPASS" {n++} END {print n + 0}' "$_fin")
  if [ "$_rc" = 3 ]; then
    exit 3
  elif [ "$_rc" != 0 ] || [ "$_bad" != 0 ]; then
    exit 1
  fi
  exit 0
}
trap finalize EXIT
# Прерывание сигналом: finalize получает 130 и завершает с кодом 1 (прерванный смоук не зелёный);
# без обработчика EXIT-trap не выполнился бы.
trap 'exit 130' INT TERM HUP

# Проверки без окна (часть --observe-only их не выполняет).
if [ "$OBSERVE_ONLY" != 1 ]; then
  # --- kernel-running ----------------------------------------------------------
  rc=0
  out=$(rt_stage "$ID" smoke-kernel rt_ssh "$ID" 'rm -rf /tmp/xcp-rt /opt/tmp/xcp-rt /opt/tmp/xcp-rt-bin; /opt/sbin/xkeen -status 2>&1; echo "xray_pid=$(pidof xray | cut -d" " -f1)"; echo "mihomo_pid=$(pidof mihomo | cut -d" " -f1)"') || rc=$?
  [ "$rc" != 3 ] || lost
  clean=$(printf '%s\n' "$out" | sed "s/${ESC}\[[0-9;]*[A-Za-z]//g")
  xpid=$(printf '%s\n' "$clean" | sed -n 's/^xray_pid=//p')
  mpid=$(printf '%s\n' "$clean" | sed -n 's/^mihomo_pid=//p')
  run_line=$(printf '%s\n' "$clean" | grep 'запущен в режиме' | head -n 1 || true)
  mode=$(printf '%s' "$run_line" | sed -n 's/.*запущен в режиме *//p' | tr -d ' ')
  core=""
  case "$run_line" in
    *xray*) core=xray ;;
    *mihomo*) core=mihomo ;;
  esac
  if [ -z "$core" ]; then
    if [ -n "$xpid" ] && [ -z "$mpid" ]; then
      core=xray
    elif [ -n "$mpid" ] && [ -z "$xpid" ]; then
      core=mihomo
    fi
  fi
  [ -z "$core" ] || printf '%s\n' "$core" | tee "$RT_REPORT/$ID/core.detected" >"$RT_REPORT/$ID/core"
  core_pid=""
  case "$core" in
    xray) core_pid=$xpid ;;
    mihomo) core_pid=$mpid ;;
  esac
  if [ -n "$run_line" ] && [ -n "$core_pid" ]; then
    chk PASS kernel-running "$core запущен, режим $mode"
  else
    chk FAIL kernel-running "XKeen не сообщает о запущенном ядре или процесс ядра не найден (ядро ${core:--}, режим ${mode:--})"
  fi

  # --- iptables-rules ----------------------------------------------------------
  if [ -n "$run_line" ]; then
    # XKeen возвращает управление раньше, чем фоновый запуск поставил правила перехвата
    # (сразу после смены ядра правил ещё нет): проверка опрашивает роутер раз в
    # IPT_POLL с, но не дольше RT_SMOKE_IPT_WAIT (по умолчанию 120 с). Предел не зависит от
    # длины окна: короткое окно набора changed не сокращает ожидание правил (D-07, D-16).
    # Правил нет и по истечении предела — FAIL.
    IPT_POLL=3
    ipt_wait=${RT_SMOKE_IPT_WAIT:-120}
    [ "$ipt_wait" -gt 0 ] 2>/dev/null || ipt_wait=0
    ipt_t0=$(date +%s)
    while :; do
      rc=0
      # только -w без числа: iptables 1.4.21 не принимает -w 5
      out=$(rt_stage "$ID" smoke-iptables rt_ssh "$ID" 'echo "tproxy=$(iptables -w -t mangle -S 2>/dev/null | grep -c "xkeen.*-j TPROXY")"; echo "redirect=$(iptables -w -t nat -S 2>/dev/null | grep -c "xkeen.*-j REDIRECT")"') || rc=$?
      [ "$rc" != 3 ] || lost
      nt=$(printf '%s\n' "$out" | sed -n 's/^tproxy=//p')
      nr=$(printf '%s\n' "$out" | sed -n 's/^redirect=//p')
      nt=${nt:-0}
      nr=${nr:-0}
      ok=0
      case "$mode" in
        TProxy | tproxy) [ "$nt" -gt 0 ] && ok=1 ;;
        Redirect | redirect) [ "$nr" -gt 0 ] && ok=1 ;;
        Hybrid | hybrid) [ "$nt" -gt 0 ] && [ "$nr" -gt 0 ] && ok=1 ;;
        *) { [ "$nt" -gt 0 ] || [ "$nr" -gt 0 ]; } && ok=1 ;;
      esac
      [ "$ok" = 1 ] && break
      ipt_waited=$(($(date +%s) - ipt_t0))
      [ "$ipt_waited" -lt "$ipt_wait" ] || break
      sleep "$IPT_POLL"
    done
    ipt_waited=$(($(date +%s) - ipt_t0))
    ipt_note=""
    [ "$ipt_waited" -lt 2 ] || ipt_note=", ожидание ${ipt_waited} с"
    if [ "$ok" = 1 ]; then
      chk PASS iptables-rules "режим ${mode:--}: TPROXY $nt, REDIRECT $nr$ipt_note"
    else
      chk FAIL iptables-rules "режим ${mode:--}: правил XKeen TPROXY $nt, REDIRECT $nr — не хватает$ipt_note"
    fi
  else
    chk SKIP iptables-rules "XKeen не запущен"
  fi

  # --- version -----------------------------------------------------------------
  rc=0
  got=$(rt_stage "$ID" smoke-version rt_ssh "$ID" "/opt/sbin/xcp -v") || rc=$?
  [ "$rc" != 3 ] || lost
  if [ "$rc" != 0 ]; then
    chk FAIL version "xcp -v завершился с кодом $rc"
  elif [ "$got" = "$EXPECT" ]; then
    chk PASS version "$got"
    printf '%s\n' "$got" >"$RT_REPORT/$ID/xcp_version"
  else
    chk FAIL version "на цели $got, ожидалась $EXPECT"
    printf '%s\n' "$got" >"$RT_REPORT/$ID/xcp_version"
  fi

  # --- xcp-pid -----------------------------------------------------------------
  rc=0
  pids=$(rt_stage "$ID" smoke-pid rt_ssh "$ID" "pidof xcp") || rc=$?
  [ "$rc" != 3 ] || lost
  count=$(printf '%s' "$pids" | wc -w | tr -d ' ')
  if [ "$rc" = 0 ] && [ "$count" = 1 ]; then
    chk PASS xcp-pid "1 процесс"
  else
    chk FAIL xcp-pid "процессов xcp: $count"
  fi

  # --- api-version -------------------------------------------------------------
  url=$(rt_get "$ID" URL)
  t0=$(date +%s)
  # Панель после перезапуска xcp может ещё не слушать порт: до 30 с ждём любой ответ.
  code=000
  tries=0
  while [ "$tries" -lt 30 ]; do
    code=$(curl -sk --connect-timeout 5 --max-time 20 -o /dev/null -w '%{http_code}' "$url/api/version" || true)
    [ "$code" != 000 ] && [ -n "$code" ] && break
    tries=$((tries + 1))
    sleep 1
  done
  t1=$(date +%s)
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$ID" smoke-api "$((t1 - t0))" 0 "$t0" "${RT_CORE:--}" >>"$RT_REPORT/timings.tsv"
  if [ "$code" = 200 ]; then
    chk PASS api-version "http 200"
  elif [ "$code" = 000 ] || [ -z "$code" ]; then
    chk FAIL api-version "нет связи с панелью"
  else
    chk FAIL api-version "http $code"
  fi

  # --- gzip-static: сжатие встроенной статики (internal/server/static.go) ------
  # Ассет — первый assets/*.js из index.html больше gzipMinSize (1024 байта); имя с хэшем сборки.
  # В detail — только имена, размеры и тип: тела ответов в отчёт не пишутся.
  # Не проверяется на стенде (были в удалённых Go-тестах): отсутствующий файл не кэшируется
  # (`g.cache`), частичное тело не уходит при панике обработчика под GzipJSON, большой
  # не-JSON ответ API не сжимается — внешне эти места не наблюдаются.
  rm -f "$GZ".*
  gs_err=""
  gs_code=$(gz_get idx /)
  if [ "$gs_code" = 000 ] || [ -z "$gs_code" ]; then
    chk FAIL gzip-static "нет связи с панелью"
  else
    gs_idx_ct=$(gz_hdr idx content-type)
    case "$gs_code:$gs_idx_ct" in
      200:text/html*) ;;
      *) gs_err="$gs_err; GET /: http $gs_code, тип ${gs_idx_ct:--}, ожидалось 200 text/html" ;;
    esac
    gs_list=$({ grep -oE 'assets/[A-Za-z0-9._-]+\.js' "$GZ.idx.b" 2>/dev/null || true; } | awk '!s[$0]++' | head -n 40)
    gs_icon=$({ grep -oE 'icons/[A-Za-z0-9._-]+\.png' "$GZ.idx.b" 2>/dev/null || true; } | head -n 1)
    gs_asset=""
    gs_small=""
    gs_raw=0
    # Первый ассет больше порога идёт в основную проверку, первый не больше порога — в проверку
    # «малый не сжимается»; порядок в index.html не важен, цикл идёт, пока не найдены оба.
    for gs_a in $gs_list; do
      gs_c=$(gz_get raw "/$gs_a")
      gs_sz=$(gz_size raw)
      if [ "$gs_c" = 200 ] && [ "$gs_sz" -gt 1024 ]; then
        [ -n "$gs_asset" ] || gs_asset=$gs_a
      elif [ "$gs_c" = 200 ]; then
        [ -n "$gs_small" ] || gs_small=$gs_a
      fi
      if [ -n "$gs_asset" ] && [ -n "$gs_small" ]; then break; fi
    done
    # слот raw мог занять другой ассет: основной берётся заново
    if [ -n "$gs_asset" ]; then
      gs_c=$(gz_get raw "/$gs_asset")
      gs_raw=$(gz_size raw)
      [ "$gs_c" = 200 ] || gs_asset=""
    fi
    if [ -z "$gs_asset" ]; then
      gs_err="$gs_err; в index.html нет ассета assets/*.js больше 1024 байт (кандидатов: $(printf '%s\n' "$gs_list" | grep -c . || true))"
    else
      gs_raw_ce=$(gz_hdr raw content-encoding)
      gs_raw_ct=$(gz_hdr raw content-type)
      [ -z "$gs_raw_ce" ] || gs_err="$gs_err; без Accept-Encoding пришёл Content-Encoding: $gs_raw_ce"
      gs_c=$(gz_get gz "/$gs_asset" -H 'Accept-Encoding: gzip')
      gs_ce=$(gz_hdr gz content-encoding)
      gs_ct=$(gz_hdr gz content-type)
      gs_gz=$(gz_size gz)
      if [ "$gs_c" != 200 ] || [ "$gs_ce" != gzip ]; then
        gs_err="$gs_err; с Accept-Encoding: gzip http $gs_c, Content-Encoding ${gs_ce:--}, ожидалось 200 gzip"
      elif ! gz_same gz raw; then
        gs_err="$gs_err; сжатое тело ($gs_gz байт) не проходит gzip -t или не равно несжатому ($gs_raw байт)"
      fi
      [ "$gs_ct" = "$gs_raw_ct" ] || gs_err="$gs_err; тип сжатого ${gs_ct:--}, несжатого ${gs_raw_ct:--}"
      gs_c=$(gz_get q0 "/$gs_asset" -H 'Accept-Encoding: gzip;q=0')
      gs_ce=$(gz_hdr q0 content-encoding)
      [ "$gs_c" = 200 ] && [ -z "$gs_ce" ] || gs_err="$gs_err; с gzip;q=0 http $gs_c, Content-Encoding ${gs_ce:--}, ожидалось 200 без сжатия"
    fi
    # Постоянного маленького ассета у встроенной статики нет (имена с хэшем сборки, все
    # стабильные файлы больше порога), поэтому проверка идёт по первому подходящему кандидату
    # из index.html; если такого нет, деталь PASS прямо говорит, что проверка не выполнялась.
    gs_smallnote=", малого ассета нет — не проверено"
    if [ -n "$gs_small" ]; then
      gs_c=$(gz_get small "/$gs_small" -H 'Accept-Encoding: gzip')
      gs_ce=$(gz_hdr small content-encoding)
      if [ "$gs_c" = 200 ] && [ -z "$gs_ce" ]; then
        gs_smallnote=", ассет до 1024 байт"
      else
        gs_err="$gs_err; $gs_small (не больше 1024 байт): http $gs_c, Content-Encoding ${gs_ce:--}, ожидалось 200 без сжатия"
      fi
    fi
    gs_c=$(gz_get miss /assets/xcp-smoke-missing.js -H 'Accept-Encoding: gzip')
    gs_ce=$(gz_hdr miss content-encoding)
    [ "$gs_c" = 404 ] && [ -z "$gs_ce" ] || gs_err="$gs_err; отсутствующий ассет: http $gs_c, Content-Encoding ${gs_ce:--}, ожидалось 404 без сжатия"
    gs_png=""
    if [ -n "$gs_icon" ]; then
      gs_c=$(gz_get png "/$gs_icon" -H 'Accept-Encoding: gzip')
      gs_ce=$(gz_hdr png content-encoding)
      if [ "$gs_c" = 200 ] && [ -z "$gs_ce" ]; then
        gs_png=", PNG"
      else
        gs_err="$gs_err; $gs_icon: http $gs_c, Content-Encoding ${gs_ce:--}, ожидалось 200 без сжатия"
      fi
    fi
    if [ -z "$gs_err" ]; then
      chk PASS gzip-static "$gs_asset: $gs_raw -> $gs_gz байт, ${gs_raw_ct:--}; gzip;q=0, отсутствующий ассет$gs_png$gs_smallnote — без сжатия"
    else
      chk FAIL gzip-static "${gs_err#; }"
    fi
  fi
  rm -f "$GZ".*

  # --- api-me, api-service-status ----------------------------------------------
  # Вход с ПК: тело строится через JSON.stringify (пароль идёт через окружение и stdin,
  # в аргументы команд не попадает). Сессия закрывается выходом: лимит 20 сессий.
  jar="$RT_REPORT/$ID/.cookies"
  rm -f "$jar"
  # LOGIN_WAIT — сколько ждать ответа входа. Вход отвечает за доли секунды (около 0,4 с
  # на arm64, около 0,8 с на mipsle: bcrypt); запас нужен на загруженный после смены
  # ядра или записи на флешку стенд, но вход не ждёт записи файлов на носитель.
  LOGIN_WAIT=20
  t0=$(date +%s)
  body=$(RT_PW="$(rt_get "$ID" PASSWORD)" node -e 'process.stdout.write(JSON.stringify({ password: process.env.RT_PW }))' || true)
  lres=$(printf '%s' "$body" | curl -sk --connect-timeout 10 --max-time "$LOGIN_WAIT" -c "$jar" -H 'Content-Type: application/json' --data-binary @- -o /dev/null -w '%{http_code} %{time_total}' "$url/api/auth/login" || true)
  body=""
  lcode=${lres%% *}
  ltime=$(printf '%s' "${lres#* }" | awk '{ printf "%.1f", $1 }')
  ltime_s=$(printf '%s' "${lres#* }" | awk '{ printf "%d", $1 }')
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$ID" smoke-login "${ltime_s:-0}" 0 "$t0" "${RT_CORE:--}" >>"$RT_REPORT/timings.tsv"
  if [ "$lcode" = 200 ]; then
    me=$(curl -sk --connect-timeout 10 --max-time 20 -b "$jar" -w '\n%{http_code}' "$url/api/auth/me" || true)
    mecode=$(printf '%s\n' "$me" | tail -n 1)
    csrf=$(printf '%s\n' "$me" | sed -n 's/.*"csrf_token" *: *"\([^"]*\)".*/\1/p' | head -n 1)
    if [ "$mecode" = 200 ]; then
      chk PASS api-me "вход и GET /api/auth/me: http 200, вход ${ltime:--} с"
    else
      chk FAIL api-me "GET /api/auth/me: http ${mecode:--}"
    fi
    sscode=$(curl -sk --connect-timeout 10 --max-time 30 -b "$jar" -o /dev/null -w '%{http_code}' "$url/api/service/status" || true)
    if [ "$sscode" = 200 ]; then
      chk PASS api-service-status "http 200"
    else
      chk FAIL api-service-status "GET /api/service/status: http ${sscode:--}"
    fi
    # --- gzip-json: сжатие JSON API (internal/middleware/gzip.go), в сессии до выхода ----
    # Большой ответ — /api/assets/definition: встроенное определение ассетов (около 22 КБ),
    # копия на диске дополняется встроенными провайдерами правил — больше gzipJSONMinSize
    # (1400 байт) на любом стенде. Маленький — /api/version, поток — /api/update/events.
    rm -f "$GZ".*
    gj_err=""
    gj_c=$(gz_get jraw /api/assets/definition -b "$jar")
    if [ "$gj_c" = 000 ] || [ -z "$gj_c" ]; then
      chk FAIL gzip-json "нет связи с панелью"
    else
      gj_raw=$(gz_size jraw)
      gj_raw_ce=$(gz_hdr jraw content-encoding)
      if [ "$gj_c" != 200 ]; then
        gj_err="$gj_err; /api/assets/definition без Accept-Encoding: http $gj_c"
      elif [ "$gj_raw" -le 1400 ]; then
        gj_err="$gj_err; /api/assets/definition $gj_raw байт — не больше порога 1400, проверка сжатия не годится"
      fi
      [ -z "$gj_raw_ce" ] || gj_err="$gj_err; /api/assets/definition без Accept-Encoding пришёл Content-Encoding: $gj_raw_ce"
      gj_c=$(gz_get jgz /api/assets/definition -b "$jar" -H 'Accept-Encoding: gzip')
      gj_ce=$(gz_hdr jgz content-encoding)
      gj_ct=$(gz_hdr jgz content-type)
      gj_gz=$(gz_size jgz)
      if [ "$gj_c" != 200 ] || [ "$gj_ce" != gzip ]; then
        gj_err="$gj_err; /api/assets/definition с Accept-Encoding: gzip http $gj_c, Content-Encoding ${gj_ce:--}, ожидалось 200 gzip"
      elif ! gz_same jgz jraw; then
        gj_err="$gj_err; сжатый JSON ($gj_gz байт) не проходит gzip -t или не равен несжатому ($gj_raw байт)"
      fi
      case "$gj_ct" in
        application/json*) ;;
        *) gj_err="$gj_err; тип сжатого JSON ${gj_ct:--}" ;;
      esac
      gj_c=$(gz_get ver /api/version -H 'Accept-Encoding: gzip')
      gj_ce=$(gz_hdr ver content-encoding)
      gj_ver=$(gz_size ver)
      [ "$gj_c" = 200 ] && [ -z "$gj_ce" ] || gj_err="$gj_err; /api/version ($gj_ver байт): http $gj_c, Content-Encoding ${gj_ce:--}, ожидалось 200 без сжатия"
      # Поток не заканчивается сам: curl обрывает его по --max-time (код 28 — не провал),
      # заголовки к этому времени уже в файле.
      gz_get sse /api/update/events -b "$jar" -H 'Accept-Encoding: gzip' --max-time 3 >/dev/null
      gj_sc=$({ head -n 1 "$GZ.sse.h" 2>/dev/null || true; } | awk '{ print $2 }')
      gj_st=$(gz_hdr sse content-type)
      gj_ce=$(gz_hdr sse content-encoding)
      case "${gj_sc:-000}:$gj_st" in
        200:text/event-stream*) [ -z "$gj_ce" ] || gj_err="$gj_err; поток /api/update/events сжат: Content-Encoding $gj_ce" ;;
        *) gj_err="$gj_err; поток /api/update/events: http ${gj_sc:-000}, тип ${gj_st:--}, ожидалось 200 text/event-stream" ;;
      esac
      if [ -z "$gj_err" ]; then
        chk PASS gzip-json "/api/assets/definition: $gj_raw -> $gj_gz байт; /api/version ($gj_ver байт) и text/event-stream — без сжатия"
      else
        chk FAIL gzip-json "${gj_err#; }"
      fi
    fi
    rm -f "$GZ".*
    curl -sk --connect-timeout 10 --max-time 20 -b "$jar" -X POST -H "X-CSRF-Token: $csrf" -o /dev/null "$url/api/auth/logout" || true
  else
    if [ "$lcode" = 000 ] || [ -z "$lcode" ]; then
      # Вход не ответил: отличить зависший вход (панель отвечает, носитель занят) от
      # недоступной панели. Состояние носителя и загрузка читаются одним вызовом ssh.
      rc=0
      stand=$(rt_ssh "$ID" "grep -E '^(Dirty|Writeback):' /proc/meminfo; cat /proc/loadavg") || rc=$?
      [ "$rc" != 3 ] || lost
      dirty=$(printf '%s\n' "$stand" | awk '$1 == "Dirty:" { print $2 }')
      wback=$(printf '%s\n' "$stand" | awk '$1 == "Writeback:" { print $2 }')
      load=$(printf '%s\n' "$stand" | awk 'NF >= 3 && $1 !~ /:$/ { print $1, $2, $3 }')
      vres=$(curl -sk --connect-timeout 5 --max-time 10 -o /dev/null -w '%{http_code} %{time_total}' "$url/api/version" || true)
      vcode=${vres%% *}
      vtime=$(printf '%s' "${vres#* }" | awk '{ printf "%.1f", $1 }')
      chk FAIL api-me "вход не ответил за $LOGIN_WAIT с; панель: /api/version http ${vcode:--} за ${vtime:--} с; носитель: Dirty ${dirty:--} КБ, Writeback ${wback:--} КБ; loadavg ${load:--}"
    else
      chk FAIL api-me "вход не удался: http ${lcode:--} за ${ltime:--} с"
    fi
    chk SKIP api-service-status "нет сессии"
    chk SKIP gzip-json "нет сессии"
  fi
  rm -f "$jar"
  t1=$(date +%s)
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$ID" smoke-api-session "$((t1 - t0))" 0 "$t0" "${RT_CORE:--}" >>"$RT_REPORT/timings.tsv"

  # --- rt-env: блок сокращённых сроков и строки xcp-rt: журнала (D-23) ---------------------------
  # Одна команда ssh: строки блока (сценарий status из lib.sh, префикс blk:), строки xcp-rt: после
  # последнего баннера старта по xcp.log.2, .1 и xcp.log подряд (префикс log:); если таких строк нет —
  # печатает ли их эта сборка вообще (bin:1|0, поиск строки формата в бинарнике).
  rte_status=$(rt_rtenv_script status)
  RTE_LOG=$(
    cat <<'EOF'
L=/opt/var/log/xcp.log
lg=$(for f in "$L.2" "$L.1" "$L"; do [ ! -f "$f" ] || cat "$f"; done |
  tr -d '\000' |
  grep -E 'XKeen Control Panel v.* starting\.\.\.|xcp-rt:' |
  awk '/XKeen Control Panel v.* starting\.\.\./ { n = 0; next } { n++; a[n] = $0 } END { for (i = 1; i <= n; i++) print "log:" a[i] }')
[ -z "$lg" ] || printf '%s\n' "$lg"
if [ -z "$lg" ]; then
  if grep -q 'xcp-rt: ' /opt/sbin/xcp 2>/dev/null; then echo bin:1; else echo bin:0; fi
fi
EOF
  )
  rc=0
  out=$(rt_stage "$ID" smoke-rtenv rt_ssh "$ID" "( $rte_status ) | sed 's/^/blk:/'; $RTE_LOG") || rc=$?
  [ "$rc" != 3 ] || lost
  rte_blk=$(printf '%s\n' "$out" | sed -n 's/^blk://p' | grep -vx 'absent' || true)
  rte_vars=$(printf '%s\n' "$rte_blk" | grep -E '^XCP_RT_[A-Z0-9_]+=' || true)
  rte_log=$(printf '%s\n' "$out" | sed -n 's/^log://p' | rt_redact)
  rte_bin=$(printf '%s\n' "$out" | sed -n 's/^bin://p' | head -n 1)
  rte_vlist=$(printf '%s\n' "$rte_vars" | tr '\n' ' ' | sed 's/ *$//')
  rte_lines=$(printf '%s\n' "$rte_log" | sed 's/.*xcp-rt: */xcp-rt: /' | cut -c1-120 | tr '\n' '|' | sed 's/|*$//')
  if [ "$rc" != 0 ]; then
    chk FAIL rt-env "проверка блока xcp-rt не выполнилась (код ssh $rc)"
  elif [ "${RT_EXPECT_RT_ENV:-0}" = 1 ]; then
    # Сверка полноты блока xcp-rt со всей таблицей RT_RTENV_VALUES (из lib.sh):
    # паника go test -timeout посреди RealTime-теста может оставить xcp.env без части строк.
    rte_absent=""
    for rte_w in $RT_RTENV_VALUES; do
      printf '%s\n' "$rte_vars" | grep -qxF "$rte_w" || rte_absent="$rte_absent $rte_w"
    done
    # Подтверждение — только строка принятого значения с тем же числом, что в таблице
    # («xcp-rt: <имя>=<секунды> (по умолчанию …)», rtenv.Var.Parse). Строка «… отклонено: …»
    # значит, что панель работает на сроке по умолчанию: это FAIL с текстом строки, не PASS.
    rte_miss=""
    rte_rej=""
    for rte_kv in $RT_RTENV_VALUES; do
      rte_n=${rte_kv%%=*}
      rte_v=${rte_kv#*=}
      if printf '%s\n' "$rte_log" | grep -qE "xcp-rt: ${rte_n}=.* отклонено"; then
        rte_rej="$rte_rej $rte_n"
        continue
      fi
      case "$rte_v" in
        '' | *[!0-9]*)
          rte_miss="$rte_miss $rte_n"
          continue
          ;;
      esac
      printf '%s\n' "$rte_log" | grep -qE "xcp-rt: ${rte_n}=${rte_v} \\(" || rte_miss="$rte_miss $rte_n"
    done
    if [ -z "$rte_blk" ]; then
      chk FAIL rt-env "прогон записал блок xcp-rt, а в xcp.env его нет"
    elif [ -z "$rte_vars" ]; then
      chk FAIL rt-env "блок xcp-rt в xcp.env без переменных"
    elif [ -n "$rte_absent" ]; then
      chk FAIL rt-env "блок xcp-rt неполный или отличается от RT_RTENV_VALUES: нет$rte_absent (в файле: ${rte_vlist:-пусто})"
    elif [ -n "$rte_rej" ]; then
      rte_rlines=$(printf '%s\n' "$rte_log" | grep -E "xcp-rt: XCP_RT_[A-Z0-9_]+=.* отклонено" |
        sed 's/.*xcp-rt: */xcp-rt: /' | cut -c1-160 | tr '\n' '|' | sed 's/|*$//')
      chk FAIL rt-env "блок: $rte_vlist; панель отклонила значения, сроки по умолчанию:$rte_rej; журнал: $rte_rlines"
    elif [ -z "$rte_miss" ]; then
      chk PASS rt-env "блок: $rte_vlist; журнал: $rte_lines"
    elif [ -z "$rte_log" ] && [ "$rte_bin" = 0 ]; then
      chk PASS rt-env "блок: $rte_vlist; сборка строк xcp-rt: не печатает (до чтения XCP_RT_*), сроки по умолчанию"
    else
      chk FAIL rt-env "блок: $rte_vlist; нет строки xcp-rt: после баннера старта для:$rte_miss"
    fi
  else
    if [ -n "$rte_blk" ]; then
      chk FAIL rt-env "в xcp.env остался блок xcp-rt (прерванный прогон?): ${rte_vlist:-без переменных}"
    elif [ -n "$rte_log" ]; then
      chk FAIL rt-env "блока нет, но в журнале после баннера старта есть строки xcp-rt: $rte_lines"
    else
      chk PASS rt-env "блока xcp-rt нет, строк xcp-rt: после баннера старта нет"
    fi
  fi
fi

# Часть без окна на этом заканчивается: kernel-restart и правила логов выносит --observe-only.
[ "$NO_OBSERVE" != 1 ] || exit 0

# Часть наблюдения берёт ядро, обнаруженное частью проверок (<отчёт>/<id>/core.detected): файл
# core после неё подменён ядром ветви и не говорит, запущено ли оно на самом деле.
if [ "$OBSERVE_ONLY" = 1 ]; then
  core=""
  [ ! -f "$RT_REPORT/$ID/core.detected" ] || core=$(cat "$RT_REPORT/$ID/core.detected")
  [ "$core" != "-" ] || core=""
fi

# --- kernel-restart: PID ядра в начале и конце окна ----------------------------
if [ -z "$core" ]; then
  chk SKIP kernel-restart "активное ядро не определено"
elif [ "$WINDOW" -le 0 ] 2>/dev/null; then
  chk SKIP kernel-restart "окно наблюдения отключено (RT_SMOKE_WINDOW=0)"
else
  # XKeen после запуска или переключения ядра на медленном устройстве заменяет процесс
  # и выходит на рабочее состояние не сразу: окно начинается, когда у ядра один и тот же
  # единственный PID продержался 30 с (не дольше 120 с; не дождались — окно покажет).
  rc=0
  rt_stage "$ID" smoke-settle rt_ssh "$ID" "i=0; last=; same=0; while [ \$i -lt 120 ]; do p=\$(pidof $core); case \"\$p\" in ''|*' '*) last=; same=0 ;; *) if [ \"\$p\" = \"\$last\" ]; then same=\$((same + 5)); else last=\$p; same=0; fi ;; esac; [ \$same -ge 30 ] && break; sleep 5; i=\$((i + 5)); done" || rc=$?
  [ "$rc" != 3 ] || lost
  rc=0
  p0=$(rt_ssh "$ID" "pidof $core") || rc=$?
  [ "$rc" != 3 ] || lost
  rt_stage "$ID" smoke-window sleep "$WINDOW"
  rc=0
  p1=$(rt_ssh "$ID" "pidof $core") || rc=$?
  [ "$rc" != 3 ] || lost
  # Перезапуск — ни один PID начала окна не дожил до конца. Рядом с ядром бывают
  # короткие вспомогательные запуски бинарника с тем же именем (версия, проверка
  # конфига): лишний PID в одном из замеров перезапуском не считается (прогон
  # 20261015-015433-24d29880: было '9748 9176', стало '9176').
  kept=""
  for _p in $p0; do
    case " $p1 " in *" $_p "*) kept=$_p ;; esac
  done
  if [ -n "$kept" ] && [ "$p0" = "$p1" ]; then
    chk PASS kernel-restart "PID $core не менялся за $WINDOW с"
  elif [ -n "$kept" ]; then
    chk PASS kernel-restart "PID $core $kept не менялся за $WINDOW с; рядом короткий процесс: было '$p0', стало '$p1'"
  else
    chk FAIL kernel-restart "PID $core за $WINDOW с: было '${p0:--}', стало '${p1:--}' — перезапуск без команды"
  fi
fi

# --- правила логов xcp.log -----------------------------------------------------
# Хвост после последнего баннера (или после строки --from-line) забирается одним
# вызовом и сразу проходит rt_redact; анализ идёт по обезличенному файлу.
tail_file="$RT_REPORT/$ID/xcp-log-tail.txt"
REMOTE_LOG='
L=/opt/var/log/xcp.log
[ -f "$L" ] || exit 9
from=${1:-}
ino=${2:-}
fp=${3:-}
lost=XCP_RT_LOG_WINDOW_LOST
if [ -z "$from" ]; then
  from=$(grep -n "XKeen Control Panel v.* starting\.\.\." "$L" | tail -n 1 | cut -d: -f1)
  from=${from:-0}
  sed -n "$((from + 1)),\$p" "$L"
  exit 0
fi
if [ -z "$ino" ]; then
  # номер строки без inode: файл не ротировался, если в нём не меньше запомненных строк
  n=$(wc -l <"$L")
  if [ "$n" -lt "$from" ]; then
    echo "$lost"
    exit 0
  fi
  sed -n "$((from + 1)),\$p" "$L"
  exit 0
fi
# файл ветви — среди текущего и двух предыдущих по ротации; ищется по inode
found=""
for f in "$L" "$L.1" "$L.2"; do
  [ -f "$f" ] || continue
  set -- $(ls -i "$f")
  if [ "$1" = "$ino" ]; then
    found=$f
    break
  fi
done
if [ -z "$found" ]; then
  echo "$lost"
  exit 0
fi
# Файл читается одним открытием (дескриптор 3): первая строка для отпечатка, остальное —
# для подсчёта и хвоста. Два открытия по пути дали бы хвост другого файла, если ротация
# случится между ними.
exec 3<"$found"
off=0
if [ "$from" -gt 0 ]; then
  IFS= read -r first <&3 || first=""
  if [ -n "$fp" ]; then
    sum=$(printf "%s\n" "$first" | md5sum | cut -c1-32)
    if [ "$sum" != "$fp" ]; then
      # inode тот же, файл другой: номер достался новому xcp.log после ротации
      echo "$lost"
      exit 0
    fi
  fi
  off=1
fi
awk -v from="$from" -v off="$off" -v lost="$lost" "NR + off > from { print } END { if (NR + off < from) print lost }" <&3
# более новые файлы целиком, в хронологическом порядке (от большего суффикса к текущему)
case "$found" in
  "$L.2") newer="$L.1 $L" ;;
  "$L.1") newer="$L" ;;
  *) newer="" ;;
esac
for f in $newer; do
  [ -f "$f" ] && cat "$f"
done
exit 0
'
rc=0
printf '%s\n' "$REMOTE_LOG" | RT_SSH_STDIN=1 rt_ssh "$ID" "sh -s -- $FROM_LINE $FROM_INODE $FROM_FP" 2>/dev/null | rt_redact >"$tail_file" || rc=$?
# rc здесь — код rt_redact; кода ssh в POSIX sh не получить, поэтому отсутствие
# лога определяется по пустому файлу и повторной проверкой наличия файла.
if [ -s "$tail_file" ] && grep -qx XCP_RT_LOG_WINDOW_LOST "$tail_file"; then
  # Файл ветви найти нельзя (ротирован дважды, усечён, inode не найден): строки ветви
  # потеряны, поэтому PASS по неполному хвосту недопустим (D-34).
  _why="xcp.log ротирован или усечён за ветвь: окно ветви не восстановлено"
  chk FAIL log-error "$_why"
  chk SKIP log-panic "$_why"
  chk SKIP log-repeat "$_why"
elif [ ! -s "$tail_file" ]; then
  rc=0
  rt_ssh "$ID" "[ -f $LOG_PATH ]" || rc=$?
  [ "$rc" != 3 ] || lost
  if [ "$rc" != 0 ]; then
    chk FAIL log-panic "нет файла $LOG_PATH"
    chk FAIL log-error "нет файла $LOG_PATH"
  else
    if [ -n "$FROM_LINE" ]; then
      _none="после строки ветви новых строк нет"
    else
      _none="после баннера запуска строк нет"
    fi
    chk PASS log-panic "$_none"
    chk PASS log-error "$_none"
    chk PASS log-repeat "$_none"
  fi
else
  lines=$(wc -l <"$tail_file" | tr -d ' ')
  pan=$(grep -i 'panic' "$tail_file" | head -n 3 | cut -c1-200 | tr '\n' '|' || true)
  if [ -z "$pan" ]; then
    chk PASS log-panic "строк проверено: $lines, panic нет"
  else
    chk FAIL log-panic "panic в xcp.log: $pan"
  fi
  err=$(grep -E '(^|[^A-Za-z])ERROR([^A-Za-z]|$)|(^|[^A-Za-z])[Ff][Aa][Tt][Aa][Ll]([^A-Za-z]|$)' "$tail_file" | head -n 3 | cut -c1-200 | tr '\n' '|' || true)
  if [ -z "$err" ]; then
    chk PASS log-error "строк проверено: $lines, ERROR и fatal нет"
  else
    chk FAIL log-error "ERROR или fatal в xcp.log: $err"
  fi
  # Повторы: нормализация (метка времени убрана, числа -> 0, адреса/hex/uuid -> маски),
  # строка «[dedup] ... repeated N time(s)» засчитывается предыдущему сообщению.
  reps=$(awk -v core="$core" '
    function days(y, m, d) {
      if (m <= 2) { y--; m += 12 }
      return 365 * y + int(y / 4) - int(y / 100) + int(y / 400) + int((153 * (m - 3) + 2) / 5) + d
    }
    {
      if (match($0, /^[0-9][0-9][0-9][0-9]\/[0-9][0-9]\/[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9] /)) {
        ts = days(substr($0, 1, 4) + 0, substr($0, 6, 2) + 0, substr($0, 9, 2) + 0) * 86400 + substr($0, 12, 2) * 3600 + substr($0, 15, 2) * 60 + substr($0, 18, 2)
        if (first == "") first = ts
        last = ts
        msg = substr($0, 21)
      } else {
        msg = $0
      }
      if (msg ~ /^\[dedup\] previous message repeated [0-9]+ time\(s\)/) {
        s = msg
        sub(/^\[dedup\] previous message repeated /, "", s)
        sub(/ .*/, "", s)
        if (prev != "") cnt[prev] += s + 0
        next
      }
      # собственный вход и выход смоука (и проверочных прогонов) — не повтор сообщения продукта
      if (msg ~ /^\[auth\] (login ok|logout) / || msg ~ /^(POST|GET) \/api\/auth\/(login|logout|me) /) {
        prev = ""
        next
      }
      # Успешное чтение в журнале доступа (GET|HEAD /api/... с ответом 1xx-3xx) не считается:
      # такие строки пишутся для потоков, закрытых переходом между страницами, и для медленных
      # успешных чтений обхода страниц, идущего параллельно окну. В простое без браузера их
      # нет, поэтому обнаружение повторов сообщений служб и ошибок не теряется. Ответы 4xx/5xx
      # и любые POST считаются, как раньше.
      if (msg ~ /^(GET|HEAD) \/api\/[^ ]+ [1-3][0-9][0-9] /) {
        prev = ""
        next
      }
      # При ядре Xray открытые страницы раз в несколько секунд опрашивают источники Mihomo:
      # трафик получает 409, список провайдеров пишет отладочную строку о недоступном
      # Clash API. Обход страниц идёт параллельно окну, поэтому эти опросы попадают в журнал.
      # Исключены только эти две строки и только при ядре Xray: при Mihomo они означают
      # дефект (гейт ядра отвечает 409 работающему Mihomo, панель потеряла Clash API).
      # Остальные 4xx/5xx и любые POST считаются, как раньше.
      if (core == "xray" && (msg ~ /^GET \/api\/traffic\/(stats|alerts) 409 / || msg ~ /^\[ProxyProviders\] Debug: Clash API unreachable \(Mihomo is not running\)$/)) {
        prev = ""
        next
      }
      gsub(/\t/, " ", msg)
      gsub(/[0-9a-fA-F]+-[0-9a-fA-F]+-[0-9a-fA-F]+-[0-9a-fA-F]+-[0-9a-fA-F]+/, "<uuid>", msg)
      gsub(/[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+(:[0-9]+)?/, "<ip>", msg)
      gsub(/[0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F]+/, "<hex>", msg)
      gsub(/[0-9]+/, "0", msg)
      cnt[msg]++
      prev = msg
    }
    END {
      span = last - first
      if (span < 60) span = 60
      for (k in cnt)
        if (cnt[k] >= 3 && cnt[k] * 60 > span)
          printf "%d\t%d\t%s\n", cnt[k], span, k
    }
  ' "$tail_file" | sort -rn | head -n 20)
  if [ -z "$reps" ]; then
    chk PASS log-repeat "сообщений, повторяющихся чаще раза в минуту, нет"
  else
    printf '%s\n' "$reps" | while IFS="$TAB" read -r rcnt rspan rmsg; do
      chk FAIL "log-repeat:$(printf '%s' "$rmsg" | cut -c1-40)" "повторов $rcnt за $rspan с: $(printf '%s' "$rmsg" | cut -c1-120)"
    done
  fi
fi
exit 0

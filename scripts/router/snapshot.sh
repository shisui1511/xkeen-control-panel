#!/bin/sh
# scripts/router/snapshot.sh — снимок, восстановление и сверка состояния роутера.
#
# Выполняется НА УСТРОЙСТВЕ (POSIX sh, busybox ash/Entware). lib.sh копирует файл
# в /opt/tmp/xcp-rt-snap/ и вызывает подкоманды по ssh. Содержимое конфигов в
# вывод не печатается — только пути, md5 и счётчики.
#
# Подкоманды:
#   preflight   GNU tar на месте (выход 5), нет окна cron xkeen -ug (выход 6),
#               нет снимка незавершённого прогона (выход 7)
#   snapshot    остановить xcp, снять архив и md5 (до трёх попыток), записать
#               версии, активное ядро и флаг прошивки opkg dns-override, запустить xcp
#   restore     вернуть файлы, ядро и dns-override к снимку со строгой сверкой (выход 4 —
#               не удалось); если файлы ядра и активное ядро равны снимку, ядро не
#               перезапускается: возвращаются только файлы панели; dns-override — последним
#   verify      сверка с снимком (файлы, версии, ядро, dns-override): 0 — равно, 1 — расхождение
#   classify    только чтение: пути со stdin → «класс <TAB> путь», класс — panel,
#               core-runtime или core (тот же классификатор, что в restore); для разбора
#               расхождений на стенде, снимок не нужен и не меняется
#   cleanup     убрать снимок (после успешной сверки)
#   status      версии, активное ядро, процессы, dns-override, proxy_dns, есть ли снимок
#
# Восстановление удаляет файлы только внутри /opt и только из фиксированного списка
# SNAP_PATHS; всё вне /opt не затрагивается. Исключение — флаг opkg dns-override
# прошивки: он возвращается командой ndmc в running-config, сохранённая конфигурация
# прошивки не меняется.

PATH=/opt/sbin:/opt/bin:/opt/usr/sbin:/opt/usr/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
umask 077

D=/opt/tmp/xcp-rt-snap
BASE=$D/baseline
WORK=$D/work
XKEEN=/opt/sbin/xkeen
INITD_XCP=/opt/etc/init.d/S99xcp
TAR=/opt/bin/tar
FIND=/opt/bin/find
TAB=$(printf '\t')
ESC=$(printf '\033')

SNAP_PATHS="/opt/etc/xray /opt/etc/mihomo /opt/etc/xkeen /opt/etc/xcp /opt/etc/init.d /opt/etc/ndm /opt/sbin/xray /opt/sbin/mihomo /opt/sbin/xkeen /opt/sbin/.xkeen /opt/sbin/xcp /opt/var/spool/cron/crontabs"

# Бинарники из архива исключены: в снимке на них жёсткие ссылки ($BASE/bin, тот же раздел),
# архив остаётся маленьким, а запись на флешку — короткой. Замена файла переименованием
# оставляет ссылке прежнее содержимое; запись «на месте» ловится сверкой md5 при восстановлении.
BIN_PATHS="/opt/sbin/xray /opt/sbin/mihomo /opt/sbin/xcp"

mkdir -p "$WORK" 2>/dev/null
chmod 700 "$D" 2>/dev/null

say() { printf '%s\n' "$*"; }
strip_ansi() { sed "s/${ESC}\[[0-9;]*[A-Za-z]//g"; }

# ---------- перечисление и md5 ----------

existing_paths() {
  for p in $SNAP_PATHS; do
    if [ -e "$p" ] || [ -L "$p" ]; then say "$p"; fi
  done
}

list_files() {
  for p in $(existing_paths); do
    "$FIND" "$p" ! -path '/opt/etc/xcp/backup/xcp.bak.*' \( -type f -o -type l \) -print
  done | LC_ALL=C sort
}

list_dirs() {
  for p in $(existing_paths); do
    "$FIND" "$p" ! -path '/opt/etc/xcp/backup/xcp.bak.*' -type d -print
  done | LC_ALL=C sort
}

hash_of() {
  if [ -L "$1" ]; then
    say "L:$(readlink "$1")"
  else
    md5sum "$1" 2>/dev/null | cut -d' ' -f1
  fi
}

# md5 (или L:<цель ссылки>) для путей со stdin: путь <TAB> хеш
md5_list() {
  while IFS= read -r p; do
    printf '%s\t%s\n' "$p" "$(hash_of "$p")"
  done
}

make_md5() {
  list_files | md5_list
}

# Сигнатура файлов (путь, размер, время изменения): дешёвая проверка, что файлы не
# менялись, пока шёл tar (md5 считается один раз, а не до и после).
make_sig() {
  for p in $(existing_paths); do
    "$FIND" "$p" ! -path '/opt/etc/xcp/backup/xcp.bak.*' \( -type f -o -type l \) -printf '%p\t%s\t%T@\n'
  done | LC_ALL=C sort
}

# сравнение текущего списка (файл $1) с базовым: строки CHANGED/EXTRA/MISSING <TAB> путь
diff_state() {
  awk -F'\t' '
    NR==FNR { b[$1]=$2; next }
    { c[$1]=$2
      if (!($1 in b)) print "EXTRA\t" $1
      else if (b[$1] != $2) print "CHANGED\t" $1 }
    END { for (k in b) if (!(k in c)) print "MISSING\t" k }
  ' "$BASE/md5.txt" "$1" | LC_ALL=C sort
}

# изменчивые файлы: меняются сами (ядро, панель, cron xkeen -ug), на код verify не влияют
is_volatile() {
  case "$1" in
    /opt/etc/xkeen/.last_policy_mark | /opt/etc/xkeen/ipset/* | /opt/etc/mihomo/cache.db) return 0 ;;
    /opt/etc/xray/*.dat | /opt/etc/xray/*.mmdb | /opt/etc/xray/*.metadb) return 0 ;;
    /opt/etc/mihomo/*.dat | /opt/etc/mihomo/*.mmdb | /opt/etc/mihomo/*.metadb) return 0 ;;
    /opt/etc/xray/configs/04_outbounds.sub_*.tail.json | /opt/etc/xray/configs/04_outbounds.zz_xcp_*) return 0 ;;
    /opt/etc/xcp/*) return 0 ;;
    # хук iptables XKeen перегенерируется при каждом старте ядра; на время записи рядом
    # лежит временный файл proxy.sh.tmp.<pid>
    /opt/etc/ndm/netfilter.d/proxy.sh | /opt/etc/ndm/netfilter.d/proxy.sh.tmp.*) return 0 ;;
  esac
  return 1
}

# разбор diff_state ($1) на $WORK/diff.nonvol и $WORK/diff.vol
split_diff() {
  : >"$WORK/diff.nonvol"
  : >"$WORK/diff.vol"
  diff_state "$1" | while IFS="$TAB" read -r kind path; do
    if is_volatile "$path"; then
      printf '%s\t%s\n' "$kind" "$path" >>"$WORK/diff.vol"
    else
      printf '%s\t%s\n' "$kind" "$path" >>"$WORK/diff.nonvol"
    fi
  done
}

# Файлы панели: восстановление возвращает их без перезапуска ядра
is_panel_path() {
  case "$1" in
    /opt/etc/xcp/* | /opt/sbin/xcp | /opt/etc/init.d/S99xcp | /opt/var/spool/cron/crontabs/*) return 0 ;;
  esac
  return 1
}

# Изменчивые файлы работы ядра: меняются при его старте и кэшировании, на сверку не влияют.
# Конфиги ядра (04_outbounds.zz_xcp_*, *.sub_*.tail.json) сюда НЕ входят: их расхождение
# требует перезапуска ядра.
is_core_runtime() {
  case "$1" in
    /opt/etc/xkeen/.last_policy_mark | /opt/etc/xkeen/ipset/* | /opt/etc/mihomo/cache.db) return 0 ;;
    /opt/etc/xray/*.dat | /opt/etc/xray/*.mmdb | /opt/etc/xray/*.metadb) return 0 ;;
    /opt/etc/mihomo/*.dat | /opt/etc/mihomo/*.mmdb | /opt/etc/mihomo/*.metadb) return 0 ;;
    /opt/etc/ndm/netfilter.d/proxy.sh | /opt/etc/ndm/netfilter.d/proxy.sh.tmp.*) return 0 ;;
  esac
  return 1
}

# Данные ядра внутри класса core-runtime: геоданные и списки ipset тесты способны удалить или
# подменить (страница DAT, обновление списков). Быстрый путь возвращает их из архива без
# перезапуска ядра. cache.db, .last_policy_mark и proxy.sh меняются сами при работе ядра и
# сюда не входят.
is_core_data() {
  case "$1" in
    /opt/etc/xkeen/ipset/*) return 0 ;;
    /opt/etc/xray/*.dat | /opt/etc/xray/*.mmdb | /opt/etc/xray/*.metadb) return 0 ;;
    /opt/etc/mihomo/*.dat | /opt/etc/mihomo/*.mmdb | /opt/etc/mihomo/*.metadb) return 0 ;;
  esac
  return 1
}

# класс пути в PCLASS: panel, core-runtime или core (всё остальное в SNAP_PATHS)
classify_path() {
  if is_panel_path "$1"; then
    PCLASS=panel
  elif is_core_runtime "$1"; then
    PCLASS=core-runtime
  else
    PCLASS=core
  fi
}

# разбор строк «вид <TAB> путь» из файла $1 по классам: $WORK/diff.panel, diff.corert, diff.core
split_classes() {
  : >"$WORK/diff.panel"
  : >"$WORK/diff.corert"
  : >"$WORK/diff.core"
  while IFS="$TAB" read -r kind path; do
    [ -n "$path" ] || continue
    classify_path "$path"
    case "$PCLASS" in
      panel) f=diff.panel ;;
      core-runtime) f=diff.corert ;;
      *) f=diff.core ;;
    esac
    printf '%s\t%s\n' "$kind" "$path" >>"$WORK/$f"
  done <"$1"
}

# Каталоги, расходящиеся со снимком: лишние ($WORK/dirs.extra) и пропавшие ($WORK/dirs.missing).
# CDIRS — сколько из них вне панели (такие требуют пути с перезапуском ядра).
core_dirs_diff() {
  list_dirs | grep -vxFf "$BASE/dirs.txt" >"$WORK/dirs.extra"
  while IFS= read -r d; do
    [ -d "$d" ] || printf '%s\n' "$d"
  done <"$BASE/dirs.txt" >"$WORK/dirs.missing"
  CDIRS=0
  for f in dirs.extra dirs.missing; do
    while IFS= read -r d; do
      is_panel_path "$d" || CDIRS=$((CDIRS + 1))
    done <"$WORK/$f"
  done
}

# ---------- версии, ядро, xcp ----------

# Версия бинарника, только если это ELF: файл без заголовка не выполняем (на
# повреждённом бинарнике sh принял бы его за скрипт).
bin_ver() {
  b=$1
  shift
  [ -x "$b" ] || { say "нет"; return 0; }
  # od -c (без -An: в busybox его нет): первая строка «0000000 177 E L F»
  if [ "$(head -c 4 "$b" 2>/dev/null | od -c | sed -n '1s/^[0-9]* *//p' | tr -d ' ')" != '177ELF' ]; then
    say "не ELF"
    return 0
  fi
  "$b" "$@" 2>/dev/null | head -1
}

versions_now() {
  say "xray=$(bin_ver /opt/sbin/xray version)"
  say "mihomo=$(bin_ver /opt/sbin/mihomo -v)"
  say "xkeen=$(grep '^xkeen_current_version=' /opt/sbin/.xkeen/01_info/01_info_variable.sh 2>/dev/null | head -1 | cut -d'"' -f2)"
  say "xcp=$(/opt/sbin/xcp -v 2>/dev/null | head -1)"
}

active_core() {
  x=$(pidof xray 2>/dev/null | cut -d' ' -f1)
  m=$(pidof mihomo 2>/dev/null | cut -d' ' -f1)
  if [ -n "$x" ] && [ -n "$m" ]; then
    say both
  elif [ -n "$x" ]; then
    say xray
  elif [ -n "$m" ]; then
    say mihomo
  else
    say none
  fi
}

base_core() { grep '^core=' "$BASE/kernel.txt" | head -1 | cut -d= -f2; }

# ---------- прошивка: opkg dns-override ----------

# Флаг прошивки лежит вне /opt и вне SNAP_PATHS: тест перехвата DNS, упавший посреди
# сценария, оставил бы стенд без DNS. Команды ndmc — только константные строки; снимок
# читает и возвращает только running-config, сохранённую конфигурацию прошивки не трогает.

# on — в running-config есть строка «opkg dns-override» или «dns-override» внутри
# раздела opkg (без «no»; те же две формы читает панель), off — нет;
# na — на устройстве нет ndmc; err — ndmc не ответил
fw_override_now() {
  command -v ndmc >/dev/null 2>&1 || { say na; return 0; }
  fw_cfg=$(ndmc -c "show running-config" 2>/dev/null | tr -d '\r')
  if [ -z "$fw_cfg" ]; then
    say err
  elif printf '%s\n' "$fw_cfg" | grep -Eq '^[[:space:]]*(opkg[[:space:]]+)?dns-override[[:space:]]*$'; then
    say on
  else
    say off
  fi
}

# включить (on) или выключить (off) override и дождаться нужного значения до 30 с
fw_override_set() {
  case "$1" in
    on) ndmc -c "opkg dns-override" >/dev/null 2>&1 ;;
    off) ndmc -c "no opkg dns-override" >/dev/null 2>&1 ;;
    *) return 1 ;;
  esac
  fw_i=0
  while [ "$(fw_override_now)" != "$1" ]; do
    fw_i=$((fw_i + 1))
    [ "$fw_i" -ge 30 ] && return 1
    sleep 1
  done
  return 0
}

# proxy_dns из init-скрипта XKeen — разбор тот же, что у панели (IsDNSProxyingEnabled):
# строки-комментарии пропускаются, ключ и значение без пробелов и кавычек; on — хотя бы
# одна строка proxy_dns=on, off — строка есть, но не on, unknown — нет файла или строки
proxy_dns_now() {
  [ -f /opt/etc/init.d/S05xkeen ] || { say unknown; return 0; }
  awk '
    { l = $0; gsub(/\r/, "", l); sub(/^[ \t]+/, "", l); sub(/[ \t]+$/, "", l) }
    l ~ /^#/ { next }
    index(l, "proxy_dns") && index(l, "=") {
      k = substr(l, 1, index(l, "=") - 1); v = substr(l, index(l, "=") + 1)
      sub(/[ \t]+$/, "", k); sub(/^[ \t]+/, "", v)
      gsub(/^["\047]+/, "", v); gsub(/["\047]+$/, "", v)
      if (k == "proxy_dns") { found = 1; if (v == "on") on = 1 }
    }
    END { if (on) print "on"; else if (found) print "off"; else print "unknown" }
  ' /opt/etc/init.d/S05xkeen
}

# значение из строки dns_override=… файла снимка firmware.txt
base_fw() { grep '^dns_override=' "$BASE/firmware.txt" 2>/dev/null | head -1 | cut -d= -f2; }

# Возврат override к снимку. Вызывается после возврата файлов и ядра: ядро уже на файлах
# снимка и отпустило :53, прошивка снова его занимает. Выход 1 — не удалось.
restore_fw() {
  if [ ! -f "$BASE/firmware.txt" ]; then
    say "прошивка: в снимке нет firmware.txt (снимок прежнего формата) — dns-override не возвращаю"
    return 0
  fi
  fw_want=$(base_fw)
  case "$fw_want" in
    on | off) ;;
    *)
      say "прошивка: dns-override в снимке $fw_want — не возвращаю"
      return 0
      ;;
  esac
  fw_now=$(fw_override_now)
  if [ "$fw_now" = "$fw_want" ]; then
    say "прошивка: dns-override $fw_now — совпадает со снимком"
    return 0
  fi
  if ! fw_override_set "$fw_want"; then
    say "ОШИБКА: прошивка: dns-override $(fw_override_now), вернуть к $fw_want за 30 с не удалось"
    return 1
  fi
  say "прошивка: dns-override возвращён к $fw_want"
}

# Возврат файлов или ядра не удался: если в снимке DNS был у прошивки, а override включён,
# DNS возвращается прошивке всё равно — иначе стенд остался бы без DNS. Включать override
# при сбое не безопасно (ядро могло не подняться), поэтому только в сторону off.
release_fw_on_fail() {
  [ -f "$BASE/firmware.txt" ] || return 0
  [ "$(base_fw)" = off ] || return 0
  [ "$(fw_override_now)" = on ] || return 0
  if fw_override_set off; then
    say "прошивка: возврат не удался, dns-override выключен — DNS у прошивки, как в снимке"
  else
    say "ОШИБКА: прошивка: возврат не удался, и dns-override выключить не удалось"
  fi
}

wait_core_gone() {
  i=0
  while [ -n "$(pidof xray 2>/dev/null)$(pidof mihomo 2>/dev/null)" ]; do
    i=$((i + 1))
    [ "$i" -ge 30 ] && return 1
    sleep 1
  done
  return 0
}

wait_core_up() {
  i=0
  while [ -z "$(pidof "$1" 2>/dev/null)" ]; do
    i=$((i + 1))
    [ "$i" -ge 120 ] && return 1
    sleep 1
  done
  return 0
}

# Ядро после xkeen -start должно продержаться с одним и тем же PID 30 с: XKeen на медленном
# устройстве поднимает процесс, заменяет его и только потом выходит на рабочее состояние.
# Если ядро исчезло и не вернулось за 40 с, запуск повторяется один раз.
wait_core_stable() {
  core=$1
  last=""
  same=0
  gone=0
  retried=0
  t=0
  while [ "$t" -lt 240 ]; do
    p=$(pidof "$core" 2>/dev/null | cut -d' ' -f1)
    if [ -n "$p" ]; then
      gone=0
      if [ "$p" = "$last" ]; then
        same=$((same + 5))
      else
        last=$p
        same=0
      fi
      [ "$same" -ge 30 ] && return 0
    else
      last=""
      same=0
      gone=$((gone + 5))
      if [ "$gone" -ge 40 ] && [ "$retried" = 0 ]; then
        say "ядро $core пропало после запуска — повторяю xkeen -start"
        "$XKEEN" -start >/dev/null 2>&1
        retried=1
      fi
    fi
    sleep 5
    t=$((t + 5))
  done
  return 1
}

# ---------- xcp ----------

stop_xcp() {
  if ! pidof xcp >/dev/null 2>&1; then
    say "xcp уже остановлен"
    return 0
  fi
  "$INITD_XCP" stop >/dev/null 2>&1
  i=0
  while pidof xcp >/dev/null 2>&1; do
    i=$((i + 1))
    [ "$i" -ge 15 ] && break
    sleep 1
  done
  if pidof xcp >/dev/null 2>&1; then
    kill $(pidof xcp) 2>/dev/null
    i=0
    while pidof xcp >/dev/null 2>&1; do
      i=$((i + 1))
      if [ "$i" -ge 15 ]; then
        kill -9 $(pidof xcp) 2>/dev/null
        sleep 1
        break
      fi
      sleep 1
    done
  fi
  if pidof xcp >/dev/null 2>&1; then
    say "ОШИБКА: xcp не остановился"
    return 1
  fi
  say "xcp остановлен"
}

start_xcp() {
  if pidof xcp >/dev/null 2>&1; then
    say "xcp уже запущен"
  else
    "$INITD_XCP" start >/dev/null 2>&1
  fi
  i=0
  while ! pidof xcp >/dev/null 2>&1; do
    i=$((i + 1))
    if [ "$i" -ge 10 ]; then
      say "ОШИБКА: xcp не запустился"
      return 1
    fi
    sleep 1
  done
  # процесс уже есть, но панель ещё может не слушать порт: ждём ответа на loopback
  # (без ошибки: если curl или порта нет, смоук проверит панель сам)
  if command -v curl >/dev/null 2>&1; then
    i=0
    while ! curl -s -o /dev/null --max-time 2 http://127.0.0.1:8091/api/version 2>/dev/null; do
      i=$((i + 1))
      [ "$i" -ge 30 ] && break
      sleep 1
    done
  fi
  got=$(/opt/sbin/xcp -v 2>/dev/null | head -1)
  if [ -f "$BASE/versions.txt" ]; then
    want=$(grep '^xcp=' "$BASE/versions.txt" | head -1 | cut -d= -f2-)
    if [ "$got" != "$want" ]; then
      say "ОШИБКА: версия xcp $got, в снимке $want"
      return 1
    fi
  fi
  say "xcp запущен, версия $got"
}

# Бинарник из жёсткой ссылки снимка: копия рядом и переименование; содержимое ссылки
# сверяется с md5 снимка (запись «на месте» испортила бы и ссылку — тогда восстановить нечем).
restore_bin() {
  src="$BASE/bin/$(basename "$1")"
  want=$(grep "^$1$TAB" "$BASE/md5.txt" | head -1 | cut -f2)
  [ -f "$src" ] && [ "$(hash_of "$src")" = "$want" ] || return 1
  cp -p "$src" "$1.xcprt" && mv -f "$1.xcprt" "$1"
}

# ---------- подкоманды ----------

cmd_preflight() {
  # tar с режимом создания нужен только GNU: busybox tar создавать архивы не умеет,
  # и снимок без этой проверки дал бы ложный успех.
  if ! "$TAR" --version 2>/dev/null | grep -q GNU; then
    say "нужен GNU tar (opkg install tar): $TAR не GNU"
    return 5
  fi
  hhmm=$(date +%H%M)
  if [ "$hhmm" -ge 0520 ] && [ "$hhmm" -le 0545 ]; then
    say "время роутера $hhmm — окно cron xkeen -ug (05:30), подождите до 05:45"
    return 6
  fi
  if [ -f "$BASE/complete" ]; then
    say "остался снимок незавершённого прогона ($BASE): выполните restore или cleanup"
    return 7
  fi
  say "preflight: GNU tar есть, время роутера $(date +%H:%M), окно cron вне"
}

cmd_snapshot() {
  rm -rf "$BASE"
  mkdir -p "$BASE"
  chmod 700 "$BASE"
  xcp_was=no
  pidof xcp >/dev/null 2>&1 && xcp_was=yes
  if [ "$xcp_was" = yes ]; then
    stop_xcp || return 1
  fi

  # исключения tar: резервные копии самообновления xcp и бинарники, взятые жёсткой ссылкой
  mkdir -p "$BASE/bin"
  printf '%s\n' 'opt/etc/xcp/backup/xcp.bak.*' >"$WORK/tar.exclude"
  : >"$BASE/bin.list"
  for b in $BIN_PATHS; do
    [ -f "$b" ] && [ ! -L "$b" ] || continue
    if ln "$b" "$BASE/bin/$(basename "$b")" 2>/dev/null; then
      printf '%s\n' "$b" >>"$BASE/bin.list"
      printf '%s\n' "${b#/}" >>"$WORK/tar.exclude"
    fi
  done

  ok=0
  try=0
  while [ "$try" -lt 3 ]; do
    try=$((try + 1))
    make_sig >"$WORK/sig.before"
    list_dirs >"$BASE/dirs.txt"
    rm -f "$BASE/baseline.tar.gz"
    GZIP=-1 "$TAR" -C / -czpf "$BASE/baseline.tar.gz" -X "$WORK/tar.exclude" $(existing_paths | sed 's#^/##') 2>"$WORK/tar.err"
    if [ ! -s "$BASE/baseline.tar.gz" ]; then
      say "ОШИБКА: tar не создал baseline.tar.gz:"
      head -5 "$WORK/tar.err"
      rm -rf "$BASE"
      [ "$xcp_was" = yes ] && start_xcp
      return 1
    fi
    make_sig >"$WORK/sig.after"
    if cmp -s "$WORK/sig.before" "$WORK/sig.after"; then
      cut -f1 "$WORK/sig.after" >"$BASE/files.txt"
      md5_list <"$BASE/files.txt" >"$BASE/md5.txt"
      ok=1
      break
    fi
    say "файлы менялись во время снимка, попытка $try"
    sleep 2
  done
  if [ "$ok" != 1 ]; then
    say "ОШИБКА: не удалось снять стабильный снимок"
    rm -rf "$BASE"
    [ "$xcp_was" = yes ] && start_xcp
    return 1
  fi

  versions_now >"$BASE/versions.txt"
  {
    say "core=$(active_core)"
    say "xcp=$xcp_was"
    say "xkeen=$("$XKEEN" -status 2>/dev/null | strip_ansi | head -1 | tr -s ' ')"
  } >"$BASE/kernel.txt"
  # состояние прошивки: dns_override=on|off|na|err (xcp уже остановлен и флаг не меняет)
  say "dns_override=$(fw_override_now)" >"$BASE/firmware.txt"
  chmod 600 "$BASE"/* 2>/dev/null
  : >"$BASE/complete"

  if [ "$xcp_was" = yes ]; then
    start_xcp || return 1
  fi
  say "снимок: файлов $(wc -l <"$BASE/files.txt"), каталогов $(wc -l <"$BASE/dirs.txt"), tar $(du -k "$BASE/baseline.tar.gz" | cut -f1) КБ"
  cat "$BASE/versions.txt" "$BASE/kernel.txt" "$BASE/firmware.txt"
}

# Возврат: файлы и ядро (restore_state), затем override прошивки. При отказе возврата
# DNS всё равно отдаётся прошивке, если так было в снимке (release_fw_on_fail).
cmd_restore() {
  restore_state
  rrc=$?
  [ "$rrc" = 0 ] || release_fw_on_fail
  return $rrc
}

restore_state() {
  [ -f "$BASE/complete" ] || { say "ОШИБКА: нет завершённого снимка"; return 4; }
  n=$(wc -l <"$BASE/files.txt" 2>/dev/null || echo 0)
  [ "$n" -ge 10 ] || { say "ОШИБКА: files.txt слишком короткий ($n строк)"; return 4; }
  [ -f "$BASE/baseline.tar.gz" ] || { say "ОШИБКА: нет baseline.tar.gz"; return 4; }

  want_core=$(base_core)
  want_xcp=no
  grep -q '^xcp=yes' "$BASE/kernel.txt" && want_xcp=yes

  # панель пишет в свои файлы и перезапускает ядро — останавливаем её первой
  stop_xcp || return 4

  make_md5 >"$WORK/md5.now"
  diff_state "$WORK/md5.now" >"$WORK/diff.all"
  diffs=$(wc -l <"$WORK/diff.all")
  split_classes "$WORK/diff.all"
  cnt_panel=$(wc -l <"$WORK/diff.panel")
  cnt_core=$(wc -l <"$WORK/diff.core")
  cnt_rt=$(wc -l <"$WORK/diff.corert")
  cur_core=$(active_core)
  breakdown="restore: расхождений $diffs (панель $cnt_panel, ядро $cnt_core, изменчивые ядра $cnt_rt), ядро сейчас $cur_core, нужно $want_core"

  # быстрый путь: файлы ядра и активное ядро равны снимку — расходятся только файлы панели
  # и изменчивые файлы работы ядра (D-15)
  fast=no
  if [ "$diffs" != 0 ] && [ "$cnt_core" = 0 ] && [ "$cur_core" = "$want_core" ]; then
    core_dirs_diff
    if [ "$CDIRS" = 0 ]; then
      fast=yes
    else
      say "restore: каталогов вне панели расходится со снимком: $CDIRS"
    fi
  fi

  if [ "$diffs" = 0 ] && [ "$cur_core" = "$want_core" ]; then
    say "$breakdown"
    say "restore: изменений нет, ядро $want_core — ядро не трогаю"
  elif [ "$fast" = yes ]; then
    say "$breakdown"
    say "restore: файлы ядра и ядро равны снимку — ядро не перезапускаю"

    # лишние файлы панели — только под /opt (EXTRA уже отобраны по SNAP_PATHS)
    while IFS="$TAB" read -r kind path; do
      [ "$kind" = EXTRA ] || continue
      case "$path" in /opt/*) rm -f "$path" ;; esac
    done <"$WORK/diff.panel"
    LC_ALL=C sort -r "$WORK/dirs.extra" | while IFS= read -r d; do
      case "$d" in /opt/*) rmdir "$d" 2>/dev/null ;; esac
    done

    # изменённые и пропавшие файлы панели: бинарник — из жёсткой ссылки снимка, остальное из архива
    : >"$WORK/restore.list"
    while IFS="$TAB" read -r kind path; do
      case "$kind" in
        CHANGED | MISSING)
          if grep -qxF "$path" "$BASE/bin.list" 2>/dev/null; then
            restore_bin "$path" || say "ОШИБКА: бинарник $path не восстановлен"
          else
            printf '%s\n' "${path#/}" >>"$WORK/restore.list"
          fi
          ;;
      esac
    done <"$WORK/diff.panel"
    # данные ядра (геоданные, ipset): изменённые и пропавшие — из архива, лишние — удалить;
    # остальные изменчивые файлы работы ядра не трогаем
    while IFS="$TAB" read -r kind path; do
      is_core_data "$path" || continue
      case "$kind" in
        CHANGED | MISSING) printf '%s\n' "${path#/}" >>"$WORK/restore.list" ;;
        EXTRA) case "$path" in /opt/*) rm -f "$path" ;; esac ;;
      esac
    done <"$WORK/diff.corert"
    while IFS= read -r d; do
      printf '%s\n' "${d#/}"
    done <"$WORK/dirs.missing" >>"$WORK/restore.list"
    if [ -s "$WORK/restore.list" ]; then
      say "restore: из архива извлекаю $(wc -l <"$WORK/restore.list") путей"
      "$TAR" -C / --no-recursion -xpzf "$BASE/baseline.tar.gz" -T "$WORK/restore.list" 2>"$WORK/untar.err" || {
        say "ОШИБКА: распаковка tar не удалась"
        head -5 "$WORK/untar.err"
        return 4
      }
    fi

    # строгая сверка: вне изменчивых файлов ядра расхождений быть не должно
    make_md5 >"$WORK/md5.now"
    diff_state "$WORK/md5.now" >"$WORK/diff.all"
    split_classes "$WORK/diff.all"
    left_panel=$(wc -l <"$WORK/diff.panel")
    left_core=$(wc -l <"$WORK/diff.core")
    left_data=0
    while IFS="$TAB" read -r kind path; do
      is_core_data "$path" && left_data=$((left_data + 1))
    done <"$WORK/diff.corert"
    if [ "$left_panel" != 0 ] || [ "$left_core" != 0 ] || [ "$left_data" != 0 ]; then
      say "ОШИБКА: после восстановления расхождений вне изменчивых файлов ядра: панель $left_panel, ядро $left_core, данные ядра $left_data"
      cat "$WORK/diff.panel" "$WORK/diff.core" "$WORK/diff.corert" | head -20
      return 4
    fi
    left_dirs=$(list_dirs | grep -cvxFf "$BASE/dirs.txt")
    [ "$left_dirs" = 0 ] || { say "ОШИБКА: остались лишние каталоги: $left_dirs"; return 4; }
    say "restore: файлы совпадают со снимком (изменчивые ядра не в счёт), ядро не перезапускалось"
  else
    say "$breakdown"
    "$XKEEN" -stop >/dev/null 2>&1
    if ! wait_core_gone; then
      say "ОШИБКА: ядро не остановилось после xkeen -stop (kill по pidof не применяю)"
      return 4
    fi
    make_md5 >"$WORK/md5.now"

    # лишние файлы — только внутри SNAP_PATHS (список построен по ним), только вне files.txt
    # и только под /opt
    diff_state "$WORK/md5.now" | while IFS="$TAB" read -r kind path; do
      [ "$kind" = EXTRA ] || continue
      case "$path" in /opt/*) rm -f "$path" ;; esac
    done
    list_dirs | grep -vxFf "$BASE/dirs.txt" | LC_ALL=C sort -r | while IFS= read -r d; do
      case "$d" in /opt/*) rmdir "$d" 2>/dev/null ;; esac
    done

    # из архива берём только изменённые и пропавшие файлы и пропавшие каталоги: запись
    # всего архива на диск роутера занимает минуты, а остальное и так равно снимку
    : >"$WORK/restore.list"
    diff_state "$WORK/md5.now" | while IFS="$TAB" read -r kind path; do
      case "$kind" in
        CHANGED | MISSING)
          if grep -qxF "$path" "$BASE/bin.list" 2>/dev/null; then
            restore_bin "$path" || say "ОШИБКА: бинарник $path не восстановлен"
          else
            printf '%s\n' "${path#/}" >>"$WORK/restore.list"
          fi
          ;;
      esac
    done
    while IFS= read -r d; do
      [ -d "$d" ] || printf '%s\n' "${d#/}"
    done <"$BASE/dirs.txt" >>"$WORK/restore.list"
    if [ -s "$WORK/restore.list" ]; then
      say "restore: из архива извлекаю $(wc -l <"$WORK/restore.list") путей"
      "$TAR" -C / --no-recursion -xpzf "$BASE/baseline.tar.gz" -T "$WORK/restore.list" 2>"$WORK/untar.err" || {
        say "ОШИБКА: распаковка tar не удалась"
        head -5 "$WORK/untar.err"
        return 4
      }
    fi

    make_md5 >"$WORK/md5.now"
    left=$(diff_state "$WORK/md5.now" | wc -l)
    if [ "$left" != 0 ]; then
      say "ОШИБКА: после восстановления расхождений: $left (ядро не запускаю)"
      diff_state "$WORK/md5.now" | head -20
      return 4
    fi
    left_dirs=$(list_dirs | grep -cvxFf "$BASE/dirs.txt")
    [ "$left_dirs" = 0 ] || { say "ОШИБКА: остались лишние каталоги: $left_dirs"; return 4; }
    say "restore: файлы совпадают со снимком"

    case "$want_core" in
      xray | mihomo)
        "$XKEEN" -start >/dev/null 2>&1
        if ! wait_core_up "$want_core"; then
          say "ОШИБКА: ядро $want_core не поднялось за 120 с"
          return 4
        fi
        if ! wait_core_stable "$want_core"; then
          say "ОШИБКА: ядро $want_core не держится после запуска"
          return 4
        fi
        say "restore: ядро $want_core запущено"
        ;;
      *) say "restore: в снимке ядро не было запущено — не запускаю" ;;
    esac
  fi

  rm -f "$WORK/diff.all" "$WORK/diff.panel" "$WORK/diff.corert" "$WORK/diff.core" "$WORK/dirs.extra" "$WORK/dirs.missing"

  # прошивка — последней: файлы и ядро уже как в снимке, ядро отпустило :53; панель ещё
  # остановлена и override не перехватит
  restore_fw || return 4

  if [ "$want_xcp" = yes ]; then
    start_xcp || return 4
  fi
}

cmd_verify() {
  [ -f "$BASE/complete" ] || { say "ОШИБКА: нет завершённого снимка"; return 1; }
  rc=0
  make_md5 >"$WORK/md5.now"
  split_diff "$WORK/md5.now"
  if [ -s "$WORK/diff.nonvol" ]; then
    say "ОШИБКА: неизменчивые файлы отличаются от снимка:"
    head -30 "$WORK/diff.nonvol"
    rc=1
  else
    say "md5 неизменчивых файлов: совпадают, лишних и пропавших нет"
  fi
  versions_now >"$WORK/ver.now"
  if cmp -s "$BASE/versions.txt" "$WORK/ver.now"; then
    say "версии: совпадают"
  else
    say "ОШИБКА: версии отличаются:"
    diff "$BASE/versions.txt" "$WORK/ver.now"
    rc=1
  fi
  if [ "$(active_core)" = "$(base_core)" ]; then
    say "активное ядро: $(active_core) — совпадает"
  else
    say "ОШИБКА: активное ядро $(active_core), в снимке $(base_core)"
    rc=1
  fi
  if grep -q '^xcp=yes' "$BASE/kernel.txt"; then
    if pidof xcp >/dev/null 2>&1; then
      want=$(grep '^xcp=' "$BASE/versions.txt" | head -1 | cut -d= -f2-)
      got=$(/opt/sbin/xcp -v 2>/dev/null | head -1)
      if [ "$got" = "$want" ]; then
        say "xcp: запущен, версия $got"
      else
        say "ОШИБКА: версия xcp $got, в снимке $want"
        rc=1
      fi
    else
      say "ОШИБКА: xcp не запущен"
      rc=1
    fi
  fi
  if [ -f "$BASE/firmware.txt" ]; then
    fw_now=$(fw_override_now)
    fw_want=$(base_fw)
    if [ "$fw_now" = "$fw_want" ]; then
      say "прошивка: dns-override $fw_now — совпадает"
    else
      say "ОШИБКА: dns-override $fw_now, в снимке $fw_want"
      rc=1
    fi
  else
    say "прошивка: в снимке нет firmware.txt (снимок прежнего формата) — dns-override не сверяю"
  fi
  if [ -s "$WORK/diff.vol" ]; then
    say "изменены после запуска (изменчивые, на код не влияют): $(wc -l <"$WORK/diff.vol")"
  fi
  say "verify: код $rc"
  rm -f "$WORK/md5.now" "$WORK/diff.nonvol" "$WORK/diff.vol" "$WORK/ver.now"
  return $rc
}

cmd_classify() {
  while IFS= read -r p; do
    [ -n "$p" ] || continue
    classify_path "$p"
    printf '%s\t%s\n' "$PCLASS" "$p"
  done
}

cmd_cleanup() {
  rm -rf "$BASE" "$WORK"
  say "снимок удалён"
}

# Быстрое лечение ключевых инвариантов между ветвями ядер и перед confirm без перезапуска ядра:
# возвращает пропавший xcp.yaml, поднимает упавший xcp, убирает «припаркованные» тестовые профили
# Mihomo (если панель не владеет Mihomo, но config.yaml пропал или остался симлинком на тестовый файл).
cmd_heal() {
  [ -f "$BASE/complete" ] || return 0
  healed=0
  if [ ! -f /opt/etc/xcp/xcp.yaml ] && grep -qxF '/opt/etc/xcp/xcp.yaml' "$BASE/files.txt" 2>/dev/null; then
    if "$TAR" -C / --no-recursion -xpzf "$BASE/baseline.tar.gz" opt/etc/xcp/xcp.yaml 2>/dev/null; then
      say "heal: восстановлен /opt/etc/xcp/xcp.yaml"
      stop_xcp >/dev/null 2>&1 || true
      start_xcp >/dev/null 2>&1 || true
      healed=$((healed + 1))
    fi
  elif grep -q '^xcp=yes' "$BASE/kernel.txt" 2>/dev/null && ! pidof xcp >/dev/null 2>&1; then
    say "heal: повторный запуск xcp"
    start_xcp >/dev/null 2>&1 || true
    healed=$((healed + 1))
  fi
  cur_m=$(readlink /opt/etc/mihomo/config.yaml 2>/dev/null || true)
  case "$cur_m" in
    *profiles/xcp-main.yaml) ;;
    *)
      base_m=$(awk -F'\t' '$1 == "/opt/etc/mihomo/config.yaml" {print $2; exit}' "$BASE/md5.txt" 2>/dev/null || true)
      if [ -n "$base_m" ]; then
        now_m=$(hash_of /opt/etc/mihomo/config.yaml 2>/dev/null || true)
        if [ ! -e /opt/etc/mihomo/config.yaml ] || { [ -L /opt/etc/mihomo/config.yaml ] && [ "$now_m" != "$base_m" ]; }; then
          rm -f /opt/etc/mihomo/config.yaml
          if "$TAR" -C / --no-recursion -xpzf "$BASE/baseline.tar.gz" opt/etc/mihomo/config.yaml 2>/dev/null; then
            say "heal: восстановлен /opt/etc/mihomo/config.yaml"
            healed=$((healed + 1))
          fi
        fi
      fi
      for pf in /opt/etc/mihomo/profiles/rt*.yaml; do
        [ -e "$pf" ] || continue
        if ! grep -qxF "$pf" "$BASE/files.txt" 2>/dev/null; then
          rm -f "$pf"
          healed=$((healed + 1))
        fi
      done
      ;;
  esac
  say "heal: исправлений $healed"
  return 0
}

cmd_status() {
  versions_now
  say "core=$(active_core)"
  say "dns_override=$(fw_override_now)"
  say "proxy_dns=$(proxy_dns_now)"
  say "xcp_pid=$(pidof xcp 2>/dev/null)"
  say "time=$(date +%H:%M:%S)"
  if [ -f "$BASE/complete" ]; then
    say "baseline=есть ($(wc -l <"$BASE/files.txt") файлов)"
  else
    say "baseline=нет"
  fi
}

cmd=${1:-}
case "$cmd" in
  preflight) cmd_preflight ;;
  snapshot) cmd_snapshot ;;
  restore) cmd_restore ;;
  verify) cmd_verify ;;
  heal) cmd_heal ;;
  classify) cmd_classify ;;
  cleanup) cmd_cleanup ;;
  status) cmd_status ;;
  *)
    say "usage: snapshot.sh preflight|snapshot|restore|verify|heal|classify|cleanup|status"
    exit 2
    ;;
esac
rc=$?
# пустой рабочий каталог после команды не оставляем (cleanup удаляет его целиком)
rmdir "$WORK" 2>/dev/null
exit $rc

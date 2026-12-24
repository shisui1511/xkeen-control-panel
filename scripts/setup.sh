#!/bin/sh

REPO="shisui1511/xkeen-control-panel"
BINARY="${XCP_BINARY:-xcp}"
INSTALL_DIR="${XCP_INSTALL_DIR:-/opt/etc/xcp}"
BIN_PATH="${XCP_BIN_PATH:-/opt/sbin/xcp}"
INIT_SCRIPT="${XCP_INIT_SCRIPT:-/opt/etc/init.d/S99xcp}"
# Устройство управляющего терминала; переопределяется в тестах (несуществующий
# путь — терминала нет, файл с ответами — интерактивный сценарий)
TTY_DEV="${XCP_TTY_DEV:-/dev/tty}"
DEFAULT_PORT=8090

# Цвета
GREEN='\033[32m'
RED='\033[31m'
YELLOW='\033[33m'
CYAN='\033[36m'
BOLD='\033[1m'
NC='\033[0m'

info()  { printf "${CYAN}ℹ  %s${NC}\n" "$1"; }
ok()    { printf "${GREEN}✅ %s${NC}\n" "$1"; }
warn()  { printf "${YELLOW}⚠  %s${NC}\n" "$1"; }
error() { printf "${RED}❌ %s${NC}\n" "$1"; }

log_install() {
  mkdir -p "$INSTALL_DIR"
  echo "$(date '+%Y-%m-%d %H:%M:%S') - $1" >> "$INSTALL_DIR/install.log"
}

# Проверка языка системы
detect_lang() {
  local sys_lang
  sys_lang="ru"
  if [ -n "$LANG" ]; then
    case "$LANG" in
      en_*|en) sys_lang="en" ;;
    esac
  fi
  if [ -n "$LC_ALL" ]; then
    case "$LC_ALL" in
      en_*|en) sys_lang="en" ;;
    esac
  fi
  echo "$sys_lang"
}

# Проверка окружения (Entware)
check_entware() {
  if [ ! -d "/opt" ]; then
    error "Директория /opt не найдена! Установка невозможна."
    error "Пожалуйста, сначала установите Entware на ваш роутер Keenetic/Netcraze."
    error "Инструкция Keenetic: https://help.keenetic.com/hc/ru/articles/360021214159"
    error "Инструкция Netcraze: https://support.netcraze.ru/giga/nc-1012/ru/20980-installing-the-entware-repository-on-a-usb-drive.html"
    exit 1
  fi
  if [ ! -w "/opt" ]; then
    error "Директория /opt не имеет прав на запись!"
    error "Запустите скрипт от имени администратора (root)."
    exit 1
  fi
}

# Проверка свободного места
check_disk_space() {
  if ! command -v df >/dev/null 2>&1; then
    warn "Утилита df не найдена, пропускаем проверку свободного места."
    return 0
  fi
  
  local avail_kb
  avail_kb=$(df -k /opt 2>/dev/null | tail -n 1 | awk '{
    if ($4 ~ /^[0-9]+$/) print $4;
    else if ($3 ~ /^[0-9]+$/) print $3;
    else print "0"
  }')
  if [ -z "$avail_kb" ] || [ "$avail_kb" -eq 0 ]; then
    avail_kb=$(df -k /opt 2>/dev/null | awk 'NR>1 {print $4}' | tr -d '[:space:]')
    if [ -z "$avail_kb" ] || ! echo "$avail_kb" | grep -qE '^[0-9]+$'; then
      avail_kb=$(df -k /opt 2>/dev/null | awk 'NR>1 {print $3}' | tr -d '[:space:]')
    fi
  fi
  
  if [ -n "$avail_kb" ] && echo "$avail_kb" | grep -qE '^[0-9]+$'; then
    # 15 MB = 15360 KB
    if [ "$avail_kb" -lt 15360 ]; then
      local avail_mb
      avail_mb=$((avail_kb / 1024))
      error "Недостаточно свободного места в /opt!"
      error "Доступно: ${avail_mb} MB, требуется минимум 15 MB."
      exit 1
    fi
  else
    warn "Не удалось точно определить свободное место на диске, продолжаем."
  fi
}

# Проверка занятости порта
is_port_busy() {
  local port
  port="$1"
  if command -v netstat >/dev/null 2>&1; then
    netstat -an | grep -E "(^|[^0-9])(${port})([^0-9]|$)" | grep -iE 'listen|establish' >/dev/null 2>&1
    return $?
  elif command -v ss >/dev/null 2>&1; then
    ss -ant | grep -E "(^|[^0-9])(${port})([^0-9]|$)" | grep -iE 'listen|establish' >/dev/null 2>&1
    return $?
  fi
  return 1
}

# Опрос для ввода порта
ask_port() {
  local default_p
  local chosen_p
  local input_p
  default_p="$1"
  chosen_p="$default_p"
  
  if is_port_busy "$default_p"; then
    warn "Порт $default_p уже занят другой службой!"
    printf "Введите альтернативный порт [8090]: "
    read input_p < /dev/tty
    if [ -n "$input_p" ] && echo "$input_p" | grep -qE '^[0-9]+$'; then
      chosen_p="$input_p"
    fi
    while is_port_busy "$chosen_p"; do
      warn "Порт $chosen_p также занят!"
      printf "Введите другой порт: "
      read input_p < /dev/tty
      if [ -n "$input_p" ] && echo "$input_p" | grep -qE '^[0-9]+$'; then
        chosen_p="$input_p"
      fi
    done
  fi
  echo "$chosen_p"
}

# Порядок байт системы по полю EI_DATA ELF-заголовка (01 — little-endian,
# 02 — big-endian). На 32-битных MIPS `uname -m` всегда отдаёт "mips",
# независимо от порядка байт, поэтому mipsle без opkg иначе не отличить.
ELF_PROBE="${XCP_ELF_PROBE:-/bin/sh}"
detect_mips_endian() {
  local ei_data
  # `od -b` вместо `od -An -tx1`: busybox od на Keenetic/Netcraze не знает флаг -A
  ei_data=$(dd if="$ELF_PROBE" bs=1 skip=5 count=1 2>/dev/null | od -b 2>/dev/null | awk 'NR==1{print $2}')
  case "$ei_data" in
    001) echo "mipsle" ;;
    002) echo "mips" ;;
    *)  echo "" ;;
  esac
}

# Определение архитектуры
detect_arch() {
  local arch
  local opkg_arch
  arch=$(uname -m)

  # Проверка через opkg (наиболее надёжно для Entware)
  if command -v opkg >/dev/null 2>&1; then
    opkg_arch=$(opkg print-architecture 2>/dev/null | grep -o 'mipsel[^[:space:]]*' | head -1)
    if [ -n "$opkg_arch" ]; then
      ARCH_LABEL="mipsle"
      return
    fi
    opkg_arch=$(opkg print-architecture 2>/dev/null | grep -o 'mips[^[:space:]]*' | head -1)
    if [ -n "$opkg_arch" ]; then
      ARCH_LABEL="mips"
      return
    fi
  fi

  # Fallback на uname
  case "$arch" in
    mipsel|mipsle)
      ARCH_LABEL="mipsle"
      ;;
    mips)
      ARCH_LABEL=$(detect_mips_endian)
      if [ -z "$ARCH_LABEL" ]; then
        error "Не удалось определить порядок байт MIPS (mips/mipsle). Установите Entware (opkg) и повторите."
        exit 1
      fi
      ;;
    aarch64|arm64)
      ARCH_LABEL="arm64"
      ;;
    *)
      error "Неподдерживаемая архитектура: $arch"
      exit 1
      ;;
  esac
}

# Получить latest stable версию
get_latest_stable_version() {
  local json
  local tag
  json=$(curl -s --connect-timeout 5 --max-time 10 "https://api.github.com/repos/${REPO}/releases/latest" || echo "")
  if [ -n "$json" ]; then
    tag=$(echo "$json" | grep -o '"tag_name"[[:space:]]*:[[:space:]]*"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/' | head -1)
    echo "$tag"
  else
    echo ""
  fi
}

# latest_beta_tag — читает теги vX.Y.Z-beta.N со stdin, печатает максимальный по
# кортежу (major, minor, patch, номер beta) числовым сравнением. Не использует
# утилиту сортировки: busybox роутера сравнивает ключи строкой (beta.9 > beta.28).
# Пустой вход — пустой вывод.
latest_beta_tag() {
  awk '
    /^v[0-9]+\.[0-9]+\.[0-9]+-beta\.[0-9]+$/ {
      s = $0
      sub(/^v/, "", s)
      sub(/-beta\./, ".", s)
      if (split(s, p, ".") != 4) next
      newer = 0
      if (!have) {
        newer = 1
      } else {
        for (i = 1; i <= 4; i++) {
          if (p[i] + 0 > b[i]) { newer = 1; break }
          if (p[i] + 0 < b[i]) break
        }
      }
      if (newer) {
        have = 1
        for (i = 1; i <= 4; i++) b[i] = p[i] + 0
        best = $0
      }
    }
    END { if (have) print best }
  '
}

# extract_non_draft_release_tags — читает JSON-массив релизов GitHub со stdin
# и печатает tag_name всех не-черновых релизов (игнорируя "draft": true, в том
# числе вложенные объекты и упоминания в тексте body). Только POSIX/BusyBox awk.
extract_non_draft_release_tags() {
  awk '
    BEGIN {
      depth = 0
      arr_depth = 0
      obj_arr_depth = 0
      in_str = 0
      str_buf = ""
      state = 0
      cur_key = ""
      tag = ""
      draft = 0
    }
    {
      s = $0
      while (length(s) > 0) {
        if (in_str) {
          if (match(s, /\\.|"/)) {
            if (RLENGTH == 1) {
              if (depth == 1 && arr_depth == obj_arr_depth && (state == 0 || (state == 2 && cur_key == "tag_name"))) {
                str_buf = str_buf substr(s, 1, RSTART - 1)
              }
              s = substr(s, RSTART + 1)
              in_str = 0
              if (depth == 1 && arr_depth == obj_arr_depth) {
                if (state == 0) {
                  cur_key = str_buf
                  state = 1
                } else if (state == 2) {
                  if (cur_key == "tag_name") tag = str_buf
                  state = 0
                  cur_key = ""
                }
              }
            } else {
              if (depth == 1 && arr_depth == obj_arr_depth && (state == 0 || (state == 2 && cur_key == "tag_name"))) {
                str_buf = str_buf substr(s, 1, RSTART + RLENGTH - 1)
              }
              s = substr(s, RSTART + RLENGTH)
            }
          } else {
            if (depth == 1 && arr_depth == obj_arr_depth && (state == 0 || (state == 2 && cur_key == "tag_name"))) {
              str_buf = str_buf s
            }
            s = ""
          }
          continue
        }

        sub(/^[[:space:]]+/, "", s)
        if (s == "") break
        ch = substr(s, 1, 1)

        if (ch == "\"") {
          in_str = 1
          str_buf = ""
          s = substr(s, 2)
        } else if (ch == "{") {
          depth++
          if (depth == 1) {
            obj_arr_depth = arr_depth
            tag = ""
            draft = 0
            state = 0
            cur_key = ""
          }
          s = substr(s, 2)
        } else if (ch == "}") {
          if (depth == 1) {
            if (tag != "" && !draft) print tag
            tag = ""
            draft = 0
            state = 0
            cur_key = ""
          }
          if (depth > 0) depth--
          if (depth == 1 && arr_depth == obj_arr_depth && state == 2) {
            state = 0
            cur_key = ""
          }
          s = substr(s, 2)
        } else if (ch == "[") {
          arr_depth++
          s = substr(s, 2)
        } else if (ch == "]") {
          if (arr_depth > 0) arr_depth--
          if (depth == 1 && arr_depth == obj_arr_depth && state == 2) {
            state = 0
            cur_key = ""
          }
          s = substr(s, 2)
        } else if (ch == ":") {
          if (depth == 1 && arr_depth == obj_arr_depth && state == 1) {
            state = 2
          }
          s = substr(s, 2)
        } else if (ch == ",") {
          if (depth == 1 && arr_depth == obj_arr_depth) {
            state = 0
            cur_key = ""
          }
          s = substr(s, 2)
        } else {
          if (match(s, /^[0-9A-Za-z_.+-]+/)) {
            tok = substr(s, 1, RLENGTH)
            s = substr(s, RLENGTH + 1)
            if (depth == 1 && arr_depth == obj_arr_depth && state == 2) {
              if (cur_key == "draft" && tok == "true") draft = 1
              state = 0
              cur_key = ""
            }
          } else {
            s = substr(s, 2)
          }
        }
      }
    }
  '
}

# Получить версию канала Предварительный: последний не-черновой тег -beta.N, а если после
# него уже вышел stable той же или более новой версии — stable (как канал beta в панели)
get_latest_beta_version() {
  local json beta stable
  json=$(curl -s --connect-timeout 5 --max-time 10 "https://api.github.com/repos/${REPO}/releases?per_page=30" || echo "")
  [ -n "$json" ] || { echo ""; return; }
  beta=$(printf '%s\n' "$json" | extract_non_draft_release_tags \
    | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+-beta\.[0-9]+$' | latest_beta_tag)
  stable=$(get_latest_stable_version)
  pick_beta "$beta" "$stable"
}

# ver_ge A B — код 0, если версия A (vX.Y.Z или X.Y.Z) не меньше B по
# major/minor/patch числом, иначе 1. Только awk: sort роутера не годится.
ver_ge() {
  awk -v a="$1" -v b="$2" '
    BEGIN {
      sub(/^v/, "", a)
      sub(/^v/, "", b)
      split(a, x, ".")
      split(b, y, ".")
      for (i = 1; i <= 3; i++) {
        if (x[i] + 0 > y[i] + 0) exit 0
        if (x[i] + 0 < y[i] + 0) exit 1
      }
      exit 0
    }
  '
}

# pick_beta BETA STABLE — тег -beta.N, если его базовая версия новее stable, иначе stable
pick_beta() {
  local beta stable base
  beta="$1"
  stable="$2"
  if [ -z "$beta" ]; then
    echo "$stable"
    return
  fi
  base="${beta%-beta.*}"
  if [ -n "$stable" ] && ver_ge "$stable" "$base"; then
    echo "$stable"
  else
    echo "$beta"
  fi
}

# Получить версию в зависимости от канала
get_release_version() {
  if [ "$CHANNEL" = "beta" ]; then
    get_latest_beta_version
  else
    get_latest_stable_version
  fi
}

get_github_releases_url() {
  local ver
  ver="$1"
  echo "https://github.com/${REPO}/releases/download/${ver}/xcp_${ver}_${ARCH_LABEL}"
}

# Прокси GitHub — запасной путь, когда загрузки с github.com недоступны (их же
# использует установщик XKeen). Целостность проверяет SHA-256 из API GitHub.
GH_PROXIES="https://gh-proxy.com/ https://ghfast.top/"

# get_asset_digest VER NAME — SHA-256 ассета релиза из API GitHub (поле digest)
get_asset_digest() {
  local ver name json
  ver="$1"
  name="$2"
  json=$(curl -fsL --connect-timeout 10 --max-time 20 "https://api.github.com/repos/${REPO}/releases/tags/${ver}" 2>/dev/null) || return 1
  printf '%s\n' "$json" | awk -v n="\"$name\"" '
    {
      m = split($0, parts, /[,{}]/)
      for (i = 1; i <= m; i++) {
        line = parts[i]
        if (line ~ /"name"[[:space:]]*:/) {
          v = line; sub(/^[^:]*:[[:space:]]*/, "", v); hit = (v == n); continue
        }
        if (hit && line ~ /"digest"[[:space:]]*:/) {
          v = line; sub(/^[^:]*:[[:space:]]*"sha256:/, "", v); sub(/".*/, "", v); print v; exit
        }
      }
    }'
}

# Есть ли рабочий управляющий терминал. [ -r /dev/tty ] истинно и без
# терминала (узел устройства существует), поэтому устройство реально
# открывается в подоболочке; ошибку открытия она гасит, не завершая скрипт.
has_tty() {
  ( true < "$TTY_DEV" ) 2>/dev/null
}

# Трехфазная остановка сервиса
stop_service() {
  info "Останавливаем сервис..."
  if [ -f "$INIT_SCRIPT" ]; then
    "$INIT_SCRIPT" stop 2>/dev/null || true
  fi

  local count
  count=0
  while [ $count -lt 5 ]; do
    if ! pgrep -x "$BINARY" >/dev/null 2>&1; then
      break
    fi
    sleep 1
    count=$((count + 1))
  done

  if pgrep -x "$BINARY" >/dev/null 2>&1; then
    warn "Отправляем SIGTERM..."
    killall -TERM "$BINARY" 2>/dev/null || true
    sleep 2
  fi

  if pgrep -x "$BINARY" >/dev/null 2>&1; then
    warn "Отправляем SIGKILL..."
    killall -KILL "$BINARY" 2>/dev/null || true
    sleep 1
  fi
}

# Запуск сервиса
start_service() {
  if [ -f "$INIT_SCRIPT" ]; then
    info "Запускаем сервис..."
    "$INIT_SCRIPT" start 2>/dev/null || true
    sleep 1
  fi
}

# Проверяет, запущен ли процесс службы именно для текущего INSTALL_DIR,
# чтобы изолированные вызовы с нестандартным XCP_INSTALL_DIR не трогали боевой демон.
service_uses_install_dir() {
  pgrep -x "$BINARY" >/dev/null 2>&1 || return 1
  if [ "$INSTALL_DIR" = "/opt/etc/xcp" ]; then
    return 0
  fi
  local pid
  local cmdline
  for pid in $(pgrep -x "$BINARY" 2>/dev/null); do
    [ -r "/proc/$pid/cmdline" ] || continue
    cmdline=$(tr '\0' ' ' < "/proc/$pid/cmdline" 2>/dev/null || true)
    case "$cmdline" in
      *"$INSTALL_DIR/config.json"*|*"$INSTALL_DIR"*)
        return 0
        ;;
    esac
  done
  return 1
}

# Создание конфига
create_config() {
  local port
  local sys_lang
  local config_file
  local update_channel
  port="$1"
  config_file="$INSTALL_DIR/config.json"
  sys_lang=$(detect_lang)
  case "$CHANNEL" in
    stable|beta) update_channel="$CHANNEL" ;;
    *) update_channel="stable" ;;
  esac
  
  if [ ! -f "$config_file" ]; then
    (umask 077 && cat > "$config_file" <<EOF
{
  "port": $port,
  "xray_config_dir": "/opt/etc/xray/configs",
  "xkeen_binary": "xkeen",
  "mihomo_config_dir": "/opt/etc/mihomo",
  "mihomo_binary": "mihomo",
  "data_dir": "$INSTALL_DIR",
  "lang": "$sys_lang",
  "update_channel": "$update_channel",
  "https": {
    "enabled": true,
    "cert_path": "",
    "key_path": ""
  }
}
EOF
    )
    chmod 600 "$config_file" 2>/dev/null || true
    ok "Конфиг создан: $config_file"
    log_install "Created default config.json with port $port"
  fi
}

# Синхронизация update_channel в существующем config.json с выбранным каналом.
# Если ключа в старом config.json нет, он атомарно вставляется после первой «{»
# (корректно обрабатывается и пустой объект «{}» без висячей запятой).
# Вызывается только при установке, обновлении или переключении канала.
sync_config_update_channel() {
  local config_file
  local tmp_file
  config_file="$INSTALL_DIR/config.json"
  [ -f "$config_file" ] || return 0
  case "$CHANNEL" in
    stable|beta) ;;
    *) return 0 ;;
  esac

  tmp_file="${config_file}.tmp.$$"
  if grep -q '"update_channel"[[:space:]]*:' "$config_file" 2>/dev/null; then
    if (umask 077 && sed 's/\("update_channel"[[:space:]]*:[[:space:]]*\)"[^"]*"/\1"'"$CHANNEL"'"/' "$config_file" > "$tmp_file"); then
      chmod 600 "$tmp_file" 2>/dev/null || true
      mv -f "$tmp_file" "$config_file"
      return 0
    fi
    rm -f "$tmp_file"
    return 1
  fi

  if (umask 077 && awk -v ch="$CHANNEL" '
    {
      buf = (NR == 1 ? $0 : buf "\n" $0)
    }
    END {
      idx = index(buf, "{")
      if (idx == 0) {
        exit 1
      }
      before = substr(buf, 1, idx)
      after = substr(buf, idx + 1)
      rest = after
      sub(/^[[:space:]]*/, "", rest)
      if (substr(rest, 1, 1) == "}") {
        printf "%s\n  \"update_channel\": \"%s\"\n%s\n", before, ch, rest
      } else if (substr(after, 1, 1) == "\n" || substr(after, 1, 1) == "\r") {
        printf "%s\n  \"update_channel\": \"%s\",%s\n", before, ch, after
      } else {
        printf "%s\"update_channel\": \"%s\", %s\n", before, ch, rest
      }
    }
  ' "$config_file" > "$tmp_file"); then
    chmod 600 "$tmp_file" 2>/dev/null || true
    mv -f "$tmp_file" "$config_file"
    return 0
  fi

  rm -f "$tmp_file"
  return 1
}

# Сохранение резервной копии бинарника панели в $INSTALL_DIR/backup/ в формате
# xcp.bak.<unix>[.<ver>], совместимом с internal/handlers/update_backups.go.
save_panel_backup() {
  local src_bin
  local old_ver
  local backup_dir
  local clean_ver
  local ts
  local exists
  local cand
  local name
  local dst
  local tmp

  src_bin="$1"
  old_ver="$2"
  [ -f "$src_bin" ] || return 0

  backup_dir="$INSTALL_DIR/backup"
  mkdir -p "$backup_dir" || return 1

  clean_ver=$(printf '%s' "$old_ver" | tr -d '[:space:]')
  clean_ver="${clean_ver#v}"
  clean_ver="${clean_ver%%+*}"
  case "$clean_ver" in
    ""|"неизвестна"|"неустановлена"|*..*)
      clean_ver=""
      ;;
    *)
      if ! printf '%s\n' "$clean_ver" | grep -Eq '^[0-9A-Za-z.-]+$'; then
        clean_ver=""
      fi
      ;;
  esac

  ts=$(date +%s 2>/dev/null || echo 0)
  while :; do
    exists=0
    for cand in "$backup_dir/xcp.bak.$ts" "$backup_dir/xcp.bak.${ts}".*; do
      if [ -e "$cand" ]; then
        exists=1
        break
      fi
    done
    [ "$exists" -eq 0 ] && break
    ts=$((ts + 1))
  done

  if [ -n "$clean_ver" ]; then
    name="xcp.bak.${ts}.${clean_ver}"
  else
    name="xcp.bak.${ts}"
  fi
  dst="$backup_dir/$name"
  tmp="${dst}.tmp.$$"
  if cp "$src_bin" "$tmp" && chmod 755 "$tmp" && mv -f "$tmp" "$dst"; then
    log_install "Saved panel backup at $dst"
    return 0
  fi
  rm -f "$tmp"
  warn "Не удалось сохранить резервную копию в $dst"
  return 1
}

# Ротация резервных копий панели в $INSTALL_DIR/backup/: оставляет не более
# keep (по умолчанию 5) новейших по <unix> копий xcp.bak.* (POSIX/BusyBox).
prune_panel_backups() {
  local keep
  local backup_dir
  local f
  local base
  local old_name

  keep="${1:-5}"
  backup_dir="$INSTALL_DIR/backup"
  [ -d "$backup_dir" ] || return 0

  for f in "$backup_dir"/xcp.bak.*; do
    [ -f "$f" ] && [ ! -L "$f" ] || continue
    base=${f##*/}
    printf '%s\n' "$base"
  done | awk -v keep="$keep" '
    /^xcp\.bak\.[0-9]+(\.[0-9A-Za-z.-]+)?$/ {
      s = substr($0, 9)
      sub(/\..*$/, "", s)
      n++
      ts[n] = s + 0
      name[n] = $0
    }
    END {
      for (i = 1; i <= n; i++) {
        for (j = i + 1; j <= n; j++) {
          if (ts[j] > ts[i] || (ts[j] == ts[i] && name[j] > name[i])) {
            t = ts[i]; ts[i] = ts[j]; ts[j] = t
            nm = name[i]; name[i] = name[j]; name[j] = nm
          }
        }
      }
      for (i = keep + 1; i <= n; i++) {
        print name[i]
      }
    }
  ' | while IFS= read -r old_name; do
    [ -n "$old_name" ] && rm -f -- "$backup_dir/$old_name"
  done
}

# Восстановление прежнего состояния канала ($INSTALL_DIR/channel и config.json)
# при ошибке обновления или провале проверки API.
restore_channel_state() {
  local had_file
  local prev_file
  local prev_cfg
  had_file="$1"
  prev_file="$2"
  prev_cfg="$3"

  if [ "$had_file" = "true" ]; then
    mkdir -p "$INSTALL_DIR"
    printf '%s\n' "$prev_file" > "$INSTALL_DIR/channel"
  else
    rm -f "$INSTALL_DIR/channel"
  fi

  case "$prev_cfg" in
    stable|beta)
      CHANNEL="$prev_cfg"
      sync_config_update_channel
      ;;
    *)
      case "$prev_file" in
        stable|beta)
          CHANNEL="$prev_file"
          ;;
        *)
          CHANNEL="stable"
          ;;
      esac
      sync_config_update_channel
      ;;
  esac
}

# Текст init-скрипта службы (в stdout). Остановка и перезапуск — свои, а не из
# rc.func: rc.func ждёт выхода процесса около 10 с, после чего запуск при живом
# старом процессе отвечает «already running», и панель остаётся лежать. Процесс
# панели, поток которого стоит в непрерываемом ожидании носителя (запись на флешку
# под чужой записью), выходит только после возврата системного вызова — иногда
# через десятки секунд. Поэтому stop ждёт настоящего выхода (pidof): SIGTERM, через
# XCP_STOP_KILL_AFTER с — SIGKILL, через XCP_STOP_TIMEOUT с — отказ; restart
# запускает панель только после выхода старого процесса. start, status, kill —
# из rc.func.
init_script_body() {
  cat <<EOF
#!/bin/sh
ENABLED=yes
PROCS=$BINARY
ARGS="-config $INSTALL_DIR/config.json"
PREARGS=""
DESC="XKeen Control Panel"
PATH=/opt/sbin:/opt/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

# Runtime environment overrides
if [ -f $INSTALL_DIR/xcp.env ]; then
    set -a
    . $INSTALL_DIR/xcp.env
    set +a
fi

# Escape hatch for Green Tea GC if needed (Go 1.26 default):
# export GOEXPERIMENT=nogreenteagc

# stop и restart ждут настоящего выхода процесса: поток, стоящий в ожидании
# носителя, держит процесс до возврата системного вызова, а запуск при живом
# процессе ответил бы «already running».
XCP_STOP_TIMEOUT=\${XCP_STOP_TIMEOUT:-60}
XCP_STOP_KILL_AFTER=\${XCP_STOP_KILL_AFTER:-20}

xcp_stop() {
    if [ -z "\$(pidof \$PROCS)" ]; then
        echo " \$DESC is not running."
        return 0
    fi
    if usleep 0 2>/dev/null; then
        _nap="usleep 200000"
        _hz=5
    else
        _nap="sleep 1"
        _hz=1
    fi
    echo -n " Shutting down \$PROCS... "
    killall \$PROCS 2>/dev/null
    _n=0
    while [ -n "\$(pidof \$PROCS)" ]; do
        if [ "\$_n" -ge \$((XCP_STOP_TIMEOUT * _hz)) ]; then
            echo "failed."
            return 255
        fi
        if [ "\$_n" -eq \$((XCP_STOP_KILL_AFTER * _hz)) ]; then
            killall -9 \$PROCS 2>/dev/null
        fi
        \$_nap
        _n=\$((_n + 1))
    done
    echo "done."
    return 0
}

case "\$1" in
    stop)
        xcp_stop
        ;;
    restart)
        xcp_stop && . /opt/etc/init.d/rc.func start "\$2"
        ;;
    *)
        . /opt/etc/init.d/rc.func
        ;;
esac
EOF
}

# Создание init-скрипта: пишется, только если текст отличается (тогда прежний
# копируется в .bak); запись — через временный файл и mv, чтобы идущий запуск
# скрипта дочитал прежнюю версию.
create_init_script() {
  local body
  body=$(init_script_body)
  if [ -f "$INIT_SCRIPT" ] && [ "$(cat "$INIT_SCRIPT")" = "$body" ]; then
    chmod +x "$INIT_SCRIPT"
    ok "Init-скрипт актуален: $INIT_SCRIPT"
  else
    if [ -f "$INIT_SCRIPT" ]; then
      cp "$INIT_SCRIPT" "${INIT_SCRIPT}.bak"
      # rc.unslung запускает все исполняемые S* в init.d — копию он запускать не должен
      chmod -x "${INIT_SCRIPT}.bak"
      ok "Бэкап старого init-скрипта создан: ${INIT_SCRIPT}.bak"
      log_install "Backed up existing init script to ${INIT_SCRIPT}.bak"
    fi
    mkdir -p "$(dirname "$INIT_SCRIPT")"
    printf '%s\n' "$body" > "${INIT_SCRIPT}.tmp.$$" || return 1
    chmod +x "${INIT_SCRIPT}.tmp.$$"
    mv -f "${INIT_SCRIPT}.tmp.$$" "$INIT_SCRIPT" || return 1
    ok "Сервис создан"
    log_install "Created init script at $INIT_SCRIPT"
  fi

  # Создание шаблонного xcp.env, если его нет
  if [ ! -f "$INSTALL_DIR/xcp.env" ]; then
    cat > "$INSTALL_DIR/xcp.env" <<'ENVEOF'
# XKeen Control Panel Runtime Environment Overrides
# GOMEMLIMIT=96MiB
# GOGC=50
# Escape-hatch для отключения Green Tea GC в Go 1.26:
# export GOEXPERIMENT=nogreenteagc
ENVEOF
    ok "Создан шаблон оверрайдов окружения: $INSTALL_DIR/xcp.env"
    log_install "Created environment override template at $INSTALL_DIR/xcp.env"
  fi
}

# Попытка скачать с одного URL
fetch_to() {
  local url dest
  url="$1"
  dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsL --connect-timeout 10 --max-time 120 -o "$dest" "$url" 2>/dev/null
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$dest" "$url" 2>/dev/null
  else
    return 1
  fi
}

# Сначала сжатый .gz: в ~3 раза меньше.
# Нет .gz (старый релиз) или нет gunzip — несжатый бинарник. SHA-256 после
# распаковки проверяет verify_checksum, как для несжатого.
try_download() {
  local url
  url="$1"
  rm -f "$TEMP_BIN" "${TEMP_BIN}.gz"
  if command -v gunzip >/dev/null 2>&1 && fetch_to "${url}.gz" "${TEMP_BIN}.gz"; then
    if gunzip -c "${TEMP_BIN}.gz" >"$TEMP_BIN" 2>/dev/null; then
      rm -f "${TEMP_BIN}.gz"
      return 0
    fi
    rm -f "$TEMP_BIN"
  fi
  rm -f "${TEMP_BIN}.gz"
  if fetch_to "$url" "$TEMP_BIN"; then
    return 0
  fi
  rm -f "$TEMP_BIN" "${TEMP_BIN}.gz"
  return 1
}

# download_from_sources URL — GitHub Releases, затем прокси GitHub. Источник
# удачной загрузки — в DOWNLOAD_SOURCE.
download_from_sources() {
  local url proxy
  url="$1"
  info "Пробуем GitHub Releases..."
  if try_download "$url"; then
    DOWNLOAD_SOURCE="GitHub Releases"
    return 0
  fi
  for proxy in $GH_PROXIES; do
    warn "GitHub недоступен, пробуем ${proxy}..."
    if try_download "${proxy}${url}"; then
      DOWNLOAD_SOURCE="$proxy"
      return 0
    fi
  done
  return 1
}

# Проверка контрольной суммы SHA-256
verify_checksum() {
  local bin_file
  local ver
  local hash_file
  local hash_downloaded
  local expected_hash
  local actual_hash
  local url
  local source

  bin_file="$1"
  ver="$2"

  info "Проверяем SHA-256 контрольную сумму..."
  hash_file="/tmp/${BINARY}_${ver}_${ARCH_LABEL}.sha256"
  rm -f "$hash_file"

  # Эталон берётся только у GitHub — digest из API или .sha256 релиза напрямую.
  # Через прокси хеш не качается: иначе прокси подменил бы и бинарник, и эталон.
  expected_hash=$(get_asset_digest "$ver" "xcp_${ver}_${ARCH_LABEL}" | tr -d '[:space:]')
  if [ -z "$expected_hash" ]; then
    hash_downloaded=false
    url="https://github.com/${REPO}/releases/download/${ver}/xcp_${ver}_${ARCH_LABEL}.sha256"
    fetch_to "$url" "$hash_file" && hash_downloaded=true
    if [ "$hash_downloaded" != "true" ]; then
      error "Сеть недоступна: не удалось получить контрольную сумму SHA-256!"
      log_install "Error: sha256 checksum unreachable"
      return 1
    fi
    expected_hash=$(awk '{print $1}' "$hash_file" | tr -d '[:space:]')
  fi
  if [ -z "$expected_hash" ]; then
    error "Не удалось считать хэш SHA-256"
    log_install "Error: expected hash is empty"
    rm -f "$hash_file"
    return 1
  fi

  if ! command -v sha256sum >/dev/null 2>&1; then
    warn "Утилита sha256sum не найдена, пропускаем проверку хеша"
    rm -f "$hash_file"
    return 0
  fi
  
  actual_hash=$(sha256sum "$bin_file" | awk '{print $1}')
  if [ "$expected_hash" != "$actual_hash" ]; then
    error "Критическая ошибка: SHA-256 не совпадает! Файл поврежден или изменен."
    error "Ожидалось: $expected_hash"
    error "Получено:  $actual_hash"
    log_install "Error: SHA-256 mismatch for xcp_${ver}_${ARCH_LABEL}"
    rm -f "$hash_file"
    return 1
  fi
  
  ok "SHA-256 контрольная сумма совпадает"
  rm -f "$hash_file"
  return 0
}

# Миграция со старых версий
do_migration() {
  local old_dir
  local old_bin_1
  local old_bin_2
  local old_init
  
  old_dir="/opt/etc/xkeen-control-panel"
  old_bin_1="/opt/bin/xkeen-control-panel"
  old_bin_2="/opt/sbin/xkeen-control-panel"
  old_init="/opt/etc/init.d/S99xkeen-control-panel"
  
  if [ -f "$old_init" ]; then
    "$old_init" stop 2>/dev/null || true
    rm -f "$old_init"
  fi
  # Только процесс старой установки: текущий xcp останавливает stop_service,
  # и лишь когда бинарник действительно заменяется
  killall -q "xkeen-control-panel" 2>/dev/null || true
  
  if [ -d "$old_dir" ]; then
    info "Обнаружена старая установка. Начинаем миграцию в $INSTALL_DIR..."
    log_install "Start migration process"
    
    mkdir -p "$INSTALL_DIR"
    if [ -f "$old_dir/config.json" ]; then
      (umask 077 && sed -e 's|/opt/etc/xkeen-control-panel|/opt/etc/xcp|g' \
          -e 's|/opt/bin/xkeen-control-panel|/opt/sbin/xcp|g' \
          "$old_dir/config.json" > "$INSTALL_DIR/config.json")
      chmod 600 "$INSTALL_DIR/config.json" 2>/dev/null || true
      ok "Конфигурация config.json перенесена и обновлена"
      log_install "Migrated config.json with updated paths"
    fi
    
    if [ -d "$old_dir/backup" ]; then
      cp -r "$old_dir/backup" "$INSTALL_DIR/"
      ok "Бэкапы перенесены"
      log_install "Migrated backup directory"
    fi

    if [ -d "$old_dir/ssl" ]; then
      cp -r "$old_dir/ssl" "$INSTALL_DIR/"
      ok "SSL сертификаты перенесены"
      log_install "Migrated ssl directory"
    fi
    
    rm -rf "$old_dir"
    log_install "Cleaned up old config directory"
  fi
  
  rm -f "$old_bin_1" "$old_bin_2"
}

# Протокол панели: всегда https (D-12) — флаг https.enabled в config.json
# панель больше не читает как переключатель, она отвечает только по TLS.
get_proto() {
  echo "https"
}

# Один запрос к API: curl или wget, с коротким таймаутом на попытку
api_responds() {
  curl -k -fsL --max-time 3 "$1" >/dev/null 2>&1 || \
    wget --no-check-certificate -T 3 -qO- "$1" >/dev/null 2>&1
}

# Опрос API для проверки доступности. Первый запуск (создание каталога
# данных и self-signed сертификата) занимает до ~15 с даже на ARM64, на MIPS
# дольше, поэтому ждём до XCP_POLL_TIMEOUT секунд. Слишком короткое окно
# приводило к ложному откату рабочей версии в do_update.
poll_api() {
  local port
  local url
  local timeout
  local interval
  local waited

  port="$1"
  url="https://127.0.0.1:${port}/api/auth/me"
  timeout="${XCP_POLL_TIMEOUT:-60}"
  interval="${XCP_POLL_INTERVAL:-2}"
  waited=0

  info "Проверяем доступность API по адресу ${url} (до ${timeout} с)..."

  while :; do
    if api_responds "$url"; then
      ok "API успешно отвечает"
      log_install "API polling succeeded after ${waited}s"
      return 0
    fi
    if [ "$waited" -ge "$timeout" ]; then
      break
    fi
    sleep "$interval"
    waited=$((waited + interval))
  done

  warn "API не ответил за ${timeout} с. Лог панели: /opt/var/log/xcp.log"
  log_install "API polling failed after ${timeout}s"
  return 1
}

# Задан ли пароль администратора в конфиге текущей установки
password_is_set() {
  [ -f "$INSTALL_DIR/config.json" ] || return 1
  grep -qE '"password_hash"[[:space:]]*:[[:space:]]*"[^"]+"' "$INSTALL_DIR/config.json" 2>/dev/null
}

# Подсказка первого входа: пароль администратора задаётся при первом входе.
# code — одноразовый код настройки (xcp --setup-code); пустой, если xcp его не
# выдал — тогда вместо пустого «код настройки: » печатается, где его взять.
print_first_login_hint() {
  local port
  local ip
  local code
  port="$1"
  ip="$2"
  code="$3"

  printf "При первом входе задайте пароль администратора.\n"
  if [ -n "$code" ]; then
    printf "Откройте https://%s:%s и введите код настройки: %s\n" "$ip" "$port" "$code"
  else
    printf "Откройте https://%s:%s — панель попросит задать пароль администратора (код настройки: xcp --setup-code)\n" "$ip" "$port"
  fi
  printf "Показать код снова: xcp --setup-code\n"
  printf "Задать пароль по SSH: xcp --reset-password\n"
}

# Предлагает задать пароль администратора сразу после установки (D-25): при
# наличии терминала — интерактивный xcp --reset-password по SSH; при отказе,
# ошибке команды или неинтерактивном запуске — подсказка первого входа с
# https-адресом панели и одноразовым кодом первичной настройки.
offer_password_setup() {
  local port
  local ip
  local response
  local code
  port="$1"
  ip="$2"

  if password_is_set; then
    return 0
  fi

  if [ "$INTERACTIVE" = "true" ] && has_tty; then
    printf "Задать пароль администратора сейчас? [Y/n]: "
    read response < "$TTY_DEV"
    case "$response" in
      [Nn]*) ;;
      *)
        if "$BIN_PATH" --reset-password -config "$INSTALL_DIR/config.json" < "$TTY_DEV"; then
          ok "Пароль задан. Вход: https://${ip}:${port}"
          return 0
        else
          warn "Не удалось задать пароль интерактивно"
        fi
        ;;
    esac
  fi

  code=$("$BIN_PATH" --setup-code -config "$INSTALL_DIR/config.json" 2>/dev/null) || code=""
  print_first_login_hint "$port" "$ip" "$code"
}

# Верификация, chmod, mv — общая часть после успешной загрузки
_apply_binary() {
  local source_label
  source_label="$1"
  verify_checksum "$TEMP_BIN" "$LATEST_VER" || { rm -f "$TEMP_BIN" "${TEMP_BIN}.gz"; return 1; }
  chmod +x "$TEMP_BIN" || { rm -f "$TEMP_BIN" "${TEMP_BIN}.gz"; return 1; }
  mv -f "$TEMP_BIN" "$BIN_PATH" || { rm -f "$TEMP_BIN" "${TEMP_BIN}.gz"; return 1; }
  ok "Бинарник установлен (источник: $source_label)"
  log_install "Installed version $LATEST_VER from $source_label"
  return 0
}

# Загрузка бинарника
install_binary() {
  mkdir -p "$INSTALL_DIR"
  mkdir -p "$(dirname "$BIN_PATH")"
  # Временный файл на той же ФС, что и $BIN_PATH: mv -f делает атомарный rename(2) без Text file busy.
  TEMP_BIN="${BIN_PATH}.new.$$"
  rm -f "$TEMP_BIN" "${TEMP_BIN}.gz"

  info "Определяем версию..."
  LATEST_VER=$(get_release_version)
  if [ -z "$LATEST_VER" ]; then
    error "Не удалось определить версию"
    log_install "Error: failed to detect version"
    return 1
  fi
  info "Версия: $LATEST_VER"

  local cur_ver
  local cur_clean
  local latest_clean
  cur_ver=$(get_version)
  cur_clean="${cur_ver#v}"
  latest_clean="${LATEST_VER#v}"
  if [ -n "$cur_clean" ] && [ "$cur_clean" = "$latest_clean" ]; then
    ok "Уже установлена последняя версия: $LATEST_VER"
    log_install "Already up to date: version $LATEST_VER"
    return 2
  fi

  if download_from_sources "$(get_github_releases_url "$LATEST_VER")"; then
    if _apply_binary "$DOWNLOAD_SOURCE"; then
      return 0
    fi
    rm -f "$TEMP_BIN" "${TEMP_BIN}.gz"
    return 1
  fi

  rm -f "$TEMP_BIN" "${TEMP_BIN}.gz"
  error "Все источники недоступны. Проверьте интернет"
  log_install "Error: all download sources failed"
  return 1
}

# Получение текущей версии
get_version() {
  if [ -f "$BIN_PATH" ]; then
    "$BIN_PATH" -version 2>/dev/null || echo "неизвестна"
  else
    echo "не установлена"
  fi
}

# Баннер
print_banner() {
  printf "\n${BOLD}${CYAN}  XKeen Control Panel${NC}\n"
  printf "  ${CYAN}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}\n\n"
}

# Установка
do_install() {
  info "Установка XKeen Control Panel ($CHANNEL)..."
  log_install "Starting installation, channel: $CHANNEL"

  check_entware
  check_disk_space
  detect_arch
  do_migration

  local chosen_port
  chosen_port="$DEFAULT_PORT"
  if [ -f "$INSTALL_DIR/config.json" ]; then
    chosen_port=$(grep -o '"port":[[:space:]]*[0-9]*' "$INSTALL_DIR/config.json" 2>/dev/null | grep -o '[0-9]*' || echo "$DEFAULT_PORT")
    if is_port_busy "$chosen_port"; then
      if pgrep -x "$BINARY" >/dev/null 2>&1; then
        info "Порт $chosen_port занят текущим процессом панели"
      else
        warn "Предупреждение: Порт $chosen_port занят сторонним процессом!"
      fi
    fi
  else
    if [ -n "$ARG_PORT" ]; then
      chosen_port="$ARG_PORT"
    elif [ "$INTERACTIVE" = "true" ]; then
      chosen_port=$(ask_port "$DEFAULT_PORT")
    else
      if is_port_busy "$DEFAULT_PORT"; then
        warn "Порт $DEFAULT_PORT занят. Установка продолжится, но служба может не запуститься."
      fi
    fi
  fi

  create_config "$chosen_port"
  echo "$CHANNEL" > "$INSTALL_DIR/channel"
  sync_config_update_channel

  local prev_version
  local prev_bin_tmp
  prev_version=""
  prev_bin_tmp=""
  if [ -f "$BIN_PATH" ]; then
    prev_version=$(get_version)
    prev_bin_tmp="${BIN_PATH}.prev.$$"
    if ! cp "$BIN_PATH" "$prev_bin_tmp" 2>/dev/null; then
      rm -f "$prev_bin_tmp"
      prev_bin_tmp=""
    fi
  fi

  install_binary
  local install_status=$?
  if [ $install_status -eq 1 ]; then
    rm -f "$prev_bin_tmp"
    error "Установка прервана из-за ошибки скачивания или проверки контрольной суммы"
    return 1
  fi

  if [ $install_status -eq 0 ] && [ -n "$prev_bin_tmp" ] && [ -f "$prev_bin_tmp" ]; then
    save_panel_backup "$prev_bin_tmp" "$prev_version" && prune_panel_backups
  fi
  rm -f "$prev_bin_tmp"
  
  create_init_script
  
  if [ $install_status -ne 2 ]; then
    stop_service
    start_service
  elif ! pgrep -x "$BINARY" >/dev/null 2>&1; then
    # Версия актуальна, но служба не запущена (например, остановлена вручную)
    start_service
  fi
  
  local _ip
  _ip=$(ip -4 a s br0 2>/dev/null | sed -n 's/.*inet \([0-9.]*\).*/\1/p')
  _ip=${_ip:-"<IP-роутера>"}

  if ! poll_api "$chosen_port"; then
    warn "Панель не ответила после запуска — проверьте лог /opt/var/log/xcp.log"
    password_is_set || print_first_login_hint "$chosen_port" "$_ip" ""
    return 1
  fi

  printf "\n${GREEN}${BOLD}========================================${NC}\n"
  printf "${GREEN}  Установка завершена!${NC}\n"
  printf "${GREEN}${BOLD}========================================${NC}\n"
  printf "  Версия:  %s\n" "$(get_version)"
  printf "  Веб-UI:  %s://%s:%s\n" "$(get_proto)" "$_ip" "$chosen_port"
  printf "  Конфиг:  %s/config.json\n" "$INSTALL_DIR"
  printf "\n  Управление:\n"
  printf "    %s start    — запуск\n" "$INIT_SCRIPT"
  printf "    %s stop     — остановка\n" "$INIT_SCRIPT"
  printf "    %s restart  — перезапуск\n" "$INIT_SCRIPT"
  printf "    %s status   — статус\n" "$INIT_SCRIPT"
  printf "${GREEN}${BOLD}========================================${NC}\n\n"
  log_install "Installation completed successfully"

  offer_password_setup "$chosen_port" "$_ip"
}

# Обновление
do_update() {
  if [ ! -f "$BIN_PATH" ]; then
    error "Панель не установлена. Сначала установите."
    return 1
  fi

  local old_version
  old_version=$(get_version)
  info "Обновление с ${old_version} (${CHANNEL})..."
  log_install "Starting update from $old_version, channel: $CHANNEL"

  detect_arch
  local had_channel_file
  local prev_file_channel
  local prev_cfg_channel
  had_channel_file="false"
  prev_file_channel=""
  if [ -f "$INSTALL_DIR/channel" ]; then
    had_channel_file="true"
    prev_file_channel=$(tr -d '[:space:]' < "$INSTALL_DIR/channel")
  fi
  prev_cfg_channel=$(extract_config_json_string "$INSTALL_DIR/config.json" "update_channel")

  mkdir -p "$INSTALL_DIR"
  echo "$CHANNEL" > "$INSTALL_DIR/channel"
  sync_config_update_channel

  # Init-скрипт — из этой версии setup.sh, в том числе когда бинарник актуален:
  # так существующая установка получает новую остановку и перезапуск службы
  create_init_script

  if ! cp "$BIN_PATH" "${BIN_PATH}.bak"; then
    rm -f "${BIN_PATH}.bak"
    error "Обновление прервано: не удалось создать резервную копию текущего бинарника"
    restore_channel_state "$had_channel_file" "$prev_file_channel" "$prev_cfg_channel"
    return 1
  fi
  log_install "Created backup of current binary at ${BIN_PATH}.bak"

  install_binary
  local install_status=$?
  if [ $install_status -eq 1 ]; then
    error "Обновление прервано: не удалось скачать бинарник"
    rm -f "${BIN_PATH}.bak"
    restore_channel_state "$had_channel_file" "$prev_file_channel" "$prev_cfg_channel"
    return 1
  fi

  if [ $install_status -eq 2 ]; then
    rm -f "${BIN_PATH}.bak"
    if [ -f "$INSTALL_DIR/config.json" ] && { [ "$prev_cfg_channel" != "$CHANNEL" ] || [ "$prev_file_channel" != "$CHANNEL" ]; } && service_uses_install_dir; then
      stop_service && start_service
    fi
    return 0
  fi

  stop_service
  start_service

  local port
  port=$(grep -o '"port":[[:space:]]*[0-9]*' "$INSTALL_DIR/config.json" 2>/dev/null | grep -o '[0-9]*' || echo "$DEFAULT_PORT")

  if poll_api "$port"; then
    local new_version
    new_version=$(get_version)
    ok "Обновлено успешно: ${old_version} → ${new_version}"
    log_install "Updated successfully: $old_version -> $new_version"
    save_panel_backup "${BIN_PATH}.bak" "$old_version" && prune_panel_backups
    rm -f "${BIN_PATH}.bak"
    return 0
  else
    error "Критическая ошибка: Новая версия не отвечает на запросы API!"
    error "Выполняется автоматический откат к предыдущей рабочей версии..."
    log_install "API polling failed. Executing automatic rollback to backup version"

    stop_service
    mv -f "${BIN_PATH}.bak" "$BIN_PATH"
    chmod +x "$BIN_PATH"
    restore_channel_state "$had_channel_file" "$prev_file_channel" "$prev_cfg_channel"
    # init-скрипт не откатывается: он не зависит от версии бинарника, а его .bak
    # может остаться от давней установки

    start_service

    if poll_api "$port"; then
      ok "Откат выполнен успешно. Восстановлена версия: ${old_version}"
      log_install "Rollback succeeded. Restored version: $old_version"
    else
      error "Ошибка при восстановлении: даже старая версия не отвечает на API."
      log_install "Rollback finished, but API still unresponsive"
    fi
    return 1
  fi
}

# Проверка безопасности абсолютного пути к каталогу ядер перед очисткой.
is_safe_abs_dir_path() {
  case "$1" in
    ""|"/"|*..*|*//*|*/./*|*/.|*/) return 1 ;;
    /*) return 0 ;;
    *) return 1 ;;
  esac
}

# Извлечение строкового значения ключа из config.json без jq (POSIX/BusyBox awk).
extract_config_json_string() {
  local file
  local key
  file="$1"
  key="$2"
  [ -f "$file" ] || return 0
  awk -v k="\"$key\"" '{
    idx = index($0, k)
    if (idx > 0) {
      s = substr($0, idx + length(k))
      if (sub(/^[[:space:]]*:[[:space:]]*"/, "", s)) {
        sub(/".*/, "", s)
        print s
        exit
      }
    }
  }' "$file"
}

# Проверка ссылки на файл провайдера панели ($needle) в активном config.yaml
# или в любом сохранённом пользовательском профиле profiles/*.yaml (включая
# копии CopyPanelProfile, продолжающие ссылаться на proxy_providers/xcp-*.yaml).
mihomo_provider_referenced() {
  local mihomo_root
  local needle
  local prof

  mihomo_root="$1"
  needle="$2"
  [ -n "$needle" ] || return 1
  if [ -f "$mihomo_root/config.yaml" ] && grep -Fq -- "$needle" "$mihomo_root/config.yaml" 2>/dev/null; then
    return 0
  fi
  if [ -d "$mihomo_root/profiles" ] && [ ! -L "$mihomo_root/profiles" ]; then
    for prof in "$mihomo_root/profiles"/*.yaml; do
      [ -f "$prof" ] && [ ! -L "$prof" ] || continue
      [ "${prof##*/}" = "xcp-main.yaml" ] && continue
      if grep -Fq -- "$needle" "$prof" 2>/dev/null; then
        return 0
      fi
    done
  fi
  return 1
}

# Очистка только зарезервированных служебных файлов самой панели (маски IsPanelFileName)
# в каталогах ядер при --uninstall --purge. Пользовательские конфиги и профили не трогаются.
# При нестандартном XCP_INSTALL_DIR (изолированный тест) реальные /opt/etc/* никогда не затрагиваются.
purge_panel_kernel_artifacts() {
  local config_file
  local xray_dir
  local mihomo_dir
  local f
  local base
  local link_target
  local panel_prof
  local resolved_cfg
  local resolved_panel
  local points_to_panel
  local fallback_base
  local n
  local cand
  local sub

  config_file="$INSTALL_DIR/config.json"
  xray_dir="${XCP_PURGE_XRAY_DIR:-}"
  mihomo_dir="${XCP_PURGE_MIHOMO_DIR:-}"

  if [ -z "$xray_dir" ] && [ -f "$config_file" ]; then
    xray_dir=$(extract_config_json_string "$config_file" "xray_config_dir")
  fi
  if [ -z "$mihomo_dir" ] && [ -f "$config_file" ]; then
    mihomo_dir=$(extract_config_json_string "$config_file" "mihomo_config_dir")
  fi

  if [ "$INSTALL_DIR" = "/opt/etc/xcp" ]; then
    [ -z "$xray_dir" ] && xray_dir="/opt/etc/xray/configs"
    [ -z "$mihomo_dir" ] && mihomo_dir="/opt/etc/mihomo"
  else
    case "$xray_dir" in
      /opt/etc|/opt/etc/*) xray_dir="" ;;
    esac
    case "$mihomo_dir" in
      /opt/etc|/opt/etc/*) mihomo_dir="" ;;
    esac
  fi

  if is_safe_abs_dir_path "$xray_dir" && [ -d "$xray_dir" ] && [ ! -L "$xray_dir" ]; then
    for f in "$xray_dir"/*; do
      [ -f "$f" ] && [ ! -L "$f" ] || continue
      base=${f##*/}
      if printf '%s\n' "$base" | grep -Eq '^([0-9][0-9]_[a-z0-9]+\.|[0-9][0-9]_)?xcp-[a-z0-9][a-z0-9-]*(\.tail)?\.json$'; then
        rm -f -- "$f"
      fi
    done
  fi

  if is_safe_abs_dir_path "$mihomo_dir" && [ -d "$mihomo_dir" ] && [ ! -L "$mihomo_dir" ]; then
    points_to_panel="false"
    panel_prof="$mihomo_dir/profiles/xcp-main.yaml"
    if [ -L "$mihomo_dir/config.yaml" ]; then
      link_target=$(readlink "$mihomo_dir/config.yaml" 2>/dev/null || true)
      resolved_cfg=$(readlink -f "$mihomo_dir/config.yaml" 2>/dev/null || true)
      resolved_panel=$(readlink -f "$panel_prof" 2>/dev/null || true)
      if [ "$mihomo_dir/config.yaml" -ef "$panel_prof" ] 2>/dev/null ||
         { [ -n "$resolved_cfg" ] && [ -n "$resolved_panel" ] && [ "$resolved_cfg" = "$resolved_panel" ]; }; then
        points_to_panel="true"
      else
        case "$link_target" in
          "profiles/xcp-main.yaml"|"./profiles/xcp-main.yaml"|"$panel_prof"|*/profiles/xcp-main.yaml)
            points_to_panel="true"
            ;;
        esac
      fi
    fi

    if [ "$points_to_panel" = "true" ] && [ -d "$mihomo_dir/profiles" ] && [ ! -L "$mihomo_dir/profiles" ]; then
      fallback_base=""
      n=1
      while [ "$n" -le 99 ]; do
        cand="config-xkeen.yaml"
        [ "$n" -gt 1 ] && cand="config-xkeen-$n.yaml"
        if [ -f "$mihomo_dir/profiles/$cand" ] && [ ! -L "$mihomo_dir/profiles/$cand" ]; then
          fallback_base="$cand"
          break
        fi
        n=$((n + 1))
      done
      if [ -n "$fallback_base" ]; then
        ln -snf "profiles/$fallback_base" "$mihomo_dir/config.yaml"
        points_to_panel="false"
      fi
    fi

    if [ "$points_to_panel" = "false" ]; then
      if [ -f "$panel_prof" ] && [ ! -L "$panel_prof" ]; then
        rm -f -- "$panel_prof"
      fi
      sub="$mihomo_dir/proxy_providers"
      if [ -d "$sub" ] && [ ! -L "$sub" ]; then
        for f in "$sub"/*; do
          [ -f "$f" ] && [ ! -L "$f" ] || continue
          base=${f##*/}
          if printf '%s\n' "$base" | grep -Eq '^xcp-[a-z0-9][a-z0-9-]*\.yaml$'; then
            if ! mihomo_provider_referenced "$mihomo_dir" "$base"; then
              rm -f -- "$f"
            fi
          fi
        done
      fi
      sub="$mihomo_dir/rule_providers"
      if [ -d "$sub" ] && [ ! -L "$sub" ]; then
        for f in "$sub"/*; do
          [ -f "$f" ] && [ ! -L "$f" ] || continue
          base=${f##*/}
          if printf '%s\n' "$base" | grep -Eq '^xcp-[a-z0-9][a-z0-9-]*\.(yaml|txt)$'; then
            if ! mihomo_provider_referenced "$mihomo_dir" "$base"; then
              rm -f -- "$f"
            fi
          fi
        done
      fi
    fi
  fi
}

# Удаление каталога данных панели (пароль, TLS, сессии) — необратимо, только
# по явному подтверждению. Белый список: путь абсолютный, без `..`, `//`, `/./`,
# завершающих `/.` и `/`, а последний компонент — xcp (штатно /opt/etc/xcp).
# Шаблон вида /opt/etc/* был бы шире: пропустил бы /opt/etc/init.d и
# /opt/etc/xkeen. Подменённый или незаданный XCP_INSTALL_DIR до rm -rf не дойдёт.
purge_install_dir() {
  case "$INSTALL_DIR" in
    *..*|*//*|*/./*|*/.|*/) ;;
    /*/xcp)
      purge_panel_kernel_artifacts
      rm -rf -- "$INSTALL_DIR"
      ok "Данные панели удалены"
      return 0
      ;;
  esac
  error "Отказ удалять каталог данных: $INSTALL_DIR"
  return 1
}

# Удаление. С терминалом — два вопроса (подтверждение и судьба конфигов).
# Без терминала (ssh без -t, автоматизация) явный флаг --uninstall считается
# подтверждением, а данные панели сохраняются, если не задан --purge:
# чтение из недоступного терминала раньше давало пустой ответ и молчаливое
# «Отменено».
do_uninstall() {
  if [ ! -f "$BIN_PATH" ] && [ ! -f "$INIT_SCRIPT" ]; then
    error "Панель не установлена."
    return
  fi

  local response
  local interactive_tty
  local purge
  interactive_tty="false"
  purge="${ARG_PURGE:-false}"
  if has_tty; then
    interactive_tty="true"
    printf "\n${RED}${BOLD}Будет удалена панель и все её файлы.${NC}\n"
    printf "Продолжить? [y/N]: "
    read response < "$TTY_DEV"
    case "$response" in
      [Yy]) ;;
      *) info "Отменено"; return 0 ;;
    esac
  elif [ "$purge" = "true" ]; then
    info "Неинтерактивное удаление: панель, init-скрипт и данные в $INSTALL_DIR по флагу --purge"
  else
    info "Неинтерактивное удаление: панель и init-скрипт; данные в $INSTALL_DIR сохраняются, для их удаления нужен флаг --purge"
  fi

  stop_service
  rm -f "$BIN_PATH"
  rm -f "${BIN_PATH}.bak"
  rm -f "$INIT_SCRIPT"
  rm -f "${INIT_SCRIPT}.bak"

  if [ "$purge" = "true" ]; then
    purge_install_dir || return 1
  elif [ "$interactive_tty" = "true" ]; then
    printf "\nУдалить директорию конфигов (%s)? [y/N]: " "$INSTALL_DIR"
    read response < "$TTY_DEV"
    case "$response" in
      [Yy]) purge_install_dir || return 1 ;;
      *) ok "Конфиги сохранены" ;;
    esac
  else
    ok "Конфиги сохранены"
  fi

  ok "Удаление завершено"
  return 0
}

# Проверки состояния для TUI
check_entware_status() {
  STATUS_ENTWARE="ERR"
  if [ -d "/opt" ] && [ -w "/opt" ]; then
    STATUS_ENTWARE="OK"
  fi
}

check_disk_space_status() {
  STATUS_SPACE="ERR"
  SPACE_VAL="0"
  if command -v df >/dev/null 2>&1; then
    local avail_kb
    avail_kb=$(df -k /opt 2>/dev/null | tail -n 1 | awk '{
      if ($4 ~ /^[0-9]+$/) print $4;
      else if ($3 ~ /^[0-9]+$/) print $3;
      else print "0"
    }')
    if [ -z "$avail_kb" ] || [ "$avail_kb" -eq 0 ]; then
      avail_kb=$(df -k /opt 2>/dev/null | awk 'NR>1 {print $4}' | tr -d '[:space:]')
      if [ -z "$avail_kb" ] || ! echo "$avail_kb" | grep -qE '^[0-9]+$'; then
        avail_kb=$(df -k /opt 2>/dev/null | awk 'NR>1 {print $3}' | tr -d '[:space:]')
      fi
    fi
    if [ -n "$avail_kb" ] && echo "$avail_kb" | grep -qE '^[0-9]+$'; then
      SPACE_VAL=$((avail_kb / 1024))
      if [ "$avail_kb" -ge 15360 ]; then
        STATUS_SPACE="OK"
      fi
    fi
  fi
}

check_port_status() {
  local p
  p="$1"
  STATUS_PORT="OK"
  if is_port_busy "$p"; then
    STATUS_PORT="ERR"
  fi
}

# Экран «Мастер установки»
show_installer_menu() {
  check_entware_status
  check_disk_space_status
  check_port_status "$DEFAULT_PORT"

  clear 2>/dev/null || printf '\033[2J\033[H'
  print_banner
  printf "  Установщик  ·  платформа: ${CYAN}%s${NC}\n\n" "$ARCH_LABEL"

  if [ "$STATUS_ENTWARE" = "OK" ]; then
    printf "  [${GREEN}OK${NC}]   /opt доступен на запись\n"
  else
    printf "  [${RED}ERR${NC}]  /opt не доступен на запись!\n"
  fi

  if [ "$STATUS_SPACE" = "OK" ]; then
    printf "  [${GREEN}OK${NC}]   Свободно: %s MB  (мин. 15 MB)\n" "$SPACE_VAL"
  else
    printf "  [${RED}ERR${NC}]  Свободно: %s MB  (недостаточно, мин. 15 MB)\n" "$SPACE_VAL"
  fi

  if [ "$STATUS_PORT" = "OK" ]; then
    printf "  [${GREEN}OK${NC}]   Порт %s свободен\n" "$DEFAULT_PORT"
  else
    printf "  [${YELLOW}WARN${NC}] Порт %s занят\n" "$DEFAULT_PORT"
  fi

  printf "\n  ${CYAN}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}\n\n"
  printf "  ${BOLD}1${NC}  Установить  (Основной, порт %s)\n" "$DEFAULT_PORT"
  printf "  ${BOLD}2${NC}  Установить  (Предварительный, порт %s)\n" "$DEFAULT_PORT"
  printf "  ${BOLD}0${NC}  Выход\n\n"
  printf "${GREEN}>${NC} "
}

# Экран «Менеджер управления»
show_manager_menu() {
  local cur_version
  local port
  local channel_label
  local status_text
  local status_color
  local _ip
  local address
  local proto

  cur_version=$(get_version)
  port=$(grep -o '"port":[[:space:]]*[0-9]*' "$INSTALL_DIR/config.json" 2>/dev/null | grep -o '[0-9]*' || echo "$DEFAULT_PORT")
  channel_label="Основной"
  if [ "$CHANNEL" = "beta" ]; then
    channel_label="Предварительный"
  fi

  status_text="остановлен"
  status_color="$RED"
  if pgrep -x "$BINARY" >/dev/null 2>&1; then
    status_text="активен"
    status_color="$GREEN"
  fi

  proto=$(get_proto)
  _ip=$(ip -4 a s br0 2>/dev/null | sed -n 's/.*inet \([0-9.]*\).*/\1/p')
  _ip=${_ip:-"192.168.1.1"}
  address="${proto}://${_ip}:${port}"

  clear 2>/dev/null || printf '\033[2J\033[H'
  print_banner
  printf "  Версия:  ${CYAN}%s${NC}  ·  статус: ${status_color}%s${NC}\n" "$cur_version" "$status_text"
  printf "  Канал:   %s  ·  порт: %s\n" "$channel_label" "$port"
  printf "  Адрес:   ${CYAN}%s${NC}\n" "$address"
  printf "\n  ${CYAN}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}\n\n"

  printf "  ${BOLD}1${NC}  Проверить и установить обновления\n"
  printf "  ${BOLD}2${NC}  Управление службой  (старт / стоп / рестарт)\n"
  printf "  ${BOLD}3${NC}  Переключить канал   (сейчас: %s)\n" "$channel_label"
  printf "  ${BOLD}4${NC}  Переустановить панель  (сброс конфига)\n"
  printf "  ${BOLD}5${NC}  Удалить панель из системы\n"
  printf "  ${BOLD}0${NC}  Выход\n\n"
  printf "${GREEN}>${NC} "
}

# Подменю управления службой
manage_service_menu() {
  local choice
  local status_text
  local status_color
  while true; do
    status_text="остановлен"
    status_color="$RED"
    if pgrep -x "$BINARY" >/dev/null 2>&1; then
      status_text="активен"
      status_color="$GREEN"
    fi
    clear 2>/dev/null || printf '\033[2J\033[H'
    printf "\n${BOLD}${CYAN}  Управление службой${NC}  ·  статус: ${status_color}%s${NC}\n" "$status_text"
    printf "  ${CYAN}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}\n\n"
    printf "  ${BOLD}1${NC}  Запустить\n"
    printf "  ${BOLD}2${NC}  Остановить\n"
    printf "  ${BOLD}3${NC}  Перезапустить\n"
    printf "  ${BOLD}0${NC}  Назад\n\n"
    printf "${GREEN}>${NC} "
    read choice < /dev/tty || return
    
    case "$choice" in
      1) start_service; sleep 1 ;;
      2) stop_service; sleep 1 ;;
      3) stop_service; start_service; sleep 1 ;;
      0) return ;;
      *) error "Неверный выбор" ;;
    esac
  done
}

switch_channel() {
  local no_restart
  no_restart="${1:-false}"

  if [ "${CHANNEL_SET_BY_ARG:-false}" = "true" ]; then
    check_channel
  else
    if [ "$CHANNEL" = "stable" ]; then
      CHANNEL="beta"
    else
      CHANNEL="stable"
    fi
  fi

  if [ "$CHANNEL" = "beta" ]; then
    ok "Канал переключен на Предварительный (новые версии до выхода в Основной)"
  else
    ok "Канал переключен на Основной (проверенные версии)"
  fi

  mkdir -p "$INSTALL_DIR"
  echo "$CHANNEL" > "$INSTALL_DIR/channel"
  sync_config_update_channel
  if [ "$no_restart" != "true" ] && service_uses_install_dir; then
    stop_service && start_service
  fi
}

status_service() {
  if pgrep -x "$BINARY" >/dev/null 2>&1; then
    local pid
    pid=$(pgrep -x "$BINARY")
    ok "Служба $BINARY запущена (PID: $pid)"
    return 0
  else
    warn "Служба $BINARY остановлена"
    return 3
  fi
}

# check_channel — единственная точка проверки имени канала (файл channel или
# --channel). Допустимы stable и beta; всё остальное (в том числе имя прежнего
# канала) — stable с предупреждением, миграции нет. Имя печатается как данные.
check_channel() {
  case "$CHANNEL" in
    stable|beta) ;;
    *)
      warn "Неизвестный канал «$CHANNEL» — используется Основной (stable). Выберите канал в меню."
      CHANNEL="stable"
      ;;
  esac
}

# Обработка CLI-аргументов
parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --install|-i|install)
        INTERACTIVE="false"
        ACTION="install"
        shift
        ;;
      --update|-u|update)
        INTERACTIVE="false"
        ACTION="update"
        shift
        ;;
      --uninstall|-d|uninstall)
        INTERACTIVE="false"
        ACTION="uninstall"
        shift
        ;;
      --restart|-r|restart)
        INTERACTIVE="false"
        ACTION="restart"
        shift
        ;;
      --status|-s|status)
        INTERACTIVE="false"
        ACTION="status"
        shift
        ;;
      --init-script)
        INTERACTIVE="false"
        ACTION="init-script"
        shift
        ;;
      --switch-channel)
        INTERACTIVE="false"
        ACTION="switch_channel"
        shift
        ;;
      --purge)
        ARG_PURGE="true"
        shift
        ;;
      --channel|-c)
        if [ -n "$2" ]; then
          CHANNEL="$2"
          CHANNEL_SET_BY_ARG="true"
          shift 2
        else
          error "Параметр --channel требует значение (stable/beta)"
          exit 1
        fi
        ;;
      --port|-p)
        if [ -n "$2" ]; then
          ARG_PORT="$2"
          shift 2
        else
          error "Параметр --port требует значение"
          exit 1
        fi
        ;;
      --help|-h|help)
        print_banner
        printf "Использование: setup.sh [ОПЦИИ]\n\n"
        printf "Опции:\n"
        printf "  -i, --install         Установка панели (неинтерактивно)\n"
        printf "  -u, --update          Обновление панели\n"
        printf "  -d, --uninstall       Удаление панели\n"
        printf "      --purge           С --uninstall: удалить и данные панели (пароль, TLS, сессии)\n"
        printf "  -r, --restart         Перезапуск службы панели\n"
        printf "  -s, --status          Проверить статус службы\n"
        printf "      --init-script     Пересоздать init-скрипт службы (без загрузки и перезапуска)\n"
        printf "      --switch-channel  Переключить канал обновлений (без -c — на противоположный)\n"
        printf "  -c, --channel CH      Канал обновления (stable/beta)\n"
        printf "  -p, --port PORT       Порт для веб-интерфейса панели\n"
        printf "  -h, --help            Показать эту справку\n\n"
        exit 0
        ;;
      *)
        error "Неизвестный параметр: $1"
        exit 1
        ;;
    esac
  done

  if [ "${ARG_PURGE:-false}" = "true" ] && [ "${ACTION:-}" != "uninstall" ]; then
    error "Флаг --purge работает только вместе с --uninstall"
    exit 1
  fi
}

# ===== Главный цикл =====

# Allow test harness to source functions without executing main
[ -n "$SETUP_TEST_MODE" ] && return 0 2>/dev/null; true

INTERACTIVE="true"
CHANNEL="stable"
CHANNEL_SET_BY_ARG="false"
ARG_PORT=""
ARG_PURGE="false"

# Считываем сохраненный канал обновлений: приоритетно из update_channel в config.json,
# с откатом к файлу channel установщика.
cfg_channel=$(extract_config_json_string "$INSTALL_DIR/config.json" "update_channel")
case "$cfg_channel" in
  stable|beta)
    CHANNEL="$cfg_channel"
    ;;
  *)
    if [ -f "$INSTALL_DIR/channel" ]; then
      CHANNEL=$(tr -d '[:space:]' < "$INSTALL_DIR/channel")
    fi
    ;;
esac

# Считываем аргументы
parse_args "$@"
check_channel

# Автоопределение архитектуры роутера
detect_arch

# Автоопределение возможности интерактива
if [ "$INTERACTIVE" = "true" ]; then
  if [ ! -r /dev/tty ] || [ ! -t 1 ]; then
    INTERACTIVE="false"
    ACTION="install"
  fi
fi

# Неинтерактивное выполнение
if [ "$INTERACTIVE" = "false" ]; then
  case "$ACTION" in
    install)
      do_install
      exit $?
      ;;
    update)
      do_update
      exit $?
      ;;
    uninstall)
      do_uninstall
      exit $?
      ;;
    restart)
      stop_service
      start_service
      exit $?
      ;;
    status)
      status_service
      exit $?
      ;;
    init-script)
      check_entware
      create_init_script
      exit $?
      ;;
    switch_channel)
      switch_channel
      exit $?
      ;;
    *)
      # По умолчанию ставим stable
      do_install
      exit $?
      ;;
  esac
fi

# Интерактивный режим
if [ -f "$BIN_PATH" ]; then
  # Режим «Менеджер управления»
  while true; do
    show_manager_menu
    read choice < /dev/tty || {
      warn "Терминал недоступен, выход."
      exit 1
    }
    
    case "$choice" in
      1)
        do_update
        ;;
      2)
        manage_service_menu
        continue
        ;;
      3)
        CHANNEL_SET_BY_ARG="false"
        if [ "$CHANNEL" = "stable" ]; then
          _next_ch="beta"
          _ch_label="Предварительный"
        else
          _next_ch="stable"
          _ch_label="Основной"
        fi
        printf "\nПереключить канал на «%s» и установить его актуальную версию сейчас? [Y/n]: " "$_ch_label"
        read response < "$TTY_DEV" || response="n"
        case "$response" in
          [Nn]*)
            switch_channel
            ;;
          *)
            CHANNEL="$_next_ch"
            if [ "$CHANNEL" = "beta" ]; then
              ok "Канал переключен на Предварительный (новые версии до выхода в Основной)"
            else
              ok "Канал переключен на Основной (проверенные версии)"
            fi
            do_update
            ;;
        esac
        ;;
      4)
        printf "\nПереустановить панель и сбросить конфиг? [y/N]: "
        read response < /dev/tty
        case "$response" in
          [Yy])
            rm -f "$INSTALL_DIR/config.json"
            do_install
            ;;
          *)
            info "Отменено"
            ;;
        esac
        ;;
      5)
        do_uninstall
        if [ ! -f "$BIN_PATH" ]; then
          exit 0
        fi
        ;;
      0)
        ok "До свидания!"
        exit 0
        ;;
      *)
        error "Неверный выбор"
        continue
        ;;
    esac
    printf "\n${CYAN}Нажмите Enter для продолжения...${NC}"
    read dummy < "$TTY_DEV" || true
  done
else
  # Режим «Мастер установки»
  while true; do
    show_installer_menu
    read choice < /dev/tty || {
      warn "Терминал недоступен, запускаем стандартную установку..."
      CHANNEL="stable"
      do_install
      exit $?
    }
    
    case "$choice" in
      1)
        CHANNEL="stable"
        do_install
        exit $?
        ;;
      2)
        CHANNEL="beta"
        do_install
        exit $?
        ;;
      0)
        ok "До свидания!"
        exit 0
        ;;
      *)
        error "Неверный выбор"
        ;;
    esac
    printf "\nНажмите Enter для продолжения..."
    read dummy < /dev/tty || true
  done
fi

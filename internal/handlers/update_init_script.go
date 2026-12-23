package handlers

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const defaultInitScriptPath = "/opt/etc/init.d/S99xcp"

// EnsureUpdatedInitScript проверяет init-скрипт службы панели (обычно
// /opt/etc/init.d/S99xcp) и, если в нём отсутствует функция xcp_stop()
// (устаревший скрипт, делегирующий stop/restart в rc.func с окном ~10 с),
// атомарно обновляет его на актуальный шаблон ожидания реального выхода
// процесса с правами 0755 (WR-05).
//
// Если файл отсутствует (не-Entware окружение или нестандартный запуск) либо
// уже содержит xcp_stop(), ничего не меняет и возвращает (false, nil).
func EnsureUpdatedInitScript(initPath string) (bool, error) {
	if initPath == "" {
		return false, nil
	}

	info, err := os.Lstat(initPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("init script %s is not a regular file", initPath)
	}

	raw, err := os.ReadFile(initPath)
	if err != nil {
		return false, err
	}
	content := string(raw)
	if strings.Contains(content, "xcp_stop()") {
		return false, nil
	}

	procs, installDir, argsLine := parseInitScriptParams(content)
	updated := renderInitScript(procs, installDir, argsLine)
	if err := utils.AtomicWriteFile(initPath, []byte(updated), 0o755); err != nil {
		return false, err
	}
	return true, nil
}

// parseInitScriptParams извлекает PROCS, каталог установки и ARGS из прежнего
// init-скрипта, чтобы сохранить нестандартные пути при автообновлении.
func parseInitScriptParams(content string) (procs, installDir, argsLine string) {
	procs = "xcp"
	installDir = "/opt/etc/xcp"
	argsLine = `"-config /opt/etc/xcp/config.json"`

	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "PROCS="):
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "PROCS="))
			val = strings.Trim(val, `"'`)
			if val != "" && !strings.ContainsAny(val, " \t\r\n;$`") {
				procs = val
			}
		case strings.HasPrefix(trimmed, "ARGS="):
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "ARGS="))
			if val != "" && !strings.ContainsAny(val, "\r\n;`$") {
				argsLine = val
				unquoted := strings.Trim(val, `"'`)
				fields := strings.Fields(unquoted)
				for i := 0; i+1 < len(fields); i++ {
					if fields[i] == "-config" && strings.HasPrefix(fields[i+1], "/") {
						installDir = filepath.Dir(fields[i+1])
						break
					}
				}
			}
		}
	}
	return procs, installDir, argsLine
}

// renderInitScript собирает актуальный текст S99xcp (синхронен с init_script_body
// из scripts/setup.sh): stop и restart ждут реального выхода процесса по pidof.
func renderInitScript(procs, installDir, argsLine string) string {
	return fmt.Sprintf(`#!/bin/sh
ENABLED=yes
PROCS=%s
ARGS=%s
PREARGS=""
DESC="XKeen Control Panel"
PATH=/opt/sbin:/opt/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

# Runtime environment overrides
if [ -f %s/xcp.env ]; then
    set -a
    . %s/xcp.env
    set +a
fi

# Escape hatch for Green Tea GC if needed (Go 1.26 default):
# export GOEXPERIMENT=nogreenteagc

# stop и restart ждут настоящего выхода процесса: поток, стоящий в ожидании
# носителя, держит процесс до возврата системного вызова, а запуск при живом
# процессе ответил бы «already running».
XCP_STOP_TIMEOUT=${XCP_STOP_TIMEOUT:-60}
XCP_STOP_KILL_AFTER=${XCP_STOP_KILL_AFTER:-20}

xcp_stop() {
    if [ -z "$(pidof $PROCS)" ]; then
        echo " $DESC is not running."
        return 0
    fi
    if usleep 0 2>/dev/null; then
        _nap="usleep 200000"
        _hz=5
    else
        _nap="sleep 1"
        _hz=1
    fi
    echo -n " Shutting down $PROCS... "
    killall $PROCS 2>/dev/null
    _n=0
    while [ -n "$(pidof $PROCS)" ]; do
        if [ "$_n" -ge $((XCP_STOP_TIMEOUT * _hz)) ]; then
            echo "failed."
            return 255
        fi
        if [ "$_n" -eq $((XCP_STOP_KILL_AFTER * _hz)) ]; then
            killall -9 $PROCS 2>/dev/null
        fi
        $_nap
        _n=$((_n + 1))
    done
    echo "done."
    return 0
}

case "$1" in
    stop)
        xcp_stop
        ;;
    restart)
        xcp_stop && . /opt/etc/init.d/rc.func start "$2"
        ;;
    *)
        . /opt/etc/init.d/rc.func
        ;;
esac
`, procs, argsLine, installDir, installDir)
}

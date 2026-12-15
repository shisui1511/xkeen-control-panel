package handlers

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const defaultInitScriptPath = "/opt/etc/init.d/S99xcp"

const initScriptTemplate = `#!/bin/sh
ENABLED=yes
PROCS=%s
ARGS="-config %s/config.json"
PREARGS=""
DESC="XKeen Control Panel"
PATH=%s

# Runtime environment overrides
if [ -f %s/xcp.env ]; then
    set -a
    . %s/xcp.env
    set +a
fi

# Escape hatch for Green Tea GC if needed:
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
`

// EnsureUpdatedInitScript обновляет устаревший init-скрипт Entware (без функции
// xcp_stop()) до актуального варианта, ожидающего реального выхода процесса при
// stop/restart (WR-05). При отсутствии initPath или уже обновлённом скрипте
// ничего не делает; резервная копия пишется без права запуска (0600).
func EnsureUpdatedInitScript(initPath, binPath, dataDir string) error {
	if initPath == "" {
		return nil
	}
	existing, err := os.ReadFile(initPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read init script %s: %w", initPath, err)
	}
	if bytes.Contains(existing, []byte("xcp_stop()")) {
		return nil
	}
	// Права 0600 без +x: rc.unslung запускает все исполняемые S* в init.d.
	if err := utils.AtomicWriteFile(initPath+".bak", existing, 0o600); err != nil {
		return fmt.Errorf("backup init script %s: %w", initPath, err)
	}
	body := renderInitScript(binPath, dataDir)
	if err := utils.AtomicWriteFile(initPath, body, 0o755); err != nil {
		return fmt.Errorf("write init script %s: %w", initPath, err)
	}
	log.Printf("Update: updated init script %s (backup saved to %s.bak)", initPath, initPath)
	return nil
}

func renderInitScript(binPath, dataDir string) []byte {
	procs := "xcp"
	pathEnv := "/opt/sbin:/opt/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	if binPath != "" {
		cleanBin := filepath.Clean(binPath)
		if base := filepath.Base(cleanBin); base != "" && base != "." && base != "/" {
			procs = base
		}
		if dir := filepath.Dir(cleanBin); dir != "" && dir != "." && !strings.Contains(":"+pathEnv+":", ":"+dir+":") {
			pathEnv = dir + ":" + pathEnv
		}
	}
	installDir := "/opt/etc/xcp"
	if dataDir != "" {
		if cleanDir := filepath.Clean(dataDir); cleanDir != "." {
			installDir = cleanDir
		}
	}
	return []byte(fmt.Sprintf(initScriptTemplate, procs, installDir, pathEnv, installDir, installDir))
}

//go:build router

// router-area: update

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
)

// Каналы установщика и чистая переустановка: настоящий scripts/setup.sh этой
// сборки запускается на устройстве (копия из XCP_RT_SETUP, go-suite.sh) и
// только во временном каталоге: XCP_INSTALL_DIR, XCP_BIN_PATH, XCP_INIT_SCRIPT,
// XCP_PURGE_XRAY_DIR, XCP_PURGE_MIHOMO_DIR и XCP_TTY_DEV указывают внутрь
// t.TempDir(), а XCP_BINARY=xcp-rt-noop (<= 15 байт TASK_COMM_LEN) исключает
// остановку живого демона /opt/sbin/xcp при --uninstall --purge.
//
// Работающая панель, /opt/sbin/xcp, /opt/etc/xcp и настоящий init-скрипт не
// затрагиваются: проверяются справка (--help), чтение/валидация файла channel
// (--status), синхронизация update_channel в config.json (--update, когда
// версия стенда равна последней версии канала), миграция $DataDir/channel в
// config.Load и безопасная очистка только xcp-* артефактов ядер с откатом
// config.yaml при --uninstall --purge.

const (
	rtSetupUnknownMark = "Неизвестный канал «%s» — используется Основной (stable)"
	rtSetupUpToDate    = "Уже установлена последняя версия: v"
	rtSetupLiveBin     = "/opt/sbin/xcp"
	rtSetupUpdateLimit = 120 * time.Second
)

// rtSetupRun запускает установщик с окружением, указывающим во временный каталог dir.
// Возвращает объединённый вывод и код выхода.
func rtSetupRun(t *testing.T, dir string, timeout time.Duration, args ...string) (string, int) {
	t.Helper()
	script := routertest.SetupScript(t)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	argv := []string{
		"XCP_INSTALL_DIR=" + dir,
		"XCP_BIN_PATH=" + filepath.Join(dir, "xcp"),
		"XCP_INIT_SCRIPT=" + filepath.Join(dir, "S99xcp"),
		"sh", script,
	}
	argv = append(argv, args...)
	stdout, stderr, code := routertest.Exec(ctx, "env", argv...)
	return stdout + stderr, code
}

// rtSetupUnknownWarn — предупреждение установщика о неизвестном канале name.
func rtSetupUnknownWarn(name string) string {
	return strings.Replace(rtSetupUnknownMark, "%s", name, 1)
}

// rtSetupStatusOK — --status печатает состояние службы: код 0 (запущена) или 3.
func rtSetupStatusOK(code int) bool { return code == 0 || code == 3 }

// rtSetupChannelFile читает файл channel установщика во временном каталоге.
func rtSetupChannelFile(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "channel"))
	if err != nil {
		t.Fatalf("файл channel не читается: %v", err)
	}
	return strings.TrimSpace(string(data))
}

// rtSetupLatest — текущая и последняя версии канала по панели; ok=false, если
// проверка обновлений недоступна (нет интернета у стенда) — путь --update не проверяется.
func rtSetupLatest(t *testing.T, p *routertest.Panel, channel string) (current, latest string, ok bool) {
	t.Helper()
	var env rtUpdEnv[struct {
		CurrentVersion string `json:"current_version"`
		LatestVersion  string `json:"latest_version"`
	}]
	status, err := p.GetJSON("/api/update/check?channel="+channel, &env)
	if err != nil || status != http.StatusOK {
		t.Logf("проверка обновлений канала %s недоступна: статус %d, ошибка %v", channel, status, err)
		return "", "", false
	}
	return strings.TrimPrefix(env.Data.CurrentVersion, "v"), strings.TrimPrefix(env.Data.LatestVersion, "v"), true
}

func rtSetupCopyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("исходный файл не открывается: %v", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatalf("копия не создаётся: %v", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("копирование не удалось: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("копия не закрывается: %v", err)
	}
}

func TestRouterSetupChannel(t *testing.T) {
	routertest.OneCore(t, "установщик setup.sh и выбор канала обновлений панели не зависят от активного ядра", "TestRouterUpdateChannels")

	t.Run("help", func(t *testing.T) {
		out, code := rtSetupRun(t, t.TempDir(), 30*time.Second, "--help")
		if code != 0 {
			t.Fatalf("--help: код %d, вывод: %s", code, out)
		}
		if !strings.Contains(out, "stable/beta") {
			t.Errorf("справка не называет каналы stable/beta: %s", out)
		}
		if strings.Contains(strings.ToLower(out), "prerelease") {
			t.Errorf("справка упоминает прежний канал: %s", out)
		}
	})

	t.Run("unknown-channel", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "channel"), []byte("prerelease\n"), 0o644); err != nil {
			t.Fatalf("файл channel не создан: %v", err)
		}
		out, code := rtSetupRun(t, dir, 30*time.Second, "--status")
		if !rtSetupStatusOK(code) {
			t.Fatalf("--status: код %d, вывод: %s", code, out)
		}
		if n := strings.Count(out, rtSetupUnknownWarn("prerelease")); n != 1 {
			t.Errorf("предупреждение о неизвестном канале встретилось %d раз, нужно ровно 1: %s", n, out)
		}
		if got := rtSetupChannelFile(t, dir); got != "prerelease" {
			t.Errorf("--status переписал файл channel: %q", got)
		}
	})

	t.Run("channel-flag", func(t *testing.T) {
		out, code := rtSetupRun(t, t.TempDir(), 30*time.Second, "--channel", "beta", "--status")
		if !rtSetupStatusOK(code) {
			t.Fatalf("--channel beta --status: код %d, вывод: %s", code, out)
		}
		if strings.Contains(out, "Неизвестный канал") {
			t.Errorf("канал beta признан неизвестным: %s", out)
		}
		out, code = rtSetupRun(t, t.TempDir(), 30*time.Second, "--channel", "nightly", "--status")
		if !rtSetupStatusOK(code) {
			t.Fatalf("--channel nightly --status: код %d, вывод: %s", code, out)
		}
		if n := strings.Count(out, rtSetupUnknownWarn("nightly")); n != 1 {
			t.Errorf("предупреждение о канале nightly встретилось %d раз, нужно ровно 1: %s", n, out)
		}
	})

	for _, channel := range []string{"stable", "beta"} {
		t.Run("update-"+channel, func(t *testing.T) {
			p := routertest.NewPanel(t)
			current, latest, ok := rtSetupLatest(t, p, channel)
			if !ok {
				t.Skipf("проверка обновлений канала %s недоступна: путь --update не проверяется", channel)
			}
			if latest == "" || current != latest {
				t.Skipf("версия стенда %s не последняя в канале %s (%s): путь --update не проверяется", current, channel, latest)
			}

			before, err := os.Stat(rtSetupLiveBin)
			if err != nil {
				t.Fatalf("бинарник панели не найден: %v", err)
			}
			dir := t.TempDir()
			rtSetupCopyFile(t, rtSetupLiveBin, filepath.Join(dir, "xcp"))
			otherChannel := "beta"
			if channel == "beta" {
				otherChannel = "stable"
			}
			cfgBytes, err := json.Marshal(map[string]any{
				"data_dir":       dir,
				"update_channel": otherChannel,
				"https":          map[string]any{"enabled": true},
			})
			if err != nil {
				t.Fatalf("маршалинг тестового config.json: %v", err)
			}
			cfgPath := filepath.Join(dir, "config.json")
			if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
				t.Fatalf("запись тестового config.json: %v", err)
			}

			out, code := rtSetupRun(t, dir, rtSetupUpdateLimit, "--channel", channel, "--update")
			if code != 0 {
				t.Errorf("--update: код %d, вывод: %s", code, out)
			}
			if want := rtSetupUpToDate + latest; !strings.Contains(out, want) {
				t.Errorf("установщик выбрал для канала %s не ту версию, что панель (%s): %s", channel, latest, out)
			}
			if got := rtSetupChannelFile(t, dir); got != channel {
				t.Errorf("файл channel содержит %q, нужно %q", got, channel)
			}
			loadedCfg, err := config.Load(cfgPath)
			if err != nil {
				t.Fatalf("чтение config.json после --update: %v", err)
			}
			if loadedCfg.UpdateChannel != channel {
				t.Errorf("update_channel в config.json после --update = %q, нужно %q", loadedCfg.UpdateChannel, channel)
			}

			after, err := os.Stat(rtSetupLiveBin)
			if err != nil {
				t.Fatalf("бинарник панели пропал: %v", err)
			}
			if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
				t.Errorf("бинарник панели изменился: размер %d→%d, время %s→%s",
					before.Size(), after.Size(), before.ModTime(), after.ModTime())
			}
			if status, err := p.GetJSON("/api/update/check?channel="+channel, nil); err != nil || status != http.StatusOK {
				t.Errorf("панель после --update не отвечает: статус %d, ошибка %v", status, err)
			}
		})
	}

	t.Run("config-load-channel-migration", func(t *testing.T) {
		writeCfg := func(t *testing.T, dir, channelBody string) *config.Config {
			t.Helper()
			raw, err := json.Marshal(map[string]any{
				"data_dir": dir,
				"https":    map[string]any{"enabled": true},
			})
			if err != nil {
				t.Fatalf("маршалинг config.json: %v", err)
			}
			cfgPath := filepath.Join(dir, "config.json")
			if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
				t.Fatalf("запись config.json: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "channel"), []byte(channelBody), 0o644); err != nil {
				t.Fatalf("запись channel: %v", err)
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			return cfg
		}

		betaCfg := writeCfg(t, t.TempDir(), "beta\n")
		if betaCfg.UpdateChannel != "beta" || !betaCfg.NeedsSave {
			t.Errorf("миграция channel=beta: UpdateChannel=%q NeedsSave=%v, ожидались beta и true",
				betaCfg.UpdateChannel, betaCfg.NeedsSave)
		}

		badCfg := writeCfg(t, t.TempDir(), "nightly\n")
		if badCfg.UpdateChannel != "stable" || badCfg.NeedsSave {
			t.Errorf("миграция мусорного channel: UpdateChannel=%q NeedsSave=%v, ожидались stable и false",
				badCfg.UpdateChannel, badCfg.NeedsSave)
		}
	})

	t.Run("uninstall-purge-isolated", func(t *testing.T) {
		p := routertest.NewPanel(t)
		base := t.TempDir()
		installDir := filepath.Join(base, "xcp")
		binPath := filepath.Join(base, "xcp-bin")
		initPath := filepath.Join(base, "S99xcp")
		xrayDir := filepath.Join(base, "xray")
		mihomoDir := filepath.Join(base, "mihomo")
		noTTY := filepath.Join(base, "no-tty")

		for _, dir := range []string{
			installDir,
			xrayDir,
			filepath.Join(mihomoDir, "profiles"),
			filepath.Join(mihomoDir, "proxy_providers"),
			filepath.Join(mihomoDir, "rule_providers"),
		} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("создание %s: %v", dir, err)
			}
		}

		if err := os.WriteFile(binPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("создание заглушки бинарника: %v", err)
		}
		if err := os.WriteFile(initPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("создание заглушки init-скрипта: %v", err)
		}
		cfgRaw, err := json.Marshal(map[string]any{
			"data_dir":          installDir,
			"xray_config_dir":   xrayDir,
			"mihomo_config_dir": mihomoDir,
			"update_channel":    "beta",
		})
		if err != nil {
			t.Fatalf("маршалинг config.json: %v", err)
		}
		if err := os.WriteFile(filepath.Join(installDir, "config.json"), cfgRaw, 0o600); err != nil {
			t.Fatalf("запись config.json: %v", err)
		}
		if err := os.WriteFile(filepath.Join(installDir, "channel"), []byte("beta\n"), 0o644); err != nil {
			t.Fatalf("запись channel: %v", err)
		}

		panelArtifacts := map[string]string{
			filepath.Join(xrayDir, "99_xcp-log.json"):                    `{"log":{"loglevel":"warning"}}`,
			filepath.Join(xrayDir, "03_inbounds.xcp-inbounds.json"):      `{"inbounds":[]}`,
			filepath.Join(xrayDir, "04_outbounds.xcp-sub.tail.json"):     `{"outbounds":[]}`,
			filepath.Join(mihomoDir, "proxy_providers", "xcp-sub.yaml"):  "proxies: []\n",
			filepath.Join(mihomoDir, "rule_providers", "xcp-ls-ads.txt"): "DOMAIN,example.invalid\n",
			filepath.Join(mihomoDir, "profiles", "xcp-main.yaml"):        "mixed-port: 19000\n",
		}
		for path, body := range panelArtifacts {
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatalf("запись артефакта %s: %v", path, err)
			}
		}

		userFiles := map[string][]byte{
			filepath.Join(xrayDir, "05_routing.json"):                 []byte("{\"routing\":{\"rules\":[]}}\n"),
			filepath.Join(xrayDir, "04_outbounds.json"):               []byte("{\"outbounds\":[{\"tag\":\"direct\",\"protocol\":\"freedom\"}]}\n"),
			filepath.Join(mihomoDir, "profiles", "config-xkeen.yaml"): []byte("mixed-port: 19001\nproxies: []\n"),
			filepath.Join(mihomoDir, "profiles", "my-user.yaml"):      []byte("mixed-port: 19002\n# user profile\n"),
		}
		for path, body := range userFiles {
			if err := os.WriteFile(path, body, 0o644); err != nil {
				t.Fatalf("запись пользовательского файла %s: %v", path, err)
			}
		}

		mihomoCfgLink := filepath.Join(mihomoDir, "config.yaml")
		if err := os.Symlink("profiles/xcp-main.yaml", mihomoCfgLink); err != nil {
			t.Fatalf("создание симлинка config.yaml: %v", err)
		}

		script := routertest.SetupScript(t)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		stdout, stderr, code := routertest.Exec(ctx, "env",
			"XCP_BINARY=xcp-rt-noop",
			"XCP_TTY_DEV="+noTTY,
			"XCP_INSTALL_DIR="+installDir,
			"XCP_BIN_PATH="+binPath,
			"XCP_INIT_SCRIPT="+initPath,
			"XCP_PURGE_XRAY_DIR="+xrayDir,
			"XCP_PURGE_MIHOMO_DIR="+mihomoDir,
			"sh", script, "--uninstall", "--purge",
		)
		out := stdout + stderr
		if code != 0 {
			t.Fatalf("--uninstall --purge: код %d, вывод: %s", code, out)
		}

		for _, removed := range []string{installDir, binPath, initPath} {
			if _, err := os.Lstat(removed); !os.IsNotExist(err) {
				t.Errorf("путь %s не удалён после --uninstall --purge: err=%v", removed, err)
			}
		}
		for path := range panelArtifacts {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("служебный файл панели %s не удалён после --uninstall --purge: err=%v", path, err)
			}
		}
		for path, want := range userFiles {
			got, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("пользовательский файл %s не читается после --uninstall --purge: %v", path, err)
				continue
			}
			if !bytes.Equal(got, want) {
				t.Errorf("пользовательский файл %s изменён после --uninstall --purge", path)
			}
		}
		target, err := os.Readlink(mihomoCfgLink)
		if err != nil {
			t.Fatalf("симлинк %s не читается: %v", mihomoCfgLink, err)
		}
		if target != "profiles/config-xkeen.yaml" {
			resolved, resErr := filepath.EvalSymlinks(mihomoCfgLink)
			wantResolved, _ := filepath.EvalSymlinks(filepath.Join(mihomoDir, "profiles", "config-xkeen.yaml"))
			if resErr != nil || resolved != wantResolved {
				t.Errorf("config.yaml указывает на %q (%q), ожидался profiles/config-xkeen.yaml", target, resolved)
			}
		}
		if status, err := p.GetJSON("/api/auth/me", nil); err != nil || status != http.StatusOK {
			t.Errorf("живая панель стенда не отвечает после изолированного --uninstall --purge: статус %d, ошибка %v", status, err)
		}
	})
}

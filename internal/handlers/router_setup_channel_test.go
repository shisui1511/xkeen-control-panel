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
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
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
		if !strings.Contains(out, "--switch-channel") {
			t.Errorf("справка не содержит флаг --switch-channel: %s", out)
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

	t.Run("switch-channel-and-config-sync", func(t *testing.T) {
		script := routertest.SetupScript(t)
		runSwitch := func(t *testing.T, dir string, args ...string) (string, int) {
			t.Helper()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			argv := []string{
				"XCP_BINARY=xcp-rt-noop",
				"XCP_INSTALL_DIR=" + dir,
				"XCP_BIN_PATH=" + filepath.Join(dir, "xcp"),
				"XCP_INIT_SCRIPT=" + filepath.Join(dir, "S99xcp"),
				"sh", script,
			}
			argv = append(argv, args...)
			stdout, stderr, code := routertest.Exec(ctx, "env", argv...)
			return stdout + stderr, code
		}

		// 1) Старый config.json без ключа update_channel: --switch-channel без -c
		// переключает дефолтный stable на противоположный beta и вставляет ключ в JSON.
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.json")
		legacyCfg := "{\n  \"data_dir\": \"" + dir + "\",\n  \"https\": {\n    \"enabled\": true\n  }\n}\n"
		if err := os.WriteFile(cfgPath, []byte(legacyCfg), 0o600); err != nil {
			t.Fatalf("запись старого config.json: %v", err)
		}

		if out, code := runSwitch(t, dir, "--switch-channel"); code != 0 {
			t.Fatalf("--switch-channel (stable->beta): код %d, вывод: %s", code, out)
		}
		if got := rtSetupChannelFile(t, dir); got != "beta" {
			t.Errorf("файл channel после первого --switch-channel = %q, ожидался beta", got)
		}
		if loaded, err := config.Load(cfgPath); err != nil {
			t.Fatalf("config.Load после вставки update_channel: %v", err)
		} else if loaded.UpdateChannel != "beta" {
			t.Errorf("config.UpdateChannel после вставки = %q, ожидался beta", loaded.UpdateChannel)
		}

		// Повторный --switch-channel без -c возвращает на противоположный stable.
		if out, code := runSwitch(t, dir, "--switch-channel"); code != 0 {
			t.Fatalf("--switch-channel (beta->stable): код %d, вывод: %s", code, out)
		}
		if got := rtSetupChannelFile(t, dir); got != "stable" {
			t.Errorf("файл channel после второго --switch-channel = %q, ожидался stable", got)
		}
		if loaded, err := config.Load(cfgPath); err != nil || loaded.UpdateChannel != "stable" {
			t.Errorf("config.UpdateChannel после второго --switch-channel = %q (err=%v), ожидался stable", loaded.UpdateChannel, err)
		}

		// Явный -c beta --switch-channel задаёт beta.
		if out, code := runSwitch(t, dir, "-c", "beta", "--switch-channel"); code != 0 {
			t.Fatalf("-c beta --switch-channel: код %d, вывод: %s", code, out)
		}
		if got := rtSetupChannelFile(t, dir); got != "beta" {
			t.Errorf("файл channel после -c beta --switch-channel = %q, ожидался beta", got)
		}
		if loaded, err := config.Load(cfgPath); err != nil || loaded.UpdateChannel != "beta" {
			t.Errorf("config.UpdateChannel после -c beta --switch-channel = %q (err=%v), ожидался beta", loaded.UpdateChannel, err)
		}

		// 2) Пустой объект {} в config.json: вставка update_channel без висячей запятой.
		emptyDir := t.TempDir()
		emptyCfgPath := filepath.Join(emptyDir, "config.json")
		if err := os.WriteFile(emptyCfgPath, []byte("{}\n"), 0o600); err != nil {
			t.Fatalf("запись пустого config.json: %v", err)
		}
		if out, code := runSwitch(t, emptyDir, "--switch-channel"); code != 0 {
			t.Fatalf("--switch-channel на пустом {}: код %d, вывод: %s", code, out)
		}
		rawEmpty, err := os.ReadFile(emptyCfgPath)
		if err != nil {
			t.Fatalf("чтение обновлённого {}: %v", err)
		}
		var parsed map[string]any
		if err := json.Unmarshal(rawEmpty, &parsed); err != nil {
			t.Fatalf("невалидный JSON после вставки в {}: %v (%s)", err, string(rawEmpty))
		}
		if parsed["update_channel"] != "beta" {
			t.Errorf("update_channel в {} = %v, ожидался beta (%s)", parsed["update_channel"], string(rawEmpty))
		}
	})

	t.Run("panel-backup-save-and-prune", func(t *testing.T) {
		script := routertest.SetupScript(t)
		dir := t.TempDir()
		srcBin := filepath.Join(dir, "xcp-sample")
		if err := os.WriteFile(srcBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("запись фиктивного бинарника: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		shCmd := `. "$1"; ` +
			`for v in v0.34.0+g1111111 v0.34.1+g2222222 v0.34.2+g3333333 v0.34.3+g4444444 v0.34.4+g5555555 v0.34.5+g6666666 v0.34.6+g7777777; do ` +
			`  save_panel_backup "$2" "$v" || exit 1; ` +
			`done; ` +
			`prune_panel_backups 5`
		stdout, stderr, code := routertest.Exec(ctx, "env",
			"SETUP_TEST_MODE=1",
			"XCP_BINARY=xcp-rt-noop",
			"XCP_INSTALL_DIR="+dir,
			"XCP_BIN_PATH="+filepath.Join(dir, "xcp"),
			"XCP_INIT_SCRIPT="+filepath.Join(dir, "S99xcp"),
			"sh", "-c", shCmd, "--", script, srcBin,
		)
		if code != 0 {
			t.Fatalf("save_panel_backup/prune_panel_backups: код %d, вывод: %s%s", code, stdout, stderr)
		}
		backups, err := listBackups(filepath.Join(dir, "backup"))
		if err != nil {
			t.Fatalf("listBackups: %v", err)
		}
		if len(backups) != 5 {
			t.Fatalf("ожидалось ровно 5 резервных копий после ротации, получено %d: %+v", len(backups), backups)
		}
		wantVersions := []string{"0.34.6", "0.34.5", "0.34.4", "0.34.3", "0.34.2"}
		for i, want := range wantVersions {
			if backups[i].Version != want {
				t.Errorf("backups[%d].Version = %q, ожидалось %q (name=%q)", i, backups[i].Version, want, backups[i].Name)
			}
			if strings.Contains(backups[i].Name, "+") {
				t.Errorf("backups[%d].Name содержит build-метаданные '+': %q", i, backups[i].Name)
			}
		}

		// Проверка extract_non_draft_release_tags на роутерном BusyBox awk и
		// отката restore_channel_state при изначально отсутствующем update_channel.
		sampleJSON := `[{"tag_name":"v0.35.0-beta.2","draft":true,"body":"draft"},{"tag_name":"v0.35.0-beta.1","draft":false,"author":{"draft":true},"body":"text with \"draft\": true"},{"tag_name":"v0.34.0","draft":false}]`
		draftCtx, draftCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer draftCancel()
		draftCmd := `. "$1"; printf '%s\n' "$2" | extract_non_draft_release_tags`
		dOut, dErr, dCode := routertest.Exec(draftCtx, "env",
			"SETUP_TEST_MODE=1",
			"XCP_INSTALL_DIR="+dir,
			"sh", "-c", draftCmd, "--", script, sampleJSON,
		)
		if dCode != 0 {
			t.Fatalf("extract_non_draft_release_tags: код %d, вывод: %s%s", dCode, dOut, dErr)
		}
		gotTags := strings.Fields(strings.TrimSpace(dOut))
		if len(gotTags) != 2 || gotTags[0] != "v0.35.0-beta.1" || gotTags[1] != "v0.34.0" {
			t.Errorf("extract_non_draft_release_tags = %v, ожидались [v0.35.0-beta.1 v0.34.0]", gotTags)
		}

		restoreDir := t.TempDir()
		restoreCfgPath := filepath.Join(restoreDir, "config.json")
		if err := os.WriteFile(restoreCfgPath, []byte("{\"port\":8090}\n"), 0o600); err != nil {
			t.Fatalf("запись config.json для restore_channel_state: %v", err)
		}
		restoreCmd := `. "$1"; CHANNEL="beta"; sync_config_update_channel || exit 1; restore_channel_state "false" "" ""`
		rOut, rErr, rCode := routertest.Exec(draftCtx, "env",
			"SETUP_TEST_MODE=1",
			"XCP_INSTALL_DIR="+restoreDir,
			"sh", "-c", restoreCmd, "--", script,
		)
		if rCode != 0 {
			t.Fatalf("restore_channel_state: код %d, вывод: %s%s", rCode, rOut, rErr)
		}
		if fi, err := os.Stat(restoreCfgPath); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("права config.json после sync/restore = %v (err=%v), ожидались 0600", fi, err)
		}
		if loaded, err := config.Load(restoreCfgPath); err != nil || loaded.UpdateChannel != "stable" {
			t.Errorf("UpdateChannel после restore_channel_state(false, \"\", \"\") = %q (err=%v), ожидался stable", loaded.UpdateChannel, err)
		}
	})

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

	t.Run("ensure-updated-init-script", func(t *testing.T) {
		dir := t.TempDir()
		initPath := filepath.Join(dir, "S99xcp")
		legacy := "#!/bin/sh\nENABLED=yes\nPROCS=xcp\nARGS=\"-config " + filepath.Join(dir, "config.json") + "\"\n. /opt/etc/init.d/rc.func\n"
		if err := os.WriteFile(initPath, []byte(legacy), 0o644); err != nil {
			t.Fatalf("запись устаревшего init-скрипта: %v", err)
		}

		updated, err := EnsureUpdatedInitScript(initPath)
		if err != nil {
			t.Fatalf("EnsureUpdatedInitScript: %v", err)
		}
		if !updated {
			t.Fatal("EnsureUpdatedInitScript: ожидалось updated=true для устаревшего скрипта")
		}

		raw, err := os.ReadFile(initPath)
		if err != nil {
			t.Fatalf("чтение обновлённого init-скрипта: %v", err)
		}
		if !strings.Contains(string(raw), "xcp_stop()") {
			t.Error("обновлённый init-скрипт не содержит xcp_stop()")
		}
		info, err := os.Stat(initPath)
		if err != nil {
			t.Fatalf("stat обновлённого init-скрипта: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o755 {
			t.Errorf("права обновлённого init-скрипта = %#o, ожидались 0755", perm)
		}

		updatedAgain, err := EnsureUpdatedInitScript(initPath)
		if err != nil {
			t.Fatalf("повторный EnsureUpdatedInitScript: %v", err)
		}
		if updatedAgain {
			t.Error("повторный EnsureUpdatedInitScript должен быть идемпотентным (updated=false)")
		}

		missingUpdated, err := EnsureUpdatedInitScript(filepath.Join(dir, "S99missing"))
		if err != nil || missingUpdated {
			t.Errorf("отсутствующий init-скрипт: updated=%v err=%v, ожидались false и nil", missingUpdated, err)
		}

		linkPath := filepath.Join(dir, "S99link")
		if err := os.Symlink(initPath, linkPath); err != nil {
			t.Fatalf("создание симлинка init-скрипта: %v", err)
		}
		if _, err := EnsureUpdatedInitScript(linkPath); err == nil {
			t.Error("EnsureUpdatedInitScript должен отклонять симлинк вместо обычного файла")
		}
	})

	t.Run("cleanup-stale-temp-files", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "data")
		tmpDir := filepath.Join(base, "tmp")
		for _, d := range []string{dataDir, tmpDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatalf("создание %s: %v", d, err)
			}
		}

		oldAtomic := filepath.Join(dataDir, "atomic-old.tmp")
		freshAtomic := filepath.Join(dataDir, "atomic-fresh.tmp")
		regularCfg := filepath.Join(dataDir, "config.json")
		atomicLink := filepath.Join(dataDir, "atomic-link")
		for _, f := range []string{oldAtomic, freshAtomic, regularCfg} {
			if err := os.WriteFile(f, []byte("{}"), 0o600); err != nil {
				t.Fatalf("создание %s: %v", f, err)
			}
		}
		if err := os.Symlink(regularCfg, atomicLink); err != nil {
			t.Fatalf("создание симлинка %s: %v", atomicLink, err)
		}

		now := time.Now()
		if err := os.Chtimes(oldAtomic, now.Add(-20*time.Minute), now.Add(-20*time.Minute)); err != nil {
			t.Fatalf("os.Chtimes %s: %v", oldAtomic, err)
		}
		if err := os.Chtimes(regularCfg, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
			t.Fatalf("os.Chtimes %s: %v", regularCfg, err)
		}

		oldRestore := filepath.Join(tmpDir, "restore-old")
		freshRestore := filepath.Join(tmpDir, "restore-fresh")
		otherOldDir := filepath.Join(tmpDir, "other-old")
		for _, d := range []string{oldRestore, freshRestore, otherOldDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatalf("создание каталога %s: %v", d, err)
			}
			if err := os.WriteFile(filepath.Join(d, "marker.txt"), []byte("x"), 0o600); err != nil {
				t.Fatalf("запись маркера в %s: %v", d, err)
			}
		}
		if err := os.Chtimes(oldRestore, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
			t.Fatalf("os.Chtimes %s: %v", oldRestore, err)
		}
		if err := os.Chtimes(otherOldDir, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
			t.Fatalf("os.Chtimes %s: %v", otherOldDir, err)
		}

		removed := utils.CleanupStaleTempFiles([]string{dataDir}, tmpDir, utils.DefaultMaxAtomicAge, utils.DefaultMaxRestoreAge)
		if removed != 2 {
			t.Errorf("CleanupStaleTempFiles удалил %d артефактов, ожидалось 2", removed)
		}

		for _, gone := range []string{oldAtomic, oldRestore} {
			if _, err := os.Lstat(gone); !os.IsNotExist(err) {
				t.Errorf("просроченный артефакт %s не удалён: err=%v", gone, err)
			}
		}
		for _, kept := range []string{freshAtomic, regularCfg, atomicLink, freshRestore, otherOldDir} {
			if _, err := os.Lstat(kept); err != nil {
				t.Errorf("актуальный файл/каталог %s был удалён: err=%v", kept, err)
			}
		}
	})

	t.Run("path-validator-broken-symlink-and-datadir", func(t *testing.T) {
		base := t.TempDir()
		allowedDir := filepath.Join(base, "allowed")
		outsideDir := filepath.Join(base, "outside")
		dataDir := filepath.Join(base, "xcp-data")
		xraySubdir := filepath.Join(dataDir, "xray")
		outsideXray := filepath.Join(base, "xray-out")
		for _, d := range []string{allowedDir, outsideDir, dataDir, xraySubdir, outsideXray} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatalf("создание каталога %s: %v", d, err)
			}
		}

		// Битый симлинк, ведущий за пределы allowedDir, должен отклоняться
		// и Validate, и ValidateUnderPath.
		danglingEscape := filepath.Join(allowedDir, "escape.json")
		if err := os.Symlink(filepath.Join(outsideDir, "missing.json"), danglingEscape); err != nil {
			t.Fatalf("создание битого симлинка: %v", err)
		}
		pv := utils.NewPathValidator([]string{allowedDir})
		if got, err := pv.Validate(danglingEscape); err == nil {
			t.Errorf("PathValidator.Validate пропустил битый симлинк за пределы корня: %q", got)
		}
		if got, err := pv.ValidateUnderPath(danglingEscape, allowedDir); err == nil {
			t.Errorf("PathValidator.ValidateUnderPath пропустил битый симлинк за пределы корня: %q", got)
		}
		validNewFile := filepath.Join(allowedDir, "ok.json")
		if _, err := pv.Validate(validNewFile); err != nil {
			t.Errorf("PathValidator.Validate отклонил легитимный путь %q: %v", validNewFile, err)
		}
		if _, err := pv.ValidateUnderPath(validNewFile, allowedDir); err != nil {
			t.Errorf("PathValidator.ValidateUnderPath отклонил легитимный путь %q: %v", validNewFile, err)
		}

		// Default-deny изоляция DataDir: корень DataDir, config.json, xcp.env,
		// живой и битый обратный симлинк из каталога ядра в DataDir блокируются;
		// обычный файл в подкаталоге ядра и путь вне DataDir разрешены.
		cfgFile := filepath.Join(dataDir, "config.json")
		if err := os.WriteFile(cfgFile, []byte("{}"), 0o600); err != nil {
			t.Fatalf("запись config.json: %v", err)
		}
		backLink := filepath.Join(xraySubdir, "leak.json")
		if err := os.Symlink(cfgFile, backLink); err != nil {
			t.Fatalf("создание обратного симлинка: %v", err)
		}
		danglingBackLink := filepath.Join(xraySubdir, "dangling-leak.json")
		if err := os.Symlink(filepath.Join(dataDir, "future-secret.json"), danglingBackLink); err != nil {
			t.Fatalf("создание битого обратного симлинка: %v", err)
		}

		for _, blocked := range []string{
			dataDir,
			cfgFile,
			filepath.Join(dataDir, "xcp.env"),
			backLink,
			danglingBackLink,
		} {
			if !utils.IsProtectedPanelDataPath(dataDir, blocked, xraySubdir) {
				t.Errorf("IsProtectedPanelDataPath должен блокировать %q", blocked)
			}
		}
		if !utils.IsProtectedPanelDataPath(dataDir, cfgFile, dataDir) {
			t.Error("IsProtectedPanelDataPath не должен принимать сам dataDir в качестве исключения allowedDirs")
		}
		for _, allowed := range []string{
			filepath.Join(xraySubdir, "05_routing.json"),
			filepath.Join(outsideXray, "05_routing.json"),
		} {
			if utils.IsProtectedPanelDataPath(dataDir, allowed, xraySubdir) {
				t.Errorf("IsProtectedPanelDataPath не должен блокировать легитимный путь %q", allowed)
			}
		}

		// Защита приватных артефактов панели при совпадении каталога конфигов с DataDir:
		// вложенные снимки config_layer, ключи, setup_code и ratelimit блокируются,
		// а обычные конфиги ядра остаются видимыми.
		for _, priv := range []string{
			filepath.Join(dataDir, "config_layer", "snapshots", "a1b2c3d4.json"),
			filepath.Join(dataDir, "ssl", "server.crt"),
			filepath.Join(dataDir, "ratelimit.json"),
			filepath.Join(dataDir, "setup_code"),
			filepath.Join(dataDir, "speedtest-state.json"),
			filepath.Join(dataDir, "custom.key"),
		} {
			if !isPrivatePanelPathInDataDir(dataDir, dataDir, priv) {
				t.Errorf("isPrivatePanelPathInDataDir должен блокировать %q", priv)
			}
		}
		if isPrivatePanelPathInDataDir(dataDir, dataDir, filepath.Join(dataDir, "05_routing.json")) {
			t.Error("isPrivatePanelPathInDataDir не должен блокировать конфиг ядра 05_routing.json")
		}

		// Классификация терминальных прокси Mihomo, UDP-протоколов и редактуры ошибок diagnose.
		if got := classifyDiagnoseTerminalProxy("DIRECT", "proxy"); got != "direct" {
			t.Errorf("classifyDiagnoseTerminalProxy(DIRECT) = %q, ожидался direct", got)
		}
		if got := classifyDiagnoseTerminalProxy("REJECT-DROP", "Reject"); got != "reject" {
			t.Errorf("classifyDiagnoseTerminalProxy(REJECT-DROP) = %q, ожидался reject", got)
		}
		if got := classifyDiagnoseTerminalProxy("Direct-NL", "Shadowsocks"); got != "" {
			t.Errorf("classifyDiagnoseTerminalProxy(Direct-NL) = %q, ожидалась пустая строка", got)
		}
		if !diagnoseNodeOverUDP("wireguard") || !diagnoseNodeOverUDP("awg") || diagnoseNodeOverUDP("vless") {
			t.Error("diagnoseNodeOverUDP классифицировал протоколы вне контракта")
		}
		redactedDiag := sanitizeDiagnoseError("dial https://user:secretpass@192.168.1.1:8443/sub/tok123456?token=zzz failed")
		for _, leak := range []string{"secretpass", "tok123456", "zzz"} {
			if strings.Contains(redactedDiag, leak) {
				t.Errorf("sanitizeDiagnoseError оставил секрет %q: %s", leak, redactedDiag)
			}
		}
		if !strings.Contains(redactedDiag, "192.168.1.1") {
			t.Errorf("sanitizeDiagnoseError скрыл частный адрес RFC 1918: %s", redactedDiag)
		}
	})

	// Контракт GET/POST /api/xkeen/flags на живой панели (401 без сессии, 403 без
	// X-CSRF-Token, 405 на неподдерживаемые методы, белый список 5 флагов, 400
	// invalid_flag на произвольные/опасные аргументы, статус speed_balancer) и
	// отсутствие self-deadlock kernelExecGate в Toggle для флага с affectsKernel.
	t.Run("xkeen-flags-contract", func(t *testing.T) {
		p := routertest.NewPanel(t)

		allowedFlags := []string{
			services.XKeenFlagGeoCron,
			services.XKeenFlagPBR,
			services.XKeenFlagKillswitch,
			services.XKeenFlagSpeedBalancer,
			services.XKeenFlagDSCP,
		}
		for _, f := range allowedFlags {
			if !services.IsValidXKeenFlag(f) {
				t.Errorf("IsValidXKeenFlag(%q) = false, ожидалось true", f)
			}
			en := true
			if err := services.ValidateXKeenFlagRequest(f, "", &en); err != nil {
				t.Errorf("ValidateXKeenFlagRequest(%q, enabled=true): %v", f, err)
			}
		}

		// Защита HandleProtected: без сессии -> 401, POST без X-CSRF-Token -> 403.
		if code, _, err := p.Request(http.MethodGet, "/api/xkeen/flags", nil, routertest.AuthNone); err != nil || code != http.StatusUnauthorized {
			t.Errorf("GET /api/xkeen/flags без сессии: статус %d, err=%v, ожидался 401", code, err)
		}
		if code, _, err := p.Request(http.MethodPost, "/api/xkeen/flags", []byte(`{"flag":"pbr","enabled":true}`), routertest.AuthNone); err != nil || code != http.StatusUnauthorized {
			t.Errorf("POST /api/xkeen/flags без сессии: статус %d, err=%v, ожидался 401", code, err)
		}
		if code, _, err := p.Request(http.MethodPost, "/api/xkeen/flags", []byte(`{"flag":"pbr","enabled":true}`), routertest.AuthNoCSRF); err != nil || code != http.StatusForbidden {
			t.Errorf("POST /api/xkeen/flags без X-CSRF-Token: статус %d, err=%v, ожидался 403", code, err)
		}

		// Неподдерживаемые методы -> HTTP 405.
		for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
			if code, _, err := p.Request(method, "/api/xkeen/flags", nil, routertest.AuthFull); err != nil || code != http.StatusMethodNotAllowed {
				t.Errorf("%s /api/xkeen/flags: статус %d, err=%v, ожидался 405", method, code, err)
			}
		}

		// GET на живой панели возвращает 200 со сводкой установленности и картой 5 флагов.
		var getEnv rtUpdEnv[services.XKeenFlagsStatus]
		if status, err := p.GetJSON("/api/xkeen/flags", &getEnv); err != nil || status != http.StatusOK {
			t.Fatalf("GET /api/xkeen/flags: статус %d, err=%v", status, err)
		}
		if !getEnv.Success {
			t.Errorf("GET /api/xkeen/flags: success=false")
		}
		if getEnv.Data.Installed {
			for _, f := range allowedFlags {
				if _, ok := getEnv.Data.Flags[f]; !ok {
					t.Errorf("GET /api/xkeen/flags: отсутствует флаг %q", f)
				}
			}
		}

		// Произвольные/опасные флаги и действия -> HTTP 400 invalid_flag.
		invalidBodies := []struct {
			name string
			body string
		}{
			{"remove-arg", `{"flag":"-remove","enabled":true}`},
			{"shell-semicolon", `{"flag":"pbr; id","enabled":true}`},
			{"shell-subshell", `{"flag":"$(reboot)","enabled":true}`},
			{"empty-flag", `{"flag":"","enabled":true}`},
			{"unknown-action", `{"flag":"pbr","action":"--remove"}`},
			{"status-on-pbr", `{"flag":"pbr","action":"status"}`},
			{"toggle-on-geo-cron", `{"flag":"geo_cron","action":"toggle"}`},
		}
		for _, tc := range invalidBodies {
			code, raw, err := p.Request(http.MethodPost, "/api/xkeen/flags", []byte(tc.body), routertest.AuthFull)
			if err != nil || code != http.StatusBadRequest {
				t.Errorf("POST %s: статус %d, err=%v, ожидался 400", tc.name, code, err)
				continue
			}
			var errEnv APIResponse
			if err := json.Unmarshal(raw, &errEnv); err != nil {
				t.Errorf("POST %s: разбор ответа: %v", tc.name, err)
				continue
			}
			if errEnv.Code != "invalid_flag" {
				t.Errorf("POST %s: code=%q, ожидался invalid_flag", tc.name, errEnv.Code)
			}
		}

		// Чтение статуса speed_balancer через POST action=status на живой панели.
		if getEnv.Data.Installed {
			code, _, err := p.Request(http.MethodPost, "/api/xkeen/flags", []byte(`{"flag":"speed_balancer","action":"status"}`), routertest.AuthFull)
			if err != nil || code != http.StatusOK {
				t.Errorf("POST speed_balancer status: статус %d, err=%v, ожидался 200", code, err)
			}
		}

		// Проверка Toggle на флаге с affectsKernel=true (pbr) с системным /bin/true
		// во временном каталоге: подтверждает отсутствие self-deadlock kernelExecGate
		// при переходе lockKernelLifecycleExec -> Status() без вмешательства в стенд.
		if trueBin := "/bin/true"; func() bool { _, err := os.Stat(trueBin); return err == nil }() {
			tmp := t.TempDir()
			xk := services.NewXKeenService(trueBin, tmp)
			flagsSvc := services.NewXKeenFlagsService(xk, trueBin, tmp)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := flagsSvc.Toggle(ctx, services.XKeenFlagPBR, "toggle", nil); err != nil {
				t.Errorf("Toggle(pbr, toggle) на /bin/true: %v", err)
			}
		}
	})

	// Контракт SanitizeXrayMirrorLogs и runSanitizedXrayDirTest: нейтрализация
	// log.access / log.error (включая регистронезависимые Log/Access/ERROR,
	// JSONC-комментарии и симлинки), сохранение нестроковых типов для проверки
	// схемой и запуск настоящего /opt/sbin/xray без создания логов вне зеркала.
	t.Run("sanitize-xray-mirror-logs", func(t *testing.T) {
		base := t.TempDir()
		mirrorDir := filepath.Join(base, "mirror")
		outsideDir := filepath.Join(base, "outside")
		for _, d := range []string{mirrorDir, outsideDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatalf("создание каталога %s: %v", d, err)
			}
		}

		extAccess := filepath.Join(outsideDir, "access.log")
		extError := filepath.Join(outsideDir, "error.log")
		jsoncLog := "{\n  // комментарий до секции log\n  \"log\": {\n    /* блочный комментарий */\n    \"access\": " +
			`"` + extAccess + `",` + "\n    \"error\": " + `"` + extError + `",` + "\n    \"dnsLog\": true\n  }\n}\n"
		logFile := filepath.Join(mirrorDir, "01_log.json")
		if err := os.WriteFile(logFile, []byte(jsoncLog), 0o644); err != nil {
			t.Fatalf("запись 01_log.json: %v", err)
		}

		// Симлинк на внешний файл не должен перезаписывать исходник.
		origOutside := filepath.Join(outsideDir, "orig_log.json")
		origBody := `{"log":{"access":"` + extAccess + `","error":"` + extError + `"}}`
		if err := os.WriteFile(origOutside, []byte(origBody), 0o644); err != nil {
			t.Fatalf("запись исходника %s: %v", origOutside, err)
		}
		symFile := filepath.Join(mirrorDir, "02_symlink.json")
		if err := os.Symlink(origOutside, symFile); err != nil {
			t.Fatalf("создание симлинка %s: %v", symFile, err)
		}

		// Регистронезависимые ключи Log / Access / ERROR, #-комментарии Xray и висячие запятые нейтрализуются.
		caseLogFile := filepath.Join(mirrorDir, "03_case_log.json")
		caseLogBody := "\xef\xbb\xbf# комментарий стиля Xray\n{\"Log\":{\"Access\":\"" + extAccess + "\",\"ERROR\":\"" + extError + "\",},}\n"
		if err := os.WriteFile(caseLogFile, []byte(caseLogBody), 0o644); err != nil {
			t.Fatalf("запись 03_case_log.json: %v", err)
		}

		// Нестроковое значение access не затирается на "none", чтобы xray -test отклонил ошибку типа.
		badTypeFile := filepath.Join(mirrorDir, "04_bad_type.json")
		badTypeBody := `{"log":{"access":123,"error":"` + extError + `"}}`
		if err := os.WriteFile(badTypeFile, []byte(badTypeBody), 0o644); err != nil {
			t.Fatalf("запись 04_bad_type.json: %v", err)
		}

		// Битый JSON пропускается без ошибки.
		brokenFile := filepath.Join(mirrorDir, "05_broken.json")
		const brokenBody = "{not-valid-json"
		if err := os.WriteFile(brokenFile, []byte(brokenBody), 0o644); err != nil {
			t.Fatalf("запись битого файла: %v", err)
		}

		if err := services.SanitizeXrayMirrorLogs(mirrorDir); err != nil {
			t.Fatalf("SanitizeXrayMirrorLogs: %v", err)
		}

		for _, name := range []string{"01_log.json", "02_symlink.json"} {
			p := filepath.Join(mirrorDir, name)
			if fi, statErr := os.Lstat(p); statErr != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: права %v (err=%v), ожидались 0600", name, fi, statErr)
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("чтение %s: %v", name, err)
			}
			var doc struct {
				Log map[string]any `json:"log"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("разбор %s: %v", name, err)
			}
			if doc.Log["access"] != "none" || doc.Log["error"] != "none" {
				t.Errorf("%s: log.access=%v log.error=%v, ожидались none", name, doc.Log["access"], doc.Log["error"])
			}
			if doc.Log["loglevel"] != "warning" {
				t.Errorf("%s: log.loglevel=%v, ожидался warning", name, doc.Log["loglevel"])
			}
		}

		// Регистронезависимый блок Log очищен от Access/ERROR и содержит канонические none.
		rawCase, err := os.ReadFile(caseLogFile)
		if err != nil {
			t.Fatalf("чтение 03_case_log.json: %v", err)
		}
		var caseDoc map[string]map[string]any
		if err := json.Unmarshal(rawCase, &caseDoc); err != nil {
			t.Fatalf("разбор 03_case_log.json: %v", err)
		}
		if lg := caseDoc["Log"]; lg["access"] != "none" || lg["error"] != "none" || lg["Access"] != nil || lg["ERROR"] != nil {
			t.Errorf("03_case_log.json санитизирован неверно: %#v", lg)
		}

		// Нестроковый access остался числом, а строковый error переведён в "none".
		rawBadType, err := os.ReadFile(badTypeFile)
		if err != nil {
			t.Fatalf("чтение 04_bad_type.json: %v", err)
		}
		var badTypeDoc struct {
			Log map[string]any `json:"log"`
		}
		if err := json.Unmarshal(rawBadType, &badTypeDoc); err != nil {
			t.Fatalf("разбор 04_bad_type.json: %v", err)
		}
		if badTypeDoc.Log["access"] != float64(123) || badTypeDoc.Log["error"] != "none" {
			t.Errorf("04_bad_type.json: log=%#v, ожидались access=123 и error=none", badTypeDoc.Log)
		}

		// Прочие поля log в 01_log.json сохранены.
		var checkDNS struct {
			Log struct {
				DNSLog bool `json:"dnsLog"`
			} `json:"log"`
		}
		rawLog, _ := os.ReadFile(logFile)
		if err := json.Unmarshal(rawLog, &checkDNS); err != nil || !checkDNS.Log.DNSLog {
			t.Errorf("01_log.json: поле dnsLog не сохранилось после санитизации: %s", string(rawLog))
		}

		// Исходник за симлинком не тронут, а в зеркале симлинк заменён обычным файлом.
		if fi, err := os.Lstat(symFile); err != nil || fi.Mode()&os.ModeSymlink != 0 {
			t.Errorf("02_symlink.json остался симлинком: err=%v", err)
		}
		gotOrig, err := os.ReadFile(origOutside)
		if err != nil || string(gotOrig) != origBody {
			t.Errorf("исходник за симлинком %s был изменён: %q", origOutside, string(gotOrig))
		}

		// Битый файл остался нетронутым, а внешние лог-файлы не созданы.
		if gotBroken, err := os.ReadFile(brokenFile); err != nil || string(gotBroken) != brokenBody {
			t.Errorf("05_broken.json был изменён: %q", string(gotBroken))
		}
		for _, outsideLog := range []string{extAccess, extError} {
			if _, err := os.Lstat(outsideLog); !os.IsNotExist(err) {
				t.Errorf("создан внешний файл %s при санитизации зеркала", outsideLog)
			}
		}

		// Идемпотентность повторного запуска.
		if err := services.SanitizeXrayMirrorLogs(mirrorDir); err != nil {
			t.Errorf("повторный SanitizeXrayMirrorLogs: %v", err)
		}

		// Проверка runSanitizedXrayDirTest на настоящем бинарнике Xray устройства:
		// исходный каталог не изменяется, а реальный `xray run -test` не создаёт
		// файлы логов за пределами зеркала даже при ключах Log/Access/ERROR.
		const realXrayBin = "/opt/sbin/xray"
		if _, err := os.Stat(realXrayBin); err == nil {
			liveDir := filepath.Join(base, "live")
			if err := os.MkdirAll(liveDir, 0o755); err != nil {
				t.Fatalf("создание liveDir: %v", err)
			}
			liveBody := `{"Log":{"Access":"` + extAccess + `","ERROR":"` + extError + `"},"outbounds":[{"protocol":"freedom","tag":"direct"}]}`
			liveLogPath := filepath.Join(liveDir, "01_log.json")
			if err := os.WriteFile(liveLogPath, []byte(liveBody), 0o600); err != nil {
				t.Fatalf("запись live 01_log.json: %v", err)
			}
			out, runErr := runSanitizedXrayDirTest(context.Background(), realXrayBin, liveDir)
			if runErr != nil {
				t.Errorf("runSanitizedXrayDirTest на реальном xray: %v (%s)", runErr, out)
			}
			if gotLive, err := os.ReadFile(liveLogPath); err != nil || string(gotLive) != liveBody {
				t.Errorf("исходный %s изменён после runSanitizedXrayDirTest: %q", liveLogPath, string(gotLive))
			}
			for _, outsideLog := range []string{extAccess, extError} {
				if _, err := os.Lstat(outsideLog); !os.IsNotExist(err) {
					t.Errorf("реальный xray run -test создал внешний лог %s", outsideLog)
				}
			}
		}
	})
}

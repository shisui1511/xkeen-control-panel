//go:build router

// router-area: kernel

package services

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
)

// Системные тесты устройства. Вердикт в каждом — поведение самой системы (ndmc,
// процессы, ядра), а не эталонный файл. Файл не использует помощников из обычных
// _test.go пакета: те удаляются отдельно от роутерных тестов.

const (
	rtXKeenBinary = "/opt/sbin/xkeen"
	rtXrayBinary  = "/opt/sbin/xray"
	rtMihomoBin   = "/opt/sbin/mihomo"
	rtXrayConfDir = "/opt/etc/xray/configs"
	rtMihomoDir   = "/opt/etc/mihomo"
)

// rtPids возвращает PID процессов с этим именем (пусто — процесса нет).
func rtPids(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stdout, _, _ := routertest.Exec(ctx, "pidof", name)
	return strings.TrimSpace(stdout)
}

// rtWaitRunning ждёт, пока процесс появится (want=true) или исчезнет (want=false),
// и возвращает PID на момент выхода.
func rtWaitRunning(name string, want bool, limit time.Duration) string {
	deadline := time.Now().Add(limit)
	for {
		pids := rtPids(name)
		if (pids != "") == want || time.Now().After(deadline) {
			return pids
		}
		time.Sleep(time.Second)
	}
}

// rtWaitStable ждёт, пока процесс работает с одним и тем же PID не меньше hold
// (XKeen возвращает управление раньше, чем закончил фоновый запуск: команда,
// пришедшая в это окно, молча не выполняется), и возвращает PID.
func rtWaitStable(name string, hold, limit time.Duration) string {
	deadline := time.Now().Add(limit)
	last, since := "", time.Now()
	for {
		pids := rtPids(name)
		if pids != last {
			last, since = pids, time.Now()
		}
		if pids != "" && time.Since(since) >= hold {
			return pids
		}
		if time.Now().After(deadline) {
			return pids
		}
		time.Sleep(time.Second)
	}
}

// rtWaitChanged ждёт, пока у процесса появится PID, отличный от old (перезапуск
// XKeen возвращает управление раньше, чем ядро поднялось заново), и возвращает PID.
func rtWaitChanged(name, old string, limit time.Duration) string {
	deadline := time.Now().Add(limit)
	for {
		pids := rtPids(name)
		if (pids != "" && pids != old) || time.Now().After(deadline) {
			return pids
		}
		time.Sleep(time.Second)
	}
}

// rtWaitHealthy опрашивает `xkeen -status` через панель, пока её оценка не станет
// want (запуск XKeen возвращает управление раньше, чем статус перестаёт быть «не запущен»).
// Возвращает последнюю оценку и текст статуса.
func rtWaitHealthy(svc *XKeenService, want bool, limit time.Duration) (bool, string) {
	deadline := time.Now().Add(limit)
	for {
		// у остановленного XKeen `xkeen -status` завершается с кодом 1: вердикт по тексту
		st, _ := svc.StatusWithTimeout(30 * time.Second)
		healthy := IsKernelStatusHealthy(st)
		if healthy == want || time.Now().After(deadline) {
			return healthy, st
		}
		time.Sleep(2 * time.Second)
	}
}

// rtWaitRules ждёт, пока XKeen поставит перехват (правила TPROXY в mangle или REDIRECT
// в nat): запуск возвращает управление раньше, а следующая команда XKeen, пришедшая
// во время ещё идущего фонового запуска, на медленном устройстве не выполняется.
func rtWaitRules(limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		for _, table := range []string{"mangle", "nat"} {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			out, _, code := routertest.Exec(ctx, "iptables", "-w", "-t", table, "-S")
			cancel()
			if code != 0 {
				continue
			}
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "xkeen") && (strings.Contains(line, "-j TPROXY") || strings.Contains(line, "-j REDIRECT")) {
					return true
				}
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(2 * time.Second)
	}
}

// rtShort обрезает вывод для сообщения о падении.
func rtShort(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = s[len(s)-300:]
	}
	return s
}

// TestRouterXKeenLifecycle: настоящий XKeen останавливает и запускает ядро, а оценка
// состояния панелью совпадает с наличием процесса. Тест разрушающий (стенд, D-04):
// исходное состояние возвращается в Cleanup, а прогон в целом — восстановлением по снимку.
func TestRouterXKeenLifecycle(t *testing.T) {
	tg := routertest.CoreSpecific(t)
	core := tg.Core
	if core != "xray" && core != "mihomo" {
		t.Fatalf("активное ядро цели не определено (%q)", core)
	}
	if rtPids(core) == "" {
		t.Fatalf("перед тестом ядро %s не запущено: стенд должен быть в рабочем состоянии", core)
	}
	svc := NewXKeenService(rtXKeenBinary, tg.WorkDir)
	t.Cleanup(func() {
		if rtPids(core) == "" {
			_, _ = svc.Start()
			rtWaitRunning(core, true, 3*time.Minute)
		}
	})
	limit := 3 * time.Minute

	t.Run("stop", func(t *testing.T) {
		out, err := svc.Stop()
		routertest.Verdict(t, err == nil, routertest.KnownMark{}, "Stop: %v: %s", err, rtShort(out))
		pids := rtWaitRunning(core, false, limit)
		routertest.Verdict(t, pids == "", routertest.KnownMark{}, "после Stop процесс %s остался (PID %s)", core, pids)
		healthy, st := rtWaitHealthy(svc, false, limit)
		routertest.Verdict(t, !healthy, routertest.KnownMark{},
			"после Stop панель считает XKeen работающим: %s", rtShort(st))
	})

	t.Run("start", func(t *testing.T) {
		out, err := svc.Start()
		routertest.Verdict(t, err == nil, routertest.KnownMark{}, "Start: %v: %s", err, rtShort(out))
		pids := rtWaitRunning(core, true, limit)
		routertest.Verdict(t, pids != "", routertest.KnownMark{}, "после Start процесса %s нет", core)
		healthy, st := rtWaitHealthy(svc, true, limit)
		routertest.Verdict(t, healthy, routertest.KnownMark{},
			"после Start панель считает XKeen неработающим: %s", rtShort(st))
		// Перезапуск сразу после запуска пришёл бы во время фонового запуска XKeen
		routertest.Verdict(t, rtWaitRules(limit), routertest.KnownMark{}, "после Start XKeen не поставил перехват")
		stable := rtWaitStable(core, 30*time.Second, limit)
		routertest.Verdict(t, stable != "", routertest.KnownMark{}, "после Start процесс %s не удержался 30 с", core)
	})

	t.Run("restart", func(t *testing.T) {
		before := rtPids(core)
		out, err := svc.Restart()
		routertest.Verdict(t, err == nil, routertest.KnownMark{}, "Restart: %v: %s", err, rtShort(out))
		after := rtWaitChanged(core, before, limit)
		routertest.Verdict(t, after != "" && after != before, routertest.KnownMark{},
			"после Restart PID ядра %s не сменился (было %q, стало %q)", core, before, after)
	})
}

// TestRouterActiveConfigAccepted: активный конфиг принимает само ядро.
func TestRouterActiveConfigAccepted(t *testing.T) {
	tg := routertest.CoreSpecific(t)
	switch tg.Core {
	case "xray":
		if _, err := os.Stat(rtXrayBinary); err != nil {
			t.Fatalf("бинарник Xray не найден: %v", err)
		}
		// ValidateXrayConfigDir запускает `xray -test -confdir` — вердикт даёт ядро.
		ok, out := ValidateXrayConfigDir(rtXrayConfDir)
		routertest.Verdict(t, ok, routertest.KnownMark{}, "Xray не принял каталог конфигов: %s", rtShort(out))
		res, err := NewXKeenService(rtXKeenBinary, tg.WorkDir).ValidateXrayConfig(rtXrayConfDir)
		routertest.Verdict(t, err == nil, routertest.KnownMark{}, "проверка конфигов Xray панелью: %v", err)
		t.Logf("предупреждений проверки панели: %d", len(res.Warnings))
	case "mihomo":
		if _, err := os.Stat(rtMihomoBin); err != nil {
			t.Fatalf("бинарник Mihomo не найден: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		_, stderr, code := routertest.Exec(ctx, rtMihomoBin, "-t", "-d", rtMihomoDir, "-f", rtMihomoDir+"/config.yaml")
		routertest.Verdict(t, code == 0, routertest.KnownMark{}, "Mihomo не принял config.yaml (код %d): %s", code, rtShort(stderr))
		res, err := NewMihomoService(rtMihomoBin, rtXKeenBinary, rtMihomoDir).ValidateMihomoConfig()
		routertest.Verdict(t, err == nil, routertest.KnownMark{}, "проверка config.yaml панелью: %v", err)
		t.Logf("ошибок проверки панели: %d, предупреждений: %d", len(res.Errors), len(res.Warnings))
	default:
		t.Fatalf("активное ядро цели не определено (%q)", tg.Core)
	}
}

// rtXKeenProbeAttempts — сколько раз подтест «во_время_перезапуска_XKeen» перезапускает XKeen,
// пока проба не застанет операцию в работе.
const rtXKeenProbeAttempts = 3

// TestRouterKernelVersions: версии ядер, которые определяет панель, совпадают с
// выводом самих ядер на устройстве.
func TestRouterKernelVersions(t *testing.T) {
	tg := routertest.CoreSpecific(t)
	ks := NewKernelService(tg.WorkDir)
	cases := []struct {
		name string
		bin  string
		args []string
	}{
		{"xray", rtXrayBinary, []string{"version"}},
		{"mihomo", rtMihomoBin, []string{"-v"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := os.Stat(c.bin); err != nil {
				t.Skipf("ядро %s не установлено", c.name)
			}
			info := ks.Get(c.name)
			if info == nil {
				t.Fatalf("панель не знает ядро %s", c.name)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			stdout, stderr, code := routertest.Exec(ctx, c.bin, c.args...)
			if code != 0 {
				// Ядро не запускается само по себе: версию определить нечем. Панель
				// при этом не должна показывать настоящую версию.
				routertest.Verdict(t, info.CurrentVersion == "error", routertest.KnownMark{},
					"бинарник %s не запускается (код %d), а панель показывает версию %q", c.name, code, info.CurrentVersion)
				t.Skipf("бинарник ядра %s не запускается на этом устройстве (код %d): %s", c.name, code, rtShort(stderr))
			}
			valid := info.CurrentVersion != "" && info.CurrentVersion != "error" &&
				info.CurrentVersion != "unknown" && info.CurrentVersion != "not installed"
			routertest.Verdict(t, valid && strings.Contains(stdout, info.CurrentVersion), routertest.KnownMark{},
				"версия ядра %s в панели %q не найдена в выводе ядра", c.name, info.CurrentVersion)
		})
	}

	// Версия активного ядра, запрошенная во время операции XKeen, ждёт её конца и
	// остаётся настоящей: ни «unknown», ни помехи самому перезапуску.
	t.Run("во_время_перезапуска_XKeen", func(t *testing.T) {
		core := tg.Core
		var bin string
		var args []string
		switch core {
		case "xray":
			bin, args = rtXrayBinary, []string{"version"}
		case "mihomo":
			bin, args = rtMihomoBin, []string{"-v"}
		default:
			t.Fatalf("активное ядро цели не определено (%q)", core)
		}
		if rtPids(core) == "" {
			t.Fatalf("перед тестом ядро %s не запущено: стенд должен быть в рабочем состоянии", core)
		}
		svc := NewXKeenService(rtXKeenBinary, tg.WorkDir)
		t.Cleanup(func() {
			if rtPids(core) == "" {
				_, _ = svc.Start()
				rtWaitRunning(core, true, 3*time.Minute)
			}
		})

		type restartResult struct {
			out string
			err error
		}
		// Операция XKeen на быстром устройстве может закончиться раньше, чем проба её
		// застанет: до rtXKeenProbeAttempts попыток, в каждой прежний срок 30 с. Не застали
		// ни разу — сценарий не воспроизводится, это провал, а не пропуск (D-17).
		var before string
		var done chan restartResult
		seen := false
		for attempt := 1; attempt <= rtXKeenProbeAttempts && !seen; attempt++ {
			before = rtPids(core)
			done = make(chan restartResult, 1)
			go func(done chan<- restartResult) {
				out, err := svc.Restart()
				done <- restartResult{out, err}
			}(done)

			for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if xkeenLifecycleRunning() {
					seen = true
					break
				}
			}
			if !seen {
				missed := <-done
				if missed.err != nil {
					t.Errorf("Restart (попытка %d): %v: %s", attempt, missed.err, rtShort(missed.out))
				}
				t.Logf("попытка %d из %d: операция XKeen закончилась раньше пробы", attempt, rtXKeenProbeAttempts)
				if attempt < rtXKeenProbeAttempts && rtWaitRunning(core, true, 3*time.Minute) == "" {
					// без ядра следующая попытка взяла бы пустой PID «до», и проверка смены PID
					// прошла бы при любом запущенном ядре
					t.Fatalf("ядро %s не вернулось за 3 мин после операции XKeen: следующая попытка невозможна", core)
				}
			}
		}
		if !seen {
			t.Fatalf("операция XKeen закончилась раньше пробы во всех %d попытках: сценарий не воспроизводится", rtXKeenProbeAttempts)
		}
		{
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			stdout, _, _ := routertest.Exec(ctx, "ps", "w")
			cancel()
			for _, line := range strings.Split(stdout, "\n") {
				if strings.Contains(line, "xkeen") || strings.Contains(line, "S05xkeen") {
					t.Logf("процесс XKeen: %s", strings.TrimSpace(line))
				}
			}
		}

		fresh := NewKernelService(tg.WorkDir)
		// Пробы установки и отката идут параллельно с Get, тоже во время операции XKeen:
		// бинарники не заменяются и бэкапы не создаются (стенд не меняется).
		type inspected struct {
			had     bool
			version string
		}
		inspectCh := make(chan inspected, 1)
		probeCh := make(chan string, 1)
		go func() {
			had, v := fresh.inspectInstalled(core, bin)
			inspectCh <- inspected{had, v}
		}()
		go func() {
			v, _ := fresh.probeInstalledVersion(core)
			probeCh <- v
		}()
		started := time.Now()
		info := fresh.Get(core)
		waited := time.Since(started)
		t.Logf("Get во время операции XKeen занял %s", waited.Round(time.Millisecond))
		if info == nil {
			t.Fatalf("панель не знает ядро %s", core)
		}

		res := <-done
		routertest.Verdict(t, res.err == nil, routertest.KnownMark{}, "Restart: %v: %s", res.err, rtShort(res.out))
		after := rtWaitChanged(core, before, 3*time.Minute)
		routertest.Verdict(t, after != "" && after != before, routertest.KnownMark{},
			"после Restart с пробой версии PID ядра %s не сменился (было %q, стало %q)", core, before, after)

		valid := info.CurrentVersion != "" && info.CurrentVersion != "error" &&
			info.CurrentVersion != "unknown" && info.CurrentVersion != "not installed"
		routertest.Verdict(t, valid, routertest.KnownMark{},
			"версия ядра %s, запрошенная во время операции XKeen: %q", core, info.CurrentVersion)
		limit := kernelHelperWait + kernelVersionTimeout + 15*time.Second
		routertest.Verdict(t, waited <= limit, routertest.KnownMark{},
			"Get ждал %s, предел %s", waited.Round(time.Millisecond), limit)
		insp := <-inspectCh
		probed := <-probeCh
		routertest.Verdict(t, insp.had && knownKernelVersion(insp.version) && insp.version == info.CurrentVersion, routertest.KnownMark{},
			"inspectInstalled во время операции XKeen: стоит %v, версия %q (в Get %q)", insp.had, insp.version, info.CurrentVersion)
		routertest.Verdict(t, knownKernelVersion(probed) && probed == info.CurrentVersion, routertest.KnownMark{},
			"probeInstalledVersion во время операции XKeen: версия %q (в Get %q)", probed, info.CurrentVersion)

		// Вывод бинарника снимается после Get и смены PID: проба теста не должна сама
		// запускать бинарник во время операции XKeen.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		stdout, stderr, code := routertest.Exec(ctx, bin, args...)
		routertest.Verdict(t, code == 0, routertest.KnownMark{}, "%s %v: код %d: %s", bin, args, code, rtShort(stderr))
		routertest.Verdict(t, valid && strings.Contains(stdout, info.CurrentVersion), routertest.KnownMark{},
			"версия ядра %s в панели %q не найдена в выводе ядра", core, info.CurrentVersion)
	})

	// Контракты KRN2-01..KRN2-04: XKEEN_FOREGROUND=1, парсер версий XKeen 2.2 с ANSI,
	// полная схема ValidateXKeenJSON, белый список ConsoleService, фильтр Prerelease-Alpha и парсеры SHA-256.
	t.Run("krn2_01_foreground_and_version_parser", func(t *testing.T) {
		orig := []string{"PATH=/opt/sbin:/usr/bin", "XKEEN_FOREGROUND=0"}
		got := envWithXKeenForeground(orig)
		if orig[1] != "XKEEN_FOREGROUND=0" {
			t.Errorf("envWithXKeenForeground изменил исходный срез: %v", orig)
		}
		found := 0
		for _, kv := range got {
			if kv == "XKEEN_FOREGROUND=1" {
				found++
			}
			if kv == "XKEEN_FOREGROUND=0" {
				t.Errorf("envWithXKeenForeground оставил XKEEN_FOREGROUND=0: %v", got)
			}
		}
		if found != 1 {
			t.Errorf("ожидался ровно один XKEEN_FOREGROUND=1, получено %d: %v", found, got)
		}

		// Парсер XKeen 2.2 с ANSI-цветами без слова «Версия».
		if v := parseXKeenVersion("\x1b[32mXKeen 2.2 (2026-12-20)\x1b[0m\n"); v != "2.2" {
			t.Errorf("parseXKeenVersion(XKeen 2.2 ANSI) = %q, ожидалось 2.2", v)
		}
		if v := parseXKeenVersion("  Версия XKeen 2.0.1 (время сборки: 2025-01-01)\n"); v != "2.0.1" {
			t.Errorf("parseXKeenVersion(legacy) = %q, ожидалось 2.0.1", v)
		}

		// Реальный запуск через GetVersionContext со скриптом во временном каталоге.
		dir := t.TempDir()
		bin := filepath.Join(dir, "xkeen-ver.sh")
		script := "#!/bin/sh\nprintf '\\033[32mXKeen 2.2 (2026-12-20)\\033[0m\\n'\n"
		if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		svc := NewXKeenService(bin, dir)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if v := svc.GetVersionContext(ctx); v != "2.2" {
			t.Errorf("GetVersionContext = %q, ожидалось 2.2", v)
		}

		// Разбор цветного ANSI-статуса XKeen 2.1/2.2 в watchdog и kernel_active.
		if !IsKernelStatusHealthy("\x1b[32mПрокси-клиент запущен на ядре xray\x1b[0m\n") {
			t.Errorf("IsKernelStatusHealthy ложно отверг ANSI-статус запущенного ядра")
		}
		if IsKernelStatusHealthy("\x1b[31mПрокси-клиент не запущен\x1b[0m\n") {
			t.Errorf("IsKernelStatusHealthy принял остановленный ANSI-статус за здоровый")
		}
		if got := idleKernel(
			func() (string, bool) {
				return "\x1b[36mXKeen (xray/mihomo)\x1b[0m\n\x1b[32mПрокси-клиент запущен на ядре mihomo\x1b[0m", true
			},
			func() string { return "xray" },
		); got != "mihomo" {
			t.Errorf("idleKernel(ANSI «на ядре mihomo») = %q, ожидалось mihomo", got)
		}
		if got := idleKernel(
			func() (string, bool) {
				return "\x1b[36mXKeen (xray/mihomo)\x1b[0m\n\x1b[32mПрокси-клиент запущен на ядре xray\x1b[0m", true
			},
			func() string { return "mihomo" },
		); got != "xray" {
			t.Errorf("idleKernel(ANSI «на ядре xray») = %q, ожидалось xray", got)
		}
	})

	t.Run("krn2_02_validate_xkeen_json", func(t *testing.T) {
		// Официальный шаблон XKeen 2.2 с пустыми строками "" и неизвестным будущим ключом -> 0 ошибок.
		officialTemplate := `{
			// Комментарий шаблона XKeen 2.2
			"xkeen": {
				"rci_token": "",
				"verify_downloads": "strict",
				"retries_download": "",
				"retry_delay_download": "",
				"gh_proxy": "",
				"backups_dir": "",
				"killswitch": "",
				"policy_name": "xkeen",
				"policy_full_name": "xkeen_full",
				"policy": [{"name": "xkeen", "pbr": true}],
				"xray": {
					"geofile_update": true,
					"geofile_symlinks": "",
					"geodata": [{"file": "geosite.dat", "url": "https://example.test/geosite.dat"}],
					"speed_balancer": {"enabled": false, "interval": "", "max_time": "", "hysteresis": "", "test_url": "", "routing_file": "", "outbounds_file": ""}
				},
				"mihomo": {
					"gomemlimit_percent": "",
					"gomemlimit_mb": ""
				},
				"future_unknown_flag": true
			}
		}`
		if _, issues := ValidateXKeenJSON(officialTemplate); len(issues) != 0 {
			t.Errorf("официальный шаблон XKeen 2.2 дал проблемы: %+v", issues)
		}

		// Негативные кейсы: rci_token (без эха секрета!), verify_downloads, retries/delay,
		// дубли имён политик (xkeen_full), backups_dir, gh_proxy, killswitch, geodata, pbr+port, speed_balancer.
		const secretRCI = "Bad RciSecretValue99!"
		badJSON := `{
			"xkeen": {
				"rci_token": "` + secretRCI + `",
				"verify_downloads": "never",
				"retries_download": 0,
				"retry_delay_download": -1,
				"gh_proxy": "http:///no-host",
				"backups_dir": "/opt/etc",
				"killswitch": "maybe",
				"policy_name": "XKeen_Full",
				"policy_full_name": "xkeen_full",
				"policy": [{"name": "p1", "pbr": true, "port": "443"}],
				"xray": {
					"geodata": [{"file": "../escape.dat", "url": "ftp://example.test/a"}],
					"speed_balancer": {"interval": 0, "test_url": "not-a-url", "routing_file": "../05_routing.json"}
				}
			}
		}`
		_, issues := ValidateXKeenJSON(badJSON)
		codes := map[string]bool{}
		for _, is := range issues {
			codes[is.Code] = true
			if is.Code == "rci_token_invalid" && is.Value != "" {
				t.Errorf("rci_token_invalid утекло значение секрета в Issue.Value: %q", is.Value)
			}
			if strings.Contains(is.Value, "RciSecretValue99") {
				t.Errorf("в Issue.Value попал секретный rci_token: %+v", is)
			}
		}
		for _, want := range []string{
			"rci_token_invalid", "verify_downloads_value", "retries_download_range",
			"retry_delay_download_range", "gh_proxy_invalid", "backups_dir_invalid",
			"killswitch_value", "policy_names_duplicate", "policy_pbr_ports_ignored",
			"geodata_entry_invalid", "speed_balancer_value",
		} {
			if !codes[want] {
				t.Errorf("ValidateXKeenJSON не вернул код %q (получены: %+v)", want, issues)
			}
		}

		// Все поддерживаемые значения killswitch ("on", "off", true, false, "") принимаются.
		for _, ks := range []string{`"on"`, `"off"`, `true`, `false`, `""`} {
			if _, ksIssues := ValidateXKeenJSON(`{"xkeen":{"killswitch":` + ks + `}}`); len(ksIssues) != 0 {
				t.Errorf("killswitch=%s отклонён: %+v", ks, ksIssues)
			}
		}

		// DoS-лимиты безопасности: глубина вложенности > 64 и размер > 512 КиБ.
		deepJSON := strings.Repeat(`{"a":`, 70) + "1" + strings.Repeat("}", 70)
		if _, deepIssues := ValidateXKeenJSON(deepJSON); len(deepIssues) != 1 || deepIssues[0].Code != "invalid_json" {
			t.Errorf("глубокий JSON (>64) не отклонён кодом invalid_json: %+v", deepIssues)
		}
		hugeJSON := `{"xkeen":{"gh_proxy":"` + strings.Repeat("a", maxXKeenSettingsSize+16) + `"}}`
		if _, hugeIssues := ValidateXKeenJSON(hugeJSON); len(hugeIssues) != 1 || hugeIssues[0].Code != "invalid_structure" {
			t.Errorf("огромный JSON (>512 КиБ) не отклонён кодом invalid_structure: %+v", hugeIssues)
		}

		// Защита прав доступа: xkeen.json записывается с 0600 (защита rci_token).
		setDir := t.TempDir()
		setSvc := NewXKeenSettingsService(setDir, setDir, []string{setDir})
		if _, saveErr := setSvc.Save(XKeenConfigJSON, `{"xkeen":{"verify_downloads":"strict"}}`); saveErr != nil {
			t.Fatalf("XKeenSettingsService.Save(xkeen_json): %v", saveErr)
		}
		if st, statErr := os.Stat(filepath.Join(setDir, "xkeen.json")); statErr != nil {
			t.Fatalf("stat xkeen.json: %v", statErr)
		} else if st.Mode().Perm() != 0o600 {
			t.Errorf("права xkeen.json = %04o, ожидалось 0600", st.Mode().Perm())
		}
	})

	t.Run("krn2_03_console_whitelist_and_args", func(t *testing.T) {
		if !IsKernelLifecycleCommand("-uk auto") {
			t.Errorf("-uk auto обязан входить в kernelLifecycleCommands")
		}
		cs := NewConsoleService(rtXKeenBinary)
		allowed := map[string][]string{
			"-uk auto":           {"-uk", "auto"},
			"-ux auto":           {"-ux", "auto"},
			"-um auto":           {"-um", "auto"},
			"-xtest":             {"-xtest"},
			"-mtest":             {"-mtest"},
			"-health":            {"-health"},
			"-cfd":               {"-cfd"},
			"-pbr status":        {"-pbr", "status"},
			"-pbr codes":         {"-pbr", "codes"},
			"-killswitch status": {"-killswitch", "status"},
			"-sb status":         {"-sb", "status"},
		}
		for cmd, wantArgs := range allowed {
			if !cs.isAllowedCommand(cmd) {
				t.Errorf("команда %q должна быть разрешена", cmd)
			}
			gotArgs, ok := cs.resolveXKeenArgs(cmd)
			if !ok || !reflect.DeepEqual(gotArgs, wantArgs) {
				t.Errorf("resolveXKeenArgs(%q) = %v (%v), ожидалось %v", cmd, gotArgs, ok, wantArgs)
			}
		}
		for _, denied := range []string{"-uk", "-ux", "-um", "-modules", "-modules status", "-killswitch on", "-pbr on", "rm -rf /"} {
			if cs.isAllowedCommand(denied) {
				t.Errorf("запрещённая/интерактивная команда %q прошла isAllowedCommand", denied)
			}
		}

		// Реальный запуск составной команды через ConsoleService: раздельные аргументы ($#=2),
		// XKEEN_FOREGROUND=1 в окружении и редактирование секретного rci_token в выводе.
		fakeDir := t.TempDir()
		fakeXKeen := filepath.Join(fakeDir, "xkeen-console.sh")
		const leakedTok = "ConsoleRci._~+/=-Secret55"
		fakeScript := "#!/bin/sh\nprintf 'argc=%d arg1=%s arg2=%s fg=%s rci_token=%s\\n' \"$#\" \"$1\" \"$2\" \"$XKEEN_FOREGROUND\" '" + leakedTok + "'\n"
		if err := os.WriteFile(fakeXKeen, []byte(fakeScript), 0o700); err != nil {
			t.Fatal(err)
		}
		execCS := NewConsoleService(fakeXKeen)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, execErr := execCS.ExecuteContext(ctx, "-pbr status")
		if execErr != nil || res == nil || !res.Success {
			t.Fatalf("ExecuteContext(-pbr status) неуспешен: execErr=%v res=%+v", execErr, res)
		}
		if !strings.Contains(res.Output, "argc=2 arg1=-pbr arg2=status fg=1") {
			t.Errorf("ExecuteContext не передал раздельные аргументы или XKEEN_FOREGROUND=1: %q", res.Output)
		}
		if strings.Contains(res.Output, leakedTok) || strings.Contains(res.Output, "Secret55") {
			t.Errorf("ExecuteContext оставил незамаскированный rci_token в выводе: %q", res.Output)
		}

		// Команда жизненного цикла (-restart) с фоновым потомком, унаследовавшим stdout/stderr
		// (как S05xkeen с start_verbose="on" при XKEEN_FOREGROUND=1): ExecuteContext не ждёт
		// закрытия дескриптора фоновым потомком, а потомок не гибнет от SIGPIPE после выхода.
		childMarker := filepath.Join(fakeDir, "bg-child-ok")
		fakeLifecycle := filepath.Join(fakeDir, "xkeen-lifecycle.sh")
		lifecycleScript := "#!/bin/sh\n" +
			"( sleep 1; printf 'bg-log\\n' && printf 'ok' > '" + childMarker + "' ) &\n" +
			"printf 'lifecycle-done fg=%s\\n' \"$XKEEN_FOREGROUND\"\n"
		if err := os.WriteFile(fakeLifecycle, []byte(lifecycleScript), 0o700); err != nil {
			t.Fatal(err)
		}
		lcCS := NewConsoleService(fakeLifecycle)
		t0 := time.Now()
		lcRes, lcErr := lcCS.ExecuteContext(ctx, "-restart")
		if lcErr != nil || lcRes == nil || !lcRes.Success {
			t.Fatalf("ExecuteContext(-restart) неуспешен: err=%v res=%+v", lcErr, lcRes)
		}
		if elapsed := time.Since(t0); elapsed >= 900*time.Millisecond {
			t.Errorf("ExecuteContext(-restart) ждал закрытия stdout фоновым потомком (%s)", elapsed)
		}
		if !strings.Contains(lcRes.Output, "lifecycle-done fg=1") {
			t.Errorf("ExecuteContext(-restart) вернул неожиданный вывод: %q", lcRes.Output)
		}
		time.Sleep(1500 * time.Millisecond)
		if data, rErr := os.ReadFile(childMarker); rErr != nil || string(data) != "ok" {
			t.Errorf("фоновый потомок не пережил запись в унаследованный stdout (SIGPIPE): err=%v data=%q", rErr, string(data))
		}
	})

	t.Run("krn2_04_kernel_release_filter_and_sha256_parsers", func(t *testing.T) {
		// Фильтрация Prerelease-Alpha, draft, prerelease и не-SemVer на канале stable.
		releases := []githubKernelRelease{
			{TagName: "Prerelease-Alpha", Prerelease: false},
			{TagName: "v1.19.36-beta.1", Prerelease: true},
			{TagName: "v1.19.99", Draft: true},
			{TagName: "v1.19.34"},
			{TagName: "v1.19.35"},
			{TagName: "nightly"},
		}
		if isValidStableRelease(githubKernelRelease{TagName: "Prerelease-Alpha", Prerelease: false}) {
			t.Errorf("Prerelease-Alpha не должен проходить isValidStableRelease")
		}
		best, ok := selectBestStableRelease(releases)
		if !ok || best.TagName != "v1.19.35" {
			t.Errorf("selectBestStableRelease = %q (%v), ожидалось v1.19.35", best.TagName, ok)
		}
		if _, ok := selectBestStableRelease([]githubKernelRelease{{TagName: "Prerelease-Alpha"}, {TagName: "v2.0.0", Draft: true}}); ok {
			t.Errorf("selectBestStableRelease не должен выбирать релиз при отсутствии стабильных")
		}

		// Парсеры SHA-256: assets[].digest, .dgst Xray и checksums.txt Mihomo (с префиксом ./ и *).
		const validHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		if h, present, valid := parseAssetDigest("sha256:" + strings.ToUpper(validHash)); !present || !valid || h != validHash {
			t.Errorf("parseAssetDigest(valid): h=%q present=%v valid=%v", h, present, valid)
		}
		if _, present, valid := parseAssetDigest(""); present || valid {
			t.Errorf("parseAssetDigest(empty): present=%v valid=%v", present, valid)
		}
		if _, present, valid := parseAssetDigest("sha256:short"); !present || valid {
			t.Errorf("parseAssetDigest(short): present=%v valid=%v", present, valid)
		}
		if _, present, valid := parseAssetDigest("md5:" + validHash); present || valid {
			t.Errorf("parseAssetDigest(md5): present=%v valid=%v", present, valid)
		}

		dgstData := []byte("MD5= 0000\nSHA1= 1111\nSHA2-256= " + strings.ToUpper(validHash) + "\n")
		if h, err := parseXrayDgst(dgstData); err != nil || h != validHash {
			t.Errorf("parseXrayDgst(valid): h=%q err=%v", h, err)
		}
		if _, err := parseXrayDgst([]byte("MD5= 0000\nSHA2-256= badhash\n")); err == nil {
			t.Errorf("parseXrayDgst(bad) должен вернуть ошибку")
		}

		checksums := []byte("# comment\n" +
			strings.ToUpper(validHash) + "  ./mihomo-linux-arm64-v1.19.35.gz\n" +
			validHash + " *mihomo-linux-mipsle-softfloat-v1.19.35.gz\n")
		if h, err := parseChecksumsTxt(checksums, "mihomo-linux-arm64-v1.19.35.gz"); err != nil || h != validHash {
			t.Errorf("parseChecksumsTxt(./ prefix): h=%q err=%v", h, err)
		}
		if h, err := parseChecksumsTxt(checksums, "mihomo-linux-mipsle-softfloat-v1.19.35.gz"); err != nil || h != validHash {
			t.Errorf("parseChecksumsTxt(* prefix): h=%q err=%v", h, err)
		}
		if _, err := parseChecksumsTxt(checksums, "missing.gz"); err == nil {
			t.Errorf("parseChecksumsTxt(missing) должен вернуть ошибку")
		}
		if gotTag := kernelReleaseTag("mihomo", "", "alpha-f103639"); gotTag != "Prerelease-Alpha" {
			t.Errorf("kernelReleaseTag(mihomo, alpha) = %q, ожидалось Prerelease-Alpha", gotTag)
		}
		if !isTrustedGitHubDownloadURL("https://objects.githubusercontent.com/github-production-release-asset/checksums.txt") ||
			isTrustedGitHubDownloadURL("http://github.com/MetaCubeX/mihomo/releases/download/v1.19.35/checksums.txt") ||
			isTrustedGitHubDownloadURL("https://evil.example/checksums.txt") {
			t.Errorf("isTrustedGitHubDownloadURL нарушил проверку схемы/домена GitHub")
		}
	})

	t.Run("upd2_05_kernel_channels_symmetry", func(t *testing.T) {
		// 1) Mihomo rolling alpha-сборка на канале stable (latest=1.19.35):
		// HasUpdate=false, AheadOfLatest=true (симметричный переход preview -> stable).
		if kernelHasUpdate("1.19.35", "alpha-f103639") {
			t.Error("kernelHasUpdate(1.19.35, alpha-f103639) = true, ожидалось false")
		}
		if !kernelAheadOfLatest("stable", "1.19.35", "alpha-f103639") {
			t.Error("kernelAheadOfLatest(stable, 1.19.35, alpha-f103639) = false, ожидалось true")
		}
		// На канале preview другая плавающая сборка даёт HasUpdate=true, та же — false, AheadOfLatest=false.
		if !kernelHasUpdate("alpha-abcdef0", "alpha-f103639") {
			t.Error("kernelHasUpdate(alpha-abcdef0, alpha-f103639) = false, ожидалось true")
		}
		if kernelHasUpdate("alpha-f103639", "alpha-f103639") {
			t.Error("kernelHasUpdate(alpha-f103639, alpha-f103639) = true, ожидалось false")
		}
		if kernelAheadOfLatest("preview", "alpha-abcdef0", "alpha-f103639") {
			t.Error("kernelAheadOfLatest(preview, alpha-abcdef0, alpha-f103639) = true, ожидалось false")
		}

		// 2) Выбор SemVer пре-релиза на preview: максимум по compareSemver, а не первый элемент среза;
		// черновики игнорируются.
		preReleases := []githubKernelRelease{
			{TagName: "v26.13.0-rc.1", Prerelease: true, Draft: true},
			{TagName: "v26.12.23-rc.1", Prerelease: true},
			{TagName: "v26.12.23-rc.3", Prerelease: true},
			{TagName: "v26.12.23-rc.2", Prerelease: true},
			{TagName: "v26.12.22", Prerelease: false},
		}
		ver, tag, _, noteKind, needFallback := selectPreviewKernelRelease("xray", preReleases)
		if ver != "26.12.23-rc.3" || tag != "v26.12.23-rc.3" || noteKind != "" || needFallback {
			t.Errorf("selectPreviewKernelRelease(max semver): ver=%q tag=%q note=%q fallback=%v, ожидались 26.12.23-rc.3/v26.12.23-rc.3/\"\"/false",
				ver, tag, noteKind, needFallback)
		}

		// 3) Устаревший пре-релиз ниже актуального stable (26.9.30 при stable 26.12.22):
		// возвращается 26.12.22 и KernelNoteNoPrereleaseYet без ложного HasUpdate и скрытого отката.
		stalePreReleases := []githubKernelRelease{
			{TagName: "v26.9.30", Prerelease: true},
			{TagName: "v26.12.22", Prerelease: false},
		}
		ver, tag, _, noteKind, needFallback = selectPreviewKernelRelease("xray", stalePreReleases)
		if ver != "26.12.22" || tag != "v26.12.22" || noteKind != KernelNoteNoPrereleaseYet || needFallback {
			t.Errorf("selectPreviewKernelRelease(stale pre): ver=%q tag=%q note=%q fallback=%v, ожидались 26.12.22/v26.12.22/%s/false",
				ver, tag, noteKind, needFallback, KernelNoteNoPrereleaseYet)
		}
		if kernelHasUpdate(ver, "26.12.22") {
			t.Errorf("kernelHasUpdate(%s, 26.12.22) = true, ожидалось false (нет ложного обновления)", ver)
		}
		if kernelAheadOfLatest("preview", ver, "26.12.22") {
			t.Errorf("kernelAheadOfLatest(preview, %s, 26.12.22) = true, ожидалось false", ver)
		}

		// 4) Отсутствие не-черновых релизов в окне -> needStableFallback=true + KernelNoteNoPrereleaseYet.
		ver, tag, _, noteKind, needFallback = selectPreviewKernelRelease("xray", []githubKernelRelease{
			{TagName: "v26.12.23-rc.1", Prerelease: true, Draft: true},
		})
		if ver != "" || tag != "" || noteKind != KernelNoteNoPrereleaseYet || !needFallback {
			t.Errorf("selectPreviewKernelRelease(only draft): ver=%q tag=%q note=%q fallback=%v",
				ver, tag, noteKind, needFallback)
		}

		// 5) Защита действия «Переустановить» на канале preview от скрытого даунгрейда и валидация тегов релиза.
		for _, validTag := range []string{"v26.12.22", "v1.19.35", "Prerelease-Alpha"} {
			if !isValidKernelReleaseTag(validTag) {
				t.Errorf("isValidKernelReleaseTag(%q) = false, ожидалось true", validTag)
			}
		}
		for _, badTag := range []string{"", "../v26.12.22", "v26.12.22/evil", "v26.12.22\\evil", "v26.12.22?x=1", "v26.12.22#f", "v26.12.22\n"} {
			if isValidKernelReleaseTag(badTag) {
				t.Errorf("isValidKernelReleaseTag(%q) = true, ожидалось false", badTag)
			}
		}

		ks := NewKernelService(t.TempDir())
		ks.mu.Lock()
		xk := ks.kernels["xray"]
		xk.Channel = "preview"
		xk.CurrentVersion = "26.12.22"
		xk.LatestVersion = "26.9.30"
		xk.LatestTag = "v26.9.30"
		xk.HasUpdate = false
		xk.cachedReleaseTag = "v26.9.30"
		xk.cachedReleaseAssets = []githubKernelAsset{{Name: "Xray-linux-64.zip"}}
		ks.mu.Unlock()

		if _, snap, _, _, rErr := ks.resolveInstallSnap("xray"); rErr != nil {
			t.Fatalf("resolveInstallSnap(xray preview reinstall): %v", rErr)
		} else if snap.LatestVersion != "26.12.22" || snap.LatestTag != "" || len(snap.cachedReleaseAssets) != 0 {
			t.Errorf("resolveInstallSnap допустил откат на preview: ver=%q tag=%q assets=%d, ожидались 26.12.22/\"\"/0",
				snap.LatestVersion, snap.LatestTag, len(snap.cachedReleaseAssets))
		}
		ks.mu.RLock()
		stillLatest := ks.kernels["xray"].LatestVersion
		ks.mu.RUnlock()
		if stillLatest != "26.9.30" {
			t.Errorf("resolveInstallSnap мутировал хранимый LatestVersion = %q, ожидалось 26.9.30", stillLatest)
		}
	})
}

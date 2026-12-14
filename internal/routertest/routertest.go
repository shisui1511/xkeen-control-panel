//go:build router

// Package routertest — общие помощники Go-тестов, которые запускаются на самом
// устройстве (тег сборки router, запуск через make router-test). Пакет не входит
// в бинарник продукта: без тега он пуст.
//
// Источник истины в таких тестах — вердикт системы (iptables, ndmc, XKeen, ядро),
// а не эталонный файл или таблица «вход → выход».
package routertest

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Target — цель, на которой запущен тест. Значения передаёт scripts/router/go-suite.sh.
type Target struct {
	// Arch — архитектура цели (arm64, mipsle).
	Arch string
	// Core — активное ядро цели (xray, mihomo).
	Core string
	// WorkDir — рабочий каталог теста на устройстве; всё временное — только в нём.
	WorkDir string
}

// Current читает цель из окружения. Без переменных тест запущен мимо make router-test.
func Current(t testing.TB) Target {
	t.Helper()
	stopRequested(t)
	coverBegin(t)
	tg := Target{
		Arch:    os.Getenv("XCP_RT_ARCH"),
		Core:    os.Getenv("XCP_RT_CORE"),
		WorkDir: os.Getenv("XCP_RT_WORKDIR"),
	}
	if tg.Arch == "" || tg.WorkDir == "" {
		t.Fatal("тест запускается только через make router-test")
	}
	return tg
}

// CoreSpecific — Current плюс явная метка «результат теста зависит от активного
// ядра цели»: тест читает Target.Core или переключает ядро. Метку читают статически
// (без запуска) гибрид матрицы в changed, сводка и страж scripts/check-core-marks.js:
// размеченный тест идёт в обе ветви ядра, неразмеченный — в одну. Поэтому вызывать
// её нужно прямо в теле TestRouter*, а не в помощнике. Ядро вне xray/mihomo — провал.
func CoreSpecific(t testing.TB) Target {
	t.Helper()
	tg := Current(t)
	if tg.Core != "xray" && tg.Core != "mihomo" {
		t.Fatalf("тест зависит от ядра, а ядро ветви не определено: %q", tg.Core)
	}
	return tg
}

// KnownMark — метка известного падения: селектор целей и slug todo.
// Пустая метка не применяется ни к одной цели.
type KnownMark struct {
	Selector string
	Slug     string
}

// Known создаёт метку известного падения. Селектор: «*», «<arch>», «<arch>/<ядро>»
// или «*/<ядро>»; slug — имя файла todo в .planning/todos/pending без расширения.
// Аргументы всегда строковые литералы: их ищет scripts/router/check-known.sh.
func Known(selector, slug string) KnownMark {
	return KnownMark{Selector: selector, Slug: slug}
}

// Applies сообщает, относится ли метка к цели. Грамматика селектора совпадает
// с rt_selector_match в scripts/router/lib.sh.
func (k KnownMark) Applies(tg Target) bool {
	if k.Selector == "" || k.Slug == "" {
		return false
	}
	sel := k.Selector
	switch {
	case sel == "*":
		return true
	case strings.HasPrefix(sel, "*/"):
		return strings.TrimPrefix(sel, "*/") == tg.Core
	case strings.Contains(sel, "/"):
		arch, core, _ := strings.Cut(sel, "/")
		return arch == tg.Arch && core == tg.Core
	default:
		return sel == tg.Arch
	}
}

// Маркеры вывода, по которым go-suite.sh отличает KNOWN, XPASS, QPASS и QFAIL от PASS
// и FAIL; markerTierFull и markerSlow нужны отчёту (ярус и долгие тесты), на статус
// теста не влияют.
const (
	markerKnown      = "KNOWN-FAILURE slug="
	markerXPass      = "XPASS slug="
	markerQuarantine = "QUARANTINE slug="
	markerTierFull   = "TIER full: "
	markerSlow       = "SLOW: "
)

// Quarantine ставит тест в карантин: нестабильный тест (прошёл на подтверждающем
// перепрогоне) продолжает идти, его исход виден в результатах как QPASS или QFAIL,
// но на итог прогона не влияет. Метка — уровня теста: подтесты наследуют её.
// Устойчивое падение продукта размечается не карантином, а Known и Verdict.
//
// Поведение теста метка не меняет: падение остаётся падением для go test, статус
// меняет разбор (scripts/router/go-parse.awk). Вызывать прямо в теле TestRouter*,
// slug — строковым литералом: его ищут scripts/router/check-known.sh (todo в pending
// со сроком until) и scripts/router/core-marks.cjs.
func Quarantine(t *testing.T, slug string) {
	t.Helper()
	if !validSlug(slug) {
		t.Fatalf("недопустимый slug карантина %q: нужен [a-z0-9][a-z0-9-]*", slug)
	}
	t.Logf("%s%s: тест в карантине, исход не влияет на итог", markerQuarantine, slug)
}

// TierLevel — ярус роутерного теста: какой прогон его выбирает.
type TierLevel int

const (
	// Gate — ярус по умолчанию: тест идёт в гейт PR (набор changed) и в полный прогон.
	Gate TierLevel = iota
	// Full — тест идёт только в полный прогон, а в гейте — при прямом затрагивании
	// его области. Ярус full выбирается по виду теста, не по длительности: реальное
	// время (cron, слот расписания), внесение сбоев, нагрузка на диск, реальные
	// загрузки из интернета.
	Full
)

// Tier задаёт ярус теста и причину. Метка статическая: её читают без запуска выбор
// набора, страж scripts/check-router-tiers.js и сводка (scripts/router/core-marks.cjs);
// маркер в выводе нужен только отчёту. Вызывать прямо в теле TestRouter*, причина —
// непустой строковый литерал вида «реальное время: …», «внесение сбоя: …»,
// «нагрузка на диск: …», «реальная загрузка: …». Gate с причиной допустим, но
// ничего не меняет.
func Tier(t *testing.T, level TierLevel, reason string) {
	t.Helper()
	if strings.TrimSpace(reason) == "" {
		t.Fatalf("ярус теста без причины: нужна строка вида «реальное время: …»")
	}
	if level == Full {
		t.Logf("%s%s", markerTierFull, reason)
	}
}

// Slow помечает долгий тест яруса gate, который не относится к ярусу full по виду
// (серии «Применить», активации профилей, смена ядра): время видно в сводке как кандидат
// на ускорение. Причина называет источник времени. Вызывать прямо в теле TestRouter*,
// причина — непустой строковый литерал; вместе с Tier(…, Full, …) метка не ставится
// (страж scripts/check-router-tiers.js).
func Slow(t *testing.T, reason string) {
	t.Helper()
	if strings.TrimSpace(reason) == "" {
		t.Fatalf("метка Slow без причины: нужен источник времени теста")
	}
	t.Logf("%s%s", markerSlow, reason)
}

// validSlug проверяет slug по шаблону ^[a-z0-9][a-z0-9-]*$ (имя файла todo).
func validSlug(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// Verdict фиксирует итог утверждения с учётом метки известного падения.
//   - метка не применяется: ok=false — провал теста;
//   - метка применяется, ok=false — известное падение (KNOWN), тест не краснеет;
//   - метка применяется, ok=true — XPASS: метка больше не нужна, тест краснеет.
func Verdict(t *testing.T, ok bool, mark KnownMark, format string, args ...any) {
	t.Helper()
	msg := fmt.Sprintf(format, args...)
	if !mark.Applies(Current(t)) {
		if !ok {
			t.Errorf("%s", msg)
		}
		return
	}
	if ok {
		t.Errorf("%s%s: метка больше не нужна — снимите её и закройте todo", markerXPass, mark.Slug)
		return
	}
	t.Logf("%s%s: %s", markerKnown, mark.Slug, msg)
}

// Exec запускает системную команду и возвращает её stdout, stderr и код выхода.
// Код -1 — команда не запустилась (нет бинарника) или убита по контексту.
func Exec(ctx context.Context, name string, args ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		code = 0
	case errors.As(err, &exitErr):
		code = exitErr.ExitCode()
	default:
		code = -1
		if errOut.Len() == 0 {
			errOut.WriteString(err.Error())
		}
	}
	return out.String(), errOut.String(), code
}

// Panel — клиент API панели, которая работает на этом же устройстве. Сессия
// (cookie и CSRF-токен) создана на ПК и передана файлом с правами 600: пароль
// панели на устройство не попадает.
type Panel struct {
	base   string
	cookie string
	csrf   string
	client *http.Client
}

// NewPanel читает сессию из XCP_RT_SESSION_FILE (строки XCP_RT_COOKIE=<имя>=<значение>
// и XCP_RT_CSRF=<токен>) и адрес панели из XCP_RT_PANEL. Проверяет флаг мягкой остановки
// сессии и снимает активную подготовку других семейств.
func NewPanel(t testing.TB) *Panel {
	t.Helper()
	stopRequested(t)
	ExitFamiliesExcept(t, "")
	coverBegin(t)
	return newPanelRaw(t, "")
}

// NewPanelForFamily читает сессию панели для теста из семейства family: проверяет флаг
// мягкой остановки и снимает активную подготовку всех семейств, кроме family.
func NewPanelForFamily(t testing.TB, family string) *Panel {
	t.Helper()
	stopRequested(t)
	ExitFamiliesExcept(t, family)
	coverBegin(t)
	return newPanelRaw(t, "")
}

// NewPanelNoStop читает сессию панели без проверки флага остановки и без выхода из семейств.
// Используется исключительно в Cleanup семейств и TestRouterZZFamilyCleanup (D-14).
func NewPanelNoStop(t testing.TB) *Panel {
	t.Helper()
	return newPanelRaw(t, "")
}

// SecondPanel читает отдельную сессию для проверки межсессионных операций.
func SecondPanel(t testing.TB) *Panel {
	t.Helper()
	stopRequested(t)
	coverBegin(t)
	return newPanelRaw(t, "_2")
}

func newPanelRaw(t testing.TB, suffix string) *Panel {
	t.Helper()
	base := os.Getenv("XCP_RT_PANEL")
	file := os.Getenv("XCP_RT_SESSION_FILE")
	if base == "" || file == "" {
		t.Fatal("нет сессии панели: тест запускается только через make router-test")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("файл сессии панели не читается: %v", err)
	}
	p := &Panel{
		base: strings.TrimRight(base, "/"),
		client: &http.Client{
			Timeout: 60 * time.Second,
			Transport: &http.Transport{
				// Сертификат панели самоподписанный: проверка цепочки невозможна.
				// Клиент используется только тестами под тегом router и только
				// для панели этого же устройства (loopback).
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
				// Ниже IdleTimeout сервера (120 с), чтобы неидемпотентные POST после
				// долгих ожиданий не натыкались на закрытое сервером соединение (EOF).
				IdleConnTimeout: 30 * time.Second,
			},
		},
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "XCP_RT_COOKIE" + suffix:
			p.cookie = val
		case "XCP_RT_CSRF" + suffix:
			p.csrf = val
		}
	}
	if p.cookie == "" || p.csrf == "" {
		t.Fatal("в файле сессии панели нет cookie или CSRF-токена")
	}
	return p
}

// GetJSON выполняет GET и разбирает ответ JSON в out (nil — тело не нужно).
// Возвращает HTTP-статус; ошибка — только сетевая или разбора.
func (p *Panel) GetJSON(path string, out any) (int, error) {
	return p.do(http.MethodGet, path, nil, out)
}

// PostJSON выполняет POST с телом JSON (in; nil — без тела) и разбирает ответ в out.
func (p *Panel) PostJSON(path string, in, out any) (int, error) {
	return p.do(http.MethodPost, path, in, out)
}

func (p *Panel) do(method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, fmt.Errorf("тело запроса: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, p.base+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Cookie", p.cookie)
	req.Header.Set("X-CSRF-Token", p.csrf)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if out != nil && len(raw) > 0 && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("ответ %s не JSON: %w", path, err)
		}
	}
	return resp.StatusCode, nil
}

// PanelAuth — какие данные сессии Request отправляет с запросом.
type PanelAuth int

const (
	// AuthFull — cookie сессии и X-CSRF-Token.
	AuthFull PanelAuth = iota
	// AuthNoCSRF — только cookie сессии (проверка защиты от CSRF).
	AuthNoCSRF
	// AuthNone — без сессии (проверка авторизации).
	AuthNone
)

// Request выполняет запрос с произвольным методом и сырым телом и возвращает
// статус и тело ответа при любом статусе. Content-Type при непустом теле —
// application/json.
func (p *Panel) Request(method, path string, body []byte, auth PanelAuth) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, p.base+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if auth != AuthNone {
		req.Header.Set("Cookie", p.cookie)
	}
	if auth == AuthFull {
		req.Header.Set("X-CSRF-Token", p.csrf)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, raw, err
}

// Call выполняет запрос с полной сессией; in (nil — без тела) кодируется в JSON.
// Возвращает статус и сырое тело ответа при любом статусе.
func (p *Panel) Call(method, path string, in any) (int, []byte, error) {
	var body []byte
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, nil, fmt.Errorf("тело запроса: %w", err)
		}
		body = raw
	}
	return p.Request(method, path, body, AuthFull)
}

// Stream открывает долгий GET (поток SSE) с cookie сессии и без предела времени
// клиента. Поток живёт, пока панель его не закроет или не отменён ctx.
func (p *Panel) Stream(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", p.cookie)
	c := *p.client
	c.Timeout = 0
	return c.Do(req)
}

// SlowCallTimeout — предел ожидания ответа для CallSlow.
const SlowCallTimeout = 6 * time.Minute

// CallSlow — как Call, но с пределом ожидания SlowCallTimeout вместо минуты: для
// запросов, которые панель выполняет синхронно вместе с перезапуском ядра
// (выключение слоя «Конфигурация»: на медленном устройстве перезапуск и ожидание
// API Mihomo дольше минуты).
func (p *Panel) CallSlow(method, path string, in any) (int, []byte, error) {
	slow := *p
	c := *p.client
	c.Timeout = SlowCallTimeout
	slow.client = &c
	return slow.Call(method, path, in)
}

// ContractFile — путь к файлу контракта ключей ответов API источников
// (frontend/src/lib/sourcesContract.json), скопированному на устройство.
func ContractFile(t testing.TB) string {
	t.Helper()
	path := os.Getenv("XCP_RT_CONTRACT")
	if path == "" {
		t.Fatal("нет XCP_RT_CONTRACT: тест запускается только через make router-test")
	}
	return path
}

// SetupScript — путь к копии scripts/setup.sh этой сборки, скопированной на
// устройство. Тесты запускают её только с временными XCP_INSTALL_DIR,
// XCP_BIN_PATH и XCP_INIT_SCRIPT.
func SetupScript(t testing.TB) string {
	t.Helper()
	path := os.Getenv("XCP_RT_SETUP")
	if path == "" {
		t.Fatal("нет XCP_RT_SETUP: тест запущен мимо make router-test")
	}
	return path
}

// RoutingContractFile — путь к файлу контракта ключей ответов API маршрутизации
// (frontend/src/lib/routingContract.json), скопированному на устройство.
func RoutingContractFile(t testing.TB) string {
	t.Helper()
	path := os.Getenv("XCP_RT_ROUTING_CONTRACT")
	if path == "" {
		t.Fatal("нет XCP_RT_ROUTING_CONTRACT: тест запускается только через make router-test")
	}
	return path
}

// expectVersionNameRE — алфавит имени теста, который принимает rt_version_guard
// (scripts/router/lib.sh): имя вне него обвязка отбрасывает, и переход не принимается.
var expectVersionNameRE = regexp.MustCompile(`^[A-Za-z0-9_./=+,:#-]+$`)

// ExpectVersion объявляет обвязке стенда версию панели, на которой тест оставляет
// стенд, — первую строку `/opt/sbin/xcp -v` в том виде, как её печатает панель.
// Обвязка (scripts/router/go-suite.sh, rt_version_guard) сверяет версию стенда после
// каждого запуска группы тестов: без объявления другая версия — посторонняя
// установка, этап останавливается. Объявленная версия принимается как новая
// ожидаемая на ближайшей границе, только если она совпала с наблюдаемой и тест
// прошёл (строка PASS, KNOWN или QPASS в разборе запуска); упавший тест снимает
// объявление сам (Cleanup). Имя теста, включая подтесты, — только из [A-Za-z0-9_./=+,:#-]
// (иначе ExpectVersion завершает тест ошибкой: обвязка не примет такое имя). Если тест сам возвращает
// исходную версию (откат), объявление безвредно: на границе версия совпадёт с
// прежней ожидаемой, а файл обвязка удалит после чтения.
//
// Объявление — файл $XCP_RT_WORKDIR/expect-version, одна строка
// «<версия><TAB><имя теста>», запись атомарная (временный файл и переименование).
// Файл один на группу тестов: объявлять версию может только один тест группы. Второй вызов
// затирает объявление первого, а Cleanup упавшего второго теста удаляет файл целиком, и законный
// переход первого теряется (обвязка остановит этап как посторонний).
func ExpectVersion(t testing.TB, version string) {
	t.Helper()
	dir := os.Getenv("XCP_RT_WORKDIR")
	if dir == "" {
		t.Fatal("нет XCP_RT_WORKDIR: тест запущен мимо make router-test")
	}
	if version == "" || strings.ContainsAny(version, "\t\r\n") {
		t.Fatalf("ExpectVersion: версия %q пустая или с табуляцией либо переводом строки", version)
	}
	name := t.Name()
	if !expectVersionNameRE.MatchString(name) {
		t.Fatalf("ExpectVersion: имя теста %q вне [A-Za-z0-9_./=+,:#-]: обвязка (rt_version_guard) не примет переход", name)
	}
	path := dir + "/expect-version"
	tmp, err := os.CreateTemp(dir, ".expect-version-*")
	if err != nil {
		t.Fatalf("ExpectVersion: временный файл: %v", err)
	}
	_, werr := tmp.WriteString(version + "\t" + name + "\n")
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		t.Fatalf("ExpectVersion: запись %s: %v", path, werr)
	}
	t.Cleanup(func() {
		if t.Failed() {
			_ = os.Remove(path)
		}
	})
}

// LinksDir — каталог с данными share-ссылок, скопированный на устройство.
func LinksDir(t testing.TB) string {
	t.Helper()
	dir := os.Getenv("XCP_RT_LINKS")
	if dir == "" {
		t.Fatal("нет XCP_RT_LINKS: тест запускается только через make router-test")
	}
	return dir
}

// InputsDir — каталог входных тел ответов (Clash YAML, Xray-JSON, sing-box,
// wg.conf, подписки), скопированный на устройство.
func InputsDir(t testing.TB) string {
	t.Helper()
	dir := os.Getenv("XCP_RT_INPUTS")
	if dir == "" {
		t.Fatal("нет XCP_RT_INPUTS: тест запускается только через make router-test")
	}
	return dir
}

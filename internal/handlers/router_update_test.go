//go:build router

// router-area: update

package handlers

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/rtenv"
	"github.com/shisui1511/xkeen-control-panel/internal/server"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// Проверка обновления панели на настоящей панели устройства. Источник истины —
// реальные релизы GitHub (published_at и блок xcp-release первой строки тела),
// прочитанные тестом отдельно, и часы устройства. Сеть и время не подменяются:
// оракул пишется здесь заново по правилам модели выпусков и функций продукта
// не вызывает. Состояние автоустановки зависит от сборки панели: на сборке
// ветки (версия вида X.Y.Z-alpha.N+g<sha>) это dev_build, на сборке под номером
// вышедшего релиза — delayed, scheduled или held. Подтест второго уровня назван
// ожидаемым состоянием, поэтому в results.tsv видно, какое состояние
// наблюдалось. Канал и настройки автообновления возвращаются прежними.

// rtUpdEnv — обёртка ответа панели.
type rtUpdEnv[T any] struct {
	Success bool   `json:"success"`
	Data    T      `json:"data"`
	Error   string `json:"error"`
	Code    string `json:"code"`
}

// rtUpdState — поля GET /api/update/state, нужные сценариям.
type rtUpdState struct {
	Channel           string `json:"channel"`
	CurrentVersion    string `json:"current_version"`
	LatestVersion     string `json:"latest_version"`
	HasUpdate         bool   `json:"has_update"`
	AutoCheck         bool   `json:"auto_check"`
	AutoInstall       bool   `json:"auto_install"`
	InstallWindow     string `json:"install_window"`
	FailedVersion     string `json:"auto_failed_version"`
	LatestPublishedAt string `json:"latest_published_at"`
	LatestUrgent      bool   `json:"latest_urgent"`
	LatestHold        bool   `json:"latest_hold"`
	AutoState         string `json:"auto_state"`
	AutoInstallOn     string `json:"auto_install_on"`
	AutoVersion       string `json:"auto_version"`
}

// rtUpdGet — GET с разбором data ответа; любой статус кроме 200 — провал.
func rtUpdGet[T any](t *testing.T, p *routertest.Panel, path string) T {
	t.Helper()
	var env rtUpdEnv[T]
	code, err := p.GetJSON(path, &env)
	if err != nil || code != http.StatusOK {
		t.Fatalf("GET %s: статус %d, ошибка %v", path, code, err)
	}
	return env.Data
}

// rtUpdPost — POST, ожидается 200.
func rtUpdPost(t *testing.T, p *routertest.Panel, path string, body any) {
	t.Helper()
	code, raw, err := p.Call(http.MethodPost, path, body)
	if err != nil || code != http.StatusOK {
		t.Fatalf("POST %s: статус %d, ошибка %v, тело %s", path, code, err, string(raw))
	}
}

func rtUpdReadState(t *testing.T, p *routertest.Panel) rtUpdState {
	t.Helper()
	return rtUpdGet[rtUpdState](t, p, "/api/update/state")
}

// rtUpdIsAlpha — сборка разработки по номеру версии (независимо от продукта).
func rtUpdIsAlpha(version string) bool {
	return strings.Contains(strings.SplitN(version, "+", 2)[0], "-alpha")
}

// rtUpdRelease — релиз GitHub, прочитанный устройством напрямую.
type rtUpdRelease struct {
	TagName     string `json:"tag_name"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
	Body        string `json:"body"`
}

// rtUpdSemver сравнивает номера версий без префикса v по SemVer 2.0 (своя
// реализация теста): числовое ядро, затем идентификаторы пре-релиза; версия без
// суффикса старше своих пре-релизов, метаданные сборки после + не учитываются.
func rtUpdSemver(a, b string) int {
	split := func(v string) (nums []int, pre []string) {
		v = strings.SplitN(v, "+", 2)[0]
		core, suffix, hasPre := strings.Cut(v, "-")
		for _, part := range strings.Split(core, ".") {
			n, _ := strconv.Atoi(part)
			nums = append(nums, n)
		}
		if hasPre {
			pre = strings.Split(suffix, ".")
		}
		return nums, pre
	}
	an, ap := split(a)
	bn, bp := split(b)
	for len(an) < len(bn) {
		an = append(an, 0)
	}
	for len(bn) < len(an) {
		bn = append(bn, 0)
	}
	for i := range an {
		if an[i] != bn[i] {
			if an[i] < bn[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(ap) == 0 && len(bp) == 0:
		return 0
	case len(ap) == 0:
		return 1
	case len(bp) == 0:
		return -1
	}
	isNum := func(s string) (int, bool) {
		n, err := strconv.Atoi(s)
		return n, err == nil
	}
	for i := 0; i < len(ap) && i < len(bp); i++ {
		x, xNum := isNum(ap[i])
		y, yNum := isNum(bp[i])
		switch {
		case xNum && yNum:
			if x != y {
				if x < y {
					return -1
				}
				return 1
			}
		case xNum:
			return -1
		case yNum:
			return 1
		case ap[i] != bp[i]:
			if ap[i] < bp[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(ap) < len(bp):
		return -1
	case len(ap) > len(bp):
		return 1
	}
	return 0
}

// rtUpdReleases читает список релизов (?per_page=50, отбрасывая черновики и с
// фолбэком на /releases/latest, если в окне нет ни одного стабильного релиза);
// второе значение — причина недоступности GitHub (лимит 403, сеть, 5xx), пустая
// при успехе.
func rtUpdReleases() ([]rtUpdRelease, string) {
	client := utils.SafeHTTPClient(20 * time.Second)
	resp, err := client.Get(githubAPIReleases + "?per_page=50")
	if err != nil {
		return nil, "GitHub недоступен: " + err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "GitHub недоступен: статус " + resp.Status
	}
	var raw []rtUpdRelease
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, "GitHub: ответ не разобран: " + err.Error()
	}
	rels := make([]rtUpdRelease, 0, len(raw))
	hasStable := false
	for _, r := range raw {
		if r.Draft || r.TagName == "" {
			continue
		}
		if !r.Prerelease {
			hasStable = true
		}
		rels = append(rels, r)
	}
	if !hasStable {
		if latestResp, lErr := client.Get(githubAPIReleases + "/latest"); lErr == nil {
			defer latestResp.Body.Close()
			if latestResp.StatusCode == http.StatusOK {
				var latest rtUpdRelease
				if json.NewDecoder(latestResp.Body).Decode(&latest) == nil && !latest.Draft && !latest.Prerelease && latest.TagName != "" {
					rels = append(rels, latest)
				}
			}
		}
	}
	return rels, ""
}

// rtUpdHasRegressionLine проверяет наличие пометки стенда о регрессии в теле
// релиза (независимо от продуктового hasRegressionLine).
func rtUpdHasRegressionLine(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "> На стенде найдена регрессия") {
			return true
		}
	}
	return false
}

// rtUpdMarkerRe — блок xcp-release первой строки тела (формат — шапка
// .github/scripts/auto_release.sh), своё выражение теста.
var rtUpdMarkerRe = regexp.MustCompile(`^<!-- xcp-release: (\{.*\}) -->$`)

// rtUpdBlock возвращает значения блока из первой строки тела; нет блока или он
// битый — false и false.
func rtUpdBlock(body string) (urgent, hold bool) {
	first := strings.SplitN(body, "\n", 2)[0]
	first = strings.TrimSuffix(first, "\r")
	m := rtUpdMarkerRe.FindStringSubmatch(first)
	if m == nil {
		return false, false
	}
	var v struct {
		Urgent *bool `json:"urgent"`
		Hold   *bool `json:"hold"`
	}
	if json.Unmarshal([]byte(m[1]), &v) != nil || v.Urgent == nil || v.Hold == nil {
		return false, false
	}
	return *v.Urgent, *v.Hold
}

// rtUpdWindow подбирает окно установки, не содержащее текущий момент и не
// переходящее через полночь, чтобы фоновая установка во время теста не началась.
// Возвращает окно и конец окна в минутах от полуночи.
func rtUpdWindow(now time.Time) (window string, endMin int) {
	h := now.Hour()
	if h <= 20 {
		return fmt.Sprintf("%02d:00-%02d:00", h+2, h+3), (h + 3) * 60
	}
	return fmt.Sprintf("%02d:00-%02d:00", h-3, h-2), (h - 2) * 60
}

// rtUpdWindowDate — дата ближайшего окна [.., endMin) для момента from.
func rtUpdWindowDate(from time.Time, endMin int) string {
	if from.Hour()*60+from.Minute() < endMin {
		return from.Format("2006-01-02")
	}
	return from.AddDate(0, 0, 1).Format("2006-01-02")
}

// rtUpdRestore запоминает канал и настройки автообновления и возвращает их в
// t.Cleanup.
func rtUpdRestore(t *testing.T, p *routertest.Panel) {
	t.Helper()
	ch := rtUpdGet[map[string]string](t, p, "/api/update/channel")["channel"]
	st := rtUpdReadState(t, p)
	t.Cleanup(func() {
		if ch == "stable" || ch == "beta" {
			if code, _, err := p.Call(http.MethodPost, "/api/update/channel", map[string]string{"channel": ch}); err != nil || code != http.StatusOK {
				t.Errorf("канал обновлений не возвращён: статус %d, ошибка %v", code, err)
			}
		}
		body := map[string]any{"auto_check": st.AutoCheck, "auto_install": st.AutoInstall, "install_window": st.InstallWindow}
		if code, _, err := p.Call(http.MethodPost, "/api/update/settings", body); err != nil || code != http.StatusOK {
			t.Errorf("настройки автообновления не возвращены: статус %d, ошибка %v", code, err)
		}
	})
}

// TestRouterUpdateAutoState сверяет auto_state, auto_install_on и auto_version
// (кандидат автоустановки) панели с реальными релизами GitHub и часами
// устройства для обоих каналов.
func TestRouterUpdateAutoState(t *testing.T) {
	routertest.Tier(t, routertest.Full, "реальная загрузка: релизы GitHub по обоим каналам, лимит запросов API стенда")
	routertest.OneCore(t, "проверка состояния автообновления панели по каналам не зависит от активного ядра", "TestRouterUpdateChannels")
	utils.ApplySystemTimezone()
	p := routertest.NewPanel(t)
	rtUpdRestore(t, p)

	for _, channel := range []string{"stable", "beta"} {
		t.Run(channel, func(t *testing.T) {
			rtUpdAutoStateChannel(t, p, channel)
		})
	}
}

func rtUpdAutoStateChannel(t *testing.T, p *routertest.Panel, channel string) {
	// Если между первым и последним чтением сменились местные сутки, расчёт
	// повторяется один раз.
	for attempt := 0; attempt < 2; attempt++ {
		started := time.Now()
		window, endMin := rtUpdWindow(started)
		rtUpdPost(t, p, "/api/update/channel", map[string]string{"channel": channel})
		rtUpdPost(t, p, "/api/update/settings", map[string]any{"auto_install": true, "install_window": window})

		// Проверка записывает факты релиза в планировщик; сбой GitHub — не провал продукта.
		checkCode, _, err := p.Call(http.MethodGet, "/api/update/check?channel="+channel, nil)
		checkOK := err == nil && checkCode == http.StatusOK
		st := rtUpdReadState(t, p)
		now := time.Now()
		if now.Format("2006-01-02") != started.Format("2006-01-02") && attempt == 0 {
			continue
		}

		alpha := rtUpdIsAlpha(st.CurrentVersion)
		want, wantDate, wantVersion := "", "", ""
		var rels []rtUpdRelease
		if checkOK {
			var reason string
			rels, reason = rtUpdReleases()
			if reason != "" {
				checkOK = false
				t.Logf("%s", reason)
			}
		}
		switch {
		case alpha:
			want = "dev_build"
		case !checkOK:
			t.Skipf("состояние на сборке выпуска сверяется по данным GitHub, а они недоступны (проверка панели: статус %d)", checkCode)
		}

		if checkOK {
			var rel *rtUpdRelease
			for i := range rels {
				if rels[i].TagName == "v"+st.LatestVersion {
					rel = &rels[i]
					break
				}
			}
			if rel == nil {
				t.Errorf("релиз %q из состояния панели не найден в списке GitHub", st.LatestVersion)
			} else {
				urgent, hold := rtUpdBlock(rel.Body)
				if st.LatestPublishedAt != rel.PublishedAt {
					t.Errorf("latest_published_at: панель %q, GitHub %q", st.LatestPublishedAt, rel.PublishedAt)
				}
				if st.LatestUrgent != urgent || st.LatestHold != hold {
					t.Errorf("факты блока релиза %s: панель urgent=%v hold=%v, GitHub urgent=%v hold=%v",
						st.LatestVersion, st.LatestUrgent, st.LatestHold, urgent, hold)
				}
				if !alpha {
					want, wantDate, wantVersion = rtUpdExpect(st, rels, hold, channel, now, endMin)
				}
			}
		}
		if want == "" {
			t.Fatalf("ожидаемое состояние не определено (канал %s, версия %s)", channel, st.CurrentVersion)
		}

		t.Run(want, func(t *testing.T) {
			if st.AutoState != want || st.AutoInstallOn != wantDate || st.AutoVersion != wantVersion {
				t.Errorf("канал %s: auto_state=%q auto_install_on=%q auto_version=%q, ожидалось %q, %q и %q (has_update=%v, latest=%s, published_at=%s, urgent=%v, hold=%v, окно %s)",
					channel, st.AutoState, st.AutoInstallOn, st.AutoVersion, want, wantDate, wantVersion,
					st.HasUpdate, st.LatestVersion, st.LatestPublishedAt, st.LatestUrgent, st.LatestHold, window)
			}
		})

		// Автоустановка выключена: состояние none (у сборки разработки — по-прежнему dev_build).
		rtUpdPost(t, p, "/api/update/settings", map[string]any{"auto_install": false})
		off := rtUpdReadState(t, p)
		wantOff := "none"
		if alpha {
			wantOff = "dev_build"
		}
		if off.AutoState != wantOff || off.AutoInstallOn != "" {
			t.Errorf("канал %s, автоустановка выключена: auto_state=%q auto_install_on=%q, ожидалось %q без даты",
				channel, off.AutoState, off.AutoInstallOn, wantOff)
		}
		return
	}
}

// rtUpdExpect — ожидаемые состояние, дата и версия кандидата на сборке выпуска
// (не alpha) по правилам модели. Кандидат ищется среди релизов канала новее
// установленной версии: на Предварительном — новейший, ближайшее окно; на
// Основном — новейший stable, которому исполнилось 168 часов от публикации или
// срочный (свежий stable не блокирует более старый выдержанный). Выдержанного
// нет — срок от самого раннего невыдержанного. Порядок: нет обновления, кандидат
// совпал с неудачной версией, стоп (блок новейшего релиза), срочное, ближайшее
// окно, отложено.
func rtUpdExpect(st rtUpdState, rels []rtUpdRelease, hold bool, channel string, now time.Time, endMin int) (state, date, version string) {
	dateFrom := func(from time.Time) string { return rtUpdWindowDate(from, endMin) }
	if !st.HasUpdate {
		return "none", "", ""
	}
	type cand struct {
		version string
		urgent  bool
		due     time.Time
		dated   bool
	}
	var ready, next *cand
	for _, r := range rels {
		if r.Draft || r.TagName == "" {
			continue
		}
		if r.Prerelease && channel != "beta" {
			continue
		}
		v := strings.TrimPrefix(r.TagName, "v")
		if rtUpdSemver(v, st.CurrentVersion) <= 0 {
			continue
		}
		urgent, relHold := rtUpdBlock(r.Body)
		if relHold || rtUpdHasRegressionLine(r.Body) {
			continue
		}
		c := &cand{version: v, urgent: urgent}
		if published, err := time.Parse(time.RFC3339, r.PublishedAt); err == nil {
			c.due, c.dated = published.Add(168*time.Hour), true
		}
		if channel == "beta" || urgent || (c.dated && !c.due.After(now)) {
			if ready == nil || rtUpdSemver(v, ready.version) > 0 {
				ready = c
			}
			continue
		}
		if c.dated && (next == nil || c.due.Before(next.due) ||
			(c.due.Equal(next.due) && rtUpdSemver(v, next.version) > 0)) {
			next = c
		}
	}
	target := ready
	if target == nil {
		target = next
	}
	switch {
	case target != nil && st.FailedVersion != "" && st.FailedVersion == target.version:
		return "failed_version", "", ""
	case hold:
		return "held", "", ""
	case target == nil:
		return "none", "", ""
	case ready == nil:
		return "delayed", dateFrom(target.due.In(time.Local)), target.version
	case target.urgent:
		return "urgent", dateFrom(now), target.version
	}
	return "scheduled", dateFrom(now), target.version
}

// TestRouterUpdateChannels: панель принимает каналы stable и beta и читает их
// обратно, любое другое значение отклоняет кодом update_channel_invalid, а
// сообщение называет каналы подписями интерфейса.
func TestRouterUpdateChannels(t *testing.T) {
	routertest.CoreSpecific(t)
	p := routertest.NewPanel(t)
	rtUpdRestore(t, p)
	readChannel := func() string {
		return rtUpdGet[map[string]string](t, p, "/api/update/channel")["channel"]
	}

	for _, ch := range []string{"beta", "stable", "beta"} {
		rtUpdPost(t, p, "/api/update/channel", map[string]string{"channel": ch})
		if got := readChannel(); got != ch {
			t.Fatalf("после записи канала %q панель отдаёт %q", ch, got)
		}
	}

	before := readChannel()
	code, raw, err := p.Call(http.MethodPost, "/api/update/channel", map[string]string{"channel": "prerelease"})
	if err != nil {
		t.Fatalf("запись канала prerelease: %v", err)
	}
	if code != http.StatusBadRequest {
		t.Fatalf("запись канала prerelease: статус %d, ожидался 400", code)
	}
	var env rtUpdEnv[json.RawMessage]
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("тело отказа не JSON: %v", err)
	}
	if env.Code != "update_channel_invalid" {
		t.Errorf("код отказа %q, ожидался update_channel_invalid", env.Code)
	}
	if !strings.Contains(env.Error, "Основной") && !strings.Contains(env.Error, "Main") {
		t.Errorf("сообщение отказа не называет канал по подписи интерфейса: %q", env.Error)
	}
	if got := readChannel(); got != before {
		t.Errorf("после отказа канал стал %q, был %q", got, before)
	}

	// Изолированные in-place проверки UPD2-01..UPD2-04 в t.TempDir() без
	// вмешательства в боевой процесс панели (версии строго <= 0.38.0).
	newLocalUpdateAPI := func(t *testing.T, dir, version string) (*API, *config.Config, *server.Server) {
		t.Helper()
		cfg := &config.Config{
			DataDir:             dir,
			ConfigPath:          filepath.Join(dir, "config.json"),
			UpdateChannel:       "stable",
			UpdateAutoCheck:     true,
			UpdateInstallWindow: "03:00-05:00",
			AllowedRoots:        []string{dir},
		}
		if err := config.Save(cfg.ConfigPath, cfg); err != nil {
			t.Fatalf("config.Save: %v", err)
		}
		srv, err := server.New(&server.Config{DataDir: dir}, version, os.DirFS(dir))
		if err != nil {
			t.Fatalf("server.New: %v", err)
		}
		t.Cleanup(func() {
			if authSvc := srv.GetAuthService(); authSvc != nil {
				authSvc.Stop()
			}
		})
		return NewAPI(cfg, srv), cfg, srv
	}

	t.Run("upd2_01_channel_switch_and_many_prereleases", func(t *testing.T) {
		origFetcher := releasesFetcher
		origState := getUpdateState()
		t.Cleanup(func() {
			releasesFetcher = origFetcher
			setUpdateState(origState)
		})
		setUpdateState(UpdateStatus{Status: "idle"})

		arch := releaseArch()
		const stableDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		const betaDigest = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
		manyRels := make([]githubRelease, 0, 36)
		// Черновик с более высокой версией должен игнорироваться.
		manyRels = append(manyRels, githubRelease{
			TagName:     "v0.38.0",
			Draft:       true,
			Prerelease:  false,
			PublishedAt: "2026-10-20T12:00:00Z",
			Body:        "draft release",
		})
		// >= 30 пре-релизов вехи (0.35.0-beta.1 .. 0.35.0-beta.32) перед стабильным 0.34.0.
		for i := 32; i >= 1; i-- {
			ver := fmt.Sprintf("0.35.0-beta.%d", i)
			binName := fmt.Sprintf("xcp_v%s_%s", ver, arch)
			manyRels = append(manyRels, githubRelease{
				TagName:     "v" + ver,
				Prerelease:  true,
				PublishedAt: "2026-10-15T12:00:00Z",
				HTMLURL:     "https://github.com/shisui1511/xkeen-control-panel/releases/tag/v" + ver,
				Body:        "beta notes " + ver,
				Assets: []githubReleaseAsset{
					{Name: binName + ".gz", Size: 2100000, Digest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
					{Name: binName, Size: 6100000, Digest: "sha256:" + betaDigest},
				},
			})
		}
		stableBin := fmt.Sprintf("xcp_v0.34.0_%s", arch)
		manyRels = append(manyRels, githubRelease{
			TagName:     "v0.34.0",
			Prerelease:  false,
			PublishedAt: "2026-10-01T12:00:00Z",
			HTMLURL:     "https://github.com/shisui1511/xkeen-control-panel/releases/tag/v0.34.0",
			Body:        "stable notes 0.34.0",
			Assets: []githubReleaseAsset{
				{Name: stableBin + ".gz", Size: 2000000, Digest: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
				{Name: stableBin, Size: 6000000, Digest: "sha256:" + stableDigest},
			},
		})
		releasesFetcher = func() ([]githubRelease, error) {
			return manyRels, nil
		}

		checkCase := func(t *testing.T, currentVer, channel string) UpdateInfo {
			t.Helper()
			localAPI, _, _ := newLocalUpdateAPI(t, t.TempDir(), currentVer)
			req := httptest.NewRequest(http.MethodGet, "/api/update/check?channel="+channel, nil)
			rec := httptest.NewRecorder()
			localAPI.UpdateCheck(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("UpdateCheck(%s, %s): статус %d, тело %s", currentVer, channel, rec.Code, rec.Body.String())
			}
			var env rtUpdEnv[UpdateInfo]
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || !env.Success {
				t.Fatalf("UpdateCheck(%s, %s): разбор ответа %v, тело %s", currentVer, channel, err, rec.Body.String())
			}
			return env.Data
		}

		// 1) beta -> stable (при >= 30 пре-релизах вехи).
		gotBetaToStable := checkCase(t, "0.35.0-beta.1", "stable")
		if gotBetaToStable.HasUpdate || !gotBetaToStable.ChannelSwitch || !gotBetaToStable.AheadOfChannel {
			t.Errorf("beta->stable: has_update=%v channel_switch=%v ahead=%v, ожидались false/true/true",
				gotBetaToStable.HasUpdate, gotBetaToStable.ChannelSwitch, gotBetaToStable.AheadOfChannel)
		}
		if gotBetaToStable.LatestVersion != "0.34.0" || gotBetaToStable.DownloadURL == "" || gotBetaToStable.DownloadSize != 2000000 {
			t.Errorf("beta->stable: latest=%q url=%q size=%d", gotBetaToStable.LatestVersion, gotBetaToStable.DownloadURL, gotBetaToStable.DownloadSize)
		}
		if len(gotBetaToStable.Releases) != 1 || gotBetaToStable.Releases[0].Version != "0.34.0" {
			t.Errorf("beta->stable: releases=%+v, ожидался releases[0]=0.34.0", gotBetaToStable.Releases)
		}

		// 2) alpha -> stable и alpha -> beta.
		for _, tc := range []struct {
			ch   string
			want string
		}{
			{"stable", "0.34.0"},
			{"beta", "0.35.0-beta.32"},
		} {
			got := checkCase(t, "0.38.0-alpha.1+g1234567", tc.ch)
			if got.HasUpdate || !got.ChannelSwitch || !got.AheadOfChannel || got.LatestVersion != tc.want {
				t.Errorf("alpha->%s: has=%v switch=%v ahead=%v latest=%q, ожидались false/true/true/%s",
					tc.ch, got.HasUpdate, got.ChannelSwitch, got.AheadOfChannel, got.LatestVersion, tc.want)
			}
			if got.DownloadURL == "" || got.DownloadSize == 0 || len(got.Releases) != 1 || got.Releases[0].Version != tc.want {
				t.Errorf("alpha->%s: неполные метаданные смены ветки: url=%q size=%d releases=%+v",
					tc.ch, got.DownloadURL, got.DownloadSize, got.Releases)
			}
		}

		// 3) Выход с отозванного тега (0.38.0 есть только как Draft, среди опубликованных его нет).
		gotRevoked := checkCase(t, "0.38.0", "stable")
		if gotRevoked.HasUpdate || !gotRevoked.ChannelSwitch || !gotRevoked.AheadOfChannel || gotRevoked.LatestVersion != "0.34.0" {
			t.Errorf("отозванный тег->stable: has=%v switch=%v ahead=%v latest=%q",
				gotRevoked.HasUpdate, gotRevoked.ChannelSwitch, gotRevoked.AheadOfChannel, gotRevoked.LatestVersion)
		}

		// 4) stable -> beta без новых пре-релизов (no_prerelease_yet=true).
		releasesFetcher = func() ([]githubRelease, error) {
			return []githubRelease{
				{TagName: "v0.34.0", Prerelease: false, PublishedAt: "2026-10-01T12:00:00Z"},
				{TagName: "v0.34.0-beta.1", Prerelease: true, PublishedAt: "2026-09-25T12:00:00Z"},
			}, nil
		}
		gotNoPre := checkCase(t, "0.34.0", "beta")
		if !gotNoPre.NoPrereleaseYet || gotNoPre.ChannelSwitch || gotNoPre.HasUpdate || gotNoPre.LatestVersion != "0.34.0" {
			t.Errorf("stable->beta без новых пре-релизов: no_prerelease=%v switch=%v has=%v latest=%q",
				gotNoPre.NoPrereleaseYet, gotNoPre.ChannelSwitch, gotNoPre.HasUpdate, gotNoPre.LatestVersion)
		}

		// 5) POST /api/update/install: валидация switch_channel и защита от скрытого даунгрейда.
		releasesFetcher = func() ([]githubRelease, error) {
			return manyRels, nil
		}
		installAPI, _, _ := newLocalUpdateAPI(t, t.TempDir(), "0.35.0-beta.1")

		callInstall := func(body string) (int, rtUpdEnv[json.RawMessage]) {
			req := httptest.NewRequest(http.MethodPost, "/api/update/install", bytes.NewBufferString(body))
			rec := httptest.NewRecorder()
			installAPI.UpdateInstall(rec, req)
			var env rtUpdEnv[json.RawMessage]
			_ = json.Unmarshal(rec.Body.Bytes(), &env)
			return rec.Code, env
		}

		if code, env := callInstall(`{"channel":"stable","switch_channel":true}`); code != http.StatusBadRequest || env.Code != "update_version_required" {
			t.Errorf("switch_channel без version: статус %d code=%q, ожидались 400/update_version_required", code, env.Code)
		}
		if code, env := callInstall(`{"channel":"stable","version":"../x","switch_channel":true}`); code != http.StatusBadRequest || env.Code != "invalid_request_body" {
			t.Errorf("невалидная version ../x: статус %d code=%q, ожидались 400/invalid_request_body", code, env.Code)
		}
		if code, _ := callInstall(`{"channel":"stable"}`); code != http.StatusOK {
			t.Fatalf("install без switch_channel на версии выше канала: статус %d, ожидался 200", code)
		}
		deadline := time.Now().Add(3 * time.Second)
		var finalSt UpdateStatus
		for time.Now().Before(deadline) {
			finalSt = getUpdateState()
			if finalSt.Status == "done" || finalSt.Status == "failed" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if finalSt.Status != "done" || finalSt.MessageCode != "up_to_date" {
			t.Errorf("install без switch_channel на версии выше канала: status=%q code=%q, ожидались done/up_to_date",
				finalSt.Status, finalSt.MessageCode)
		}
	})

	t.Run("upd2_03_ghcache_digest_and_statfs", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		var totalCalls, notModifiedCalls atomic.Int32
		const etag = `"xcp-etag-v1"`
		const payload = `[{"tag_name":"v0.34.0"}]`
		httpSrv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/slow-releases" {
					time.Sleep(60 * time.Millisecond)
					w.Header().Set("ETag", etag)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(payload))
					return
				}
				n := totalCalls.Add(1)
				if r.Header.Get("If-None-Match") == etag {
					notModifiedCalls.Add(1)
					w.Header().Set("ETag", etag)
					w.WriteHeader(http.StatusNotModified)
					return
				}
				if n == 1 {
					time.Sleep(50 * time.Millisecond)
				}
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(payload))
			}),
		}
		go func() { _ = httpSrv.Serve(ln) }()
		t.Cleanup(func() {
			_ = httpSrv.Close()
			_ = ln.Close()
		})

		url := "http://" + ln.Addr().String() + "/releases"
		client := &http.Client{Timeout: 5 * time.Second}
		cache := utils.NewGitHubCache(30*time.Second, 8, 1<<20)

		// Коалесцирование 6 параллельных запросов через singleflight в 1 сетевой вызов.
		const workers = 6
		startCh := make(chan struct{})
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startCh
				body, status, gErr := cache.Get(context.Background(), client, url, false, 1<<20)
				if gErr != nil || status != http.StatusOK || string(body) != payload {
					errCh <- fmt.Errorf("status=%d err=%v body=%q", status, gErr, string(body))
				}
			}()
		}
		close(startCh)
		wg.Wait()
		close(errCh)
		for gErr := range errCh {
			t.Errorf("параллельный GitHubCache.Get: %v", gErr)
		}
		if got := totalCalls.Load(); got != 1 {
			t.Errorf("singleflight: сетевых вызовов %d, ожидался 1", got)
		}

		// Чтение внутри freshTTL -> 0 сетевых вызовов.
		body, status, err := cache.Get(context.Background(), client, url, false, 1<<20)
		if err != nil || status != http.StatusOK || string(body) != payload {
			t.Errorf("freshTTL hit: status=%d err=%v body=%q", status, err, string(body))
		}
		if got := totalCalls.Load(); got != 1 {
			t.Errorf("freshTTL: сетевых вызовов стало %d, ожидался 1", got)
		}

		// forceRefresh=true -> условная валидация If-None-Match -> 304 Not Modified -> 200 OK с телом.
		body, status, err = cache.Get(context.Background(), client, url, true, 1<<20)
		if err != nil || status != http.StatusOK || string(body) != payload {
			t.Errorf("forceRefresh 304: status=%d err=%v body=%q", status, err, string(body))
		}
		if totalCalls.Load() != 2 || notModifiedCalls.Load() != 1 {
			t.Errorf("forceRefresh 304: totalCalls=%d notModifiedCalls=%d, ожидались 2 и 1",
				totalCalls.Load(), notModifiedCalls.Load())
		}

		// Отмена контекста лидера singleflight не должна обрывать параллельных ведомых с живым контекстом.
		slowURL := "http://" + ln.Addr().String() + "/slow-releases"
		leaderCtx, leaderCancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer leaderCancel()
		followerDone := make(chan error, 1)
		go func() {
			time.Sleep(3 * time.Millisecond)
			fBody, fStatus, fErr := cache.Get(context.Background(), client, slowURL, false, 1<<20)
			if fErr != nil || fStatus != http.StatusOK || string(fBody) != payload {
				followerDone <- fmt.Errorf("follower status=%d err=%v body=%q", fStatus, fErr, string(fBody))
				return
			}
			followerDone <- nil
		}()
		if _, _, lErr := cache.Get(leaderCtx, client, slowURL, false, 1<<20); lErr == nil {
			t.Error("лидер с отменённым контекстом 10ms не вернул ошибку контекста")
		}
		if fErr := <-followerDone; fErr != nil {
			t.Errorf("ведомый вызов сорвался после отмены лидера: %v", fErr)
		}

		// Извлечение ExpectedSHA256 строго из несжатого ассета (не .gz).
		binName := fmt.Sprintf("xcp_v0.34.0_%s", releaseArch())
		const gzHash = "1111111111111111111111111111111111111111111111111111111111111111"
		const plainHash = "2222222222222222222222222222222222222222222222222222222222222222"
		dlSize, plainSize, gotSHA := releaseAssetMeta([]githubRelease{{
			TagName: "v0.34.0",
			Assets: []githubReleaseAsset{
				{Name: binName + ".gz", Size: 1500000, Digest: "sha256:" + gzHash},
				{Name: binName, Size: 5000000, Digest: "sha256:" + strings.ToUpper(plainHash)},
			},
		}}, "0.34.0", binName)
		if dlSize != 1500000 || plainSize != 5000000 || gotSHA != plainHash {
			t.Errorf("releaseAssetMeta: dl=%d plain=%d sha=%q, ожидались 1500000/5000000/%s",
				dlSize, plainSize, gotSHA, plainHash)
		}

		// syscall.Statfs: отказ при запросе размера заведомо больше доступного места на ФС и при переполнении downloadSize.
		spaceDir := t.TempDir()
		if err := checkUpdateDiskSpace(spaceDir, spaceDir, 1<<60, 0, 1024); err == nil {
			t.Error("checkUpdateDiskSpace не вернул ошибку при запросе 1 EiB")
		}
		if err := checkUpdateDiskSpace(spaceDir, spaceDir, 0, 1<<60, 1024); err == nil {
			t.Error("checkUpdateDiskSpace не отклонил downloadSize > maxBinarySize")
		}
		if err := checkUpdateDiskSpace(spaceDir, spaceDir, 1024, 512, 1024); err != nil {
			t.Errorf("checkUpdateDiskSpace отклонил малый размер (1 KiB): %v", err)
		}

		// downloadAndVerifyUpdateBinary + writeLimitedStreamAtomic: constant-time сверка SHA-256
		// по ExpectedSHA256 и гарантированная очистка временных файлов atomic-xcp-* на ветках ошибок.
		dlDir := t.TempDir()
		sampleBin := []byte("#!/bin/sh\necho xcp\n")
		sum := sha256.Sum256(sampleBin)
		realSHA := hex.EncodeToString(sum[:])

		origDlFn := downloadBinaryFn
		t.Cleanup(func() { downloadBinaryFn = origDlFn })
		downloadBinaryFn = func(_ string, destPath string, _ progressFunc) error {
			var gzBuf bytes.Buffer
			zw := gzip.NewWriter(&gzBuf)
			if _, wErr := zw.Write(sampleBin); wErr != nil {
				return wErr
			}
			if cErr := zw.Close(); cErr != nil {
				return cErr
			}
			zr, rErr := gzip.NewReader(&gzBuf)
			if rErr != nil {
				return rErr
			}
			zr.Multistream(false)
			defer zr.Close()
			return writeLimitedStreamAtomic(zr, destPath, 1024)
		}

		// Несовпадение SHA-256 -> checksum_failed и 0 оставшихся временных файлов.
		_, badCode, _ := downloadAndVerifyUpdateBinary(dlDir, &UpdateInfo{
			LatestVersion:  "0.34.0",
			ExpectedSHA256: gzHash,
		})
		if badCode != "checksum_failed" {
			t.Errorf("downloadAndVerifyUpdateBinary(mismatch): code=%q, ожидался checksum_failed", badCode)
		}
		if entries, rErr := os.ReadDir(dlDir); rErr != nil || len(entries) != 0 {
			t.Errorf("после checksum_failed остались временные файлы в %s: %v (err=%v)", dlDir, entries, rErr)
		}

		// Превышение лимита потока в writeLimitedStreamAtomic -> ошибка и 0 оставшихся atomic-xcp-dl-*.
		if wErr := writeLimitedStreamAtomic(bytes.NewReader(bytes.Repeat([]byte("a"), 64)), filepath.Join(dlDir, "over"), 32); wErr == nil {
			t.Error("writeLimitedStreamAtomic не отклонил поток больше лимита")
		}
		if entries, rErr := os.ReadDir(dlDir); rErr != nil || len(entries) != 0 {
			t.Errorf("после переполнения writeLimitedStreamAtomic остались файлы в %s: %v (err=%v)", dlDir, entries, rErr)
		}

		// Совпадение SHA-256 -> успешный возврат исполняемого файла 0755.
		okPath, okCode, okMsg := downloadAndVerifyUpdateBinary(dlDir, &UpdateInfo{
			LatestVersion:  "0.34.0",
			ExpectedSHA256: realSHA,
		})
		if okCode != "" || okPath == "" {
			t.Fatalf("downloadAndVerifyUpdateBinary(valid): code=%q msg=%q", okCode, okMsg)
		}
		if fi, sErr := os.Stat(okPath); sErr != nil || fi.Mode().Perm() != 0o755 {
			t.Errorf("права проверенного бинарника = %v (err=%v), ожидались 0755", fi, sErr)
		}
		_ = os.Remove(okPath)
	})

	t.Run("upd2_02_03_04_scheduler_result_sse_and_backups", func(t *testing.T) {
		origState := getUpdateState()
		t.Cleanup(func() { setUpdateState(origState) })
		setUpdateState(UpdateStatus{Status: "idle"})

		// 1) Фильтрация REGRESSION_LINE и индивидуального hold:true в channelReleasesAbove и autoTarget.
		now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
		oldPub := now.Add(-10 * 24 * time.Hour).Format(time.RFC3339)
		rels := []githubRelease{
			{TagName: "v0.38.0", PublishedAt: oldPub, Body: "<!-- xcp-release: {\"urgent\":false,\"hold\":false} -->\n\n> На стенде найдена регрессия: сбой запуска"},
			{TagName: "v0.35.0", PublishedAt: oldPub, Body: "<!-- xcp-release: {\"urgent\":false,\"hold\":true} -->\nрелиз на удержании"},
			{TagName: "v0.34.0", PublishedAt: oldPub, Body: "<!-- xcp-release: {\"urgent\":false,\"hold\":false} -->\nстабильный релиз"},
		}
		above := channelReleasesAbove(rels, "stable", "0.33.0")
		if len(above) != 1 || above[0].Version != "0.34.0" {
			t.Fatalf("channelReleasesAbove = %+v, ожидался только 0.34.0", above)
		}
		target, ready, _, ok := autoTarget(above, "stable", now)
		if !ok || !ready || target.Version != "0.34.0" {
			t.Errorf("autoTarget: ok=%v ready=%v version=%q, ожидались true/true/0.34.0", ok, ready, target.Version)
		}

		// 2) InvalidateChannel при UpdateChannelSet + авто-сброс FailedVersion при current >= FailedVersion.
		dir := t.TempDir()
		localAPI, _, _ := newLocalUpdateAPI(t, dir, "0.34.0")
		sched := NewUpdateScheduler(localAPI)
		localAPI.SetUpdateScheduler(sched)
		sched.Record("beta", "0.34.0", &UpdateInfo{
			LatestVersion: "0.35.0-beta.1",
			HasUpdate:     true,
			Prerelease:    true,
		}, nil)
		chReq := httptest.NewRequest(http.MethodPost, "/api/update/channel", bytes.NewBufferString(`{"channel":"stable"}`))
		chRec := httptest.NewRecorder()
		localAPI.UpdateChannelSet(chRec, chReq)
		if chRec.Code != http.StatusOK {
			t.Fatalf("UpdateChannelSet(stable): статус %d, тело %s", chRec.Code, chRec.Body.String())
		}
		stAfterSwitch := sched.State()
		if stAfterSwitch.Channel != "stable" || stAfterSwitch.HasUpdate || stAfterSwitch.LatestVersion != "" {
			t.Errorf("InvalidateChannel не очистил снимок прежней ветки: %+v", stAfterSwitch)
		}
		if rawCh, err := os.ReadFile(filepath.Join(dir, "channel")); err != nil || strings.TrimSpace(string(rawCh)) != "stable" {
			t.Errorf("файл channel не синхронизирован: err=%v raw=%q", err, string(rawCh))
		}

		sched.mu.Lock()
		sched.journal.FailedVersion = "0.34.0"
		sched.mu.Unlock()
		sched.version = func() string { return "0.33.0" }
		if got := sched.State().FailedVersion; got != "0.34.0" {
			t.Errorf("FailedVersion при current < FailedVersion = %q, ожидалось 0.34.0", got)
		}
		sched.version = func() string { return "0.34.0" }
		sched.mu.Lock()
		sched.state.CurrentVersion = "0.34.0"
		sched.mu.Unlock()
		if got := sched.State().FailedVersion; got != "" {
			t.Errorf("FailedVersion не сбросился при current >= FailedVersion: %q", got)
		}

		// 3) rtenv.Active() при наличии переменной XCP_RT_* блокирует запуск фоновой автоустановки в tick().
		t.Setenv("XCP_RT_UPD2_CHECK", "1")
		if !rtenv.Active() {
			t.Error("rtenv.Active() вернул false при установленной XCP_RT_UPD2_CHECK=1")
		}
		rtDir := t.TempDir()
		rtAPI, rtCfg, _ := newLocalUpdateAPI(t, rtDir, "0.33.0")
		rtCfg.Lock()
		rtCfg.UpdateAutoCheck = true
		rtCfg.UpdateAutoInstall = true
		rtCfg.UpdateInstallWindow = "03:00-05:00"
		rtCfg.Unlock()
		rtSched := NewUpdateScheduler(rtAPI)
		rtSched.now = func() time.Time { return time.Date(2026, 10, 20, 3, 30, 0, 0, time.Local) }
		var rtInstallCalls atomic.Int32
		rtSched.check = func(ch, cur string) (*UpdateInfo, error) {
			return &UpdateInfo{
				CurrentVersion: cur,
				LatestVersion:  "0.34.0",
				Channel:        ch,
				HasUpdate:      true,
				PublishedAt:    oldPub,
				AutoReleases:   []autoRelease{{Version: "0.34.0", PublishedAt: oldPub}},
			}, nil
		}
		rtSched.install = func(_, _ string) bool {
			rtInstallCalls.Add(1)
			return true
		}
		rtSched.tick()
		if got := rtInstallCalls.Load(); got != 0 {
			t.Errorf("UpdateScheduler.tick() вызвал install %d раз при активном XCP_RT_*, ожидалось 0", got)
		}
		if !rtSched.State().HasUpdate {
			t.Error("UpdateScheduler.tick() при XCP_RT_* не обновил состояние фоновой проверки")
		}

		// 4) update-last-result.json: одноразовое чтение auto_rollback_done в NewAPI и игнор просроченного (> 5 мин).
		resDir := t.TempDir()
		saveLastUpdateResult(resDir, makeUpdateStatus("failed", 0, "auto_rollback_done", nil, "auto rollback"))
		setUpdateState(UpdateStatus{Status: "idle"})
		_, _, _ = newLocalUpdateAPI(t, resDir, "0.34.0")
		gotRolled := getUpdateState()
		if gotRolled.Status != "failed" || gotRolled.MessageCode != "auto_rollback_done" {
			t.Errorf("NewAPI не восстановил auto_rollback_done: status=%q code=%q", gotRolled.Status, gotRolled.MessageCode)
		}
		if _, err := os.Stat(lastUpdateResultPath(resDir)); !os.IsNotExist(err) {
			t.Errorf("update-last-result.json не удалён после одноразового чтения: err=%v", err)
		}
		// Просроченный файл (> 5 мин) игнорируется и удаляется.
		expired := makeUpdateStatus("failed", 0, "auto_rollback_done", nil, "expired")
		expired.Timestamp = time.Now().Unix() - lastUpdateResultTTL - 120
		saveLastUpdateResult(resDir, expired)
		setUpdateState(UpdateStatus{Status: "idle"})
		_, _, _ = newLocalUpdateAPI(t, resDir, "0.34.0")
		if st := getUpdateState(); st.Status != "idle" {
			t.Errorf("просроченный update-last-result.json не был проигнорирован: status=%q code=%q", st.Status, st.MessageCode)
		}
		if _, err := os.Stat(lastUpdateResultPath(resDir)); !os.IsNotExist(err) {
			t.Errorf("просроченный update-last-result.json не удалён: err=%v", err)
		}

		// 5) Отсутствие wildcard CORS Access-Control-Allow-Origin: * на /api/update/events.
		setUpdateState(UpdateStatus{Status: "done", Progress: 100})
		sseCtx, sseCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer sseCancel()
		sseReq := httptest.NewRequest(http.MethodGet, "/api/update/events", nil).WithContext(sseCtx)
		sseRec := httptest.NewRecorder()
		localAPI.UpdateEventsSSE(sseRec, sseReq)
		if gotCORS := sseRec.Header().Get("Access-Control-Allow-Origin"); gotCORS != "" {
			t.Errorf("/api/update/events выставил заголовок Access-Control-Allow-Origin=%q, ожидалось отсутствие", gotCORS)
		}
		if ct := sseRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
			t.Errorf("/api/update/events Content-Type=%q, ожидался text/event-stream", ct)
		}
		setUpdateState(UpdateStatus{Status: "idle"})

		// 6) DELETE /api/update/backups: позитивный и негативные сценарии.
		bakDir := filepath.Join(dir, "backup")
		if err := os.MkdirAll(bakDir, 0o755); err != nil {
			t.Fatalf("MkdirAll backup: %v", err)
		}
		validBak := "xcp.bak.1700000001.0.34.0"
		validBakPath := filepath.Join(bakDir, validBak)
		if err := os.WriteFile(validBakPath, []byte("bin"), 0o755); err != nil {
			t.Fatalf("WriteFile backup: %v", err)
		}
		symBak := "xcp.bak.1700000002.0.34.0"
		if err := os.Symlink(filepath.Join(dir, "config.json"), filepath.Join(bakDir, symBak)); err != nil {
			t.Fatalf("Symlink backup: %v", err)
		}

		callDeleteBackup := func(query string) (int, rtUpdEnv[json.RawMessage]) {
			req := httptest.NewRequest(http.MethodDelete, "/api/update/backups"+query, nil)
			rec := httptest.NewRecorder()
			localAPI.UpdateBackups(rec, req)
			var env rtUpdEnv[json.RawMessage]
			_ = json.Unmarshal(rec.Body.Bytes(), &env)
			return rec.Code, env
		}

		// 400 пустое имя.
		if code, env := callDeleteBackup(""); code != http.StatusBadRequest || env.Code != "invalid_request_body" {
			t.Errorf("DELETE без имени: статус %d code=%q, ожидались 400/invalid_request_body", code, env.Code)
		}
		// 400 path traversal.
		if code, env := callDeleteBackup("?name=../config.json"); code != http.StatusBadRequest || env.Code != "update_backup_invalid" {
			t.Errorf("DELETE traversal: статус %d code=%q, ожидались 400/update_backup_invalid", code, env.Code)
		}
		// 400 симлинк.
		if code, env := callDeleteBackup("?name=" + symBak); code != http.StatusBadRequest || env.Code != "update_backup_invalid" {
			t.Errorf("DELETE симлинк: статус %d code=%q, ожидались 400/update_backup_invalid", code, env.Code)
		}
		// 404 отсутствующий файл.
		if code, env := callDeleteBackup("?name=xcp.bak.1700000099.0.34.0"); code != http.StatusNotFound || env.Code != "update_no_backup" {
			t.Errorf("DELETE отсутствующего файла: статус %d code=%q, ожидались 404/update_no_backup", code, env.Code)
		}
		// 409 при активной операции обновления.
		setUpdateState(UpdateStatus{Status: "downloading", Progress: 30})
		if code, env := callDeleteBackup("?name=" + validBak); code != http.StatusConflict || env.Code != "update_in_progress" {
			t.Errorf("DELETE во время обновления: статус %d code=%q, ожидались 409/update_in_progress", code, env.Code)
		}
		setUpdateState(UpdateStatus{Status: "idle"})
		// 200 удаление валидной копии.
		if code, _ := callDeleteBackup("?name=" + validBak); code != http.StatusOK {
			t.Errorf("DELETE валидной копии: статус %d, ожидался 200", code)
		}
		if _, err := os.Stat(validBakPath); !os.IsNotExist(err) {
			t.Errorf("валидная копия не удалена: err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
			t.Errorf("config.json пострадал при негативных проверках DELETE: %v", err)
		}
		// 403 без X-CSRF-Token на живой панели.
		if code, _, err := p.Request(http.MethodDelete, "/api/update/backups?name=xcp.bak.1700000099.0.34.0", nil, routertest.AuthNoCSRF); err != nil || code != http.StatusForbidden {
			t.Errorf("DELETE /api/update/backups без X-CSRF-Token: статус %d err=%v, ожидался 403", code, err)
		}
	})
}

// rtUpdStatus — GET /api/update/status.
type rtUpdStatus struct {
	Status      string `json:"status"`
	MessageCode string `json:"message_code"`
}

// rtUpdCurrent возвращает версию панели; false — панель не отвечает (перезапуск).
func rtUpdCurrent(p *routertest.Panel) (string, bool) {
	var env rtUpdEnv[rtUpdState]
	code, err := p.GetJSON("/api/update/state", &env)
	if err != nil || code != http.StatusOK {
		return "", false
	}
	return env.Data.CurrentVersion, true
}

// rtUpdWaitVersion ждёт, пока панель ответит версией want; ошибки соединения во
// время перезапуска допустимы.
func rtUpdWaitVersion(p *routertest.Panel, want string, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if v, ok := rtUpdCurrent(p); ok && v == want {
			return true
		}
		time.Sleep(3 * time.Second)
	}
	return false
}

// rtUpdWaitDone опрашивает статус обновления до done или failed.
func rtUpdWaitDone(t *testing.T, p *routertest.Panel, limit time.Duration) rtUpdStatus {
	t.Helper()
	var st rtUpdStatus
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		var env rtUpdEnv[rtUpdStatus]
		if code, err := p.GetJSON("/api/update/status", &env); err == nil && code == http.StatusOK {
			st = env.Data
			if st.Status == "done" || st.Status == "failed" {
				return st
			}
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("обновление не завершилось за %s, последний статус %q", limit, st.Status)
	return st
}

// rtUpdCheck — GET /api/update/check для канала stable; false — проверка не удалась.
func rtUpdCheck(p *routertest.Panel) (latest string, hasUpdate, ok bool) {
	var env rtUpdEnv[struct {
		LatestVersion string `json:"latest_version"`
		HasUpdate     bool   `json:"has_update"`
	}]
	code, err := p.GetJSON("/api/update/check?channel=stable", &env)
	if err != nil || code != http.StatusOK {
		return "", false, false
	}
	return env.Data.LatestVersion, env.Data.HasUpdate, true
}

// TestRouterUpdateManualInstall: ручная установка не блокируется признаком сборки
// и ставит настоящий новейший stable. На сборке ветки (версия X.Y.Z-alpha.N) новее
// сборки ничего нет, поэтому установка завершается без скачивания; на сборке
// вышедшего релиза установка идёт полностью, затем откат возвращает исходную
// сборку.
func TestRouterUpdateManualInstall(t *testing.T) {
	p := routertest.NewPanel(t)
	orig := rtUpdReadState(t, p).CurrentVersion

	t.Run("dev-build-not-blocked", func(t *testing.T) {
		if !rtUpdIsAlpha(orig) {
			t.Skip("сборка не разработки: подтест идёт только на сборке ветки")
		}
		_, hasUpdate, ok := rtUpdCheck(p)
		if !ok {
			t.Skip("проверка релизов не удалась (GitHub недоступен)")
		}
		if hasUpdate {
			t.Skip("есть более новый stable — на сборке ветки установка не запускается")
		}
		rtUpdPost(t, p, "/api/update/install?channel=stable", nil)
		st := rtUpdWaitDone(t, p, 60*time.Second)
		if st.Status != "done" || st.MessageCode != "up_to_date" {
			t.Errorf("установка на сборке разработки: status=%q message_code=%q, ожидалось done и up_to_date", st.Status, st.MessageCode)
		}
		if v, ok := rtUpdCurrent(p); !ok || v != orig {
			t.Errorf("версия панели изменилась: была %q, стала %q (ответ получен: %v)", orig, v, ok)
		}
	})

	t.Run("install-and-rollback", func(t *testing.T) {
		if rtUpdIsAlpha(orig) {
			t.Skip("сборка разработки: подтест идёт только на сборке выпуска")
		}
		latest, hasUpdate, ok := rtUpdCheck(p)
		if !ok {
			t.Skip("проверка релизов не удалась (GitHub недоступен)")
		}
		if !hasUpdate {
			t.Skipf("новейший stable %s не новее установленной сборки %s — ставить нечего", latest, orig)
		}

		// Возвращает исходную сборку, если панель на другой; безопасен для повтора.
		rollback := func() {
			// Панель могла быть в перезапуске — дождаться ответа.
			deadline := time.Now().Add(2 * time.Minute)
			var cur string
			var up bool
			for time.Now().Before(deadline) {
				if cur, up = rtUpdCurrent(p); up {
					break
				}
				time.Sleep(3 * time.Second)
			}
			if up && cur == orig {
				return
			}
			if code, raw, err := p.Call(http.MethodPost, "/api/update/rollback", nil); err != nil || code != http.StatusOK {
				t.Errorf("откат: статус %d, ошибка %v, тело %s", code, err, string(raw))
				return
			}
			if !rtUpdWaitVersion(p, orig, 3*time.Minute) {
				t.Errorf("стенд не вернулся на исходную сборку %s", orig)
			}
		}
		t.Cleanup(rollback)

		rtUpdPost(t, p, "/api/update/install?channel=stable", nil)
		if !rtUpdWaitVersion(p, latest, 5*time.Minute) {
			t.Fatalf("после установки панель не отдаёт версию %s", latest)
		}
		stdout, stderr, code := routertest.Exec(t.Context(), "/opt/sbin/xcp", "-v")
		if code != 0 || !strings.Contains(stdout, "v"+latest) {
			t.Errorf("xcp -v: код %d, вывод %q %q, ожидался тег v%s", code, strings.TrimSpace(stdout), strings.TrimSpace(stderr), latest)
		} else {
			// объявление версии оставлено по правилу стенда (тест, ставящий другую сборку, объявляет её).
			// Защиты оно не даёт: граница группы видит версию только после отката (rollback() ниже),
			// а при неудачном откате тест падает и Cleanup ExpectVersion объявление снимает
			first, _, _ := strings.Cut(stdout, "\n")
			routertest.ExpectVersion(t, strings.TrimSpace(first))
		}
		rollback()
	})
}

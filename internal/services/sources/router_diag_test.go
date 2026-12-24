//go:build router

// router-area: sources

package sources

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// Диагностика ответа по ядрам: маскирование, предел, ленивый каталог, уборка. Узлы —
// настоящие ссылки testdata/links, разбор — настоящий разбор тела ответа.

func rtDiagDir(e *rtEnv) string { return filepath.Join(e.dir, "config_layer", "diag") }

// rtReadDiag читает файл диагностики как общий JSON (ключи snake_case) и как запись.
func rtReadDiag(t *testing.T, path string) (diagRecord, map[string]any, []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("файл диагностики: %v", err)
	}
	var rec diagRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("диагностика не JSON: %v", err)
	}
	var generic map[string]any
	if err := json.Unmarshal(data, &generic); err != nil {
		t.Fatal(err)
	}
	return rec, generic, data
}

func TestRouterDiagMaskedAndCapped(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnv(t, false, false)
	const id = "a1b2c3d4"
	const token = "subtoken987654"
	subURL := "https://provider.invalid/api/" + token

	// Ответ: список ссылок (настоящие узлы), строка, которую разобрать нельзя, и
	// длинный хвост комментариев, чтобы тело превысило 2 МиБ.
	// vmess и ss SIP002 хранят учётные данные в base64: буквальной замены
	// секретов они избегают и должны маскироваться по форме ссылки.
	vmess, sip002 := rtLink(t, "vmess_ws_tls"), rtLink(t, "ss_sip002")
	// Строки, которые не стали узлом (неизвестная схема, недопустимый порт), своих
	// секретов в список не дают: userinfo маскируется по форме ссылки.
	const unknownSecret, brokenUUID = "Sup3rSecretPass", "11111111-2222-3333-4444-555555555555"
	unknown := "mieru://" + unknownSecret + "@node9.invalid:443?sni=a#n1"
	broken := "vless://" + brokenUUID + "@node9.invalid:99999?type=tcp#bad"
	// Неэкранированные «#» и «?» в пароле: адрес разбирается с частью пароля в роли
	// хоста, ссылка не становится узлом. Хвост пароля не должен остаться ни в теле,
	// ни в имени пропуска.
	const hashTail, queryTail = "ss0rdHashTail", "Pass2QueryTail"
	hashPass := "trojan://pa#" + hashTail + "@node9.invalid:443?sni=a#n2"
	queryPass := "hysteria2://Secret?" + queryTail + "@node9.invalid:443#n3"
	links := []string{rtLink(t, "vless_ws"), rtLink(t, "trojan_ws"), rtLink(t, "ss_plain"), vmess, sip002, "foo://broken", unknown, broken, hashPass, queryPass, "# " + subURL}
	body := strings.Join(links, "\n") + "\n" + strings.Repeat("# "+strings.Repeat("x", 78)+"\n", (maxDiagBody/80)+1000)
	pr, err := nodes.ParseBody([]byte(body))
	if err != nil {
		t.Fatalf("ParseBody: %v", err)
	}
	if len(pr.Nodes) != 5 || len(pr.Skipped) != 5 {
		t.Fatalf("разбор ответа: узлов %d, пропусков %d", len(pr.Nodes), len(pr.Skipped))
	}
	fr := fetchResult{
		Body:   []byte(body),
		Status: 200,
		Header: http.Header{
			"Authorization":         {"Bearer topsecretvalue"},
			"Cookie":                {"session=abcdef123456"},
			"Set-Cookie":            {"sid=zzzzzzzzzzzz"},
			"Proxy-Authorization":   {"Basic dXNlcjpwYXNz"},
			"Profile-Web-Page-Url":  {subURL},
			"Subscription-Userinfo": {"upload=1; download=2; total=3"},
		},
		Secrets: urlSecrets(mustURL(t, subURL)),
	}
	e.svc.writeDiag(id, kernelXray, fr, pr)

	path := filepath.Join(rtDiagDir(e), id+"."+kernelXray+".json")
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("права файла диагностики: %v %v", st, err)
	}
	rec, generic, data := rtReadDiag(t, path)
	for _, k := range []string{"kernel", "fetched_at", "http_status", "headers", "body", "truncated", "report"} {
		if _, ok := generic[k]; !ok {
			t.Errorf("нет ключа %q", k)
		}
	}
	if rec.Kernel != kernelXray || rec.HTTPStatus != 200 || !rec.Truncated || len(rec.Body) > maxDiagBody {
		t.Errorf("запись: ядро %s, статус %d, усечено %v, тело %d байт", rec.Kernel, rec.HTTPStatus, rec.Truncated, len(rec.Body))
	}
	if rec.Report.Parsed != 5 || rec.Report.Stubs != 0 || len(rec.Report.Skipped) != 5 || rec.Report.Skipped[0].Code == "" {
		t.Errorf("отчёт: %+v", rec.Report)
	}
	sk := generic["report"].(map[string]any)["skipped"].([]any)[0].(map[string]any)
	for _, k := range []string{"line", "code", "fragment"} {
		if _, ok := sk[k]; !ok {
			t.Errorf("в пропуске нет ключа %q: %v", k, sk)
		}
	}

	for _, h := range rec.Headers {
		switch strings.ToLower(h.Name) {
		case "authorization", "cookie", "set-cookie", "proxy-authorization":
			if h.Value != "…" {
				t.Errorf("значение заголовка %s не скрыто: %q", h.Name, h.Value)
			}
		}
	}
	text := string(data)
	secrets := []string{token, "topsecretvalue", "abcdef123456", "zzzzzzzzzzzz", "dXNlcjpwYXNz", subURL}
	// Закодированные формы: блок vmess целиком и base64 userinfo ss.
	vmessBlock := strings.TrimPrefix(vmess, "vmess://")
	ssUserinfo, _, _ := strings.Cut(strings.TrimPrefix(sip002, "ss://"), "@")
	secrets = append(secrets, vmessBlock, ssUserinfo, unknownSecret, brokenUUID, hashTail, queryTail)
	for _, n := range pr.Nodes {
		secrets = append(secrets, nodes.Secrets(n)...)
	}
	for _, s := range secrets {
		if len(s) >= 6 && strings.Contains(text, s) {
			t.Errorf("в диагностике остался секрет %q…", s[:4])
		}
	}
	if !strings.Contains(text, "Subscription-Userinfo") {
		t.Error("безопасный заголовок потерян")
	}

	// Маскирование секретов vpn:// и anytls:// в writeDiag (права 0600).
	const (
		vpnPayload = "eJzT0yMAAGTvBe8DiagSecretVPNToken123456"
		anyPass    = "AnyTLSDiagSecretPass7788"
		apiKeySec  = "CloudDiagApiKeySecret4455"
		authSec    = "CloudDiagAuthSecret6677"
	)
	vpnAnyBody := "anytls://" + anyPass + "@node9.invalid:443?sni=cdn.example#Any\nvpn://" + vpnPayload + "\n{\"auth_data\":\"" + authSec + "\",\"api_key\":\"" + apiKeySec + "\"}\n"
	prVA, _ := nodes.ParseBody([]byte(vpnAnyBody))
	e.svc.writeDiag("b2c3d4e5", kernelMihomo, fetchResult{
		Body:    []byte(vpnAnyBody),
		Status:  200,
		Secrets: []string{authSec, apiKeySec},
	}, prVA)
	vaPath := filepath.Join(rtDiagDir(e), "b2c3d4e5."+kernelMihomo+".json")
	if st, err := os.Stat(vaPath); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("права файла диагностики vpn/anytls: %v %v", st, err)
	}
	_, _, vaData := rtReadDiag(t, vaPath)
	for _, leak := range []string{vpnPayload, vpnPayload[:10], anyPass, apiKeySec, authSec} {
		if strings.Contains(string(vaData), leak) {
			t.Errorf("в диагностике vpn/anytls остался секрет %q…", leak[:4])
		}
	}

	// Нераспакованный/битый vpn:// внутри JSON "config" заменяется на vpn://[REDACTED],
	// а секреты внутри строкового last_config (INI и экранированный JSON) маскируются.
	const (
		brokenVPNTok = "eJzBrokenZlibStreamSecretPayload99887766"
		iniPrivLeak  = "IniStringPrivateKeySecretValue1234567890abc="
		escPassLeak  = "EscapedNestedJsonPasswordSecret5566"
	)
	brokenCloudBody := `{"config":"vpn://` + brokenVPNTok + `","status":"ok"}`
	e.svc.writeDiag("c3d4e5f6", kernelMihomo, fetchResult{
		Body:   []byte(brokenCloudBody),
		Status: 200,
	}, nodes.ParseResult{Format: "vpn"})
	_, _, brokenDiag := rtReadDiag(t, filepath.Join(rtDiagDir(e), "c3d4e5f6."+kernelMihomo+".json"))
	if strings.Contains(string(brokenDiag), brokenVPNTok[:10]) || !strings.Contains(string(brokenDiag), "vpn://[REDACTED]") {
		t.Errorf("битый config vpn:// не заменён на vpn://[REDACTED] в диагностике")
	}

	nestedDoc := `{"containers":[` +
		`{"container":"amnezia-awg2","awg":{"last_config":"[Interface]\nPrivateKey = ` + iniPrivLeak + `\n[Peer]\nEndpoint = bad\n"}},` +
		`{"container":"amnezia-ssxray","shadowsocks":{"last_config":"{\"cipher\":\"rc4-md5\",\"password\":\"` + escPassLeak + `\",\"secretKey\":\"EscapedDiagSecretKey99887766=\"}"}}` +
		`]}`
	e.svc.writeDiag("d4e5f6a1", kernelMihomo, fetchResult{
		Body:   []byte(nestedDoc),
		Status: 200,
	}, nodes.ParseResult{Format: "vpn"})
	_, _, nestedDiag := rtReadDiag(t, filepath.Join(rtDiagDir(e), "d4e5f6a1."+kernelMihomo+".json"))
	for _, leak := range []string{iniPrivLeak, escPassLeak, "EscapedDiagSecretKey99887766="} {
		if strings.Contains(string(nestedDiag), leak) {
			t.Errorf("в диагностике строкового last_config остался секрет %q…", leak[:6])
		}
	}

	// Сырой base64 в поле "config" без префикса vpn:// тоже раскрывается или скрывается в vpn://[REDACTED].
	rawB64CloudBody := `{"config":"` + brokenVPNTok + `","status":"ok"}`
	e.svc.writeDiag("e5f6a1b2", kernelMihomo, fetchResult{
		Body:   []byte(rawB64CloudBody),
		Status: 200,
	}, nodes.ParseResult{Format: "vpn"})
	_, _, rawB64Diag := rtReadDiag(t, filepath.Join(rtDiagDir(e), "e5f6a1b2."+kernelMihomo+".json"))
	if strings.Contains(string(rawB64Diag), brokenVPNTok[:10]) || !strings.Contains(string(rawB64Diag), "vpn://[REDACTED]") {
		t.Errorf("битый base64 config без vpn:// не скрыт в диагностике")
	}

	// Глубоко вложенный JSON в контейнере vpn:// отсекается до MarshalIndent и заменяется на vpn://[REDACTED].
	deepDiagJSON := `{"containers":` + strings.Repeat("[", maxDiagJSONDepth+16) + "1" + strings.Repeat("]", maxDiagJSONDepth+16) + `}`
	e.svc.writeDiag("f6a1b2c3", kernelMihomo, fetchResult{
		Body:   []byte("vpn://" + base64.RawURLEncoding.EncodeToString([]byte(deepDiagJSON))),
		Status: 200,
	}, nodes.ParseResult{Format: "vpn"})
	_, _, deepDiag := rtReadDiag(t, filepath.Join(rtDiagDir(e), "f6a1b2c3."+kernelMihomo+".json"))
	if !strings.Contains(string(deepDiag), "vpn://[REDACTED]") {
		t.Errorf("глубоко вложенный vpn:// не заменён на vpn://[REDACTED]")
	}

	// Глубокий Xray last_config (14 уровней внутри doc.config) собирает все ключи IsCredentialKey.
	const deepXrayKey = "DeepXrayAuthPayloadSecret14Levels9988"
	deepXrayInner := `{"containers":[{"container":"amnezia-xray","xray":{"last_config":"{\"outbounds\":[{\"protocol\":\"vless\",\"settings\":{\"vnext\":[{\"address\":\"node1.example\",\"port\":443,\"users\":[{\"authPayload\":\"` + deepXrayKey + `\"}]}]}}]}"}}]}`
	deepCloudResp := `{"http_status":500,"config":"vpn://` + base64.RawURLEncoding.EncodeToString([]byte(deepXrayInner)) + `"}`
	e.svc.writeDiag("a9b8c7d6", kernelMihomo, fetchResult{
		Body:   []byte(deepCloudResp),
		Status: 500,
	}, nodes.ParseResult{Format: "vpn"})
	_, _, deepXrayDiag := rtReadDiag(t, filepath.Join(rtDiagDir(e), "a9b8c7d6."+kernelMihomo+".json"))
	if strings.Contains(string(deepXrayDiag), deepXrayKey) {
		t.Errorf("collectDiagJSONSecrets пропустил секрет на глубине >10 внутри last_config")
	}

	// Невалидный/усечённый распакованный JSON внутри doc["config"] закрывается fail-closed (vpn://[REDACTED]),
	// а слишком глубокий внешний конверт с полем "config" не пропускает сырой base64.
	const badInnerSec = "BadInnerConfigSecretLeak7788"
	badInnerCloud := `{"config":"` + base64.RawURLEncoding.EncodeToString([]byte(`{"password":"`+badInnerSec)) + `","status":"ok"}`
	e.svc.writeDiag("b8c7d6e5", kernelMihomo, fetchResult{Body: []byte(badInnerCloud), Status: 200}, nodes.ParseResult{Format: "vpn"})
	_, _, badInnerDiag := rtReadDiag(t, filepath.Join(rtDiagDir(e), "b8c7d6e5."+kernelMihomo+".json"))
	if strings.Contains(string(badInnerDiag), badInnerSec) || !strings.Contains(string(badInnerDiag), "vpn://[REDACTED]") {
		t.Errorf("невалидный распакованный config должен закрываться в vpn://[REDACTED]")
	}
	const deepRawB64 = "eJzDeepEnvelopeRawBase64Secret990011223344"
	deepEnv := `{"config":"` + deepRawB64 + `","pad":` + strings.Repeat("[", maxDiagJSONDepth+8) + "1" + strings.Repeat("]", maxDiagJSONDepth+8) + `}`
	e.svc.writeDiag("c7d6e5f4", kernelMihomo, fetchResult{Body: []byte(deepEnv), Status: 500}, nodes.ParseResult{})
	_, _, deepEnvDiag := rtReadDiag(t, filepath.Join(rtDiagDir(e), "c7d6e5f4."+kernelMihomo+".json"))
	if strings.Contains(string(deepEnvDiag), deepRawB64[:12]) || !strings.Contains(string(deepEnvDiag), "vpn://[REDACTED]") {
		t.Errorf("глубокий JSON-конверт с config должен закрываться fail-closed")
	}
}

// Тело подписки в base64 хранится расшифрованным и замаскированным: учётные данные
// узлов не прячутся от маскирования внутри base64.
func TestRouterDiagBase64BodyMasked(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnv(t, false, false)
	raw := rtLink(t, "vless_ws") + "\n" + rtLink(t, "trojan_ws") + "\n"
	body := []byte(rtBase64(raw))
	pr, err := nodes.ParseBody(body)
	if err != nil || pr.Format != "base64" {
		t.Fatalf("ParseBody: %v, формат %s", err, pr.Format)
	}
	e.svc.writeDiag("0a0b0c0d", kernelMihomo, fetchResult{Body: body, Status: 200}, pr)
	rec, _, data := rtReadDiag(t, filepath.Join(rtDiagDir(e), "0a0b0c0d."+kernelMihomo+".json"))
	if strings.Contains(rec.Body, string(body[:32])) {
		t.Error("в записи осталось тело в base64")
	}
	for _, n := range pr.Nodes {
		for _, s := range nodes.Secrets(n) {
			if len(s) >= 6 && strings.Contains(string(data), s) {
				t.Errorf("секрет %q… в диагностике", s[:4])
			}
		}
	}
	if !strings.Contains(rec.Body, "vless://") {
		t.Errorf("расшифрованное тело не сохранено: %.40s", rec.Body)
	}
}

// Каталог diag создаётся при первой записи с правами 0700, а не в New.
func TestRouterDiagLazyDir(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnv(t, false, false)
	if _, err := os.Stat(rtDiagDir(e)); !os.IsNotExist(err) {
		t.Fatalf("каталог diag есть до первой записи: %v", err)
	}
	e.svc.writeDiag("a1b2c3d4", kernelXray, fetchResult{Status: 200}, nodes.ParseResult{})
	st, err := os.Stat(rtDiagDir(e))
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Fatalf("каталог diag: %v %v", st, err)
	}
	// Идентификатор и ядро проверяются до построения пути.
	e.svc.writeDiag("../escape", kernelXray, fetchResult{}, nodes.ParseResult{})
	e.svc.writeDiag("a1b2c3d4", "other", fetchResult{}, nodes.ParseResult{})
	e.svc.writeDiag(MySourceID, kernelXray, fetchResult{}, nodes.ParseResult{})
	entries, _ := os.ReadDir(rtDiagDir(e))
	if len(entries) != 1 {
		t.Errorf("файлов в diag: %d, нужен один", len(entries))
	}
}

// Уборка удаляет диагностику источников, которых нет ни в черновике, ни в
// применённом состоянии, ни в живых токенах; остальную оставляет.
func TestRouterDiagGCUnknownSources(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnv(t, false, false)
	const inDraft, orphan, tokenID, held = "a1b2c3d4", "0f0f0f0f", "11223344", "55667788"
	ref := rtPut(t, e, "vless_ws")
	rtAddSub(t, e, rtSubNamed(t, inDraft, "Провайдер", nil), inDraft, false, map[string]*Ref{kernelXray: ref})
	for _, id := range []string{inDraft, orphan, tokenID, held} {
		for _, k := range previewKernels {
			e.svc.writeDiag(id, k, fetchResult{Status: 200}, nodes.ParseResult{})
		}
	}
	cand := &subCandidate{kernels: map[string]*kernelOutcome{}, diagID: tokenID}
	if _, _, err := e.svc.putPreview(&previewEntry{subs: []*subCandidate{cand}}); err != nil {
		t.Fatal(err)
	}
	release := e.svc.blobs.holdDiag(held)
	stray := filepath.Join(rtDiagDir(e), "readme.txt")
	if err := os.WriteFile(stray, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	e.svc.collectGarbage()
	list := func() string {
		entries, _ := os.ReadDir(rtDiagDir(e))
		var names []string
		for _, en := range entries {
			names = append(names, en.Name())
		}
		sort.Strings(names)
		return strings.Join(names, ",")
	}
	want := strings.Join([]string{
		inDraft + ".mihomo.json", inDraft + ".xray.json",
		held + ".mihomo.json", held + ".xray.json",
		"readme.txt",
		tokenID + ".mihomo.json", tokenID + ".xray.json",
	}, ",")
	sorted := strings.Split(want, ",")
	sort.Strings(sorted)
	if got := list(); got != strings.Join(sorted, ",") {
		t.Errorf("после уборки в diag: %s", got)
	}
	release()
	e.svc.collectGarbage()
	if got := list(); strings.Contains(got, held) {
		t.Errorf("диагностика отпущенного id осталась: %s", got)
	}
}

// Предпросмотр URL пишет диагностику каждого установленного ядра под идентификатором
// кандидата; при «Добавить» он становится идентификатором источника. Запрос идёт на
// настоящую сеть устройства: адрес loopback отклоняет защита от SSRF (ответа нет),
// диагностика пишется и при отказе.
func TestRouterPreviewWritesDiagPerKernel(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	for _, tc := range []struct {
		name         string
		xray, mihomo bool
		want         []string
	}{
		{"оба ядра", true, true, []string{kernelMihomo, kernelXray}},
		{"только Xray", true, false, []string{kernelXray}},
		{"только Mihomo", false, true, []string{kernelMihomo}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := rtSubscriptionEnv(t, tc.xray, tc.mihomo, false)
			view, err := e.svc.Preview(context.Background(), inputOf("http://127.0.0.1:1/pathsecret1234"))
			if err != nil || view.Token == "" {
				t.Fatalf("Preview: %v, %+v", err, view)
			}
			entries, err := os.ReadDir(rtDiagDir(e))
			if err != nil {
				t.Fatalf("каталог diag: %v", err)
			}
			var kernels []string
			id := ""
			for _, en := range entries {
				m := diagFileRE.FindStringSubmatch(en.Name())
				if m == nil {
					t.Fatalf("лишний файл в diag: %s", en.Name())
				}
				if id != "" && id != m[1] {
					t.Fatalf("диагностика под двумя идентификаторами: %s и %s", id, m[1])
				}
				id = m[1]
				kernels = append(kernels, strings.TrimSuffix(strings.TrimPrefix(en.Name(), id+"."), ".json"))
				_, _, data := rtReadDiag(t, filepath.Join(rtDiagDir(e), en.Name()))
				if strings.Contains(string(data), "pathsecret1234") || strings.Contains(string(data), "127.0.0.1:1/") {
					t.Errorf("в диагностике адрес запроса: %s", en.Name())
				}
			}
			sort.Strings(kernels)
			if strings.Join(kernels, ",") != strings.Join(tc.want, ",") {
				t.Errorf("диагностика по ядрам: %v, нужно %v", kernels, tc.want)
			}

			// «Добавить»: идентификатор источника совпадает с идентификатором диагностики.
			if _, err := e.svc.Add(e.rev(t), view.Token); err != nil {
				t.Fatalf("Add: %v", err)
			}
			srcID, _, _ := rtDraftSubscription(t, e)
			if srcID != id {
				t.Errorf("идентификатор источника %s, диагностики %s", srcID, id)
			}
			for _, k := range tc.want {
				if !rtExists(filepath.Join(rtDiagDir(e), srcID+"."+k+".json")) {
					t.Errorf("после «Добавить» диагностика %s пропала", k)
				}
			}
		})
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func rtBase64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// Учётные данные записей, которые не стали узлом (пропущенный outbound Xray-JSON,
// прокси Clash, outbound sing-box), маскируются в теле диагностики: в узлах их
// нет, а в сыром теле ответа они остаются.
func TestRouterDiagMasksSkippedStructuralSecrets(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnv(t, false, false)
	cases := map[string]struct {
		body    string
		secrets []string
	}{
		"a1b2c3d4": {
			body:    `{"outbounds":[{"tag":"a","protocol":"vmess","settings":{"vnext":[{"address":"h.invalid","port":99999,"users":[{"id":"9f1d2c3b-aaaa-bbbb-cccc-0123456789ab"}]}]}},{"tag":"b","protocol":"socks","settings":{"servers":[{"address":"h.invalid","port":0,"users":[{"user":"u","pass":"SocksPassXyz"}]}]}}]}`,
			secrets: []string{"9f1d2c3b-aaaa-bbbb-cccc-0123456789ab", "SocksPassXyz"},
		},
		"b1b2c3d4": {
			body:    "proxies:\n  - name: c1\n    type: hysteria\n    server: h.invalid\n    port: 0\n    auth-str: ClashAuthStr1\n",
			secrets: []string{"ClashAuthStr1"},
		},
		"c1b2c3d4": {
			body:    `{"outbounds":[{"type":"hysteria","tag":"s","server":"h.invalid","server_port":0,"auth_str":"SbAuthStrXy"}]}`,
			secrets: []string{"SbAuthStrXy"},
		},
	}
	for id, c := range cases {
		pr, err := nodes.ParseBody([]byte(c.body))
		if err != nil {
			t.Fatalf("%s: ParseBody: %v", id, err)
		}
		if len(pr.Nodes) != 0 || len(pr.Skipped) == 0 {
			t.Fatalf("%s: узлов %d, пропусков %d: запись должна быть пропущена", id, len(pr.Nodes), len(pr.Skipped))
		}
		e.svc.writeDiag(id, kernelXray, fetchResult{Body: []byte(c.body), Status: 200, Header: http.Header{}}, pr)
		_, _, data := rtReadDiag(t, filepath.Join(rtDiagDir(e), id+"."+kernelXray+".json"))
		for _, s := range c.secrets {
			if strings.Contains(string(data), s) {
				t.Errorf("%s: в диагностике остался секрет пропущенной записи %q…", id, s[:4])
			}
		}
	}

	t.Run("diag_unique_collapsed_and_openvpn_pem_redaction", func(t *testing.T) {
		rtTestDiagUniqueAndOpenVPNRedaction(t)
	})
}

func rtTestDiagUniqueAndOpenVPNRedaction(t *testing.T) {
	t.Helper()
	e := rtNewEnv(t, false, false)
	const id = "d1e2f3a4"

	// 1. Счётчики unique и collapsed в writeDiag / diagRecord JSON (включая заглушки stubs > 0).
	dupLink := rtLink(t, "vless_ws")
	otherLink := rtLink(t, "trojan_ws")
	stubLink := "vless://00000000-0000-0000-0000-000000000000@127.0.0.1:443#InfoStub"
	body := dupLink + "\n" + dupLink + "\n" + otherLink + "\n" + stubLink + "\n" + stubLink + "\n"
	pr, err := nodes.ParseBody([]byte(body))
	if err != nil {
		t.Fatalf("ParseBody: %v", err)
	}
	e.svc.writeDiag(id, kernelXray, fetchResult{Body: []byte(body), Status: 200, Header: http.Header{}}, pr)
	rec, generic, _ := rtReadDiag(t, filepath.Join(rtDiagDir(e), id+"."+kernelXray+".json"))
	if rec.Report.Parsed != 5 || rec.Report.Stubs != 2 || rec.Report.Unique != 2 || rec.Report.Collapsed != 1 {
		t.Errorf("отчёт дублей+заглушек: parsed=%d stubs=%d unique=%d collapsed=%d (want 5/2/2/1)", rec.Report.Parsed, rec.Report.Stubs, rec.Report.Unique, rec.Report.Collapsed)
	}
	repMap, _ := generic["report"].(map[string]any)
	if repMap["unique"] != float64(2) || repMap["collapsed"] != float64(1) {
		t.Errorf("JSON-ключи report.unique/collapsed: %+v", repMap)
	}

	rtTestDiagOpenVPNAndUnicodePEM(t, e)
}

func rtTestDiagOpenVPNAndUnicodePEM(t *testing.T, e *rtEnv) {
	t.Helper()
	// 2. Редактирование PEM-ключей и XML-тегов OpenVPN (включая UTF-8 İ/K и tls-crypt-v2 PEM).
	const (
		pemSecret    = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC_OVPN_TEST_SECRET_KEY"
		staticSecret = "0123456789abcdef0123456789abcdef_OVPN_STATIC_KEY_SECRET"
		cryptSecret  = "abcdef0123456789_TLS_CRYPT_V2_SECRET_MATERIAL"
	)
	ovpnBody := "client\ndev tun\nremote 198.51.100.30 1194\n" +
		"<key>\n# İİİ KKK\n-----BEGIN PRIVATE KEY-----\n" + pemSecret + "\n-----END PRIVATE KEY-----\n</key>\n" +
		"<tls-auth>\n-----BEGIN OpenVPN Static key V1-----\n" + staticSecret + "\n-----END OpenVPN Static key V1-----\n</tls-auth>\n" +
		"<tls-crypt-v2>\n" + cryptSecret + "\n</tls-crypt-v2>\n"
	ovpnVPN := "vpn://" + base64.RawURLEncoding.EncodeToString([]byte(ovpnBody))

	const ovpnID = "e2f3a4b5"
	e.svc.writeDiag(ovpnID, kernelMihomo, fetchResult{Body: []byte(ovpnVPN), Status: 200, Header: http.Header{}}, nodes.ParseResult{Format: "vpn"})
	ovpnPath := filepath.Join(rtDiagDir(e), ovpnID+"."+kernelMihomo+".json")
	st, err := os.Stat(ovpnPath)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("права файла диагностики OpenVPN: %v %v", st, err)
	}
	_, _, rawDiag := rtReadDiag(t, ovpnPath)
	redactedDirect := utils.RedactSensitiveTextPreservePrivate(ovpnBody)
	for _, leak := range []string{pemSecret, staticSecret, cryptSecret} {
		if strings.Contains(string(rawDiag), leak) || strings.Contains(redactedDirect, leak) {
			t.Errorf("утечка PEM/XML OpenVPN: найден секрет %q…", leak[:8])
		}
	}
	for _, bare := range []string{
		"-----BEGIN RSA PRIVATE KEY-----\n" + pemSecret + "\n-----END RSA PRIVATE KEY-----",
		"-----BEGIN OpenVPN tls-crypt-v2 client key-----\n" + cryptSecret + "\n-----END OpenVPN tls-crypt-v2 client key-----",
	} {
		if out := utils.RedactSensitiveText(bare); strings.Contains(out, pemSecret) || strings.Contains(out, cryptSecret) || !strings.Contains(out, "[REDACTED_PEM]") {
			t.Errorf("RedactSensitiveText не замаскировал голый PEM: %q", out)
		}
	}
}

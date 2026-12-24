//go:build router

// router-area: cores

package cores

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Файлы секций Xray из значений черновика на устройстве: настоящий генератор,
// файлы во временном каталоге рабочего каталога теста и `xray run -test
// -confdir` роутера. Работающие ядра стенда не трогаются, тест ядро не читает и
// не переключает — метка ядра не нужна.

// rtXraySecBinPath — бинарник Xray на роутере.
const rtXraySecBinPath = "/opt/sbin/xray"

// rtXraySecOutbound — исходящий freedom рядом с файлами панели: без исходящего
// Xray каталог не принимает.
const rtXraySecOutbound = `{"outbounds": [{"tag": "direct", "protocol": "freedom"}]}` + "\n"

// rtXraySecBin возвращает бинарник Xray или пропускает сценарий.
func rtXraySecBin(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat(rtXraySecBinPath); err != nil {
		t.Skipf("Xray не установлен на устройстве: %v", err)
	}
	return rtXraySecBinPath
}

// rtXraySecDir создаёт пустой каталог в рабочем каталоге теста.
func rtXraySecDir(t *testing.T) string {
	t.Helper()
	tg := routertest.Current(t)
	dir, err := os.MkdirTemp(tg.WorkDir, "cores-xray-")
	if err != nil {
		t.Fatalf("каталог теста: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// rtXraySecTest проверяет каталог ядром: `xray run -test -confdir`, код 0.
func rtXraySecTest(t *testing.T, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, rtXraySecBin(t), "run", "-test", "-confdir", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("xray run -test -confdir (%s): %v\n%s", filepath.Base(dir), err, out)
	}
}

// rtXraySecSection кодирует секцию черновика: managed с заданным значением.
func rtXraySecSection(t *testing.T, value string) json.RawMessage {
	t.Helper()
	cs := configlayer.CoreSection{Managed: true}
	if value != "" {
		cs.Value = json.RawMessage(value)
	}
	raw, err := configlayer.EncodeCoreSection(cs)
	if err != nil {
		t.Fatalf("EncodeCoreSection: %v", err)
	}
	return raw
}

// rtXraySecSectionKeep кодирует секцию черновика с тегами keep.
func rtXraySecSectionKeep(t *testing.T, value string, keep []string) json.RawMessage {
	t.Helper()
	raw, err := configlayer.EncodeCoreSection(configlayer.CoreSection{Managed: true, Value: json.RawMessage(value), Keep: keep})
	if err != nil {
		t.Fatalf("EncodeCoreSection: %v", err)
	}
	return raw
}

// rtXraySecGenerate запускает настоящий генератор на секциях черновика.
func rtXraySecGenerate(t *testing.T, sections configlayer.Sections) []configlayer.GeneratedFile {
	t.Helper()
	files, err := XrayGenerator().Generate(configlayer.Input{Sections: sections, Mode: configlayer.SourceDraft}, configlayer.InstalledKernels{Xray: true})
	if err != nil {
		t.Fatalf("XrayGenerator: %v", err)
	}
	return files
}

// rtXraySecWrite раскладывает сгенерированные файлы и исходящий freedom по
// каталогу, возвращает файлы по имени.
func rtXraySecWrite(t *testing.T, dir string, files []configlayer.GeneratedFile) map[string][]byte {
	t.Helper()
	byName := map[string][]byte{}
	for _, f := range files {
		if f.Kernel != configlayer.KernelXray || f.Kind != configlayer.KindXrayJSON {
			t.Fatalf("файл %s: ядро %q, вид %q", f.RelPath, f.Kernel, f.Kind)
		}
		if err := os.WriteFile(filepath.Join(dir, f.RelPath), f.Content, 0o644); err != nil {
			t.Fatal(err)
		}
		byName[f.RelPath] = f.Content
	}
	if err := os.WriteFile(filepath.Join(dir, "04_outbounds.json"), []byte(rtXraySecOutbound), 0o644); err != nil {
		t.Fatal(err)
	}
	return byName
}

// rtXraySecCompact приводит JSON к компактному виду.
func rtXraySecCompact(t *testing.T, raw []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("json.Compact: %v: %s", err, raw)
	}
	return buf.String()
}

// rtXraySecValue достаёт значение ключа верхнего уровня файла панели в
// компактном виде.
func rtXraySecValue(t *testing.T, content []byte, key string) string {
	t.Helper()
	o, err := configlayer.ParseOrderedObject(content)
	if err != nil {
		t.Fatalf("файл панели не JSON-объект: %v\n%s", err, content)
	}
	raw, ok := o.Get(key)
	if !ok {
		t.Fatalf("в файле панели нет ключа %q:\n%s", key, content)
	}
	return rtXraySecCompact(t, raw)
}

// rtXraySecDNSValue — значение секции DNS: сервер-строка, сервер-объект и поля,
// которых форма не знает ("tag").
const rtXraySecDNSValue = `{"servers":["127.0.0.1",{"address":"127.0.0.2","domains":["domain:example.test"],"port":5353}],` +
	`"queryStrategy":"UseIPv4","disableCache":true,"tag":"dns-in"}`

// Значения остальных секций: поля вне формы (log.access и log.error, policy
// statsUserUplink, sniffing и streamSettings входящих) и «Прочие ключи».
const (
	rtXraySecLogValue = `{"loglevel":"warning","access":"/opt/var/log/xray/access.log","error":"/opt/var/log/xray/error.log","dnsLog":false}`
	// statsInboundUplink выключен в значении: панель закрепляет его включённым.
	rtXraySecPolicyValue = `{"levels":{"0":{"handshake":4,"connIdle":300,"uplinkOnly":2,"downlinkOnly":5,"statsUserUplink":true}},` +
		`"system":{"statsInboundUplink":false,"statsInboundDownlink":true}}`
	rtXraySecPolicyWant = `{"levels":{"0":{"handshake":4,"connIdle":300,"uplinkOnly":2,"downlinkOnly":5,"statsUserUplink":true}},` +
		`"system":{"statsInboundUplink":true,"statsInboundDownlink":true,"statsOutboundUplink":true,"statsOutboundDownlink":true}}`
	rtXraySecInboundsValue = `[` +
		`{"tag":"redirect","port":1181,"protocol":"dokodemo-door","settings":{"network":"tcp","followRedirect":true},"sniffing":{"enabled":true,"destOverride":["http","tls"]}},` +
		`{"tag":"tproxy","port":1181,"protocol":"dokodemo-door","settings":{"network":"udp","followRedirect":true},"streamSettings":{"sockopt":{"tproxy":"tproxy"}},"sniffing":{"enabled":true,"destOverride":["http","tls"]}},` +
		`{"tag":"socks-in","listen":"127.0.0.1","port":10808,"protocol":"socks","settings":{"auth":"noauth","udp":true},"sniffing":{"enabled":true,"destOverride":["http","tls"]}}` +
		`]`
	rtXraySecOtherValue = `{"stats":{},"fakedns":{"ipPool":"198.18.0.0/15","poolSize":65535}}`
)

// rtXraySecAll — все пять секций managed со значениями.
func rtXraySecAll(t *testing.T) configlayer.Sections {
	t.Helper()
	return configlayer.Sections{
		configlayer.SectionXrayLog:      rtXraySecSection(t, rtXraySecLogValue),
		configlayer.SectionXrayDNS:      rtXraySecSection(t, rtXraySecDNSValue),
		configlayer.SectionXrayInbounds: rtXraySecSection(t, rtXraySecInboundsValue),
		configlayer.SectionXrayPolicy:   rtXraySecSection(t, rtXraySecPolicyValue),
		configlayer.SectionXrayOther:    rtXraySecSection(t, rtXraySecOtherValue),
	}
}

// rtXraySecWant сверяет значение ключа файла панели с ожидаемым.
func rtXraySecWant(t *testing.T, files map[string][]byte, name, key, want string) {
	t.Helper()
	content, ok := files[name]
	if !ok {
		t.Fatalf("файла панели %s нет", name)
	}
	got := rtXraySecValue(t, content, key)
	if w := rtXraySecCompact(t, []byte(want)); got != w {
		t.Errorf("%s: значение %q изменилось:\n got: %s\nwant: %s", name, key, got, w)
	}
	if bytes.Contains(content, []byte(`"managed"`)) || bytes.Contains(content, []byte(`"keep"`)) {
		t.Errorf("%s: в файле ядра служебные поля панели", name)
	}
}

// rtXraySecGood — значения, которые проверка принимает: счётчики policy
// включены, у входящих заданы теги keep.
func rtXraySecGood(t *testing.T, keep []string) configlayer.Sections {
	t.Helper()
	sections := rtXraySecAll(t)
	sections[configlayer.SectionXrayInbounds] = rtXraySecSectionKeep(t, rtXraySecInboundsValue, keep)
	sections[configlayer.SectionXrayPolicy] = rtXraySecSectionKeep(t, rtXraySecPolicyWant, nil)
	return sections
}

func TestRouterCoresXraySectionsGenerate(t *testing.T) {
	rtXraySecBin(t)

	t.Run("dns", func(t *testing.T) {
		dir := rtXraySecDir(t)
		files := rtXraySecGenerate(t, configlayer.Sections{
			configlayer.SectionXrayDNS: rtXraySecSection(t, rtXraySecDNSValue),
		})
		if len(files) != 1 || files[0].RelPath != configlayer.PanelXrayDNSFile {
			t.Fatalf("ожидался один файл %s, получено %d", configlayer.PanelXrayDNSFile, len(files))
		}
		byName := rtXraySecWrite(t, dir, files)
		rtXraySecTest(t, dir)
		rtXraySecWant(t, byName, configlayer.PanelXrayDNSFile, "dns", rtXraySecDNSValue)
	})

	t.Run("все секции", func(t *testing.T) {
		dir := rtXraySecDir(t)
		sections := rtXraySecAll(t)
		files := rtXraySecGenerate(t, sections)
		if len(files) != 5 {
			t.Fatalf("ожидалось пять файлов панели, получено %d", len(files))
		}
		again := rtXraySecGenerate(t, sections)
		for i := range files {
			if files[i].RelPath != again[i].RelPath || !bytes.Equal(files[i].Content, again[i].Content) {
				t.Errorf("вывод генератора недетерминирован: %s", files[i].RelPath)
			}
		}
		byName := rtXraySecWrite(t, dir, files)
		rtXraySecTest(t, dir)
		rtXraySecWant(t, byName, configlayer.PanelXrayLogFile, "log", rtXraySecLogValue)
		rtXraySecWant(t, byName, configlayer.PanelXrayDNSFile, "dns", rtXraySecDNSValue)
		rtXraySecWant(t, byName, configlayer.PanelXrayInboundsFile, "inbounds", rtXraySecInboundsValue)
		rtXraySecWant(t, byName, configlayer.PanelXrayPolicyFile, "policy", rtXraySecPolicyWant)
		other := byName[configlayer.PanelXrayOtherFile]
		if got, want := rtXraySecCompact(t, other), rtXraySecCompact(t, []byte(rtXraySecOtherValue)); got != want {
			t.Errorf("99_xcp-other.json:\n got: %s\nwant: %s", got, want)
		}
	})

	t.Run("пустые прочие ключи", func(t *testing.T) {
		files := rtXraySecGenerate(t, configlayer.Sections{
			configlayer.SectionXrayOther: rtXraySecSection(t, `{}`),
		})
		if len(files) != 0 {
			t.Fatalf("пустые «Прочие ключи» не должны давать файл, получено %d", len(files))
		}
	})

	t.Run("не управляется и не установлен", func(t *testing.T) {
		raw, err := configlayer.EncodeCoreSection(configlayer.CoreSection{Managed: false, Value: json.RawMessage(rtXraySecDNSValue)})
		if err != nil {
			t.Fatal(err)
		}
		if files := rtXraySecGenerate(t, configlayer.Sections{configlayer.SectionXrayDNS: raw}); len(files) != 0 {
			t.Fatalf("секция без managed дала %d файлов", len(files))
		}
		files, err := XrayGenerator().Generate(configlayer.Input{Sections: rtXraySecAll(t), Mode: configlayer.SourceDraft}, configlayer.InstalledKernels{})
		if err != nil || len(files) != 0 {
			t.Fatalf("Xray не установлен: файлов %d, ошибка %v", len(files), err)
		}
	})

	t.Run("пресеты", func(t *testing.T) {
		dir := rtXraySecDir(t)
		sections := configlayer.Sections{}
		for _, spec := range XraySpecs {
			sections[spec.Section] = rtXraySecSection(t, "")
		}
		files := rtXraySecGenerate(t, sections)
		if len(files) != 4 {
			t.Fatalf("пресеты дают четыре файла (без «Прочих ключей»), получено %d", len(files))
		}
		byName := rtXraySecWrite(t, dir, files)
		rtXraySecTest(t, dir)
		rtXraySecWant(t, byName, configlayer.PanelXrayLogFile, "log", string(XrayPreset("log")))
		rtXraySecWant(t, byName, configlayer.PanelXrayDNSFile, "dns", string(XrayPreset("dns")))
		rtXraySecWant(t, byName, configlayer.PanelXrayInboundsFile, "inbounds", string(XrayPreset("inbounds")))
	})

	t.Run("проверка", func(t *testing.T) {
		installed := configlayer.InstalledKernels{Xray: true}
		keep := []string{"redirect", "tproxy"}

		// Корректные значения — те же, что принимает xray run -test.
		good := rtXraySecGood(t, keep)
		dir := rtXraySecDir(t)
		rtXraySecWrite(t, dir, rtXraySecGenerate(t, good))
		rtXraySecTest(t, dir)
		if issues := CheckXray(configlayer.Input{Sections: good, Mode: configlayer.SourceDraft}, installed); len(issues) != 0 {
			t.Fatalf("корректные значения отклонены: %+v", issues)
		}
		if issues := CheckXray(configlayer.Input{Sections: good, Mode: configlayer.SourceDraft}, configlayer.InstalledKernels{}); len(issues) != 0 {
			t.Fatalf("Xray не установлен, а проверка нашла проблемы: %+v", issues)
		}

		const socks = `{"tag":"socks-in","listen":"127.0.0.1","port":10808,"protocol":"socks","settings":{"auth":"noauth","udp":true}}`
		const redirectTproxy = `{"tag":"redirect","port":1181,"protocol":"dokodemo-door","settings":{"network":"tcp","followRedirect":true}},` +
			`{"tag":"tproxy","port":1181,"protocol":"dokodemo-door","settings":{"network":"udp","followRedirect":true},"streamSettings":{"sockopt":{"tproxy":"tproxy"}}}`
		const tunnelInbounds = `[` +
			`{"tag":"redirect","port":1181,"protocol":"tunnel","settings":{"allowedNetwork":"tcp","followRedirect":true}},` +
			`{"tag":"tproxy","port":1181,"protocol":"tunnel","settings":{"allowedNetwork":"udp","followRedirect":true},"streamSettings":{"sockopt":{"tproxy":"tproxy"}}},` +
			`{"tag":"force-proxy-redirect","port":1191,"protocol":"tunnel","settings":{"allowedNetwork":["tcp"],"followRedirect":true}},` +
			`{"tag":"force-proxy-tproxy","port":1191,"protocol":"tunnel","settings":{"allowedNetwork":["udp"],"followRedirect":true},"streamSettings":{"sockopt":{"tproxy":"tproxy"}}}` +
			`]`
		t.Run("TCP и UDP на одном порту", func(t *testing.T) {
			tunnelKeep := []string{"redirect", "tproxy", "force-proxy-redirect", "force-proxy-tproxy"}
			sections := rtXraySecGood(t, tunnelKeep)
			sections[configlayer.SectionXrayInbounds] = rtXraySecSectionKeep(t, tunnelInbounds, tunnelKeep)
			dir := rtXraySecDir(t)
			rtXraySecWrite(t, dir, rtXraySecGenerate(t, sections))
			rtXraySecTest(t, dir)
			in := configlayer.Input{Sections: sections, Mode: configlayer.SourceDraft}
			if issues := CheckXray(in, installed); len(issues) != 0 {
				t.Fatalf("TCP и UDP на одном порту отклонены: %+v", issues)
			}

			conflicting := strings.Replace(tunnelInbounds, `"allowedNetwork":"udp"`, `"allowedNetwork":"udp","network":"tcp"`, 1)
			sections[configlayer.SectionXrayInbounds] = rtXraySecSectionKeep(t, conflicting, tunnelKeep)
			issues := CheckXray(in, installed)
			if len(issues) != 1 || issues[0].Code != configlayer.IssueInboundDuplicate || issues[0].Params["key"] != "tproxy.port" {
				t.Fatalf("ожидался конфликт tproxy.port при заданном network=tcp, получено %+v", issues)
			}
		})
		cases := []struct {
			name, section, value, code, key string
		}{
			{"зарезервированный ключ", configlayer.SectionXrayOther, `{"routing":{}}`, configlayer.IssueRawReserved, "routing"},
			{"ключ собственной секции", configlayer.SectionXrayOther, `{"dns":{}}`, configlayer.IssueRawReserved, "dns"},
			{"выключен счётчик", configlayer.SectionXrayPolicy, `{"system":{"statsOutboundUplink":false}}`, configlayer.IssueRawPinned, "system.statsOutboundUplink"},
			{"нет прозрачного входящего", configlayer.SectionXrayInbounds, `[` + socks + `]`, configlayer.IssueRawPinned, "redirect"},
			{"новый прозрачный входящий", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,{"tag":"extra","port":1182,"protocol":"dokodemo-door","settings":{"network":"tcp","followRedirect":true}}]`,
				configlayer.IssueRawPinned, "extra"},
			{"повтор тега", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,` + socks + `,` + strings.Replace(socks, "10808", "10809", 1) + `]`,
				configlayer.IssueInboundDuplicate, "socks-in.tag"},
			{"повтор адреса и порта", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,` + socks + `,` + strings.Replace(socks, "socks-in", "socks-2", 1) + `]`,
				configlayer.IssueInboundDuplicate, "socks-2.port"},
			{"порт вне диапазона", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,` + strings.Replace(socks, "10808", "70000", 1) + `]`,
				configlayer.IssueInboundPort, "socks-in.port"},
			{"значение не того типа", configlayer.SectionXrayPolicy, `[1]`, configlayer.IssueCoreSectionInvalid, ""},
			{"открытый в LAN socks без пароля", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,{"tag":"lan-socks","listen":"0.0.0.0","port":10808,"protocol":"socks","settings":{"auth":"noauth"}}]`,
				configlayer.IssueInboundLANNoAuth, "lan-socks.settings.auth"},
			{"открытый в LAN http без accounts", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,{"tag":"lan-http","port":10809,"protocol":"http","settings":{}}]`,
				configlayer.IssueInboundLANNoAuth, "lan-http.settings.auth"},
			{"открытый в LAN http с фиктивным settings.users вместо accounts", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,{"tag":"lan-http-users","listen":"0.0.0.0","port":10809,"protocol":"http","settings":{"users":[{"user":"u","pass":"p"}]}}]`,
				configlayer.IssueInboundLANNoAuth, "lan-http-users.settings.auth"},
			{"открытый в LAN mixed без пароля", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,{"tag":"lan-mixed","listen":"::","port":10810,"protocol":"mixed","settings":{"auth":"password","accounts":[{"user":"u","pass":""}]}}]`,
				configlayer.IssueInboundLANNoAuth, "lan-mixed.settings.auth"},
			{"небулевый sockopt.mptcp", configlayer.SectionXrayInbounds,
				`[` + redirectTproxy + `,{"tag":"socks-mptcp","listen":"127.0.0.1","port":10808,"protocol":"socks","settings":{"auth":"noauth"},"streamSettings":{"sockopt":{"mptcp":"yes"}}}]`,
				configlayer.IssueCoreSectionInvalid, "socks-mptcp.streamSettings.sockopt.mptcp"},
		}
		for _, c := range cases {
			sections := rtXraySecGood(t, keep)
			sections[c.section] = rtXraySecSectionKeep(t, c.value, keep)
			found := false
			for _, is := range CheckXray(configlayer.Input{Sections: sections, Mode: configlayer.SourceDraft}, installed) {
				if is.Key == c.section && is.Code == c.code && is.Params["key"] == c.key {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: нет проблемы %s по ключу %q в секции %s", c.name, c.code, c.key, c.section)
			}
		}

		// Позитивные проверки KRN2-04: LAN-прокси с паролем и булевый sockopt.mptcp принимаются.
		t.Run("LAN с паролем и sockopt.mptcp", func(t *testing.T) {
			sections := rtXraySecGood(t, keep)
			sections[configlayer.SectionXrayInbounds] = rtXraySecSectionKeep(t,
				`[`+redirectTproxy+`,`+
					`{"tag":"lan-socks-ok","listen":"0.0.0.0","port":10808,"protocol":"socks","settings":{"auth":"password","accounts":[{"user":"u","pass":"p"}]},"streamSettings":{"sockopt":{"mptcp":true}}},`+
					`{"tag":"loop-http-ok","listen":"127.0.0.1","port":10809,"protocol":"http","settings":{},"streamSettings":{"sockopt":{"mptcp":false}}}`+
					`]`, keep)
			if issues := CheckXray(configlayer.Input{Sections: sections, Mode: configlayer.SourceDraft}, installed); len(issues) != 0 {
				t.Fatalf("LAN-прокси с паролем и булевый mptcp отклонены: %+v", issues)
			}
		})
	})
}

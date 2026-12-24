//go:build router

// router-area: cores

package cores

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Перенос профиля Mihomo по секциям (D-06, MIHO-01): настоящий разбор YAML,
// профиль панели собирается из частей и проходит настоящий `mihomo -t`
// устройства. Ядро стенда не трогается и не читается — метка ядра не нужна.

// rtMihomoSeedBin — бинарник Mihomo на устройстве.
const rtMihomoSeedBin = "/opt/sbin/mihomo"

// rtMihomoSeedTail — хвост маршрутизации, который в профиль панели дописывает
// генератор (здесь — минимальный).
const rtMihomoSeedTail = "proxies: []\nproxy-groups: []\nrules:\n  - MATCH,DIRECT\n"

// rtMihomoSeedBasic — прежний профиль с ключами, которые раньше терялись.
const rtMihomoSeedBasic = "mode: rule\n" +
	"hosts:\n" +
	"  zz.example.test: 127.0.0.1\n" +
	"  aa.example.test: 127.0.0.2\n" +
	"  mm.example.test: 127.0.0.3\n" +
	"proxies: []\n" +
	"rules:\n" +
	"  - MATCH,DIRECT\n"

// rtMihomoSeedMergeKey — прежний профиль с ключом слияния в кавычках. Текст
// собран строкой: кодировщик yaml.v3 пишет «<<» простым скаляром, то есть
// слиянием, и обход T-147-19 не воспроизводится. Ключа secret нет.
const rtMihomoSeedMergeKey = "mode: rule\n" +
	"\"<<\":\n" +
	"  external-controller: 0.0.0.0:9090\n" +
	"proxies: []\n" +
	"rules:\n" +
	"  - MATCH,DIRECT\n"

// rtMihomoSeedSections превращает результат переноса в секции черновика: под
// управлением только перечисленные идентификаторы.
func rtMihomoSeedSections(t *testing.T, seeded map[string]json.RawMessage, managed ...string) configlayer.Sections {
	t.Helper()
	out := configlayer.Sections{}
	for _, id := range managed {
		raw, err := configlayer.EncodeCoreSection(configlayer.CoreSection{Managed: true, Value: seeded[id]})
		if err != nil {
			t.Fatalf("секция %s: %v", id, err)
		}
		out[configlayer.CoreSectionName(configlayer.KernelMihomo, id)] = raw
	}
	return out
}

// rtMihomoSeedProfile собирает профиль панели из частей секций и хвоста
// маршрутизации так же, как генератор: содержимое частей идёт в корень.
func rtMihomoSeedProfile(t *testing.T, s configlayer.Sections, ports configlayer.MihomoPorts) string {
	t.Helper()
	parts, err := MihomoProfileParts(s, ports)
	if err != nil {
		t.Fatalf("MihomoProfileParts: %v", err)
	}
	if len(parts) != 5 {
		t.Fatalf("частей профиля %d, ждали 5", len(parts))
	}
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, p := range parts {
		if p.Kind != yaml.MappingNode {
			t.Fatalf("часть профиля не отображение")
		}
		root.Content = append(root.Content, p.Content...)
	}
	var tail yaml.Node
	if err := yaml.Unmarshal([]byte(rtMihomoSeedTail), &tail); err != nil || len(tail.Content) == 0 {
		t.Fatalf("хвост маршрутизации: %v", err)
	}
	root.Content = append(root.Content, tail.Content[0].Content...)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		t.Fatalf("кодирование профиля: %v", err)
	}
	if err := enc.Close(); err != nil {
		t.Fatalf("кодирование профиля: %v", err)
	}
	return buf.String()
}

// rtMihomoSeedKernelCheck отдаёт профиль ядру Mihomo устройства (`mihomo -t`);
// ядро не установлено — сценарий пропускается.
func rtMihomoSeedKernelCheck(t *testing.T, profile string) {
	t.Helper()
	if _, err := os.Stat(rtMihomoSeedBin); err != nil {
		t.Skipf("Mihomo не установлен на устройстве: %v", err)
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	stdout, stderr, code := routertest.Exec(ctx, rtMihomoSeedBin, "-t", "-d", dir, "-f", cfg)
	if code != 0 {
		tail := strings.TrimSpace(stdout + " " + stderr)
		if len(tail) > 1500 {
			tail = tail[len(tail)-1500:]
		}
		t.Fatalf("mihomo -t отверг профиль панели: код %d: %s\nпрофиль:\n%s", code, tail, profile)
	}
}

// rtMihomoSeedObject разбирает значение секции как упорядоченный объект.
func rtMihomoSeedObject(t *testing.T, raw json.RawMessage) *configlayer.OrderedObject {
	t.Helper()
	o, err := configlayer.ParseOrderedObject(raw)
	if err != nil {
		t.Fatalf("значение секции не объект: %v: %s", err, raw)
	}
	return o
}

// rtMihomoSeedOrdered проверяет, что подстроки встречаются в тексте в заданном
// порядке.
func rtMihomoSeedOrdered(t *testing.T, what, text string, items ...string) {
	t.Helper()
	prev := -1
	for _, it := range items {
		i := strings.Index(text, it)
		if i < 0 {
			t.Fatalf("%s: нет %q в тексте:\n%s", what, it, text)
		}
		if i < prev {
			t.Fatalf("%s: порядок нарушен на %q:\n%s", what, it, text)
		}
		prev = i
	}
}

// rtMihomoSeedFull — прежний профиль со всеми видами ключей: якорь и ключ
// слияния, hosts, ntp, sub-rules, experimental, dns с nameserver-policy,
// listeners redir, tun, подключи profile, закреплённые routing-mark и сокет.
const rtMihomoSeedFull = "x-common: &c\n" +
	"  udp: true\n" +
	"mixed-port: 7890\n" +
	"allow-lan: false\n" +
	"mode: rule\n" +
	"log-level: info\n" +
	"routing-mark: 9\n" +
	"external-controller-unix: /tmp/x.sock\n" +
	"profile:\n" +
	"  store-selected: false\n" +
	"  store-fake-ip: true\n" +
	"hosts:\n" +
	"  zz.example.test: 127.0.0.1\n" +
	"  aa.example.test: 127.0.0.2\n" +
	"  mm.example.test: 127.0.0.3\n" +
	"ntp:\n" +
	"  enable: true\n" +
	"  server: time.example.test\n" +
	"sub-rules:\n" +
	"  SUB:\n" +
	"    - MATCH,DIRECT\n" +
	"experimental:\n" +
	"  quic-go-disable-ecn: true\n" +
	"dns:\n" +
	"  enable: true\n" +
	"  nameserver:\n" +
	"    - 127.0.0.1\n" +
	"  nameserver-policy:\n" +
	"    \"+.zz.example.test\": 127.0.0.1\n" +
	"    \"+.aa.example.test\": 127.0.0.2\n" +
	"    \"+.mm.example.test\": 127.0.0.3\n" +
	"listeners:\n" +
	"  - <<: *c\n" +
	"    name: in-redir\n" +
	"    type: redir\n" +
	"    port: 7100\n" +
	"  - name: force-proxy\n" +
	"    type: redir\n" +
	"    port: 7101\n" +
	"tun:\n" +
	"  enable: false\n" +
	"  stack: gvisor\n" +
	"proxies: []\n" +
	"proxy-groups: []\n" +
	"rules:\n" +
	"  - MATCH,DIRECT\n"

// rtMihomoSeedAll — все пять секций Mihomo под управлением.
var rtMihomoSeedAll = []string{"main", "dns", "inbounds", "sniffer", "other"}

func TestRouterCoresMihomoSeedRoundTrip(t *testing.T) {
	routertest.CoreSpecific(t)
	t.Run("hosts в Прочих ключах в прежнем порядке", func(t *testing.T) {
		seeded, err := SeedMihomo([]byte(rtMihomoSeedBasic), configlayer.MihomoPorts{})
		if err != nil {
			t.Fatalf("SeedMihomo: %v", err)
		}
		other := rtMihomoSeedObject(t, seeded["other"])
		if _, ok := other.Get("hosts"); !ok {
			t.Fatalf("hosts не перенесён в «Прочие ключи»: %s", seeded["other"])
		}
		for _, k := range []string{"proxies", "rules"} {
			if _, ok := other.Get(k); ok {
				t.Fatalf("ключ маршрутизации %s попал в «Прочие ключи»", k)
			}
		}
		profile := rtMihomoSeedProfile(t, rtMihomoSeedSections(t, seeded, "other"), configlayer.MihomoPorts{})
		rtMihomoSeedOrdered(t, "hosts в профиле панели", profile,
			"zz.example.test", "aa.example.test", "mm.example.test")
		rtMihomoSeedKernelCheck(t, profile)
	})
	t.Run("большой профиль: ключи маршрутизации не лимитируют перенос", func(t *testing.T) {
		// Правила и узлы подписки выводят текст за 256 КиБ и за 200 000 узлов,
		// но в секции не переносятся и бюджет ключей секций не тратят.
		var b strings.Builder
		b.WriteString(rtMihomoSeedBasic)
		b.WriteString("rule-providers:\n")
		for i := 0; b.Len() < 600<<10; i++ {
			fmt.Fprintf(&b, "  p%d: {type: http, behavior: domain, url: \"https://example.test/%d.yaml\"}\n", i, i)
		}
		seeded, err := SeedMihomo([]byte(b.String()), configlayer.MihomoPorts{})
		if err != nil {
			t.Fatalf("SeedMihomo большого профиля: %v", err)
		}
		other := rtMihomoSeedObject(t, seeded["other"])
		if _, ok := other.Get("hosts"); !ok {
			t.Fatalf("hosts не перенесён из большого профиля: %s", seeded["other"])
		}
		if _, ok := other.Get("rule-providers"); ok {
			t.Fatal("rule-providers попал в «Прочие ключи»")
		}
	})
	t.Run("все ключи по секциям, закреплённое поверх", func(t *testing.T) {
		seeded, err := SeedMihomo([]byte(rtMihomoSeedFull), configlayer.MihomoPorts{Redir: 7100, TProxy: 7101})
		if err != nil {
			t.Fatalf("SeedMihomo: %v", err)
		}
		mainObj := rtMihomoSeedObject(t, seeded["main"])
		for _, k := range []string{"redir-port", "tproxy-port", "routing-mark", "external-controller-unix"} {
			if _, ok := mainObj.Get(k); ok {
				t.Fatalf("в «Основном» не должно быть %s (listeners redir есть, закреплённое ведёт панель)", k)
			}
		}
		if v, _ := mainObj.Get("mixed-port"); string(v) != "7890" {
			t.Fatalf("mixed-port потерян: %s", seeded["main"])
		}
		prof, ok := mainObj.Get("profile")
		if !ok {
			t.Fatalf("подключи profile не перенесены в «Основное»: %s", seeded["main"])
		}
		po := rtMihomoSeedObject(t, prof)
		if _, ok := po.Get("store-selected"); ok {
			t.Fatalf("store-selected перенесён в «Основное»: %s", prof)
		}
		if v, _ := po.Get("store-fake-ip"); string(v) != "true" {
			t.Fatalf("store-fake-ip потерян: %s", prof)
		}

		other := rtMihomoSeedObject(t, seeded["other"])
		if got := strings.Join(other.Keys(), ","); got != "x-common,hosts,ntp,sub-rules,experimental" {
			t.Fatalf("«Прочие ключи»: %s, ждали x-common,hosts,ntp,sub-rules,experimental в порядке профиля", got)
		}

		sections := rtMihomoSeedSections(t, seeded, rtMihomoSeedAll...)
		profile := rtMihomoSeedProfile(t, sections, configlayer.MihomoPorts{Redir: 7100, TProxy: 7101})
		for _, want := range []string{"routing-mark: 255", "external-controller-unix: /opt/var/run/mihomo.sock", "store-selected: true", "store-fake-ip: true"} {
			if !strings.Contains(profile, want) {
				t.Fatalf("в профиле панели нет %q:\n%s", want, profile)
			}
		}
		for _, bad := range []string{"routing-mark: 9", "/tmp/x.sock", "store-selected: false"} {
			if strings.Contains(profile, bad) {
				t.Fatalf("в профиле панели осталось прежнее закреплённое %q:\n%s", bad, profile)
			}
		}
		rtMihomoSeedOrdered(t, "nameserver-policy", profile, "+.zz.example.test", "+.aa.example.test", "+.mm.example.test")
		rtMihomoSeedOrdered(t, "hosts", profile, "\n  zz.example.test: 127.0.0.1", "\n  aa.example.test: 127.0.0.2", "\n  mm.example.test: 127.0.0.3")

		// Ключ слияния раскрыт: listener in-redir получил udp из якоря.
		value, _, err := ParseYAMLText(profile)
		if err != nil {
			t.Fatalf("профиль панели не разбирается: %v", err)
		}
		top := rtMihomoSeedObject(t, value)
		lraw, _ := top.Get("listeners")
		var listeners []map[string]any
		if err := json.Unmarshal(lraw, &listeners); err != nil || len(listeners) != 2 {
			t.Fatalf("listeners профиля панели: %v: %s", err, lraw)
		}
		if listeners[0]["name"] != "in-redir" || listeners[0]["udp"] != true {
			t.Fatalf("listener in-redir не получил udp из якоря: %v", listeners[0])
		}
		if names := MihomoListenerNames(sections); strings.Join(names, ",") != "in-redir,force-proxy" {
			t.Fatalf("MihomoListenerNames: %v", names)
		}
		rtMihomoSeedKernelCheck(t, profile)
	})

	t.Run("нет прежнего профиля: все секции из пресетов", func(t *testing.T) {
		ports := configlayer.MihomoPorts{Redir: 7000, TProxy: 7001}
		seeded, err := SeedMihomo(nil, ports)
		if err != nil {
			t.Fatalf("SeedMihomo(nil): %v", err)
		}
		for _, id := range rtMihomoSeedAll {
			if string(seeded[id]) != string(MihomoPreset(id, ports)) {
				t.Fatalf("секция %s не равна пресету: %s", id, seeded[id])
			}
		}
		if v, _ := rtMihomoSeedObject(t, seeded["main"]).Get("redir-port"); string(v) != "7000" {
			t.Fatalf("redir-port пресета: %s", seeded["main"])
		}
		rtMihomoSeedKernelCheck(t, rtMihomoSeedProfile(t, rtMihomoSeedSections(t, seeded, rtMihomoSeedAll...), ports))
	})

	t.Run("состояние без секций: пять частей из пресетов", func(t *testing.T) {
		profile := rtMihomoSeedProfile(t, configlayer.Sections{}, configlayer.MihomoPorts{})
		for _, want := range []string{"redir-port: 5000", "tproxy-port: 5001", "routing-mark: 255", "store-selected: true", "sniffer:", "dns:"} {
			if !strings.Contains(profile, want) {
				t.Fatalf("в профиле из пресетов нет %q:\n%s", want, profile)
			}
		}
		rtMihomoSeedKernelCheck(t, profile)
	})
	t.Run("проверка", func(t *testing.T) {
		seeded, err := SeedMihomo([]byte(rtMihomoSeedFull), configlayer.MihomoPorts{Redir: 7100, TProxy: 7101})
		if err != nil {
			t.Fatalf("SeedMihomo: %v", err)
		}
		// issues возвращает коды проблем значения секции id.
		issues := func(id string, value json.RawMessage) []string {
			var out []string
			for _, is := range MihomoValueIssues(id, value) {
				out = append(out, is.Code+":"+is.Key)
			}
			return out
		}
		for _, id := range rtMihomoSeedAll {
			if got := issues(id, seeded[id]); len(got) != 0 {
				t.Fatalf("секция %s из переноса даёт проблемы: %v", id, got)
			}
		}
		// with возвращает значение секции с заменой одного ключа.
		with := func(id, key, val string) json.RawMessage {
			o := rtMihomoSeedObject(t, seeded[id])
			o.Set(key, json.RawMessage(val))
			b, err := o.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		wantIssue := func(what string, got []string, want string) {
			t.Helper()
			for _, g := range got {
				if g == want {
					return
				}
			}
			t.Fatalf("%s: ждали %s, получили %v", what, want, got)
		}

		// API по TCP без secret закрыт, с secret — нет, профиль проходит mihomo -t.
		open := with("other", "external-controller", `"0.0.0.0:9090"`)
		wantIssue("external-controller без secret", issues("other", open), "controller_no_secret:external-controller")
		secured := with("other", "secret", `"s"`)
		o := rtMihomoSeedObject(t, secured)
		o.Set("external-controller", json.RawMessage(`"0.0.0.0:9090"`))
		securedRaw, err := o.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		if got := issues("other", securedRaw); len(got) != 0 {
			t.Fatalf("external-controller с secret даёт проблемы: %v", got)
		}

		// CheckMihomo ссылается на секцию черновика и ключ, значения secret нет.
		in := configlayer.Input{Sections: rtMihomoSeedSections(t, map[string]json.RawMessage{"other": open}, "other")}
		bi := CheckMihomo(in, configlayer.InstalledKernels{Mihomo: true})
		if len(bi) != 1 || bi[0].Key != configlayer.SectionMihomoOther || bi[0].Code != configlayer.IssueControllerNoSecret ||
			bi[0].Params["key"] != "external-controller" {
			t.Fatalf("CheckMihomo: %+v", bi)
		}
		if got := CheckMihomo(in, configlayer.InstalledKernels{Xray: true}); len(got) != 0 {
			t.Fatalf("CheckMihomo без Mihomo: %+v", got)
		}

		wantIssue("rules в «Прочих ключах»", issues("other", with("other", "rules", `["MATCH,DIRECT"]`)), "raw_reserved:rules")
		wantIssue("routing-mark в «Основном»", issues("main", with("main", "routing-mark", "9")), "raw_pinned:routing-mark")
		wantIssue("порт вне диапазона", issues("main", with("main", "mixed-port", "70000")), "inbound_port_invalid:mixed-port")
		wantIssue("store-selected false", issues("main", with("main", "profile", `{"store-selected":false}`)), "raw_pinned:profile.store-selected")
		wantIssue("повтор имени listener", issues("inbounds",
			with("inbounds", "listeners", `[{"name":"in-redir","type":"redir","port":7100},{"name":"in-redir","type":"redir","port":7101}]`)),
			"inbound_duplicate:listeners[].name")

		// Профиль с защищённым API проходит ядро; проверка ядра — последней, она
		// пропускает сценарий, если Mihomo на устройстве нет.
		seeded["other"] = securedRaw
		rtMihomoSeedKernelCheck(t, rtMihomoSeedProfile(t, rtMihomoSeedSections(t, seeded, rtMihomoSeedAll...), configlayer.MihomoPorts{}))
	})
	// Сочетания секций, которые через API собирать дольше (G-147-4, D-11): вердикт
	// даёт та же CheckMihomo, что блокирует «Применить». Как подсценарий «проверка»,
	// работает в памяти по секциям из переноса; tls, пустой secret, неуправляемая
	// секция и mihomo -t идут через панель в TestRouterCoresMihomoControllerSecret.
	t.Run("external-controller в любой секции", func(t *testing.T) {
		seeded, err := SeedMihomo([]byte(rtMihomoSeedFull), configlayer.MihomoPorts{Redir: 7100, TProxy: 7101})
		if err != nil {
			t.Fatalf("SeedMihomo: %v", err)
		}
		// edit возвращает копию значений секций с выставленными ключами (сырой JSON).
		type keys map[string]string
		edit := func(set map[string]keys) map[string]json.RawMessage {
			out := map[string]json.RawMessage{}
			for id, raw := range seeded {
				out[id] = raw
			}
			for id, kv := range set {
				o := rtMihomoSeedObject(t, seeded[id])
				for k, v := range kv {
					o.Set(k, json.RawMessage(v))
				}
				b, err := o.MarshalJSON()
				if err != nil {
					t.Fatal(err)
				}
				out[id] = b
			}
			return out
		}
		cases := []struct {
			name string
			set  map[string]keys
			want []string
		}{
			// Адрес не строкой тоже считается заданным.
			{"main: адрес числом", map[string]keys{"main": {"external-controller": `9090`}},
				[]string{"mihomo_main:external-controller"}},
			// Обратное направление к живому secret_in_other_section.
			{"other: контроллер, main: secret", map[string]keys{
				"other": {"external-controller": `"127.0.0.1:9090"`}, "main": {"secret": `"s"`}}, nil},
			{"контроллеры в двух секциях без secret", map[string]keys{
				"main": {"external-controller": `"127.0.0.1:9090"`}, "inbounds": {"external-controller-tls": `"127.0.0.1:9091"`}},
				[]string{"mihomo_main:external-controller", "mihomo_inbounds:external-controller-tls"}},
		}
		for _, c := range cases {
			in := configlayer.Input{Sections: rtMihomoSeedSections(t, edit(c.set), rtMihomoSeedAll...)}
			got := map[string]bool{}
			for _, bi := range CheckMihomo(in, configlayer.InstalledKernels{Mihomo: true}) {
				if bi.Code == configlayer.IssueControllerNoSecret {
					got[bi.Key+":"+bi.Params["key"]] = true
				}
			}
			for _, w := range c.want {
				if !got[w] {
					t.Errorf("CheckMihomo, %s: %s без secret принят", c.name, w)
				}
				delete(got, w)
			}
			for g := range got {
				t.Errorf("CheckMihomo, %s: лишний controller_no_secret %s — secret другой секции не учтён", c.name, g)
			}
		}
	})
	// Ключ слияния в кавычках (T-147-19): перенос оставляет его буквальным ключом
	// «Прочих ключей», проверка его отклоняет, а профиль пишет его в кавычках,
	// поэтому вложенный external-controller в корень не попадает.
	t.Run("ключ слияния в кавычках", func(t *testing.T) {
		seeded, err := SeedMihomo([]byte(rtMihomoSeedMergeKey), configlayer.MihomoPorts{Redir: 7100, TProxy: 7101})
		if err != nil {
			t.Fatalf("SeedMihomo: %v", err)
		}
		other := rtMihomoSeedObject(t, seeded["other"])
		if _, ok := other.Get("<<"); !ok {
			t.Fatal("после переноса в «Прочих ключах» нет ключа «<<»")
		}
		if _, ok := other.Get("external-controller"); ok {
			t.Fatal("после переноса external-controller попал в корень «Прочих ключей» через слияние")
		}

		in := configlayer.Input{Sections: rtMihomoSeedSections(t, seeded, rtMihomoSeedAll...)}
		issues := CheckMihomo(in, configlayer.InstalledKernels{Mihomo: true})
		found := false
		var listed []string
		for _, bi := range issues {
			listed = append(listed, bi.Key+":"+bi.Code+":"+bi.Params["key"])
			if bi.Key == configlayer.SectionMihomoOther && bi.Code == configlayer.IssueRawReserved && bi.Params["key"] == "<<" {
				found = true
			}
		}
		if !found {
			t.Errorf("CheckMihomo не отклонил ключ «<<» в «Прочих ключах»: %v", listed)
		}

		prof := rtMihomoSeedProfile(t, in.Sections, configlayer.MihomoPorts{})
		var top map[string]any
		if err := yaml.Unmarshal([]byte(prof), &top); err != nil {
			t.Fatalf("профиль панели не YAML: %v", err)
		}
		if _, ok := top["<<"]; !ok {
			t.Error("в профиле нет ключа «<<» в кавычках")
		}
		if _, ok := top["external-controller"]; ok {
			t.Error("в профиле external-controller попал в корень через «<<» без кавычек")
		}
		rtMihomoSeedKernelCheck(t, prof)
	})
	t.Run("sniffer/dns: очистка ссылок rule-set без rule-providers", func(t *testing.T) {
		const zkeenLike = "mode: rule\n" +
			"dns:\n" +
			"  enable: true\n" +
			"  nameserver:\n" +
			"    - 1.1.1.1\n" +
			"  fake-ip-filter:\n" +
			"    - rule-set:private_domains\n" +
			"    - \"+.lan\"\n" +
			"  nameserver-policy:\n" +
			"    \"rule-set:cn_domains\": 223.5.5.5\n" +
			"    \"rule-set:corp_domains,+.corp.test\": 10.0.0.1\n" +
			"  proxy-server-nameserver-policy:\n" +
			"    \"RULE-SET:only_set\": 8.8.8.8\n" +
			"sniffer:\n" +
			"  enable: true\n" +
			"  sniff:\n" +
			"    TLS:\n" +
			"      ports: [443]\n" +
			"  skip-dst-address:\n" +
			"    - rule-set:telegram@ipcidr\n" +
			"    - 192.168.0.0/16\n" +
			"  skip-src-address:\n" +
			"    - RULE-SET:local@ipcidr\n" +
			"  force-domain:\n" +
			"    - rule-set:custom_force\n" +
			"    - \"+.example.test\"\n" +
			"  skip-domain:\n" +
			"    - \"  Rule-Set:custom_skip \"\n" +
			"rule-providers:\n" +
			"  telegram@ipcidr:\n" +
			"    type: file\n" +
			"    behavior: ipcidr\n" +
			"    path: ./telegram.yaml\n" +
			"proxies: []\n" +
			"rules:\n" +
			"  - MATCH,DIRECT\n"
		seeded, err := SeedMihomo([]byte(zkeenLike), configlayer.MihomoPorts{})
		if err != nil {
			t.Fatalf("SeedMihomo zkeen-like: %v", err)
		}
		sn := rtMihomoSeedObject(t, seeded["sniffer"])
		dstRaw, ok := sn.Get("skip-dst-address")
		if !ok {
			t.Fatalf("skip-dst-address пропал целиком, хотя остался 192.168.0.0/16: %s", seeded["sniffer"])
		}
		var dst []string
		if err := json.Unmarshal(dstRaw, &dst); err != nil || len(dst) != 1 || dst[0] != "192.168.0.0/16" {
			t.Fatalf("skip-dst-address: %s, ожидался [\"192.168.0.0/16\"]", dstRaw)
		}
		if _, ok := sn.Get("skip-src-address"); ok {
			t.Fatalf("опустевший skip-src-address остался в sniffer: %s", seeded["sniffer"])
		}
		forceRaw, ok := sn.Get("force-domain")
		if !ok {
			t.Fatalf("force-domain пропал целиком, хотя остался +.example.test: %s", seeded["sniffer"])
		}
		var force []string
		if err := json.Unmarshal(forceRaw, &force); err != nil || len(force) != 1 || force[0] != "+.example.test" {
			t.Fatalf("force-domain: %s, ожидался [\"+.example.test\"]", forceRaw)
		}
		if _, ok := sn.Get("skip-domain"); ok {
			t.Fatalf("опустевший skip-domain остался в sniffer: %s", seeded["sniffer"])
		}
		dnsObj := rtMihomoSeedObject(t, seeded["dns"])
		if _, ok := dnsObj.Get("proxy-server-nameserver-policy"); ok {
			t.Fatalf("опустевший proxy-server-nameserver-policy остался в dns: %s", seeded["dns"])
		}
		polRaw, ok := dnsObj.Get("nameserver-policy")
		if !ok {
			t.Fatalf("nameserver-policy пропал целиком, хотя остался +.corp.test: %s", seeded["dns"])
		}
		polObj := rtMihomoSeedObject(t, polRaw)
		if _, ok := polObj.Get("+.corp.test"); !ok || polObj.Len() != 1 {
			t.Fatalf("nameserver-policy очищен некорректно: %s", polRaw)
		}
		prof := rtMihomoSeedProfile(t, rtMihomoSeedSections(t, seeded, rtMihomoSeedAll...), configlayer.MihomoPorts{})
		if strings.Contains(strings.ToLower(prof), "rule-set:") {
			t.Fatalf("в собранном профиле осталась ссылка rule-set:\n%s", prof)
		}
		rtMihomoSeedKernelCheck(t, prof)
	})

	// KRN2-04: inbound_lan_no_auth, сохранение allow-lan: false в SeedMihomo,
	// tun.dns-mode и dns.fake-ip-disable-mapping.
	t.Run("krn2_04_inbound_lan_no_auth_and_mihomo_fields", func(t *testing.T) {
		// 1. SeedMihomo на профиле с mixed-port без allow-lan сохраняет allow-lan: false.
		const loopbackProfile = "mode: rule\nmixed-port: 7890\nproxies: []\nrules:\n  - MATCH,DIRECT\n"
		seededLoop, err := SeedMihomo([]byte(loopbackProfile), configlayer.MihomoPorts{})
		if err != nil {
			t.Fatalf("SeedMihomo loopback: %v", err)
		}
		mainLoop := rtMihomoSeedObject(t, seededLoop["main"])
		if v, ok := mainLoop.Get("allow-lan"); !ok || string(v) != "false" {
			t.Fatalf("SeedMihomo не сохранил allow-lan: false для mixed-port без allow-lan: %s", seededLoop["main"])
		}
		if issues := CheckMihomo(configlayer.Input{Sections: rtMihomoSeedSections(t, seededLoop, rtMihomoSeedAll...)}, configlayer.InstalledKernels{Mihomo: true}); len(issues) != 0 {
			t.Fatalf("CheckMihomo для allow-lan: false + mixed-port дал ошибки: %+v", issues)
		}

		// 2. Save (MihomoValueIssues) поля mixed-port в черновик проходит без блокировки,
		// а CheckMihomo блокирует allow-lan: true + mixed-port > 0 без authentication
		// и LAN listeners[] без users/authentication.
		draftMain := json.RawMessage(`{"allow-lan":true,"mixed-port":7890}`)
		if valIssues := MihomoValueIssues("main", draftMain); len(valIssues) != 0 {
			t.Fatalf("MihomoValueIssues(main) для черновика mixed-port: %+v", valIssues)
		}
		checkNoAuth := CheckMihomo(configlayer.Input{
			Sections: rtMihomoSeedSections(t, map[string]json.RawMessage{"main": draftMain}, "main"),
		}, configlayer.InstalledKernels{Mihomo: true})
		if len(checkNoAuth) != 1 || checkNoAuth[0].Code != configlayer.IssueInboundLANNoAuth || checkNoAuth[0].Params["key"] != "mixed-port" {
			t.Fatalf("CheckMihomo allow-lan+mixed-port без auth: %+v", checkNoAuth)
		}

		// С authentication в другой секции (other) -> 0 проблем.
		checkWithAuth := CheckMihomo(configlayer.Input{
			Sections: rtMihomoSeedSections(t, map[string]json.RawMessage{
				"main":  draftMain,
				"other": json.RawMessage(`{"authentication":["u:p"]}`),
			}, "main", "other"),
		}, configlayer.InstalledKernels{Mihomo: true})
		if len(checkWithAuth) != 0 {
			t.Fatalf("CheckMihomo с authentication в other: %+v", checkWithAuth)
		}
		// skip-auth-prefixes вне loopback отключает authentication для LAN -> inbound_lan_no_auth.
		checkSkipAuth := CheckMihomo(configlayer.Input{
			Sections: rtMihomoSeedSections(t, map[string]json.RawMessage{
				"main":  draftMain,
				"other": json.RawMessage(`{"authentication":["u:p"],"skip-auth-prefixes":["0.0.0.0/0"]}`),
			}, "main", "other"),
		}, configlayer.InstalledKernels{Mihomo: true})
		if len(checkSkipAuth) != 1 || checkSkipAuth[0].Code != configlayer.IssueInboundLANNoAuth {
			t.Fatalf("CheckMihomo skip-auth-prefixes 0.0.0.0/0 не отклонён: %+v", checkSkipAuth)
		}

		// LAN listener (socks/http/mixed) без собственного users (даже при наличии корневого authentication) -> inbound_lan_no_auth.
		lanInbounds := json.RawMessage(`{"listeners":[{"name":"lan-socks","type":"socks","port":1080,"listen":"0.0.0.0"}]}`)
		checkLanListener := CheckMihomo(configlayer.Input{
			Sections: rtMihomoSeedSections(t, map[string]json.RawMessage{
				"inbounds": lanInbounds,
				"other":    json.RawMessage(`{"authentication":["u:p"]}`),
			}, "inbounds", "other"),
		}, configlayer.InstalledKernels{Mihomo: true})
		if len(checkLanListener) != 1 || checkLanListener[0].Code != configlayer.IssueInboundLANNoAuth {
			t.Fatalf("CheckMihomo LAN listener без собственного users: %+v", checkLanListener)
		}
		// Loopback listener и LAN listener с users -> 0 проблем.
		okListeners := json.RawMessage(`{"listeners":[{"name":"loop-socks","type":"socks","port":1080,"listen":"127.0.0.1"},{"name":"lan-mixed","type":"mixed","port":1081,"listen":"0.0.0.0","users":[{"username":"u","password":"p"}]}]}`)
		if got := CheckMihomo(configlayer.Input{
			Sections: rtMihomoSeedSections(t, map[string]json.RawMessage{"inbounds": okListeners}, "inbounds"),
		}, configlayer.InstalledKernels{Mihomo: true}); len(got) != 0 {
			t.Fatalf("CheckMihomo loopback + LAN listener с users: %+v", got)
		}

		// 3. tun.dns-mode и dns.fake-ip-disable-mapping.
		for _, mode := range []string{"disabled", "native", "hijack", ""} {
			if got := MihomoValueIssues("inbounds", json.RawMessage(`{"tun":{"enable":true,"dns-mode":"`+mode+`"}}`)); len(got) != 0 {
				t.Errorf("tun.dns-mode=%q отклонён: %+v", mode, got)
			}
		}
		badTun := MihomoValueIssues("inbounds", json.RawMessage(`{"tun":{"enable":true,"dns-mode":"bogus"}}`))
		if len(badTun) != 1 || badTun[0].Key != "tun.dns-mode" || badTun[0].Code != configlayer.IssueCoreSectionInvalid {
			t.Errorf("tun.dns-mode=bogus: %+v", badTun)
		}

		for _, rawBool := range []string{"true", "false"} {
			if got := MihomoValueIssues("dns", json.RawMessage(`{"enable":true,"fake-ip-disable-mapping":`+rawBool+`}`)); len(got) != 0 {
				t.Errorf("fake-ip-disable-mapping=%s отклонён: %+v", rawBool, got)
			}
		}
		badFake := MihomoValueIssues("dns", json.RawMessage(`{"enable":true,"fake-ip-disable-mapping":"yes"}`))
		if len(badFake) != 1 || badFake[0].Key != "fake-ip-disable-mapping" || badFake[0].Code != configlayer.IssueCoreSectionInvalid {
			t.Errorf("fake-ip-disable-mapping=\"yes\": %+v", badFake)
		}
	})
}

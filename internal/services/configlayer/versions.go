package configlayer

import (
	"regexp"
	"strconv"
	"strings"
)

// Минимальные версии ядер и XKeen (D-20). Единственное место в Go, где они
// объявлены; UI номера не сравнивает, а получает готовые статусы от API.
// Источник — 143-FINDINGS «Минимальные версии (SPK-02)».
const (
	MinXrayVersion   = "1.8.13"
	MinMihomoVersion = "1.18.4"
	MinXKeenVersion  = "2.0"
)

// Имена ядер в таблице порогов и во входе KernelVersionViews.
const (
	kernelXKeen  = "xkeen"
	kernelXray   = "xray"
	kernelMihomo = "mihomo"
)

// Feature — функция модели слоя, у которой есть порог версии ядра.
type Feature string

const (
	FeatureXrayOutboundsTail Feature = "xray_outbounds_tail"
	// FeatureXrayAutoGroup — авто-группа Xray (balancer с leastPing/leastLoad).
	// Порог 1.8.10 (D-42, 146): у каждого balancer панели есть fallbackTag
	// xcp-block, а fallbackTag появился в 1.8.10; общий минимум MinXrayVersion
	// не меняется.
	FeatureXrayAutoGroup     Feature = "xray_auto_group"
	FeatureXrayFallbackGroup Feature = "xray_fallback_group"
	FeatureXrayHotSwapAPI    Feature = "xray_hot_swap_api"
	// FeatureXrayListOutbounds — сверка исходящих после горячей замены через
	// xray api lso (143 «Минимальные версии»).
	FeatureXrayListOutbounds Feature = "xray_list_outbounds"
	// FeatureXraySpeedtest — продуктовый active-core speedtest через постоянный
	// loopback-слот xcp-spd-in -> xcp-spd-out и горячую подмену rmo/ado.
	FeatureXraySpeedtest        Feature = "xray_speedtest"
	FeatureMihomoUnixSocket     Feature = "mihomo_unix_socket"
	FeatureMihomoInlineProvider Feature = "mihomo_inline_provider"
	// FeatureMihomoSpeedtest — продуктовый active-core speedtest Mihomo через
	// loopback-слушатель xcp-spd-in -> скрытую группу xcp-spd-grp.
	FeatureMihomoSpeedtest      Feature = "mihomo_speedtest"
	FeatureXKeenManagedInbounds Feature = "xkeen_managed_inbounds"
	// FeatureXKeenUserGeodata — пользовательские geodata (`xkeen -ug` с файлами
	// пользователя): порог XKeen 2.0.1.
	FeatureXKeenUserGeodata Feature = "xkeen_user_geodata"
	// FeatureMihomoGroups — группы Mihomo, которые строит панель. Порог 1.19.27
	// (D-45, 146): у каждой группы панели задан empty-fallback: REJECT — пустая
	// группа не уходит в DIRECT; общий минимум MinMihomoVersion не меняется.
	FeatureMihomoGroups Feature = "mihomo_groups"

	// Функции узлов (145, D-21). Пороги — по релизам ядер.
	FeatureXrayXHTTP Feature = "xray_xhttp"
	// FeatureXrayFinalmask — слой маскировки streamSettings.finalmask (в Xray 26.2.6+
	// удалены kcpSettings.header и kcpSettings.seed, вместо них finalmask.udp).
	FeatureXrayFinalmask Feature = "xray_finalmask"
	// FeatureXrayMKCPLegacy — объединённый тип finalmask.udp «mkcp-legacy» с полями
	// header и value (Xray >= 26.6.22).
	FeatureXrayMKCPLegacy Feature = "xray_mkcp_legacy"
	// FeatureXraySessionIDFields — поля sessionID транспорта xhttp. Порог взят по
	// истории коммитов Xray и не бисектован (A9): проверка на роутере в 145-16.
	FeatureXraySessionIDFields Feature = "xray_xhttp_session_id"
	// FeatureXrayHysteria2 — нативная поддержка исходящего Hysteria2 в Xray-core >= 26.11.9.
	FeatureXrayHysteria2    Feature = "xray_hysteria2"
	FeatureMihomoXHTTP      Feature = "mihomo_xhttp"
	FeatureMihomoXHTTPReuse Feature = "mihomo_xhttp_reuse"
	FeatureMihomoAWG        Feature = "mihomo_awg"
	FeatureMihomoAWG15      Feature = "mihomo_awg_15"
	FeatureMihomoAWG20      Feature = "mihomo_awg_20"
	FeatureMihomoAWG3       Feature = "mihomo_awg_3"
	// FeatureMihomoAnyTLS — поддержка исходящего AnyTLS в Mihomo >= 1.19.15.
	FeatureMihomoAnyTLS Feature = "mihomo_anytls"
)

// featureThreshold — ядро, к которому относится функция, и первая версия,
// на которой она работает.
type featureThreshold struct {
	kernel string
	min    string
}

// featureThresholds — таблица «функция → ядро → порог». Источник —
// 143-FINDINGS «Минимальные версии (SPK-02)». Пометки у конкретных функций
// появляются в фазах, где появляются сами функции (D-07 из 143).
// «Применить» из-за версии не блокируется (D-20): таблица только сообщает,
// что функция недоступна или не определена.
var featureThresholds = map[Feature]featureThreshold{
	FeatureXrayOutboundsTail:    {kernelXray, "1.8.6"},
	FeatureXrayAutoGroup:        {kernelXray, "1.8.10"},
	FeatureXrayFallbackGroup:    {kernelXray, "1.8.10"},
	FeatureXrayHotSwapAPI:       {kernelXray, "1.8.13"},
	FeatureXrayListOutbounds:    {kernelXray, "25.6.7"},
	FeatureXraySpeedtest:        {kernelXray, "26.11.9"},
	FeatureMihomoUnixSocket:     {kernelMihomo, "1.18.4"},
	FeatureMihomoInlineProvider: {kernelMihomo, "1.19.1"},
	FeatureMihomoSpeedtest:      {kernelMihomo, "1.19.31"},
	FeatureXKeenManagedInbounds: {kernelXKeen, "2.0"},
	FeatureXKeenUserGeodata:     {kernelXKeen, "2.0.1"},
	FeatureMihomoGroups:         {kernelMihomo, "1.19.27"},

	FeatureXrayXHTTP:           {kernelXray, "24.11.21"},
	FeatureXrayFinalmask:       {kernelXray, "26.2.6"},
	FeatureXrayMKCPLegacy:      {kernelXray, "26.6.22"},
	FeatureXraySessionIDFields: {kernelXray, "26.6.22"},
	FeatureXrayHysteria2:       {kernelXray, "26.11.9"},
	FeatureMihomoXHTTP:         {kernelMihomo, "1.19.22"},
	FeatureMihomoXHTTPReuse:    {kernelMihomo, "1.19.23"},
	FeatureMihomoAWG:           {kernelMihomo, "1.18.9"},
	FeatureMihomoAWG15:         {kernelMihomo, "1.19.13"},
	FeatureMihomoAWG20:         {kernelMihomo, "1.19.14"},
	FeatureMihomoAWG3:          {kernelMihomo, "1.19.30"},
	FeatureMihomoAnyTLS:        {kernelMihomo, "1.19.15"},
}

// FeatureMinVersion — минимальная версия ядра, на которой работает функция;
// неизвестная функция — пустая строка.
func FeatureMinVersion(f Feature) string {
	return featureThresholds[f].min
}

// Version — числовая версия ядра.
type Version struct {
	Major, Minor, Patch int
}

// VersionStatus — результат разбора строки версии.
type VersionStatus string

const (
	VersionOK           VersionStatus = "ok"
	VersionUndetermined VersionStatus = "undetermined"
)

// Availability — доступность функции на установленной версии ядра.
type Availability string

const (
	Available    Availability = "available"
	Unavailable  Availability = "unavailable"
	Undetermined Availability = "undetermined"
)

// versionRe берёт числа с начала строки: хвост вроде " Beta" отбрасывается,
// отсутствующая патч-часть читается как 0 («2.0» → 2.0.0).
var versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.(\d+))?`)

// xkeenPrefixRe снимает ведущий префикс «XKeen » / «Версия XKeen » / «Version XKeen »
// из вывода `xkeen -v` (например, «XKeen 2.2 Stable» → «2.2 Stable»).
var xkeenPrefixRe = regexp.MustCompile(`(?i)^(?:(?:Версия|Version)\s+)?XKeen\s+`)

// ParseKernelVersion разбирает сырую строку версии. Пустая строка, Alpha-сборка
// Mihomo («alpha-<хэш>») и всё нераспознанное («unknown», «error») дают
// VersionUndetermined: такая версия не сравнивается с релизными номерами и
// не должна выключать функции ложно (T-144-05).
func ParseKernelVersion(raw string) (Version, VersionStatus) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(strings.ToLower(s), "alpha") {
		return Version{}, VersionUndetermined
	}
	s = strings.TrimSpace(xkeenPrefixRe.ReplaceAllString(s, ""))
	if s == "" || strings.HasPrefix(strings.ToLower(s), "alpha") {
		return Version{}, VersionUndetermined
	}
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		return Version{}, VersionUndetermined
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	patch := 0
	var err3 error
	if m[3] != "" {
		patch, err3 = strconv.Atoi(m[3])
	}
	if err1 != nil || err2 != nil || err3 != nil {
		return Version{}, VersionUndetermined
	}
	return Version{Major: major, Minor: minor, Patch: patch}, VersionOK
}

// CompareVersions сравнивает версии по трём числам: -1, 0 или 1.
func CompareVersions(a, b Version) int {
	switch {
	case a.Major != b.Major:
		return cmpInt(a.Major, b.Major)
	case a.Minor != b.Minor:
		return cmpInt(a.Minor, b.Minor)
	default:
		return cmpInt(a.Patch, b.Patch)
	}
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// mustParseConst разбирает константу-порог из таблицы; константы заданы в
// этом файле и всегда разбираются.
func mustParseConst(raw string) Version {
	v, st := ParseKernelVersion(raw)
	if st != VersionOK {
		panic("configlayer: неразбираемая константа версии " + raw)
	}
	return v
}

// FeatureAvailable отвечает, доступна ли функция на версии ядра. Неизвестная
// функция или ядро, не совпадающее с ядром функции, — unavailable; версия не
// определена — undetermined.
func FeatureAvailable(kernel, rawVersion string, f Feature) Availability {
	th, ok := featureThresholds[f]
	if !ok || th.kernel != kernel {
		return Unavailable
	}
	v, st := ParseKernelVersion(rawVersion)
	if st != VersionOK {
		return Undetermined
	}
	if CompareVersions(v, mustParseConst(th.min)) < 0 {
		return Unavailable
	}
	return Available
}

// KernelVersionInput — сырые данные об одном ядре от кэшей KernelService и
// XKeenStatusCache.
type KernelVersionInput struct {
	Name      string
	Installed bool
	Version   string
}

// KernelVersionView — строка версий для каркаса раздела.
type KernelVersionView struct {
	Name       string `json:"name"`
	Installed  bool   `json:"installed"`
	Version    string `json:"version"`
	Status     string `json:"status"`
	MinVersion string `json:"min_version"`
}

// Статусы строки версий ядра в KernelVersionView.Status.
const (
	statusOK           = "ok"
	statusBelowMin     = "below_min"
	statusUndetermined = "undetermined"
	statusNotInstalled = "not_installed"
)

// kernelOrder — фиксированный порядок строк версий в каркасе раздела.
var kernelOrder = []string{kernelXKeen, kernelXray, kernelMihomo}

// kernelMinVersion возвращает минимальную версию ядра (D-20).
func kernelMinVersion(kernel string) string {
	switch kernel {
	case kernelXKeen:
		return MinXKeenVersion
	case kernelXray:
		return MinXrayVersion
	case kernelMihomo:
		return MinMihomoVersion
	}
	return ""
}

// KernelVersionViews формирует три строки версий — xkeen, xray, mihomo —
// строго в этом порядке. Ядро, которого нет во входе или у которого
// Installed=false, получает not_installed; нераспознанная версия (Alpha,
// unknown, error) — undetermined; ниже минимума — below_min; иначе ok.
// Version отдаётся сырой строкой без изменений.
func KernelVersionViews(inputs []KernelVersionInput) []KernelVersionView {
	byName := make(map[string]KernelVersionInput, len(inputs))
	for _, in := range inputs {
		byName[in.Name] = in
	}
	views := make([]KernelVersionView, 0, len(kernelOrder))
	for _, name := range kernelOrder {
		in, found := byName[name]
		view := KernelVersionView{
			Name:       name,
			Installed:  found && in.Installed,
			Version:    in.Version,
			MinVersion: kernelMinVersion(name),
		}
		switch {
		case !view.Installed:
			view.Status = statusNotInstalled
		default:
			v, st := ParseKernelVersion(in.Version)
			switch {
			case st != VersionOK:
				view.Status = statusUndetermined
			case CompareVersions(v, mustParseConst(view.MinVersion)) < 0:
				view.Status = statusBelowMin
			default:
				view.Status = statusOK
			}
		}
		views = append(views, view)
	}
	return views
}

// FeatureMap возвращает доступность каждой функции из таблицы порогов.
// Версия берётся из входа соответствующего ядра; ядро не установлено или
// отсутствует во входе — unavailable.
func FeatureMap(inputs []KernelVersionInput) map[Feature]Availability {
	byName := make(map[string]KernelVersionInput, len(inputs))
	for _, in := range inputs {
		byName[in.Name] = in
	}
	result := make(map[Feature]Availability, len(featureThresholds))
	for f, th := range featureThresholds {
		in, found := byName[th.kernel]
		if !found || !in.Installed {
			result[f] = Unavailable
			continue
		}
		result[f] = FeatureAvailable(th.kernel, in.Version, f)
	}
	return result
}

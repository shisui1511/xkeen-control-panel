package nodes

import (
	"sort"
	"strings"
)

// Коды ошибок ввода и ответа провайдера (D-32). Список совпадает с
// frontend/src/lib/sourceErrorCodes.json.
const (
	CodeHTMLResponse           = "html_response"
	CodeHTTPAuth               = "http_auth"
	CodeAllStubs               = "all_stubs"
	CodeEmptyResponse          = "empty_response"
	CodeExpired                = "expired"
	CodeDNSFailed              = "dns_failed"
	CodeTimeout                = "timeout"
	CodeTLSError               = "tls_error"
	CodeSSRFBlocked            = "ssrf_blocked"
	CodeUnreachableDirect      = "unreachable_direct"
	CodeServerError            = "server_error"
	CodeUnknownScheme          = "unknown_scheme"
	CodeBadBase64              = "bad_base64"
	CodeYAMLError              = "yaml_error"
	CodeJSONError              = "json_error"
	CodeFullKernelConfig       = "full_kernel_config"
	CodeWGMissingKey           = "wg_missing_key"
	CodeInvalidURL             = "invalid_url"
	CodeTooLarge               = "too_large"
	CodeTooManyURLs            = "too_many_urls"
	CodeDupSubscription        = "dup_subscription"
	CodeUnrecognized           = "unrecognized"
	CodeEditSingleNode         = "edit_single_node"
	CodeTUICXray               = "tuic_xray"
	CodeNeedsMihomo            = "needs_mihomo"
	CodeNeedsXray              = "needs_xray"
	CodeAWGXray                = "awg_xray"
	CodeHysteria2Xray          = "hysteria2_xray"
	CodeSSPluginXray           = "ss_plugin_xray"
	CodeXrayNoHTTPTransport    = "xray_no_http_transport"
	CodeXrayNoInsecure         = "xray_no_insecure"
	CodeXrayForbiddenKey       = "xray_forbidden_key"
	CodeXHTTPUnknownField      = "xhttp_unknown_field"
	CodeXHTTPDownloadSettings  = "xhttp_download_settings"
	CodeXHTTPBadMode           = "xhttp_bad_mode"
	CodeUnsupportedType        = "unsupported_type"
	CodeKCPMihomo              = "kcp_mihomo"
	CodeFinalmaskMihomo        = "finalmask_mihomo"
	CodeRealityNoPublicKey     = "reality_no_public_key"
	CodeStub                   = "stub"
	CodeNoteUDPDropped         = "note_udp_dropped"
	CodeNoteSpiderXDropped     = "note_spiderx_dropped"
	CodeNotePacketEncDropped   = "note_packet_encoding_dropped"
	CodeNoteChainRemoved       = "note_chain_removed"
	CodeNoteFingerprintDropped = "note_fingerprint_dropped"
	// CodePinNotExpressible — проверка сертификата отключена, а заданное
	// закрепление ядро не выражает: без отказа ядро доверяло бы любому серверу.
	CodePinNotExpressible = "pin_not_expressible"
	// CodeNotePinDropped — примечание уровня B: закрепление не перенесено в ядро,
	// оно проверяет сертификат цепочкой доверия.
	CodeNotePinDropped = "note_pin_dropped"
	// CodeAWGV3Conflict — несовместимая комбинация параметров AmneziaWG 3 и 1.5
	// (version: 3 или v3-поля вместе с j1..j3/itime, либо version: 1.x/2.x с v3-полями).
	CodeAWGV3Conflict = "awg_v3_conflict"
	// CodeVPNUnsupportedContainer — контейнер vpn:// / .vpn содержит только
	// неподдерживаемые службами роутера протоколы.
	CodeVPNUnsupportedContainer = "vpn_unsupported_container"
	// CodeVPNMissingClientConfig — в контейнере vpn:// / .vpn отсутствует
	// клиентская конфигурация с ключами (админ- или серверный шаблон).
	CodeVPNMissingClientConfig = "vpn_missing_client_config"
	// CodeVPNLegacyAPIV1EOL — устаревший формат облачного профиля API v1.
	CodeVPNLegacyAPIV1EOL = "vpn_legacy_api_v1_eol"
	// CodeVPNCloudActivationRequired — облачный токен без активированной конфигурации
	// и без открытой конечной точки API.
	CodeVPNCloudActivationRequired = "vpn_cloud_activation_required"
	// CodeCaptchaRequired — конечная точка выдачи конфигурации потребовала CAPTCHA.
	CodeCaptchaRequired = "captcha_required"
	// CodeAnyTLSXray — протокол AnyTLS поддерживается только в ядре Mihomo.
	CodeAnyTLSXray = "anytls_xray"
	// CodeXrayRemovedXTLS — удалённый в Xray 26.x режим security: "xtls" / xtlsSettings.
	CodeXrayRemovedXTLS = "xray_removed_xtls"
	// CodeSSRRemoved — устаревшие схемы ShadowsocksR (ssr:// / ssd://).
	CodeSSRRemoved = "ssr_removed"
	// CodeSSCipherRemoved — удалённый или неподдерживаемый шифр Shadowsocks.
	CodeSSCipherRemoved = "ss_cipher_removed"
	// CodeNoteXrayDeprecatedTransport — примечание уровня B: транспорт объявлен
	// устаревшим в Xray 26.x в пользу XHTTP.
	CodeNoteXrayDeprecatedTransport = "note_xray_deprecated_transport"
	// CodeNoteVMessAlterID — примечание уровня B: VMess alterId > 0 устарел.
	CodeNoteVMessAlterID = "note_vmess_alterid"
)

// SourceError — ошибка ввода или ответа провайдера; уходит клиенту как есть.
type SourceError struct {
	Code       string            `json:"code"`
	Params     map[string]string `json:"params,omitempty"`
	HTTPStatus int               `json:"http_status,omitempty"`
	Line       int               `json:"line,omitempty"`
	Fragment   string            `json:"fragment,omitempty"`
	Detail     string            `json:"detail,omitempty"`
}

// Error возвращает код и параметры. Detail и Fragment в текст не попадают:
// они могут нести данные ввода.
func (e *SourceError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Params) == 0 {
		return e.Code
	}
	keys := make([]string, 0, len(e.Params))
	for k := range e.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(e.Code)
	b.WriteString(" (")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(e.Params[k])
	}
	b.WriteByte(')')
	return b.String()
}

// NewError собирает ошибку с параметрами из пар ключ-значение.
func NewError(code string, kv ...string) *SourceError {
	e := &SourceError{Code: code}
	for i := 0; i+1 < len(kv); i += 2 {
		if e.Params == nil {
			e.Params = make(map[string]string, len(kv)/2)
		}
		e.Params[kv[i]] = kv[i+1]
	}
	return e
}

// AllCodes — отсортированный список всех кодов (ошибки и примечания).
func AllCodes() []string {
	out := []string{
		CodeHTMLResponse, CodeHTTPAuth, CodeAllStubs, CodeEmptyResponse, CodeExpired,
		CodeDNSFailed, CodeTimeout, CodeTLSError, CodeSSRFBlocked, CodeUnreachableDirect,
		CodeServerError, CodeUnknownScheme, CodeBadBase64, CodeYAMLError, CodeJSONError,
		CodeFullKernelConfig, CodeWGMissingKey, CodeInvalidURL, CodeTooLarge, CodeTooManyURLs,
		CodeDupSubscription,
		CodeUnrecognized, CodeEditSingleNode, CodeTUICXray, CodeNeedsMihomo, CodeNeedsXray,
		CodeAWGXray, CodeHysteria2Xray, CodeSSPluginXray, CodeXrayNoHTTPTransport,
		CodeXrayNoInsecure, CodeXrayForbiddenKey, CodeXHTTPUnknownField,
		CodeXHTTPDownloadSettings, CodeXHTTPBadMode, CodeUnsupportedType, CodeKCPMihomo,
		CodeFinalmaskMihomo, CodeRealityNoPublicKey,
		CodeStub, CodeNoteUDPDropped, CodeNoteSpiderXDropped, CodeNotePacketEncDropped,
		CodeNoteChainRemoved, CodeNoteFingerprintDropped, CodePinNotExpressible, CodeNotePinDropped,
		CodeAWGV3Conflict, CodeVPNUnsupportedContainer, CodeVPNMissingClientConfig,
		CodeVPNLegacyAPIV1EOL, CodeVPNCloudActivationRequired, CodeCaptchaRequired,
		CodeAnyTLSXray, CodeXrayRemovedXTLS, CodeSSRRemoved, CodeSSCipherRemoved,
		CodeNoteXrayDeprecatedTransport, CodeNoteVMessAlterID,
	}
	sort.Strings(out)
	return out
}

package nodes

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Распознаватель ввода поля «Добавить» (SRC-01, D-10…D-14): вставка и файлы
// превращаются в список URL подписок, узлы «Моих узлов» и ошибки строк с кодами
// D-32. Сеть не трогается: запрос подписки по URL делает сервис источников.

// Пределы ввода (T-145-09). Каждый URL подписки стоит до двух сетевых запросов.
const (
	// MaxInputBytes — предел суммарного размера вставки и файлов.
	MaxInputBytes = 1 << 20
	// MaxInputLines — предел суммарного числа строк вставки и файлов.
	MaxInputLines = 5000
	// MaxURLs — предел числа URL подписок в одном вводе.
	MaxURLs = 10
	// MaxFragment — предел длины фрагмента в ошибке строки (в символах).
	MaxFragment = 80
)

// maxFileName — предел длины имени файла в ошибках (в символах).
const maxFileName = 80

// File — файл, выбранный пользователем: имя и текст.
type File struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// Input — ввод поля «Добавить»: вставленный текст и выбранные файлы.
type Input struct {
	Text  string `json:"text"`
	Files []File `json:"files,omitempty"`
}

// URLItem — адрес подписки из ввода. Line — номер строки (с 1) в тексте или файле.
type URLItem struct {
	Line  int             `json:"line"`
	File  string          `json:"file,omitempty"`
	URL   string          `json:"url"`
	Cloud *CloudAPIConfig `json:"cloud,omitempty"`
}

// LineError — ошибка строки или документа: Line == 0, если номер неизвестен.
// Fragment — не длиннее MaxFragment символов, без userinfo, запроса и секретов.
type LineError struct {
	Line     int          `json:"line"`
	File     string       `json:"file,omitempty"`
	Fragment string       `json:"fragment,omitempty"`
	Err      *SourceError `json:"error"`
}

// Recognition — итог распознавания. NodesOnly — из полного конфига ядра взяты
// только узлы (D-12). Collapsed — сколько узлов-дублей схлопнуто (D-14).
type Recognition struct {
	URLs      []URLItem   `json:"urls"`
	Nodes     []Node      `json:"nodes"`
	Errors    []LineError `json:"errors"`
	NodesOnly bool        `json:"nodes_only"`
	Collapsed int         `json:"collapsed"`
}

var (
	// base64LineRE — строка, похожая на блок base64 (подписка, свёрнутая в одну строку).
	base64LineRE = regexp.MustCompile(`^[A-Za-z0-9+/_=-]{16,}$`)
	// wgHeaderRE — заголовок секции INI.
	wgHeaderRE = regexp.MustCompile(`^\[[^\]\[]+\]$`)
	// iniKeyRE — строка «ключ = значение» INI (включая ключи с дефисами вроде ip-stack, header-protection-key).
	iniKeyRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*\s*=\s*[^=\s]`)
	// yamlListRE — первая строка YAML-списка прокси.
	yamlListRE = regexp.MustCompile(`^-\s+["']?(?:name|type|server)["']?\s*:`)
	// yamlProxyKeyRE — первая строка YAML с одним прокси-картой.
	yamlProxyKeyRE = regexp.MustCompile(`^["']?(?:name|type)["']?\s*:`)
	yamlTypeRE     = regexp.MustCompile(`(?m)^type\s*:`)
	yamlServerRE   = regexp.MustCompile(`(?m)^server\s*:`)
	// yamlClashKeyRE — верхние ключи Clash-конфига: документ разбирает ParseClash.
	yamlClashKeyRE = regexp.MustCompile(`(?m)^(?:proxy-groups|proxy-providers|rules|mixed-port|allow-lan)\s*:`)
	schemeRE       = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)
	shortLocCodeRE = regexp.MustCompile(`^[A-Za-z]{2,3}(?:[-_][A-Za-z0-9]{1,8})?$`)
)

// genericFileStems — технические имена файлов, которые не несут локации и не
// должны подменяться вместо дефолтного имени узла.
var genericFileStems = map[string]bool{
	"wg": true, "wg0": true, "wg1": true,
	"awg": true, "awg0": true, "awg1": true,
	"config": true, "client": true, "tunnel": true,
	"vpn": true, "peer": true, "amnezia": true,
}

func isDefaultTunnelPeerName(n Node) bool {
	if normProtocol(n.Protocol) != "wireguard" || n.WG == nil {
		return false
	}
	name := strings.TrimSpace(n.Name)
	if name == "" {
		return true
	}
	for _, prefix := range []string{"AmneziaWG", "WireGuard"} {
		base := prefix
		if n.Host != "" {
			base += "-" + n.Host
		}
		if name == base {
			return true
		}
		if strings.HasPrefix(name, base+"-") {
			if idx, err := strconv.Atoi(name[len(base)+1:]); err == nil && idx > 0 {
				return true
			}
		}
	}
	return false
}

func extractFileStemForNaming(fileName string) string {
	s := strings.TrimSpace(fileName)
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}
	for _, ext := range []string{".conf", ".vpn", ".wg", ".txt"} {
		if len(s) > len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
			s = s[:len(s)-len(ext)]
			break
		}
	}
	s = strings.TrimSpace(s)
	if s == "" || genericFileStems[strings.ToLower(s)] {
		return ""
	}
	if shortLocCodeRE.MatchString(s) {
		return strings.ToUpper(strings.ReplaceAll(s, "_", "-"))
	}
	return s
}

func applyFileStemNames(file string, nodes []Node) {
	if file == "" || len(nodes) == 0 {
		return
	}
	stem := extractFileStemForNaming(file)
	if stem == "" {
		return
	}
	var targets []int
	for i := range nodes {
		if isDefaultTunnelPeerName(nodes[i]) {
			targets = append(targets, i)
		}
	}
	for k, idx := range targets {
		protoLabel := "WireGuard"
		if nodes[idx].IsAWG() {
			protoLabel = "AmneziaWG"
		}
		name := stem + " — " + protoLabel
		if len(targets) > 1 && k > 0 {
			name += " #" + strconv.Itoa(k+1)
		}
		nodes[idx].Name = name
	}
}

// Recognize разбирает ввод целиком. Нераспознанное не блокирует остальное:
// каждая строка или документ даёт URL, узел или ошибку с кодом и номером строки.
func Recognize(in Input) Recognition {
	res := Recognition{URLs: []URLItem{}, Nodes: []Node{}, Errors: []LineError{}}

	type document struct{ file, content string }
	docs := []document{{"", in.Text}}
	for _, f := range in.Files {
		docs = append(docs, document{cleanFileName(f.Name), f.Content})
	}
	total, lines := 0, 0
	for _, d := range docs {
		total += len(d.content)
		if d.content != "" {
			lines += strings.Count(d.content, "\n") + 1
		}
	}
	// Проверка до разбора: превышение не обрабатывается частично (T-145-09).
	if total > MaxInputBytes {
		res.Errors = append(res.Errors, LineError{
			Err: NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(MaxInputBytes)),
		})
		return res
	}
	if lines > MaxInputLines {
		res.Errors = append(res.Errors, LineError{
			Err: NewError(CodeTooLarge, "unit", "lines", "limit", itoa(MaxInputLines)),
		})
		return res
	}

	r := &recognizer{res: &res}
	for _, d := range docs {
		from := len(r.nodes)
		r.document(d.file, d.content, 0)
		applyFileStemNames(d.file, r.nodes[from:])
	}
	res.Nodes, res.Collapsed = dedupeNodes(r.nodes)
	return res
}

// RecognizeNode распознаёт текст одного узла (правка в «Моих узлах», запись
// источника): URL подписки здесь не бывает, поэтому одиночная строка http(s)://
// — ссылка http-прокси, как внутри декодированного base64. Прочий текст идёт
// общим путём Recognize.
func RecognizeNode(text string) Recognition {
	line := strings.TrimSpace(text)
	lower := strings.ToLower(line)
	isHTTP := strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
	if !isHTTP || strings.ContainsAny(line, "\r\n") || len(text) > MaxInputBytes {
		return Recognize(Input{Text: text})
	}
	res := Recognition{URLs: []URLItem{}, Nodes: []Node{}, Errors: []LineError{}}
	r := &recognizer{res: &res}
	r.lineItem("", line, 1, 1)
	res.Nodes, res.Collapsed = dedupeNodes(r.nodes)
	return res
}

// recognizer накапливает результат по документам ввода.
type recognizer struct {
	res         *Recognition
	nodes       []Node
	vpnPayloads int
	vpnBytes    int64
}

// document разбирает один документ: JSON, YAML, либо построчно (ссылки, URL,
// блоки wg.conf, base64).
func (r *recognizer) document(file, content string, depth int) {
	text := strings.TrimPrefix(content, "\xef\xbb\xbf")
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	switch {
	case trimmed[0] == '{' || (trimmed[0] == '[' && !hasPrefixFold(trimmed, "[interface]")):
		r.jsonDoc(file, text)
	case yamlKind(trimmed) != yamlKindNone:
		r.yamlDoc(file, text, trimmed)
	default:
		if depth == 0 {
			if joined, ok := isWrappedVPNToken(trimmed); ok {
				r.vpnText(file, joined, 1)
				return
			}
		}
		if r.wrappedBase64(file, trimmed, depth) {
			return
		}
		r.lineDoc(file, text, depth)
	}
}

// jsonDoc разбирает документ .vpn, Xray-JSON или sing-box.
func (r *recognizer) jsonDoc(file, text string) {
	v, serr := decodeJSON([]byte(text))
	if serr != nil {
		r.addSourceError(file, serr.Line, "", serr)
		return
	}
	if looksVPNJSON(v) {
		r.vpnValue(file, v, 1)
		return
	}
	var (
		res ParseResult
		err error
	)
	m := mapOf(v)
	switch {
	case m != nil && m["outbounds"] == nil && m["protocol"] == nil && m["type"] != nil:
		// Один outbound sing-box (исходный текст узла из «Моих узлов»).
		res, err = parseSingboxValue([]any{m})
	case looksSingbox(v):
		res, err = parseSingboxValue(v)
	default:
		res, err = parseXrayValue(v)
	}
	r.take(file, res, err, 0, 1)
}

func (r *recognizer) reserveVPNBudget() (int64, *SourceError) {
	r.vpnPayloads++
	rem := maxRecognizeVPNBytes - r.vpnBytes
	if r.vpnPayloads > maxVPNPayloads || rem <= 0 {
		return 0, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(maxRecognizeVPNBytes)))
	}
	return min(int64(MaxInputBytes), rem), nil
}

func (r *recognizer) vpnText(file, line string, lineNo int) {
	perLimit, berr := r.reserveVPNBudget()
	if berr != nil {
		r.addSourceError(file, lineNo, "vpn://", berr)
		return
	}
	res, cloudCfg, _, spent, err := parseVPNCounted(line, perLimit, nil)
	r.vpnBytes += spent
	if err != nil {
		var se *SourceError
		if errors.As(err, &se) && se.Code == CodeTooLarge && perLimit < int64(MaxInputBytes) {
			err = NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(maxRecognizeVPNBytes)))
		}
	}
	r.takeVPN(file, res, cloudCfg, err, lineNo, "vpn://")
}

func (r *recognizer) vpnValue(file string, v any, lineNo int) {
	res, cloudCfg, _, err := parseVPNValue(v, nil)
	r.takeVPN(file, res, cloudCfg, err, lineNo, "")
}

func (r *recognizer) takeVPN(file string, res ParseResult, cloudCfg *CloudAPIConfig, err error, lineNo int, fragment string) {
	if err != nil {
		r.addSourceError(file, lineNo, fragment, asSourceError(err))
		return
	}
	if cloudCfg != nil {
		if len(r.res.URLs) >= MaxURLs {
			r.addSourceError(file, lineNo, fragment, NewError(CodeTooManyURLs, "limit", itoa(MaxURLs)))
			return
		}
		r.res.URLs = append(r.res.URLs, URLItem{
			Line:  lineNo,
			File:  file,
			URL:   cloudCfg.APIEndpoint,
			Cloud: cloudCfg,
		})
		return
	}
	r.take(file, res, nil, 0, lineNo)
}

const (
	yamlKindNone = iota
	yamlKindList
	yamlKindMap
	yamlKindSingle
)

// yamlKind определяет, что документ — YAML Clash: словарь с proxies (или
// другими ключами конфига), список прокси или один прокси-словарь.
func yamlKind(trimmed string) int {
	if proxiesKeyRE.MatchString(trimmed) || yamlClashKeyRE.MatchString(trimmed) {
		return yamlKindMap
	}
	first := firstMeaningfulLine(trimmed)
	switch {
	case yamlListRE.MatchString(first):
		return yamlKindList
	case yamlProxyKeyRE.MatchString(first) && yamlTypeRE.MatchString(trimmed) && yamlServerRE.MatchString(trimmed):
		return yamlKindSingle
	}
	return yamlKindNone
}

// firstMeaningfulLine — первая строка без пустых и комментариев.
func firstMeaningfulLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			return l
		}
	}
	return ""
}

// yamlDoc разбирает YAML Clash. Номера строк ошибок сохраняются: одиночный
// прокси оборачивается в список без сдвига строк.
func (r *recognizer) yamlDoc(file, text, trimmed string) {
	data := text
	if yamlKind(trimmed) == yamlKindSingle {
		lines := strings.Split(text, "\n")
		seen := false
		for i, l := range lines {
			t := strings.TrimSpace(l)
			if !seen && t != "" && !strings.HasPrefix(t, "#") {
				lines[i] = "- " + l
				seen = true
				continue
			}
			if seen && l != "" {
				lines[i] = "  " + l
			}
		}
		data = strings.Join(lines, "\n")
	}
	res, err := ParseClash([]byte(data))
	if len(res.Nodes) > 0 && yamlHasConfigKeys(text) {
		res.FullConfig = true
	}
	r.take(file, res, err, 0, 1)
}

// yamlHasConfigKeys — в верхнем уровне YAML есть rules или proxy-groups: документ
// — полный конфиг Clash, берутся только узлы (D-12).
func yamlHasConfigKeys(text string) bool {
	var top map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(text), &top); err != nil {
		return false
	}
	_, rules := top["rules"]
	_, groups := top["proxy-groups"]
	return rules || groups
}

// take переносит результат разборщика в итог. Пропуски несут свои коды; ошибка
// самого разбора добавляется, только если пропусков нет (иначе она их дублирует).
func (r *recognizer) take(file string, res ParseResult, err error, offset, defLine int) {
	r.nodes = append(r.nodes, res.Nodes...)
	if res.FullConfig {
		r.res.NodesOnly = true
	}
	for _, sk := range res.Skipped {
		line := sk.Line
		if line > 0 {
			line += offset
		}
		se := &SourceError{Code: sk.Code}
		if len(sk.Params) > 0 {
			se.Params = make(map[string]string, len(sk.Params))
			for k, v := range sk.Params {
				se.Params[k] = v
			}
		}
		r.addSourceError(file, line, MaskText(sk.Fragment, nil), se)
	}
	switch {
	case err != nil && len(res.Skipped) == 0:
		se := asSourceError(err)
		line := se.Line
		if line > 0 {
			line += offset
		} else {
			line = defLine
		}
		r.addSourceError(file, line, "", se)
	case err == nil && len(res.Nodes) == 0 && len(res.Skipped) == 0:
		// Документ распознан, но узлов в нём нет: не молчим.
		r.addSourceError(file, defLine, "", NewError(CodeEmptyResponse))
	}
}

// lineDoc разбирает документ построчно: комментарии и пустые строки пропускаются,
// блок [Interface] целиком уходит в ParseWG, прочие строки — ссылки, URL, base64.
func (r *recognizer) lineDoc(file, text string, depth int) {
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		switch {
		case line == "" || line[0] == '#':
			i++
		case strings.EqualFold(line, "[interface]"):
			end := wgBlockEnd(lines, i)
			res, err := ParseWG(strings.Join(lines[i:end], "\n"))
			r.take(file, res, err, i, i+1)
			i = end
		default:
			r.lineItem(file, line, i+1, depth)
			i++
		}
	}
}

// wgBlockEnd возвращает индекс (не включая) конца блока wg.conf, начатого строкой
// start: блок идёт, пока строки — заголовки секций, пары «ключ = значение»,
// комментарии и пустые строки; пустые и комментарии в хвосте блоку не принадлежат.
func wgBlockEnd(lines []string, start int) int {
	end := start + 1
	for k := start + 1; k < len(lines); k++ {
		l := strings.TrimSpace(lines[k])
		switch {
		case l == "" || l[0] == '#' || l[0] == ';':
			continue
		case strings.EqualFold(l, "[interface]"):
			return end
		case wgHeaderRE.MatchString(l), iniKeyRE.MatchString(l):
			end = k + 1
		default:
			return end
		}
	}
	return end
}

// lineItem разбирает одну строку: URL подписки, share-ссылку или base64.
func (r *recognizer) lineItem(file, line string, lineNo, depth int) {
	lower := strings.ToLower(line)
	isHTTP := strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
	// Внутри декодированного base64 http(s) — прокси-ссылка списка, а не подписка.
	if isHTTP && depth == 0 {
		r.urlItem(file, line, lineNo)
		return
	}
	if scheme, _, ok := strings.Cut(line, "://"); ok {
		scheme = strings.ToLower(scheme)
		if !schemeRE.MatchString(scheme) {
			r.addSourceError(file, lineNo, fragmentOfLine(line), NewError(CodeUnrecognized))
			return
		}
		if scheme == "vpn" {
			r.vpnText(file, line, lineNo)
			return
		}
		n, err := ParseLink(line)
		if err != nil {
			r.addSourceError(file, lineNo, fragmentOfLine(line), asSourceError(err))
			return
		}
		r.nodes = append(r.nodes, n)
		return
	}
	if depth == 0 && base64LineRE.MatchString(line) {
		r.base64Block(file, line, lineNo, depth)
		return
	}
	r.addSourceError(file, lineNo, fragmentOfLine(line), NewError(CodeUnrecognized))
}

// urlItem принимает http(s) URL с непустым хостом (T-145-10); проверка приватных
// адресов — задача SafeHTTPClient сервиса источников.
func (r *recognizer) urlItem(file, line string, lineNo int) {
	u, err := url.Parse(line)
	if err != nil || u.Hostname() == "" {
		r.addSourceError(file, lineNo, fragmentOfLine(line), NewError(CodeInvalidURL))
		return
	}
	if len(r.res.URLs) >= MaxURLs {
		r.addSourceError(file, lineNo, fragmentOfLine(line),
			NewError(CodeTooManyURLs, "limit", itoa(MaxURLs)))
		return
	}
	r.res.URLs = append(r.res.URLs, URLItem{Line: lineNo, File: file, URL: line})
}

// isPrintableText проверяет, что декодированный base64 содержит валидный
// печатный UTF-8 текст (без бинарных/управляющих байт, кроме \t, \n, \r).
func isPrintableText(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	for _, r := range string(raw) {
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
		if r == 0x7f {
			return false
		}
	}
	return true
}

// looksRecognizableBase64Payload проверяет, что декодированный текст похож на
// подписку/конфиг (ссылки со схемой, Clash YAML, Xray/sing-box JSON или wg.conf).
func looksRecognizableBase64Payload(decoded string) bool {
	trimmed := strings.TrimSpace(strings.TrimPrefix(decoded, "\xef\xbb\xbf"))
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "://") {
		return true
	}
	if yamlKind(trimmed) != yamlKindNone {
		return true
	}
	if LooksLikeWgQuickConf(trimmed) {
		return true
	}
	if trimmed[0] == '{' || (trimmed[0] == '[' && !hasPrefixFold(trimmed, "[interface]")) {
		lower := strings.ToLower(trimmed)
		return strings.Contains(lower, `"outbounds"`) ||
			strings.Contains(lower, `"endpoints"`) ||
			strings.Contains(lower, `"protocol"`) ||
			strings.Contains(lower, `"type"`)
	}
	return false
}

func (r *recognizer) tryBase64ZlibVPN(file, block string, raw []byte, lineNo int) bool {
	if !looksLikeZlibPayload(raw) {
		return false
	}
	perLimit, berr := r.reserveVPNBudget()
	if berr != nil {
		r.addSourceError(file, lineNo, MaskSecret(block), berr)
		return true
	}
	unpacked, spent, uerr := unpackVPNBinaryCounted(raw, perLimit, false)
	r.vpnBytes += spent
	if uerr != nil && uerr.Code == CodeTooLarge {
		if spent < perLimit {
			r.vpnBytes += perLimit - spent
		}
		if perLimit < int64(MaxInputBytes) {
			uerr = NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(maxRecognizeVPNBytes)))
		}
		r.addSourceError(file, lineNo, MaskSecret(block), uerr)
		return true
	}
	if uerr == nil {
		if v, jerr := decodeJSON(unpacked); jerr == nil && looksVPNJSON(v) {
			r.vpnValue(file, v, lineNo)
			return true
		}
	}
	return false
}

// base64Block декодирует блок base64. Подпиской или конфигом он считается, если
// после декодирования получился печатный текст со ссылками («://»), Clash YAML,
// JSON (outbounds/endpoints) или wg.conf; иначе строка — unrecognized. Ошибки и
// URL декодированного содержимого привязаны к строке блока.
func (r *recognizer) base64Block(file, block string, lineNo, depth int) {
	if depth > 0 {
		r.addSourceError(file, lineNo, MaskSecret(block), NewError(CodeUnrecognized))
		return
	}
	raw, err := decodeBase64Any(block)
	if err != nil {
		r.addSourceError(file, lineNo, MaskSecret(block), NewError(CodeBadBase64))
		return
	}
	if !isPrintableText(raw) {
		if !r.tryBase64ZlibVPN(file, block, raw, lineNo) {
			r.addSourceError(file, lineNo, MaskSecret(block), NewError(CodeUnrecognized))
		}
		return
	}
	decoded := string(raw)
	if !looksRecognizableBase64Payload(decoded) {
		r.addSourceError(file, lineNo, MaskSecret(block), NewError(CodeUnrecognized))
		return
	}
	if strings.Count(decoded, "\n")+1 > MaxInputLines {
		r.addSourceError(file, lineNo, MaskSecret(block),
			NewError(CodeTooLarge, "unit", "lines", "limit", itoa(MaxInputLines)))
		return
	}
	errFrom, urlFrom := len(r.res.Errors), len(r.res.URLs)
	r.document(file, decoded, depth+1)
	for i := errFrom; i < len(r.res.Errors); i++ {
		r.res.Errors[i].Line = lineNo
		r.res.Errors[i].Err.Line = lineNo
	}
	for i := urlFrom; i < len(r.res.URLs); i++ {
		r.res.URLs[i].Line = lineNo
	}
}

// wrappedBase64 — документ из нескольких строк, целиком состоящий из base64 с
// переносами (подписка или конфиг, свёрнутые по ширине): склеивается и
// декодируется как один блок. Если не декодируется или содержимое не похоже на
// поддерживаемый формат — документ идёт построчным путём.
func (r *recognizer) wrappedBase64(file, trimmed string, depth int) bool {
	if depth != 0 || !strings.ContainsAny(trimmed, "\r\n") || !base64BodyRE.MatchString(trimmed) {
		return false
	}
	joined := strings.Join(strings.Fields(trimmed), "")
	if len(joined) < 16 {
		return false
	}
	raw, err := decodeBase64Any(joined)
	if err != nil {
		return false
	}
	if !isPrintableText(raw) {
		if !looksLikeZlibPayload(raw) {
			return false
		}
		perLimit, berr := r.reserveVPNBudget()
		if berr != nil {
			r.addSourceError(file, 1, MaskSecret(joined), berr)
			return true
		}
		unpacked, spent, uerr := unpackVPNBinaryCounted(raw, perLimit, false)
		r.vpnBytes += spent
		if uerr != nil && uerr.Code == CodeTooLarge {
			if spent < perLimit {
				r.vpnBytes += perLimit - spent
			}
			if perLimit < int64(MaxInputBytes) {
				uerr = NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(maxRecognizeVPNBytes)))
			}
			r.addSourceError(file, 1, MaskSecret(joined), uerr)
			return true
		}
		if uerr == nil {
			if v, jerr := decodeJSON(unpacked); jerr == nil && looksVPNJSON(v) {
				r.vpnValue(file, v, 1)
				return true
			}
		}
		return false
	}
	if !looksRecognizableBase64Payload(string(raw)) {
		return false
	}
	r.base64Block(file, joined, 1, depth)
	return true
}

// addSourceError добавляет ошибку строки. SourceError копируется: Detail не
// переносится, Fragment и Line выставляются из строки.
func (r *recognizer) addSourceError(file string, line int, fragment string, se *SourceError) {
	fragment = truncFragment(fragment)
	e := &SourceError{Code: se.Code, HTTPStatus: se.HTTPStatus, Line: line, Fragment: fragment}
	if len(se.Params) > 0 {
		e.Params = make(map[string]string, len(se.Params))
		for k, v := range se.Params {
			e.Params[k] = v
		}
	}
	r.res.Errors = append(r.res.Errors, LineError{Line: line, File: file, Fragment: fragment, Err: e})
}

// dedupeNodes схлопывает дубли по идентичности узла и отпечатку транспорта
// (как Uniq): остаются первые экземпляры в порядке ввода.
func dedupeNodes(list []Node) (out []Node, collapsed int) {
	out = make([]Node, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, n := range list {
		k := n.Identity() + "|" + transportFingerprint(n)
		if seen[k] {
			collapsed++
			continue
		}
		seen[k] = true
		out = append(out, n)
	}
	return out, collapsed
}

// schemeRequiresCredentials сообщает, что схема по стандарту несёт секрет или
// base64-токен сразу после «://» и без «@» часть после «://» никогда не является
// открытым хостом.
func schemeRequiresCredentials(scheme string) bool {
	switch scheme {
	case "vmess", "ss", "ssr", "awg", "wireguard", "wg", "vless", "trojan", "tuic",
		"anytls", "hy2", "hysteria2", "hysteria":
		return true
	}
	return false
}

// fragmentOfLine — фрагмент строки для ошибки. Для строк со схемой — схема и хост
// без userinfo, пути и запроса; для непрозрачных токенов (vpn, ssd) скрывается
// всё тело (остаётся только схема://); для base64-блоков и схем с обязательным
// секретом без '@' тело заменяется на «…». Если до первого '?'/'#' нет '@', но
// '@' встречается дальше (неэкранированный '?' или '#' внутри пароля), хост
// берётся после последнего '@'.
func extractURIAuthorityFragment(scheme, rest string) string {
	head := rest
	if i := strings.IndexAny(head, "?#"); i >= 0 {
		head = head[:i]
	}
	if i := strings.LastIndexByte(head, '@'); i >= 0 {
		auth := head[i+1:]
		if j := strings.IndexByte(auth, '/'); j >= 0 {
			return auth[:j]
		}
		return auth
	}
	if scheme != "http" && scheme != "https" {
		if i := strings.LastIndexByte(rest, '@'); i >= 0 {
			// Неэкранированный '?' или '#' внутри пароля перед '@host'.
			auth := rest[i+1:]
			if j := strings.IndexAny(auth, "/?#"); j >= 0 {
				return auth[:j]
			}
			return auth
		}
	}
	if schemeRequiresCredentials(scheme) {
		return maskEllipsis
	}
	auth := head
	if j := strings.IndexByte(auth, '/'); j >= 0 {
		auth = auth[:j]
	}
	if auth == "" {
		return ""
	}
	if scheme != "http" && scheme != "https" && !looksHostAuthority(auth) {
		return maskEllipsis
	}
	return MaskText(auth, nil)
}

func fragmentOfLine(line string) string {
	if scheme, rest, ok := strings.Cut(line, "://"); ok {
		scheme = strings.ToLower(scheme)
		if schemeRE.MatchString(scheme) {
			if scheme == "vpn" || scheme == "ssd" {
				return scheme + "://"
			}
			if scheme == "vmess" || scheme == "ssr" {
				return scheme + "://" + maskEllipsis
			}
			return truncFragment(scheme + "://" + extractURIAuthorityFragment(scheme, rest))
		}
	}
	return truncFragment(MaskText(line, nil))
}

func looksHostAuthority(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	return strings.Contains(s, ".") || strings.Contains(s, ":") || strings.EqualFold(s, "localhost")
}

// truncFragment ограничивает фрагмент MaxFragment символами по границе руны.
func truncFragment(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= MaxFragment {
		return s
	}
	return string([]rune(s)[:MaxFragment-1]) + maskEllipsis
}

// cleanFileName оставляет имя файла без каталогов и управляющих символов.
func cleanFileName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxFileName {
		name = string([]rune(name)[:maxFileName-1]) + maskEllipsis
	}
	return name
}

// asSourceError приводит ошибку к *SourceError; чужая ошибка — unrecognized.
func asSourceError(err error) *SourceError {
	var se *SourceError
	if errors.As(err, &se) && se != nil {
		return se
	}
	return NewError(CodeUnrecognized)
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func itoa(n int) string { return strconv.Itoa(n) }

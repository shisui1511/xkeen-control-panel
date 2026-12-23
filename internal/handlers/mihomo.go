package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
)

func (a *API) MihomoStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	out, err := a.mihomoSvc.Status()
	if err != nil {
		a.errorResponse(w, out, http.StatusInternalServerError)
		return
	}
	w.Write([]byte(out))
}

const mihomoProxyPrefix = "/api/mihomo/proxy"

// kernelRestarting сообщает, что идёт перезапуск ядра, начатый панелью: окно
// после XKeenService.Restart и SwitchKernel (InRestart). XKeen выполняет
// -restart в фоне, и старый процесс ядра гаснет уже после ответа панели, когда
// гейт опросов фронтенда ещё открыт (capabilities видели старый процесс): пока
// новый процесс не открыл API, запросы к нему не проходят.
func (a *API) kernelRestarting() bool {
	return a.xkeenSvc != nil && a.xkeenSvc.InRestart()
}

// kernelIntentionallyStopped сообщает, что ядро остановлено намеренно через
// панель или консоль (`-stop`). Вызывается только после отказа сокета Clash API
// (в mihomoProxyContext и ErrorHandler): даже если процесс Mihomo ещё доли
// секунды виден в /proc после закрытия listener-а по SIGTERM или пока xkeen -stop
// завершается в фоне, запросы получают 409 kernel_inactive вместо 502 Bad Gateway.
func (a *API) kernelIntentionallyStopped() bool {
	return a.xkeenSvc != nil && a.xkeenSvc.IntentionalStop()
}

// mihomoProxyContext проверяет сокет до открытия потока и отменяет его при смене профиля.
func (a *API) mihomoProxyContext(w http.ResponseWriter, r *http.Request) (services.ControllerInfo, context.Context, context.CancelFunc) {
	if a.mihomoSvc == nil {
		a.errorResponse(w, a.t(r, "mihomo.not_running"), http.StatusServiceUnavailable)
		return services.ControllerInfo{}, nil, nil
	}
	ctx, cancel := a.mihomoSvc.ControllerContext(r.Context())
	info, err := a.mihomoSvc.UnixController()
	if err == nil {
		return info, ctx, cancel
	}
	cancel()
	switch {
	case errors.Is(err, services.ErrMihomoNoSocket):
		JSONErrorCode(w, http.StatusConflict, "no_socket", a.t(r, "mihomo.not_running"))
	case a.kernelRestarting():
		JSONErrorCode(w, http.StatusConflict, "kernel_restarting", a.t(r, "kernel.restarting"))
	case a.kernelIntentionallyStopped():
		JSONErrorKernelInactive(w, a.t(r, "kernel.inactive"), "mihomo", "none")
	default:
		a.errorResponse(w, a.t(r, "mihomo.not_running"), http.StatusBadGateway)
	}
	return services.ControllerInfo{}, nil, nil
}

func (a *API) MihomoProxy(w http.ResponseWriter, r *http.Request) {
	// Whitelist allowed HTTP methods
	switch r.Method {
	case http.MethodGet, http.MethodPut, http.MethodPost, http.MethodDelete, http.MethodPatch:
		// allowed
	default:
		a.errorResponse(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	info, ctx, cancel := a.mihomoProxyContext(w, r)
	if cancel == nil {
		return
	}
	defer cancel()
	r = r.WithContext(ctx)

	release, ok := a.acquireMihomoDelayGuard(w, r)
	if !ok {
		return
	}
	if release != nil {
		defer release()
	}

	secret := info.Secret
	if secret == "" {
		secret = a.cfg.MihomoSecret
	}

	stripMihomoProxyPrefix(r.URL)
	a.newMihomoReverseProxy(secret).ServeHTTP(w, r)
}

func (a *API) acquireMihomoDelayGuard(w http.ResponseWriter, r *http.Request) (func(), bool) {
	if a.delayGuard == nil || (!strings.Contains(r.URL.Path, "/delay") && !strings.Contains(r.URL.Path, "/healthcheck")) {
		return nil, true
	}
	release, err := a.delayGuard.Acquire(r.Context())
	if err == nil {
		return release, true
	}
	if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrWaitTimeout) {
		w.Header().Set("Retry-After", "2")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error":       "Too many requests to Mihomo core",
			"retry_after": 2,
			"code":        "busy",
		})
		return nil, false
	}
	if errors.Is(err, context.Canceled) {
		return nil, false
	}
	a.errorResponse(w, err.Error(), http.StatusInternalServerError)
	return nil, false
}

func (a *API) newMihomoReverseProxy(secret string) *httputil.ReverseProxy {
	target := &url.URL{Scheme: "http", Host: "localhost"}
	return &httputil.ReverseProxy{
		Transport: a.mihomoSvc.GetHTTPTransport(),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// Ядро перезапускает сама панель: API недоступен штатно, это не сбой
			// шлюза. Ответ сразу, без ожидания API: опросы страниц повторятся по
			// своему такту, а гейт опросов закроется по capabilities.
			if a.kernelRestarting() {
				JSONErrorCode(w, http.StatusConflict, "kernel_restarting", a.t(r, "kernel.restarting"))
				return
			}
			if a.kernelIntentionallyStopped() {
				JSONErrorKernelInactive(w, a.t(r, "kernel.inactive"), "mihomo", "none")
				return
			}
			a.errorResponse(w, a.t(r, "mihomo.not_running")+": "+err.Error(), http.StatusBadGateway)
		},
		Rewrite: func(pr *httputil.ProxyRequest) {
			// X-Forwarded-* is intentionally not propagated: Rewrite mode
			// strips inbound X-Forwarded-* and we deliberately do not call
			// pr.SetXForwarded() — the target is the local loopback Clash
			// API on the Unix socket, which ignores client-forwarding headers.
			pr.SetURL(target)
			pr.Out.Host = target.Host
			if secret != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+secret)
			}
		},
	}
}

// stripMihomoProxyPrefix обрезает /api/mihomo/proxy у Path и RawPath: иначе
// RawPath перестаёт соответствовать Path, EscapedPath() его отбрасывает, и %2F
// в имени прокси («HK/SG Auto») становится разделителем пути.
func stripMihomoProxyPrefix(u *url.URL) {
	u.Path = strings.TrimPrefix(u.Path, mihomoProxyPrefix)
	if u.Path == "" {
		u.Path = "/"
	}
	if u.RawPath != "" {
		u.RawPath = strings.TrimPrefix(u.RawPath, mihomoProxyPrefix)
		if u.RawPath == "" {
			u.RawPath = "/"
		}
	}
}

// MihomoDNSQuery handles interactive DNS resolution via /api/mihomo/dns/query.
func (a *API) MihomoDNSQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	name := r.URL.Query().Get("name")
	if strings.TrimSpace(name) == "" {
		a.errorResponse(w, "name query parameter is required", http.StatusBadRequest)
		return
	}
	qtype := r.URL.Query().Get("type")
	if qtype == "" {
		qtype = "A"
	}

	if a.mihomoSvc == nil {
		a.errorResponse(w, "mihomo service not available", http.StatusServiceUnavailable)
		return
	}

	res, err := a.mihomoSvc.DNSQuery(r.Context(), name, qtype)
	if err != nil {
		a.errorResponse(w, err.Error(), http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(res)
}

// MihomoFlushFakeIP handles Fake-IP cache flush via /api/mihomo/cache/fakeip/flush.
func (a *API) MihomoFlushFakeIP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	if a.mihomoSvc == nil {
		a.errorResponse(w, "mihomo service not available", http.StatusServiceUnavailable)
		return
	}

	if err := a.mihomoSvc.FlushFakeIPCache(r.Context()); err != nil {
		a.errorResponse(w, err.Error(), http.StatusBadGateway)
		return
	}

	JSONSuccess(w, nil)
}

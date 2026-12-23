import { get } from 'svelte/store';
import { showToast } from '../stores';
import { t } from '../i18n';
import { saveDraftsToSessionStorage } from './dirtyRegistry';
import { claimUnauthorized, markLoggedOut } from './authState';
import { confirmPanelReachable, reportPanelUnreachable } from './panelHealth';
import { kernelGateMessage, readKernelGateMeta } from './kernelGateError';

/**
 * APIResponse — standard envelope returned by migrated backend handlers.
 * Handlers using JSONSuccess/JSONError in response.go return this shape.
 */
export interface APIResponse<T = unknown> {
  success: boolean;
  data?: T;
  error?: string;
}

/** Таймаут HTTP-запросов панели по умолчанию (30 с). Значение 0 отключает таймаут. */
export const DEFAULT_API_TIMEOUT_MS = 30_000;

/**
 * ApiError — Error с HTTP-статусом и метаданными конверта ответа бэкенда.
 */
export interface ApiError extends Error {
  status?: number;
  code?: string;
  detail?: string;
  params?: Record<string, unknown>;
  data?: Record<string, unknown>;
  required?: string;
  active?: string;
}

/**
 * ApiFetchOptions — RequestInit plus apiFetch-specific control fields.
 *
 * skip401Redirect: when true, a 401 response does NOT trigger the centralized
 * logout/toast/redirect sequence (used for expected-anonymous 401s, e.g.
 * App.svelte's checkAuth() against /api/auth/me). The function still throws
 * an Error with status === 401 in both branches — only the side effects are
 * suppressed.
 *
 * timeoutMs: per-request timeout in ms. Omit for DEFAULT_API_TIMEOUT_MS (30 s);
 * pass 0 to disable timeout (e.g. large binary uploads).
 */
export interface ApiFetchOptions extends RequestInit {
  skip401Redirect?: boolean;
  timeoutMs?: number;
}

/**
 * reasonToastKey — maps the backend's 401 `reason` field (134-03 contract)
 * to the matching i18n key. An absent or unrecognized reason falls back to
 * the generic session-expired copy (D-19).
 */
export function reasonToastKey(reason?: string): string {
  switch (reason) {
    case 'password_changed':
      return 'auth.session_password_changed';
    case 'terminated_elsewhere':
      return 'auth.session_terminated_elsewhere';
    default:
      return 'auth.session_expired';
  }
}

/**
 * handleUnauthorized — centralized session-expiry side effects (D-01, D-19).
 * Not exported: only apiFetch's 401 branch (via claimUnauthorized()) is
 * allowed to trigger this. Switches the app to the login screen in place —
 * no navigation/reload — so the current #/route and sessionStorage drafts
 * survive for DraftRestoreBanner to pick up after the next login.
 */
function handleUnauthorized(reason?: string): void {
  // A 401 means the server answered — the panel is reachable again. Clear
  // the reconnect banner first so the reason toast and the banner are never
  // shown at the same time for the same event (UI-SPEC backstop). Also
  // cancels any backoff poll still pending from an earlier network failure
  // (134-REVIEW IN-01) — otherwise it fires a redundant /api/version request
  // after reachability was already confirmed by this response.
  confirmPanelReachable();
  try {
    saveDraftsToSessionStorage();
  } catch (e) {
    console.error('[api] Failed to auto-save drafts on 401:', e);
  }
  localStorage.removeItem('csrf_token');
  showToast('error', get(t)(reasonToastKey(reason)));
  markLoggedOut();
}

function createTimeoutError(timeoutMs: number): ApiError {
  const tr = get(t);
  const localized = tr('errors.timeout');
  const message =
    localized && localized !== 'errors.timeout'
      ? localized
      : `Request timed out after ${timeoutMs}ms`;
  const err: ApiError = new Error(message);
  err.name = 'TimeoutError';
  err.code = 'timeout';
  return err;
}

interface ComposedSignal {
  signal: AbortSignal | undefined;
  didTimeout: () => boolean;
  cleanup: () => void;
}

/**
 * Объединяет внешний AbortSignal и клиентский таймаут в один AbortSignal.
 * cleanup() обязан вызываться в finally, чтобы не утекали таймеры и слушатели abort.
 */
function composeFetchSignal(
  externalSignal: AbortSignal | null | undefined,
  timeoutMs: number | undefined
): ComposedSignal {
  const effectiveTimeout = timeoutMs === undefined ? DEFAULT_API_TIMEOUT_MS : timeoutMs;
  if (!Number.isFinite(effectiveTimeout) || effectiveTimeout <= 0) {
    return {
      signal: externalSignal ?? undefined,
      didTimeout: () => false,
      cleanup: () => {}
    };
  }

  const controller = new AbortController();
  if (externalSignal?.aborted) {
    controller.abort(externalSignal.reason);
    return {
      signal: controller.signal,
      didTimeout: () => false,
      cleanup: () => {}
    };
  }

  let timedOut = false;
  let timer: ReturnType<typeof setTimeout> | null = null;

  const onExternalAbort = () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    controller.abort(externalSignal?.reason);
  };

  if (externalSignal) {
    externalSignal.addEventListener('abort', onExternalAbort, { once: true });
  }

  timer = setTimeout(() => {
    timer = null;
    timedOut = true;
    controller.abort(createTimeoutError(effectiveTimeout));
  }, effectiveTimeout);

  const cleanup = () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    if (externalSignal) {
      externalSignal.removeEventListener('abort', onExternalAbort);
    }
  };

  return {
    signal: controller.signal,
    didTimeout: () => timedOut,
    cleanup
  };
}

async function handleApi401(res: Response, skip401Redirect?: boolean): Promise<never> {
  if (!skip401Redirect && claimUnauthorized()) {
    let reason: string | undefined;
    try {
      const payload = await res.clone().json();
      reason = payload?.reason;
    } catch {
      // non-JSON or empty 401 body: fall back to the default reason
    }
    handleUnauthorized(reason);
  }
  const err: ApiError = new Error('Unauthorized');
  err.status = 401;
  throw err;
}

/**
 * apiFetch — drop-in wrapper for fetch() that automatically injects
 * the X-CSRF-Token header from localStorage, applies a default timeout
 * (DEFAULT_API_TIMEOUT_MS unless overridden via timeoutMs), and centrally
 * handles session expiry (401) via logout + toast + redirect (D-01), with
 * an opt-out via skip401Redirect (D-02).
 *
 * Scope note: this file provides infrastructure for new code (US5+).
 * Migrating existing fetch() calls in other components is a separate task.
 */
export async function apiFetch(url: string, options: ApiFetchOptions = {}): Promise<Response> {
  const { skip401Redirect, timeoutMs, signal: externalSignal, ...init } = options;
  const csrfToken =
    typeof localStorage !== 'undefined' ? (localStorage.getItem('csrf_token') ?? '') : '';
  const headers = new Headers(init.headers);
  if (csrfToken) {
    headers.set('X-CSRF-Token', csrfToken);
  }
  const effectiveTimeout = timeoutMs === undefined ? DEFAULT_API_TIMEOUT_MS : timeoutMs;
  const composed = composeFetchSignal(externalSignal, timeoutMs);
  let res: Response;
  try {
    res = await fetch(url, { ...init, headers, signal: composed.signal });
  } catch (e: unknown) {
    const err = composed.didTimeout() ? createTimeoutError(effectiveTimeout) : e;
    const errName =
      err && typeof err === 'object' && 'name' in err
        ? (err as { name?: unknown }).name
        : undefined;
    const isAborted =
      errName === 'AbortError' || errName === 'TimeoutError' || Boolean(externalSignal?.aborted);
    // A rejected fetch() (TypeError, connection refused/reset) means the
    // panel process itself is unreachable — the restart/update/deploy case
    // D-20 targets. An aborted or timed-out request (component unmount,
    // poller cancellation, slow operation timeout) is not an outage and must
    // not trigger the banner.
    if (!isAborted) {
      reportPanelUnreachable();
    }
    throw err;
  } finally {
    composed.cleanup();
  }
  if (res.status === 401) {
    await handleApi401(res, skip401Redirect);
  }
  return res;
}

/** Переносит машинный код и техническую деталь конверта ошибки в объект ошибки. */
function attachErrorMeta(err: any, payload: any): void {
  if (!payload || typeof payload !== 'object') return;
  if (typeof payload.code === 'string') err.code = payload.code;
  if (typeof payload.detail === 'string') err.detail = payload.detail;
  // Параметры ошибки источников (код + params, текст собирает фронтенд)
  if (payload.params && typeof payload.params === 'object') err.params = payload.params;
  // Результат, который объясняет отказ (предпросмотр правки узла с причинами по строкам)
  if (payload.data && typeof payload.data === 'object') err.data = payload.data;
  // Поля ответа гейта ядра (409 kernel_inactive): в текст попадают только через kernelGateMessage
  if (typeof payload.required === 'string') err.required = payload.required;
  if (typeof payload.active === 'string') err.active = payload.active;
}

/**
 * Прямые fetch-клиенты (без конверта apiFetchJSON): ответ 409 гейта ядра превращается
 * в ошибку с переведённым текстом; остальные ответы идут прежним путём.
 */
async function throwIfKernelGate(res: Response): Promise<void> {
  const meta = await readKernelGateMeta(res);
  const message = kernelGateMessage(meta, get(t));
  if (!meta || !message) return;
  const err: any = new Error(message);
  err.status = 409;
  err.code = meta.code;
  if (meta.required) err.required = meta.required;
  if (meta.active) err.active = meta.active;
  throw err;
}

function buildHttpError(res: Response, body: unknown): ApiError {
  const payload = body && typeof body === 'object' ? (body as Record<string, unknown>) : null;
  const errorMsg =
    payload && typeof payload.error === 'string' && payload.error
      ? payload.error
      : `HTTP ${res.status}`;
  const err: ApiError = new Error(errorMsg);
  err.status = res.status;
  attachErrorMeta(err, payload);
  const gate = kernelGateMessage(err, get(t));
  if (gate) err.message = gate;
  return err;
}

async function parseResponseJSON(res: Response): Promise<{ ok: true; body: any } | { ok: false }> {
  try {
    return { ok: true, body: await res.json() };
  } catch {
    return { ok: false };
  }
}

/**
 * apiFetchJSON — like apiFetch but automatically parses the JSON envelope.
 * Returns envelope.data on success, throws with envelope.error message on failure.
 * Use this for endpoints that return {success, data?, error?} from JSONSuccess/JSONError.
 */
export async function apiFetchJSON<T = unknown>(
  url: string,
  options: ApiFetchOptions = {}
): Promise<T> {
  const res = await apiFetch(url, options);
  const parsed = await parseResponseJSON(res);
  if (!parsed.ok) {
    if (!res.ok) {
      throw buildHttpError(res, null);
    }
    throw new Error('Invalid JSON response');
  }
  const payload = parsed.body;

  if (!res.ok) {
    throw buildHttpError(res, payload);
  }

  if (payload && typeof payload === 'object' && 'success' in payload) {
    if (!payload.success) {
      throw buildHttpError(res, payload);
    }
    return (payload.data !== undefined ? payload.data : payload) as T;
  }

  return payload as T;
}

export interface RuleProvider {
  name: string;
  behavior: string;
  type: string;
  ruleCount: number;
  updatedAt: string;
  vehicleType: string;
}

export interface RouteTraceResult {
  target: string;
  matched: boolean;
  rule_type: string;
  rule_payload: string;
  target_action: string;
  target_group: string;
  selected_proxy: string;
  proxy_type: string;
  trace_time_ms: number;
  source: string;
  rule_index?: number;
  undetermined?: boolean;
  undetermined_rule?: string;
  undetermined_group?: string;
  undetermined_reason?: string;
}

export async function testRoute(target: string, port?: number): Promise<RouteTraceResult> {
  return apiFetchJSON<RouteTraceResult>('/api/rules/test', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ target, port }),
    timeoutMs: 60_000
  });
}

export async function flushFakeIP(): Promise<void> {
  const res = await apiFetch('/api/mihomo/cache/fakeip/flush', {
    method: 'POST'
  });
  if (!res.ok) {
    await throwIfKernelGate(res);
    throw new Error('Failed to flush Fake-IP cache');
  }
}

export async function flushDNSCache(): Promise<void> {
  const res = await apiFetch('/api/mihomo/proxy/cache/dns/flush', {
    method: 'POST'
  });
  if (!res.ok) {
    await throwIfKernelGate(res);
    throw new Error('Failed to flush DNS cache');
  }
}

export async function fetchRuleProviders(): Promise<RuleProvider[]> {
  const res = await apiFetch('/api/mihomo/proxy/providers/rules');
  if (!res.ok) {
    await throwIfKernelGate(res);
    throw new Error('Failed to load rule providers');
  }
  const data = await res.json();
  const providersMap = data.providers || {};
  return Object.values(providersMap) as RuleProvider[];
}

export async function updateRuleProvider(name: string): Promise<void> {
  const res = await apiFetch(`/api/mihomo/proxy/providers/rules/${encodeURIComponent(name)}`, {
    method: 'PUT',
    timeoutMs: 60_000
  });
  if (!res.ok) {
    await throwIfKernelGate(res);
    // Mihomo explains the failure, e.g. {"message":"404 Not Found"} for a dead URL.
    let reason = `HTTP ${res.status}`;
    try {
      const body = await res.json();
      reason = body?.message || body?.error || reason;
    } catch {
      // non-JSON body: keep the status
    }
    throw new Error(`${name}: ${reason}`);
  }
}

export interface RuleProviderDetails {
  name: string;
  type: string;
  behavior: string;
  format: string;
  url?: string;
  /** Прокси или группа, через которые провайдер скачивает список (имя из профиля). */
  proxy?: string;
  path?: string;
  file_exists: boolean;
  file_size?: number;
  file_mtime?: number;
  inline_count?: number;
}

export interface RuleProviderPage {
  name: string;
  total: number;
  matched: number;
  offset: number;
  entries: string[];
}

/** Одна проба ссылки провайдера: через ядро (delay_ms, без кода HTTP) или напрямую (status_code). */
export interface RuleProviderProbe {
  ok: boolean;
  delay_ms?: number;
  status_code?: number;
  error?: string;
  /** Код причины отказа пробы через ядро; переводится в интерфейсе. */
  error_code?: string;
  error_status?: number;
}

export interface RuleProviderURLCheck {
  name: string;
  url: string;
  proxy?: string;
  /** Код и текст ошибки прямой пробы. */
  status_code?: number;
  error?: string;
  /** Прошла хотя бы одна проба. */
  ok: boolean;
  duration_ms: number;
  via_proxy?: RuleProviderProbe;
  direct?: RuleProviderProbe;
  /** Прокси задан, но API ядра недоступен: ссылку проверили только напрямую. */
  direct_only?: boolean;
}

export async function fetchRuleProviderDetails(): Promise<RuleProviderDetails[]> {
  const list = await apiFetchJSON<RuleProviderDetails[]>('/api/rule-providers/info');
  return Array.isArray(list) ? list : [];
}

export async function fetchRuleProviderContent(
  name: string,
  query: string,
  offset: number,
  limit = 200
): Promise<RuleProviderPage> {
  const params = new URLSearchParams({
    name,
    q: query,
    offset: String(offset),
    limit: String(limit)
  });
  return apiFetchJSON<RuleProviderPage>(`/api/rule-providers/content?${params}`);
}

export async function checkRuleProviderURL(name: string): Promise<RuleProviderURLCheck> {
  return apiFetchJSON<RuleProviderURLCheck>(
    `/api/rule-providers/check-url?name=${encodeURIComponent(name)}`,
    { method: 'POST', timeoutMs: 60_000 }
  );
}

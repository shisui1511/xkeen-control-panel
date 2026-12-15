import { get } from 'svelte/store';
import { t } from '../i18n';
import { activeKernelName, capabilities, fetchCapabilities, showToast } from '../stores';
import { apiFetch, apiFetchJSON } from './api';
import { anyKernelInstalled } from './navCaps';
import { preflightConfigReady } from './nextStep';
import { rememberPanelVersion } from './panelHealth';
import { parseServiceStatus, type ServiceStatusData } from './serviceStatus';
import { detectPanelUpdate } from './updateNotify';
import { xkeenCardStatus, xkeenState, type XKeenState } from './xkeenState';

export interface Kernel {
  name: string;
  current_version?: string;
  process_status?: string;
}

export interface ServiceStatus {
  xkeen: string;
  xray: string;
  mihomo: string;
  xrayVersion: string;
  mihomoVersion: string;
}

export interface WatchdogStatus {
  state: string;
  consecutive_failures: number;
  disarm_attempts: number;
  last_disarm_error: string;
  interception_active: boolean;
  interception_family: string;
  next_attempt_at: number;
  degraded_at: number;
}

export interface SystemStats {
  memory: { total: number; used: number; free: number };
  disk: { total: number; used: number; free: number };
  ssl_cert_days: number;
  load: [number, number, number];
  uptime: { seconds: number; days: number; hours: number; minutes: number };
  go_runtime: {
    goroutines: number;
    heap_alloc: number;
    heap_sys: number;
    num_gc: number;
    go_version: string;
    gomaxprocs: number;
    goarch: string;
  };
  router_model: string;
  hostname: string;
  wan_status: string;
  default_gateway: string;
  dns_servers: string[];
  dns_resolving: boolean;
  invalid_config: boolean;
  platform: string;
  kernel_version: string;
  ip_interface: string;
  timezone: string;
  config_path: string;
  config_lines: number;
  boot_time: string;
}

export type VersionStatus = 'loading' | 'ready' | 'error';

export interface PreflightCacheEntry {
  kernel: 'xray' | 'mihomo';
  ready: boolean | null;
  at: number;
}

interface ParsedServiceResponse {
  data: ServiceStatusData | null;
  error: boolean;
  watchdog?: WatchdogStatus;
}

interface KernelSnapshot {
  xrayVersion: string;
  mihomoVersion: string;
  xray: string;
  mihomo: string;
}

// Шаг «Настройте» определяется по preflight активного ядра. Запрос не чаще
// раза в минуту на ядро и только в состоянии «остановлено». Ответ «не готово»
// или неизвестный (ошибка, не та форма) держится короче: шаг «Настройте»
// должен смениться после создания конфигурации без минутной задержки.
const PREFLIGHT_TTL_MS = 60_000;
const PREFLIGHT_RETRY_MS = 10_000;
const LOAD_HISTORY_LIMIT = 16;

let sessionController = new AbortController();
let restartRefreshTimer: ReturnType<typeof setTimeout> | null = null;

function createInitialServiceStatus(): ServiceStatus {
  return {
    xkeen: 'loading',
    xray: 'loading',
    mihomo: 'loading',
    xrayVersion: '',
    mihomoVersion: ''
  };
}

const state = $state({
  versionStatus: 'loading' as VersionStatus,
  version: '',
  panelVersion: '',
  serviceStatus: createInitialServiceStatus(),
  statusError: false,
  statusLoading: true,
  svcSnapshot: null as ServiceStatusData | null,
  watchdogStatus: null as WatchdogStatus | null,
  isResettingWatchdog: false,
  isRefreshing: false,
  systemStats: null as SystemStats | null,
  loadHistory: [] as number[],
  statsLastFetched: '',
  preflightCache: null as PreflightCacheEntry | null
});

export const shellTelemetry = {
  get versionStatus(): VersionStatus {
    return state.versionStatus;
  },
  get version(): string {
    return state.version;
  },
  get panelVersion(): string {
    return state.panelVersion;
  },
  get serviceStatus(): ServiceStatus {
    return state.serviceStatus;
  },
  get statusError(): boolean {
    return state.statusError;
  },
  get statusLoading(): boolean {
    return state.statusLoading;
  },
  get svcSnapshot(): ServiceStatusData | null {
    return state.svcSnapshot;
  },
  get watchdogStatus(): WatchdogStatus | null {
    return state.watchdogStatus;
  },
  get isResettingWatchdog(): boolean {
    return state.isResettingWatchdog;
  },
  get isRefreshing(): boolean {
    return state.isRefreshing;
  },
  get systemStats(): SystemStats | null {
    return state.systemStats;
  },
  get loadHistory(): number[] {
    return state.loadHistory;
  },
  get statsLastFetched(): string {
    return state.statsLastFetched;
  },
  get preflightCache(): PreflightCacheEntry | null {
    return state.preflightCache;
  },
  // Unknown until the first status poll: keep the capsule LED neutral
  // instead of reporting XKeen as stopped.
  get xkeenRunningForCapsule(): boolean | undefined {
    return state.serviceStatus.xkeen === 'loading'
      ? undefined
      : state.serviceStatus.xkeen === 'running';
  }
};

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isAbortError(err: unknown): boolean {
  return isPlainObject(err) && err.name === 'AbortError';
}

function isAuthError(err: unknown): boolean {
  return isPlainObject(err) && err.status === 401;
}

function isAbortOrAuthError(err: unknown): boolean {
  return isAbortError(err) || isAuthError(err);
}

function isSupportedKernel(kernel: string): kernel is 'xray' | 'mihomo' {
  return kernel === 'xray' || kernel === 'mihomo';
}

function linkSessionSignal(external?: AbortSignal): {
  signal: AbortSignal;
  release: () => void;
} {
  const sessionSignal = sessionController.signal;
  if (!external) {
    return { signal: sessionSignal, release: () => {} };
  }
  const combined = new AbortController();
  if (sessionSignal.aborted || external.aborted) {
    combined.abort();
    return { signal: combined.signal, release: () => {} };
  }
  const onAbort = () => combined.abort();
  sessionSignal.addEventListener('abort', onAbort, { once: true });
  external.addEventListener('abort', onAbort, { once: true });
  return {
    signal: combined.signal,
    release: () => {
      sessionSignal.removeEventListener('abort', onAbort);
      external.removeEventListener('abort', onAbort);
    }
  };
}

export function clearScheduledStatusRefresh(): void {
  if (restartRefreshTimer !== null) {
    clearTimeout(restartRefreshTimer);
    restartRefreshTimer = null;
  }
}

export function scheduleLiveStatusRefresh(delayMs = 3000): void {
  clearScheduledStatusRefresh();
  restartRefreshTimer = setTimeout(() => {
    restartRefreshTimer = null;
    void fetchLiveStatus();
  }, delayMs);
}

export function resetShellTelemetry(): void {
  clearScheduledStatusRefresh();
  sessionController.abort();
  sessionController = new AbortController();
  state.versionStatus = 'loading';
  state.version = '';
  state.panelVersion = '';
  state.serviceStatus = createInitialServiceStatus();
  state.statusError = false;
  state.statusLoading = true;
  state.svcSnapshot = null;
  state.watchdogStatus = null;
  state.isResettingWatchdog = false;
  state.isRefreshing = false;
  state.systemStats = null;
  state.loadHistory = [];
  state.statsLastFetched = '';
  state.preflightCache = null;
}

// WR-04: a plain "running"/"запущен" substring match also matches its own
// negation ("not running" / "не запущен"), misreporting a stopped service
// as running. Require the positive word AND the absence of a "not"/"не"
// immediately preceding it.
function guessXkeenRunning(text: string): boolean {
  const lower = text.toLowerCase();
  const hasRunningWord =
    /\brunning\b/.test(lower) ||
    /[\u0437][\u0430][\u043F][\u0443][\u0449][\u0435][\u043D]/.test(lower);
  const isNegated =
    /\bnot\s+running\b/.test(lower) ||
    /[\u043D][\u0435]\s*[\u0437][\u0430][\u043F][\u0443][\u0449][\u0435][\u043D]/.test(lower);
  return hasRunningWord && !isNegated;
}

async function parseLiveServiceResponse(
  svcRes: PromiseSettledResult<Response>
): Promise<ParsedServiceResponse> {
  if (svcRes.status !== 'fulfilled' || !svcRes.value.ok) {
    return { data: null, error: true };
  }
  const text = await svcRes.value.text();
  let parsed: ServiceStatusData | null = null;
  try {
    parsed = parseServiceStatus(JSON.parse(text));
  } catch {
    parsed = null;
  }
  if (parsed) {
    const watchdog = parsed.watchdog ? (parsed.watchdog as WatchdogStatus) : undefined;
    return { data: parsed, error: false, watchdog };
  }
  // Не JSON-конверт: запасной разбор по тексту ответа
  return { data: { is_running: guessXkeenRunning(text) }, error: false };
}

function applyServiceSnapshot(parsed: ParsedServiceResponse): XKeenState {
  state.statusError = parsed.error;
  state.svcSnapshot = parsed.data;
  if (parsed.watchdog) {
    state.watchdogStatus = parsed.watchdog;
  }
  const currentXkeenState = xkeenState(get(capabilities), parsed.data);
  state.serviceStatus = {
    ...state.serviceStatus,
    xkeen: xkeenCardStatus(currentXkeenState)
  };
  return currentXkeenState;
}

function extractKernelSnapshot(kernels: unknown): KernelSnapshot {
  if (!Array.isArray(kernels)) {
    return { xrayVersion: '', mihomoVersion: '', xray: 'error', mihomo: 'error' };
  }
  const xray = kernels.find((k: Kernel) => k.name === 'xray') as Kernel | undefined;
  const mihomo = kernels.find((k: Kernel) => k.name === 'mihomo') as Kernel | undefined;
  return {
    xrayVersion: xray?.current_version || '',
    mihomoVersion: mihomo?.current_version || '',
    xray: xray?.process_status || 'unknown',
    mihomo: mihomo?.process_status || 'unknown'
  };
}

async function fetchKernelsSnapshot(signal?: AbortSignal): Promise<KernelSnapshot | null> {
  try {
    const kernels = await apiFetchJSON<Kernel[]>('/api/kernels', { signal });
    return extractKernelSnapshot(kernels);
  } catch (e: unknown) {
    if (isAbortOrAuthError(e)) return null;
    return { xrayVersion: '', mihomoVersion: '', xray: 'error', mihomo: 'error' };
  }
}

function applyKernelSnapshot(snap: KernelSnapshot | null): void {
  if (!snap) return;
  state.serviceStatus = {
    ...state.serviceStatus,
    xray: snap.xray,
    mihomo: snap.mihomo,
    xrayVersion: snap.xrayVersion,
    mihomoVersion: snap.mihomoVersion
  };
}

function isPreflightCacheFresh(entry: PreflightCacheEntry | undefined, now: number): boolean {
  if (!entry) return false;
  const ttl = entry.ready === true ? PREFLIGHT_TTL_MS : PREFLIGHT_RETRY_MS;
  return now - entry.at < ttl;
}

async function fetchPreflightReady(
  kernel: 'xray' | 'mihomo',
  signal?: AbortSignal
): Promise<boolean | null> {
  const res = await apiFetch(`/api/config/preflight?kernel=${kernel}`, { signal });
  if (!res.ok) return null;
  const body = await res.json();
  const payload = isPlainObject(body?.data) ? body.data : body;
  return preflightConfigReady(kernel, payload);
}

export async function refreshPreflight(
  kernel: string,
  force = false,
  signal?: AbortSignal
): Promise<void> {
  if (!isSupportedKernel(kernel)) return;
  const now = Date.now();
  const existing = state.preflightCache?.kernel === kernel ? state.preflightCache : undefined;
  if (!force && isPreflightCacheFresh(existing, now)) return;

  const { signal: reqSignal, release } = linkSessionSignal(signal);
  // Метка времени ставится до ответа: параллельные опросы не дублируют запрос.
  state.preflightCache = { kernel, ready: existing?.ready ?? null, at: now };
  let ready: boolean | null = null;
  try {
    ready = await fetchPreflightReady(kernel, reqSignal);
  } catch (e: unknown) {
    if (reqSignal.aborted || isAbortOrAuthError(e)) return;
  } finally {
    release();
  }
  if (reqSignal.aborted) return;
  state.preflightCache = { kernel, ready, at: now };
}

function maybeRefreshPreflight(currentXkeenState: XKeenState, signal?: AbortSignal): void {
  if (currentXkeenState === 'stopped' && anyKernelInstalled(get(capabilities)) === true) {
    void refreshPreflight(get(activeKernelName), false, signal);
  }
}

export async function fetchLiveStatus(signal?: AbortSignal): Promise<void> {
  const { signal: reqSignal, release } = linkSessionSignal(signal);
  let settled = false;
  try {
    const [svcRes, kernelsRes] = await Promise.allSettled([
      apiFetch('/api/service/status', { signal: reqSignal }),
      fetchKernelsSnapshot(reqSignal)
    ]);
    if (reqSignal.aborted) return;
    if (svcRes.status === 'rejected' && isAbortOrAuthError(svcRes.reason)) return;
    const parsed = await parseLiveServiceResponse(svcRes);
    if (reqSignal.aborted) return;
    const currentXkeenState = applyServiceSnapshot(parsed);
    applyKernelSnapshot(kernelsRes.status === 'fulfilled' ? kernelsRes.value : null);
    settled = true;
    maybeRefreshPreflight(currentXkeenState, signal);
  } catch (e: unknown) {
    if (reqSignal.aborted || isAbortOrAuthError(e)) return;
    state.statusError = true;
    state.serviceStatus = { ...state.serviceStatus, xray: 'error', mihomo: 'error' };
    settled = true;
  } finally {
    release();
    if (settled) {
      state.statusLoading = false;
    }
  }
}

const statsTimestampFormatter = new Intl.DateTimeFormat('en-GB', {
  day: '2-digit',
  month: '2-digit',
  year: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23'
});

function formatStatsTimestamp(nowMs: number): string {
  const parts = statsTimestampFormatter.formatToParts(nowMs);
  const part = (type: Intl.DateTimeFormatPartTypes) =>
    parts.find((item) => item.type === type)?.value ?? '00';
  return `${part('day')}.${part('month')}.${part('year')} ${part('hour')}:${part('minute')}`;
}

export async function fetchSystemStats(signal?: AbortSignal): Promise<void> {
  const { signal: reqSignal, release } = linkSessionSignal(signal);
  try {
    const res = await apiFetch('/api/system/stats', { signal: reqSignal });
    if (reqSignal.aborted || !res.ok) return;
    const next = await res.json();
    if (reqSignal.aborted) return;
    // Неполный или чужой по форме ответ не затирает прежние данные и не роняет виджеты
    if (!isPlainObject(next) || !Array.isArray(next.load)) return;
    state.systemStats = next as unknown as SystemStats;
    state.loadHistory = [...state.loadHistory, next.load[0]].slice(-LOAD_HISTORY_LIMIT);
    state.statsLastFetched = formatStatsTimestamp(Date.now());
  } catch (e: unknown) {
    if (reqSignal.aborted || isAbortOrAuthError(e)) return;
  } finally {
    release();
  }
}

export async function fetchVersion(signal?: AbortSignal): Promise<void> {
  const { signal: reqSignal, release } = linkSessionSignal(signal);
  const tr = get(t);
  try {
    const data = await apiFetchJSON<{ version: string; panel_version: string }>('/api/version', {
      signal: reqSignal
    });
    if (reqSignal.aborted) return;
    state.version = data.version;
    state.panelVersion = data.panel_version;
    state.versionStatus = 'ready';
    rememberPanelVersion(data.panel_version);
    const updatedTo = detectPanelUpdate(data.panel_version);
    if (updatedTo) {
      showToast('success', tr('dash.panel_updated', { version: updatedTo }), 8000);
    }
  } catch (e: unknown) {
    if (reqSignal.aborted || isAbortOrAuthError(e)) return;
    state.version = '';
    state.panelVersion = '';
    state.versionStatus = 'error';
  } finally {
    release();
  }
}

async function extractResponseError(res: Response): Promise<string> {
  const raw = await res.text().catch(() => '');
  if (raw) {
    try {
      const errData = JSON.parse(raw) as { error?: string; message?: string } | null;
      return errData?.error || errData?.message || raw;
    } catch {
      return raw;
    }
  }
  return res.statusText;
}

export async function handleResetWatchdog(): Promise<void> {
  if (state.isResettingWatchdog) return;
  state.isResettingWatchdog = true;
  const tr = get(t);
  try {
    const res = await apiFetch('/api/service/watchdog/reset', { method: 'POST' });
    if (!res.ok) {
      const error = await extractResponseError(res);
      showToast('error', tr('watchdog.reset_failed', { error }));
      return;
    }
    await fetchLiveStatus();
  } catch (e: unknown) {
    if (isAuthError(e)) return;
    const message = e instanceof Error && e.message ? e.message : tr('app.error');
    showToast('error', tr('watchdog.reset_failed', { error: message }));
  } finally {
    state.isResettingWatchdog = false;
  }
}

export async function handleRefresh(): Promise<void> {
  if (state.isRefreshing) return;
  state.isRefreshing = true;
  try {
    await Promise.all([fetchCapabilities(), fetchLiveStatus(), fetchSystemStats(), fetchVersion()]);
    if (
      xkeenState(get(capabilities), state.svcSnapshot) === 'stopped' &&
      anyKernelInstalled(get(capabilities)) === true
    ) {
      await refreshPreflight(get(activeKernelName), true);
    }
  } finally {
    state.isRefreshing = false;
  }
}

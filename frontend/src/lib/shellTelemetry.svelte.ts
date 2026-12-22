import { fromStore, get } from 'svelte/store';
import { t, currentLang } from '../i18n';
import { capabilities, activeKernelName, isMihomo, showToast } from '../stores';
import { apiFetch, apiFetchJSON } from './api';
import { usePoller, type PollerControls } from './poller';
import { serviceAction } from './serviceControl';
import { rememberPanelVersion } from './panelHealth';
import { detectPanelUpdate } from './updateNotify';
import {
  parseServiceStatus,
  staleBadgeVisible,
  snapshotTimeLabel,
  type ServiceStatusData
} from './serviceStatus';
import { xkeenState, xkeenCardStatus } from './xkeenState';
import { nextStep, preflightConfigReady } from './nextStep';
import { anyKernelInstalled } from './navCaps';

interface KernelEntry {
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

export interface WatchdogBadge {
  cssClass: string;
  labelKey: string;
  hintKey: string;
}

export interface SparklineData {
  line: string;
  fill: string;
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

const PREFLIGHT_TTL_MS = 60_000;
const PREFLIGHT_RETRY_MS = 10_000;

const capsStore = fromStore(capabilities);
const activeKernelStore = fromStore(activeKernelName);
const isMihomoStore = fromStore(isMihomo);
const tStore = fromStore(t);
const langStore = fromStore(currentLang);

let versionRaw = $state<string | null>(null);
let panelVersionRaw = $state<string | null>(null);
let versionError = $state(false);

let serviceStatus = $state<ServiceStatus>({
  xkeen: 'loading',
  xray: 'loading',
  mihomo: 'loading',
  xrayVersion: '',
  mihomoVersion: ''
});
let statusError = $state(false);
let statusLoading = $state(true);
let svcSnapshot = $state<ServiceStatusData | null>(null);

let watchdogStatus = $state<WatchdogStatus | null>(null);
let isResettingWatchdog = $state(false);

let systemStats = $state<SystemStats | null>(null);
let loadHistory = $state<number[]>([]);
let statsLastFetched = $state('');
let isRefreshing = $state(false);

// Шаг «Настройте» определяется по preflight выбранного ядра. Запрос не чаще
// раза в минуту на ядро и только в состоянии «остановлено». Ответ «не готово»
// или неизвестный (ошибка, не та форма) держится короче: шаг «Настройте»
// должен смениться после создания конфигурации без минутной задержки.
let preflightCache = $state<{
  kernel: 'xray' | 'mihomo';
  ready: boolean | null;
  at: number;
} | null>(null);

const version = $derived(
  versionError ? tStore.current('app.error') : (versionRaw ?? tStore.current('app.loading'))
);
const panelVersion = $derived(
  versionError ? tStore.current('app.error') : (panelVersionRaw ?? tStore.current('app.loading'))
);
const xkeenVersion = $derived(versionRaw ?? '');

const xkeenStateValue = $derived(xkeenState(capsStore.current, svcSnapshot));
const statusAgeSeconds = $derived(svcSnapshot?.age_seconds);
const staleBadgeText = $derived(
  svcSnapshot && staleBadgeVisible(svcSnapshot) && statusAgeSeconds !== undefined
    ? tStore.current('svc.status_stale', {
        time: snapshotTimeLabel(statusAgeSeconds, Date.now(), langStore.current)
      })
    : null
);
const staleBadgeTitle = $derived(
  statusAgeSeconds !== undefined
    ? tStore.current('svc.status_stale_title', { seconds: String(statusAgeSeconds) })
    : ''
);

const isWatchdogIncident = $derived(
  watchdogStatus?.state === 'degraded' || watchdogStatus?.state === 'disarmed'
);

const watchdogBadge = $derived.by<WatchdogBadge | null>(() => {
  if (!watchdogStatus?.state) return null;
  switch (watchdogStatus.state) {
    case 'armed':
      return {
        cssClass: 'badge badge--tag badge-success',
        labelKey: 'watchdog.state_armed',
        hintKey: 'watchdog.state_armed_hint'
      };
    case 'idle':
      return {
        cssClass: 'badge badge--tag',
        labelKey: 'watchdog.state_idle',
        hintKey: 'watchdog.state_idle_hint'
      };
    case 'degraded':
      return {
        cssClass: 'badge badge--tag badge-danger',
        labelKey: 'watchdog.state_degraded',
        hintKey: 'watchdog.state_degraded_hint'
      };
    case 'disarmed':
      return {
        cssClass: 'badge badge--tag badge-warning',
        labelKey: 'watchdog.state_disarmed',
        hintKey: 'watchdog.state_disarmed_hint'
      };
    default:
      return null;
  }
});

function buildSparklineData(values: number[]): SparklineData | null {
  if (values.length < 2) return null;
  const w = 200;
  const h = 42;
  // Запас сверху над пиком, чтобы максимальная точка не прилипала к верхней границе.
  const max = Math.max(...values, 0.01) * 1.15;
  const pts = values.map((v, i) => {
    const x = (i / (values.length - 1)) * w;
    const y = h - 4 - (v / max) * (h - 10);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });
  const line = `M${pts.join(' L')}`;
  const fill = `${line} L${w},${h} L0,${h} Z`;
  return { line, fill };
}

const sparklineData = $derived(buildSparklineData(loadHistory));

// До первого ответа статуса держим индикатор капсулы нейтральным, не отмечая XKeen остановленным.
const xkeenRunningForCapsule = $derived(
  serviceStatus.xkeen === 'loading' ? undefined : serviceStatus.xkeen === 'running'
);

// Один следующий шаг для чистой системы (лестница). Пока capabilities не
// загружены или статус неизвестен, шаг не выдаётся.
const currentNextStep = $derived(
  capsStore.current === null
    ? null
    : nextStep({
        xkeen: xkeenStateValue,
        kernelsInstalled: anyKernelInstalled(capsStore.current),
        configReady:
          preflightCache !== null && preflightCache.kernel === activeKernelStore.current
            ? preflightCache.ready
            : null,
        isRunning: serviceStatus.xkeen === 'running'
      })
);

const nextStepKernelName = $derived(isMihomoStore.current ? 'Mihomo' : 'Xray');

// Пустое имя (нет ядра, конфликт, ответа ещё не было) — «ядро упало» не показывается.
const isKernelCrashed = $derived(
  serviceStatus.xkeen === 'running' &&
    ((activeKernelStore.current === 'mihomo' &&
      (serviceStatus.mihomo === 'stopped' || serviceStatus.mihomo === 'error')) ||
      (activeKernelStore.current === 'xray' &&
        (serviceStatus.xray === 'stopped' || serviceStatus.xray === 'error')))
);

const isDiskLow = $derived(
  systemStats !== null && Boolean(systemStats.disk) && systemStats.disk.free < 10 * 1024 * 1024
);

const isSSLExpiring = $derived(
  systemStats !== null && systemStats.ssl_cert_days >= 0 && systemStats.ssl_cert_days < 7
);

// Число замечаний для «пульта» на телефоне — те же условия, что у панели проблем.
const problemCount = $derived(
  [
    systemStats?.invalid_config,
    currentNextStep !== null,
    capsStore.current !== null &&
      !capsStore.current.mihomo?.api_reachable &&
      capsStore.current.mihomo?.process_running,
    capsStore.current !== null && capsStore.current.mihomo?.is_insecure_lan,
    isKernelCrashed,
    isDiskLow,
    isSSLExpiring,
    isWatchdogIncident
  ].filter(Boolean).length
);

// Шаг «установить XKeen / ядро / запустить» на телефоне уже назван «пультом» вместе с кнопкой
// перехода в «Службы»: в списке замечаний ниже он не повторяется и не входит в счётчик.
const pulseCoversStep = $derived(
  currentNextStep === 'install_xkeen' ||
    currentNextStep === 'install_kernel' ||
    currentNextStep === 'start'
);

// WR-04: простое совпадение подстроки "running"/"запущен" срабатывает и на отрицании
// ("not running" / "не запущен"), ошибочно показывая остановленную службу запущенной.
export function guessXkeenRunning(text: string): boolean {
  const lower = text.toLowerCase();
  const hasRunningWord =
    /\brunning\b/.test(lower) ||
    /[\u0437][\u0430][\u043F][\u0443][\u0449][\u0435][\u043D]/.test(lower);
  const isNegated =
    /\bnot\s+running\b/.test(lower) ||
    /[\u043D][\u0435]\s*[\u0437][\u0430][\u043F][\u0443][\u0449][\u0435][\u043D]/.test(lower);
  return hasRunningWord && !isNegated;
}

let preflightSeq = 0;
let liveStatusSeq = 0;
let statsSeq = 0;
let versionSeq = 0;

async function refreshPreflight(kernel: string, signal?: AbortSignal): Promise<void> {
  if (kernel !== 'xray' && kernel !== 'mihomo') return;
  const now = Date.now();
  if (preflightCache?.kernel === kernel) {
    const ttl = preflightCache.ready === true ? PREFLIGHT_TTL_MS : PREFLIGHT_RETRY_MS;
    if (now - preflightCache.at < ttl) return;
  }
  const seq = ++preflightSeq;
  const prevCache = preflightCache;
  // Метка времени ставится до ответа: параллельные опросы не дублируют запрос.
  const previous = prevCache?.kernel === kernel ? prevCache.ready : null;
  preflightCache = { kernel, ready: previous, at: now };
  let ready: boolean | null = null;
  try {
    const res = await apiFetch(`/api/config/preflight?kernel=${kernel}`, { signal });
    if (signal?.aborted || seq !== preflightSeq) {
      if (seq === preflightSeq) preflightCache = prevCache;
      return;
    }
    if (res.ok) {
      const body = await res.json();
      if (signal?.aborted || seq !== preflightSeq) {
        if (seq === preflightSeq) preflightCache = prevCache;
        return;
      }
      const payload =
        body && typeof body.data === 'object' && body.data !== null ? body.data : body;
      ready = preflightConfigReady(kernel, payload);
    }
  } catch (e: unknown) {
    const err = e as { name?: string; status?: number } | null;
    if (err?.name === 'AbortError' || err?.status === 401 || signal?.aborted) {
      if (seq === preflightSeq) preflightCache = prevCache;
      return;
    }
    if (seq !== preflightSeq) return;
  }
  if (seq !== preflightSeq) return;
  preflightCache = { kernel, ready, at: now };
}

async function fetchLiveStatus(signal?: AbortSignal): Promise<void> {
  const seq = ++liveStatusSeq;
  try {
    const svcRes = await apiFetch('/api/service/status', { signal });
    if (signal?.aborted || seq !== liveStatusSeq) return;

    let nextStatusError = false;
    let svcData: ServiceStatusData | null = null;
    let nextWatchdog: WatchdogStatus | undefined;
    if (svcRes.ok) {
      const text = await svcRes.text();
      if (signal?.aborted || seq !== liveStatusSeq) return;
      try {
        svcData = parseServiceStatus(JSON.parse(text));
      } catch {
        svcData = null;
      }
      if (svcData) {
        if (svcData.watchdog) {
          nextWatchdog = svcData.watchdog as WatchdogStatus;
        }
      } else {
        // Не JSON-конверт: запасной разбор по тексту ответа
        svcData = { is_running: guessXkeenRunning(text) };
      }
    } else {
      nextStatusError = true;
    }

    const currentCaps = get(capabilities);
    const currentXkeenState = xkeenState(currentCaps, svcData);

    // Версии и process_status ядер из /api/kernels
    let xrayVer = '';
    let mihomoVer = '';
    let xrayProcessStatus = 'unknown';
    let mihomoProcessStatus = 'unknown';
    try {
      const kernels = await apiFetchJSON<KernelEntry[]>('/api/kernels', { signal });
      if (signal?.aborted || seq !== liveStatusSeq) return;
      if (Array.isArray(kernels)) {
        for (const k of kernels) {
          if (k.name === 'xray') {
            xrayVer = k.current_version || '';
            xrayProcessStatus = k.process_status || 'unknown';
          }
          if (k.name === 'mihomo') {
            mihomoVer = k.current_version || '';
            mihomoProcessStatus = k.process_status || 'unknown';
          }
        }
      } else {
        xrayProcessStatus = 'error';
        mihomoProcessStatus = 'error';
      }
    } catch (e: unknown) {
      const err = e as { name?: string; status?: number } | null;
      if (err?.name === 'AbortError' || err?.status === 401 || signal?.aborted) return;
      if (seq !== liveStatusSeq) return;
      xrayProcessStatus = 'error';
      mihomoProcessStatus = 'error';
    }

    if (signal?.aborted || seq !== liveStatusSeq) return;
    if (nextWatchdog !== undefined) {
      watchdogStatus = nextWatchdog;
    }
    statusError = nextStatusError;
    svcSnapshot = svcData;
    serviceStatus = {
      xkeen: xkeenCardStatus(currentXkeenState),
      xray: xrayProcessStatus,
      mihomo: mihomoProcessStatus,
      xrayVersion: xrayVer,
      mihomoVersion: mihomoVer
    };
    statusLoading = false;

    if (currentXkeenState === 'stopped' && anyKernelInstalled(currentCaps) === true) {
      void refreshPreflight(get(activeKernelName), signal);
    }
  } catch (e: unknown) {
    const err = e as { name?: string; status?: number } | null;
    if (err?.name === 'AbortError' || err?.status === 401 || signal?.aborted) return;
    if (seq !== liveStatusSeq) return;
    statusError = true;
    const fallbackXkeen = xkeenCardStatus(xkeenState(get(capabilities), svcSnapshot));
    serviceStatus = {
      ...serviceStatus,
      xkeen: serviceStatus.xkeen === 'loading' ? fallbackXkeen : serviceStatus.xkeen,
      xray: 'error',
      mihomo: 'error'
    };
    statusLoading = false;
  }
}

async function fetchSystemStats(signal?: AbortSignal): Promise<void> {
  const seq = ++statsSeq;
  try {
    const res = await apiFetch('/api/system/stats', { signal });
    if (signal?.aborted || seq !== statsSeq) return;
    if (res.ok) {
      const next = await res.json();
      if (signal?.aborted || seq !== statsSeq) return;
      // Неполный или чужой по форме ответ не затирает прежние данные и не роняет виджеты
      if (!next || typeof next !== 'object' || !Array.isArray(next.load)) return;
      systemStats = next as SystemStats;
      loadHistory = [...loadHistory, next.load[0]].slice(-16);
      const d = new Date();
      const p = (n: number) => n.toString().padStart(2, '0');
      statsLastFetched = `${p(d.getDate())}.${p(d.getMonth() + 1)}.${String(d.getFullYear()).slice(2)} ${p(d.getHours())}:${p(d.getMinutes())}`;
    }
  } catch (e: unknown) {
    const err = e as { name?: string; status?: number } | null;
    if (err?.name === 'AbortError' || err?.status === 401) return;
  }
}

async function fetchVersion(): Promise<void> {
  const seq = ++versionSeq;
  try {
    const data = await apiFetchJSON<{ version: string; panel_version: string }>('/api/version');
    if (seq !== versionSeq) return;
    versionRaw = data.version;
    panelVersionRaw = data.panel_version;
    versionError = false;
    rememberPanelVersion(data.panel_version);
    const updatedTo = detectPanelUpdate(data.panel_version);
    if (updatedTo) {
      showToast('success', get(t)('dash.panel_updated', { version: updatedTo }), 8000);
    }
  } catch (e: unknown) {
    const err = e as { status?: number } | null;
    if (err?.status === 401 || seq !== versionSeq) return;
    versionError = true;
  }
}

async function handleRefresh(): Promise<void> {
  if (isRefreshing) return;
  isRefreshing = true;
  try {
    await Promise.all([fetchLiveStatus(), fetchSystemStats(), fetchVersion()]);
  } finally {
    isRefreshing = false;
  }
}

async function handleResetWatchdog(): Promise<void> {
  if (isResettingWatchdog) return;
  isResettingWatchdog = true;
  const tr = get(t);
  try {
    const res = await apiFetch('/api/service/watchdog/reset', { method: 'POST' });
    if (!res.ok) {
      let errMessage = '';
      try {
        const errData = await res.json();
        errMessage = errData?.error || errData?.message || '';
      } catch {
        errMessage = await res.text().catch(() => '');
      }
      showToast('error', tr('watchdog.reset_failed', { error: errMessage || res.statusText }));
      return;
    }
    await fetchLiveStatus();
  } catch (e: unknown) {
    const err = e as { status?: number; message?: string } | null;
    if (err?.status === 401) return;
    showToast('error', tr('watchdog.reset_failed', { error: err?.message || tr('app.error') }));
  } finally {
    isResettingWatchdog = false;
  }
}

let restartRefreshTimer: ReturnType<typeof setTimeout> | null = null;

async function restartXkeen(): Promise<void> {
  const tr = get(t);
  try {
    await serviceAction('restart');
    showToast('success', tr('app.restart') + ' XKeen...');
    if (restartRefreshTimer !== null) clearTimeout(restartRefreshTimer);
    restartRefreshTimer = setTimeout(() => {
      restartRefreshTimer = null;
      void fetchLiveStatus();
    }, 3000);
  } catch (e: unknown) {
    const err = e as { status?: number; message?: string } | null;
    if (err?.status === 401) return;
    showToast('error', err?.message || tr('app.error'));
  }
}

function resetTelemetryState(): void {
  preflightSeq++;
  liveStatusSeq++;
  statsSeq++;
  versionSeq++;
  versionRaw = null;
  panelVersionRaw = null;
  versionError = false;
  serviceStatus = {
    xkeen: 'loading',
    xray: 'loading',
    mihomo: 'loading',
    xrayVersion: '',
    mihomoVersion: ''
  };
  statusError = false;
  statusLoading = true;
  svcSnapshot = null;
  watchdogStatus = null;
  isResettingWatchdog = false;
  systemStats = null;
  loadHistory = [];
  statsLastFetched = '';
  isRefreshing = false;
  preflightCache = null;
}

let activeStarts = 0;
let livePoller: PollerControls | null = null;
let statsPoller: PollerControls | null = null;

function start(): () => void {
  activeStarts++;
  if (activeStarts === 1) {
    void fetchVersion();
    livePoller = usePoller((signal) => fetchLiveStatus(signal), 10000);
    statsPoller = usePoller((signal) => fetchSystemStats(signal), 5000);
  }

  let released = false;
  return () => {
    if (released) return;
    released = true;
    activeStarts = Math.max(0, activeStarts - 1);
    if (activeStarts === 0) {
      livePoller?.stop();
      livePoller = null;
      statsPoller?.stop();
      statsPoller = null;
      if (restartRefreshTimer !== null) {
        clearTimeout(restartRefreshTimer);
        restartRefreshTimer = null;
      }
      resetTelemetryState();
    }
  };
}

export const shellTelemetry = {
  get version(): string {
    return version;
  },
  get panelVersion(): string {
    return panelVersion;
  },
  get xkeenVersion(): string {
    return xkeenVersion;
  },
  get serviceStatus(): ServiceStatus {
    return serviceStatus;
  },
  get statusError(): boolean {
    return statusError;
  },
  get statusLoading(): boolean {
    return statusLoading;
  },
  get svcSnapshot(): ServiceStatusData | null {
    return svcSnapshot;
  },
  get xkeenStateValue() {
    return xkeenStateValue;
  },
  get staleBadgeText(): string | null {
    return staleBadgeText;
  },
  get staleBadgeTitle(): string {
    return staleBadgeTitle;
  },
  get watchdogStatus(): WatchdogStatus | null {
    return watchdogStatus;
  },
  get isResettingWatchdog(): boolean {
    return isResettingWatchdog;
  },
  get isWatchdogIncident(): boolean {
    return isWatchdogIncident;
  },
  get watchdogBadge(): WatchdogBadge | null {
    return watchdogBadge;
  },
  get systemStats(): SystemStats | null {
    return systemStats;
  },
  get loadHistory(): number[] {
    return loadHistory;
  },
  get statsLastFetched(): string {
    return statsLastFetched;
  },
  get sparklineData(): SparklineData | null {
    return sparklineData;
  },
  get xkeenRunningForCapsule(): boolean | undefined {
    return xkeenRunningForCapsule;
  },
  get currentNextStep() {
    return currentNextStep;
  },
  get nextStepKernelName(): string {
    return nextStepKernelName;
  },
  get isKernelCrashed(): boolean {
    return isKernelCrashed;
  },
  get isDiskLow(): boolean {
    return isDiskLow;
  },
  get isSSLExpiring(): boolean {
    return isSSLExpiring;
  },
  get problemCount(): number {
    return problemCount;
  },
  get pulseCoversStep(): boolean {
    return pulseCoversStep;
  },
  get isRefreshing(): boolean {
    return isRefreshing;
  },
  start,
  fetchLiveStatus,
  fetchSystemStats,
  fetchVersion,
  handleRefresh,
  handleResetWatchdog,
  restartXkeen
};

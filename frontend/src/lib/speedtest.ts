import { writable } from 'svelte/store';
import { apiFetchJSON } from './api';
import { onLayerEvent, post } from './configLayer';
import type { PingMemory, PingProfile } from './configProxies';

const PATH = '/api/configlayer/proxies/speedtest';

export interface SpeedProfile extends PingProfile {
  arch: string;
  cpus: number;
  mem_total_mb: number | null;
  limits: PingProfile['limits'] & {
    speed: { bytes: number; seconds: number; mem_need_mb: number };
  };
}

export interface SpeedQueueRow {
  ref: string;
  status: string;
  reason?: string;
  fingerprint?: string;
  generation?: string;
  kernel?: string;
  bytes?: number;
  expected_bytes?: number;
  quota_accounting?: string;
}

export interface SpeedBatch {
  id: string;
  state: 'running' | 'completed' | 'cancelled' | 'interrupted' | 'failed';
  scope: 'direct' | 'node' | 'group' | 'all';
  group?: string;
  total: number;
  done: number;
  skipped: number;
  expected_bytes: number;
  actual_bytes: number;
  current_ref?: string;
  started_at: string;
  finished_at?: string;
  memory_check: string;
  rows?: SpeedQueueRow[];
}

export interface SpeedResult {
  ref: string;
  kernel: string;
  kernel_version: string;
  fingerprint: string;
  at: string;
  router_class: PingProfile['class'];
  bytes: number;
  elapsed_ms: number;
  mbps?: number | null;
  latency_ms?: number | null;
  cpu_peak_pct?: number | null;
  cpu_bound: boolean;
  bypass: string;
  quota_accounting: string;
  status: string;
  reason?: string;
  stale?: boolean;
}

export interface SpeedSettings {
  direct_url: string;
  node_url?: string;
}

export interface SpeedAvailability {
  available: boolean;
  reason?: string;
  kernel?: string;
  route_generation?: string;
}

export interface SpeedCatalogSource {
  id: string;
  name: string;
  enabled: boolean;
}

export interface SpeedCatalogGroup {
  id: string;
  name: string;
  mode: string;
}

export interface SpeedCatalogNode {
  ref: string;
  source_id: string;
  source_name: string;
  display: string;
  protocol: string;
  fingerprint: string;
  groups: string[];
  availability: SpeedAvailability;
}

export interface SpeedCatalog {
  sources: SpeedCatalogSource[];
  groups: SpeedCatalogGroup[];
  nodes: SpeedCatalogNode[];
}

export interface SpeedSnapshot {
  profile: SpeedProfile;
  settings: SpeedSettings;
  heavy: { kind: '' | 'ping' | 'speedtest'; id: string };
  batch: SpeedBatch | null;
  results: SpeedResult[];
  catalog: SpeedCatalog;
  adapters: Record<string, { state: string; reason?: string }>;
  recovery_error?: boolean;
}

export interface SpeedError {
  code?: string;
  message?: string;
  data?: SpeedProfile;
  params?: PingMemory & { operation?: string };
}

export interface SpeedStart {
  batch_id: string;
  joined: boolean;
  batch: SpeedBatch;
}

export type SpeedLaunch =
  | { scope: 'direct'; confirmed?: true }
  | { scope: 'node'; node: string; confirmed?: true }
  | { scope: 'group'; group: string; confirmed?: true }
  | { scope: 'all'; confirmed?: true };

const REASONS = new Set([
  'kernel_stopped',
  'not_active_route',
  'route_unverified',
  'quota_unverified',
  'adapter_unverified',
  'measurement_path_missing',
  'unsupported',
  'need_xray',
  'need_mihomo',
  'direct_url_required',
  'invalid_url',
  'invalid_response',
  'download_failed',
  'empty_response',
  'timeout',
  'start_failed',
  'server_unreachable',
  'partial',
  'cancelled',
  'interrupted',
  'failed'
]);

/** Ключ локализованной серверной причины. Неизвестный код не подменяет успех. */
export function speedReasonKey(code: string): string {
  return REASONS.has(code) ? `speed.reason.${code}` : 'speed.reason.failed';
}

export const speedSnapshot = writable<SpeedSnapshot | null>(null);
export const speedReadError = writable(false);
let snapshotRequest = 0;
let latestSnapshot: Promise<void> = Promise.resolve();

export function loadSpeedtest(): Promise<void> {
  const request = ++snapshotRequest;
  const current = (async () => {
    try {
      const value = await apiFetchJSON<SpeedSnapshot>(PATH);
      if (request !== snapshotRequest) {
        await latestSnapshot;
        return;
      }
      speedSnapshot.set(value);
      speedReadError.set(false);
    } catch {
      if (request === snapshotRequest) speedReadError.set(true);
      else await latestSnapshot;
    }
  })();
  latestSnapshot = current;
  return current;
}

export function watchSpeedtest(): () => void {
  let refresh: ReturnType<typeof setTimeout> | undefined;
  let lastSpeedAt = 0;
  const refreshNow = (recordStamp = false) => {
    clearTimeout(refresh);
    refresh = undefined;
    if (recordStamp) lastSpeedAt = Date.now();
    void loadSpeedtest();
  };
  void loadSpeedtest();
  const offs = [
    onLayerEvent('proxies', (data) => {
      const event = data as { kind?: string } | undefined;
      if (
        event?.kind &&
        event.kind !== 'speedtest' &&
        event.kind !== 'heavy' &&
        event.kind !== 'batch' &&
        event.kind !== 'ping' &&
        event.kind !== 'select' &&
        event.kind !== 'structure'
      )
        return;
      const isSpeed = event?.kind === 'speedtest';
      const wait = isSpeed ? Math.max(0, 1000 - (Date.now() - lastSpeedAt)) : 0;
      if (wait === 0) {
        refreshNow(isSpeed || event?.kind === 'heavy');
        return;
      }
      if (refresh !== undefined) return;
      refresh = setTimeout(() => {
        refresh = undefined;
        lastSpeedAt = Date.now();
        void loadSpeedtest();
      }, wait);
    }),
    onLayerEvent('routing', () => refreshNow()),
    onLayerEvent('sources', () => refreshNow())
  ];
  return () => {
    clearTimeout(refresh);
    refresh = undefined;
    for (const off of offs) off();
  };
}

export function startSpeed(request: SpeedLaunch) {
  const body: { scope: string; node?: string; group?: string; confirmed?: true } = {
    scope: request.scope
  };
  if ('node' in request && request.node) body.node = request.node;
  if ('group' in request && request.group) body.group = request.group;
  if (request.confirmed) body.confirmed = true;
  return post<SpeedStart>(`${PATH}/start`, body);
}

export function startDirect(confirmed?: true) {
  return startSpeed({ scope: 'direct', confirmed });
}

export function cancelSpeedtest(batch_id: string) {
  return post<{ batch_id: string; batch: SpeedBatch }>(`${PATH}/cancel`, { batch_id });
}

export function saveSpeedSettings(settings: Partial<SpeedSettings>) {
  return apiFetchJSON<{ settings: SpeedSettings }>(`${PATH}/settings`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(settings)
  });
}

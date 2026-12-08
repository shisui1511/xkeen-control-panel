import { writable } from 'svelte/store';
import { apiFetchJSON } from './api';
import { onLayerEvent, post } from './configLayer';
import { PROXIES_BASE, type PingMemory, type PingProfile } from './configProxies';

const PATH = `${PROXIES_BASE}/speedtest`;

export interface SpeedProfile extends PingProfile {
  arch: string;
  cpus: number;
  mem_total_mb: number | null;
  limits: PingProfile['limits'] & {
    speed: { bytes: number; seconds: number; mem_need_mb: number };
  };
}

export interface SpeedBatch {
  id: string;
  state: 'running' | 'completed' | 'cancelled' | 'interrupted' | 'failed';
  scope: 'direct' | 'node' | 'group' | 'all';
  total: number;
  done: number;
  skipped: number;
  expected_bytes: number;
  actual_bytes: number;
  current_ref?: string;
  started_at: string;
  finished_at?: string;
  memory_check: string;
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
  params?: PingMemory;
}

export const speedSnapshot = writable<SpeedSnapshot | null>(null);
export const speedReadError = writable(false);
let snapshotRequest = 0;

export async function loadSpeedtest(): Promise<void> {
  const request = ++snapshotRequest;
  try {
    const value = await apiFetchJSON<SpeedSnapshot>(PATH);
    if (request !== snapshotRequest) return;
    speedSnapshot.set(value);
    speedReadError.set(false);
  } catch {
    if (request === snapshotRequest) speedReadError.set(true);
  }
}

export function watchSpeedtest(): () => void {
  let refresh: ReturnType<typeof setTimeout> | undefined;
  void loadSpeedtest();
  const off = onLayerEvent('proxies', (data) => {
    const event = data as { kind?: string } | undefined;
    if (event?.kind && event.kind !== 'speedtest' && event.kind !== 'heavy') return;
    if (refresh !== undefined) return;
    refresh = setTimeout(
      () => {
        refresh = undefined;
        void loadSpeedtest();
      },
      event?.kind === 'speedtest' ? 1000 : 0
    );
  });
  return () => {
    clearTimeout(refresh);
    off();
  };
}

export function startDirect(confirmed?: true) {
  return post<{ batch_id: string; joined: boolean; batch: SpeedBatch }>(`${PATH}/start`, {
    scope: 'direct',
    confirmed
  });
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

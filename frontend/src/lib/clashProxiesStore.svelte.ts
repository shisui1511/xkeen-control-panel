// Контроллер Clash API для страницы пользовательского профиля Mihomo (Proxies.svelte, PRX2-01).
// Управляет графом групп/узлов, защитой идущих замеров от фонового опроса, выбором узлов
// и расчётом задержек/истории.
import { fromStore, get } from 'svelte/store';
import { SvelteSet } from 'svelte/reactivity';
import { t, tp, currentLang } from '../i18n';
import { showToast } from '../stores';
import { apiFetch, apiFetchJSON } from './api';
import { BatchLatencyTester, type BatchProgressState, formatTimeAgo } from './batchLatencyTester';
import { getTargetUrl, getCurrentPingConfig } from './pingTargetStore';
import { classifyLatency, isSystemProxy, isProxyGroupType } from './proxyClassification';
import { getLastDelay, isProxyAlive, type NodeSnapshot } from './proxyStats';
import { preserveInFlightLatency } from './proxyMerge';
import { fetchClientExitIP } from './clientIp';

export interface ClashProxy {
  name: string;
  type: string;
  alive?: boolean;
  delay?: number;
  now?: string;
  all?: string[];
  provider?: string;
  history?: { time: string; delay: number }[];
}

export interface ClashProxyGroup {
  name: string;
  type: string;
  now: string;
  all: string[];
  alive?: boolean;
  delay?: number;
  history?: { time: string; delay: number }[];
  icon?: string;
}

const LOAD_TIMEOUT_MS = 10_000;
const STALE_LATENCY_MS = 300_000;
const EXIT_IP_REFRESH_DELAY_MS = 1_500;
const UNSAFE_OBJECT_KEYS = new Set(['__proto__', 'constructor', 'prototype']);
const PRIVATE_ICON_HOST_RE =
  /^(?:localhost|127\.\d+\.\d+\.\d+|10\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+|169\.254\.\d+\.\d+|0\.0\.0\.0|\[::1?\]|.*\.(?:local|lan))$/i;

function isSafeKey(key: string): boolean {
  return key !== '' && !UNSAFE_OBJECT_KEYS.has(key);
}

function ownProxy(map: Record<string, ClashProxy>, key: string): ClashProxy | undefined {
  return Object.prototype.hasOwnProperty.call(map, key) ? map[key] : undefined;
}

function safeExternalIconUrl(raw: unknown): string {
  const s = typeof raw === 'string' ? raw.trim() : '';
  if (!s) return '';
  try {
    const u = new URL(s);
    const allowedScheme = u.protocol === 'https:' || u.protocol === 'http:';
    if (!allowedScheme || u.username !== '' || u.password !== '') return '';
    const host = u.hostname.toLowerCase();
    return host !== '' && !PRIVATE_ICON_HOST_RE.test(host) ? u.href : '';
  } catch {
    return '';
  }
}

function mergeProviderProxies(
  rootProxies: Record<string, ClashProxy>,
  providersMap: Record<string, { proxies?: ClashProxy[] }>
): Record<string, ClashProxy> {
  const merged: Record<string, ClashProxy> = Object.create(null);
  for (const [name, proxy] of Object.entries(rootProxies)) {
    if (isSafeKey(name) && proxy) merged[name] = proxy;
  }
  for (const [provName, provData] of Object.entries(providersMap)) {
    if (!Array.isArray(provData?.proxies)) continue;
    for (const node of provData.proxies) {
      if (!node || !isSafeKey(node.name)) continue;
      const prev = ownProxy(merged, node.name);
      merged[node.name] = prev
        ? { ...prev, ...node, provider: provName }
        : { ...node, provider: provName };
    }
  }
  return merged;
}

function mapAndSortGroups(rootProxies: Record<string, ClashProxy>): ClashProxyGroup[] {
  const mapped: ClashProxyGroup[] = Object.values(rootProxies)
    .filter((p) => isProxyGroupType(p.type))
    .map((p) => ({
      name: p.name,
      type: p.type,
      now: p.now || '',
      all: p.all || [],
      alive: p.alive,
      delay: p.history?.[p.history.length - 1]?.delay,
      history: p.history || [],
      icon: safeExternalIconUrl((p as { icon?: unknown }).icon)
    }));

  const groupNames = new Set(mapped.map((g) => g.name));
  const isLeaf = (g: ClashProxyGroup): boolean => {
    if (g.name === 'GLOBAL') return false;
    return !g.all.some((member) => member !== g.name && groupNames.has(member));
  };

  mapped.sort((a, b) => {
    if (a.name === 'GLOBAL') return 1;
    if (b.name === 'GLOBAL') return -1;
    const aLeaf = isLeaf(a);
    const bLeaf = isLeaf(b);
    if (aLeaf !== bLeaf) return aLeaf ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
  return mapped;
}

function isIgnorableError(err: unknown): boolean {
  const e = err as { name?: string; status?: number } | null;
  return e?.name === 'AbortError' || e?.status === 401;
}

function messageOf(err: unknown, fallback: string): string {
  const msg = (err as { message?: unknown } | null)?.message;
  return typeof msg === 'string' && msg !== '' ? msg : fallback;
}

function currentIso(): string {
  return new Date().toISOString();
}

function uniqueStrings(items: string[]): string[] {
  const seen: Record<string, true> = Object.create(null);
  const out: string[] = [];
  for (const item of items) {
    if (!seen[item]) {
      seen[item] = true;
      out.push(item);
    }
  }
  return out;
}

export class ClashProxiesStore {
  private readonly trStore = fromStore(t);
  private readonly tpStore = fromStore(tp);

  groups = $state<ClashProxyGroup[]>([]);
  proxies = $state<Record<string, ClashProxy>>({});
  loading = $state(false);
  error = $state('');
  // Потрековое состояние тестируемых групп (D-16, G-90-7): SvelteSet мутируется на месте
  readonly testingGroupNames = new SvelteSet<string>();
  testingProxy = $state('');
  batchProgress = $state<BatchProgressState | null>(null);

  private readonly batchTester = new BatchLatencyTester();
  private loadTimeoutId: ReturnType<typeof setTimeout> | null = null;
  private exitIpTimeoutId: ReturnType<typeof setTimeout> | null = null;
  private fetchSeq = 0;
  private disposed = false;

  private clearLoadTimeout(): void {
    if (this.loadTimeoutId !== null) {
      clearTimeout(this.loadTimeoutId);
      this.loadTimeoutId = null;
    }
  }

  private armLoadTimeout(seq: number): void {
    this.clearLoadTimeout();
    this.loadTimeoutId = setTimeout(() => {
      if (this.loading && !this.disposed && seq === this.fetchSeq) {
        this.loading = false;
        this.error = get(t)('ds.empty.load_timeout');
      }
    }, LOAD_TIMEOUT_MS);
  }

  private recordFetchError(err: unknown): void {
    if (!isIgnorableError(err)) {
      this.error = messageOf(err, get(t)('proxies.load_error'));
    }
  }

  private commitFetchedProxies(
    rootProxies: Record<string, ClashProxy> | undefined,
    providersRes: PromiseSettledResult<{ providers: Record<string, { proxies?: ClashProxy[] }> }>,
    onLoaded?: (groups: ClashProxyGroup[]) => void
  ): void {
    const safeRoot = rootProxies ?? {};
    const providersMap =
      providersRes.status === 'fulfilled' ? (providersRes.value?.providers ?? {}) : {};
    const merged = mergeProviderProxies(safeRoot, providersMap);
    this.proxies = preserveInFlightLatency(merged, this.proxies, this.getProtectedNodeNames());
    this.groups = mapAndSortGroups(safeRoot);
    onLoaded?.(this.groups);
  }

  private getProtectedNodeNames(): Set<string> {
    if (this.testingGroupNames.size === 0 && !this.testingProxy) return new SvelteSet<string>();
    const protectedSet = new SvelteSet<string>();
    for (const groupName of this.testingGroupNames) {
      protectedSet.add(groupName);
      const group = this.groups.find((g) => g.name === groupName);
      if (group) {
        for (const node of group.all) protectedSet.add(node);
      }
    }
    if (this.testingProxy) protectedSet.add(this.testingProxy);
    return protectedSet;
  }

  private applyDelayMap(data: Record<string, unknown>): void {
    const nowIso = currentIso();
    for (const [nodeName, nodeDelay] of Object.entries(data)) {
      if (!isSafeKey(nodeName)) continue;
      const existing = ownProxy(this.proxies, nodeName);
      if (!existing) continue;
      const delayNum = typeof nodeDelay === 'number' ? nodeDelay : 0;
      const hist = existing.history ? [...existing.history] : [];
      hist.push({ time: nowIso, delay: delayNum });
      this.proxies[nodeName] = {
        ...existing,
        delay: delayNum,
        alive: delayNum > 0,
        history: hist
      };
    }
  }

  private applySingleDelay(
    nodeName: string,
    delay: number,
    historyItem?: { time: string; delay: number }
  ): void {
    if (!isSafeKey(nodeName)) return;
    const existing = ownProxy(this.proxies, nodeName);
    if (!existing) return;
    const hist = existing.history ? [...existing.history] : [];
    hist.push(historyItem ?? { time: currentIso(), delay });
    this.proxies[nodeName] = {
      ...existing,
      delay,
      alive: delay > 0,
      history: hist
    };
  }

  async fetchProxies(
    signal?: AbortSignal,
    onLoaded?: (groups: ClashProxyGroup[]) => void
  ): Promise<void> {
    if (this.disposed) return;
    const seq = ++this.fetchSeq;
    const reqSignal = signal instanceof AbortSignal ? signal : undefined;
    if (Object.keys(this.proxies).length === 0) {
      this.loading = true;
    }
    this.error = '';
    this.armLoadTimeout(seq);

    try {
      const [proxiesRes, providersRes] = await Promise.allSettled([
        apiFetchJSON<{ proxies: Record<string, ClashProxy> }>('/api/mihomo/proxy/proxies', {
          signal: reqSignal
        }),
        apiFetchJSON<{ providers: Record<string, { proxies?: ClashProxy[] }> }>(
          '/api/mihomo/proxy/providers/proxies',
          { signal: reqSignal }
        )
      ]);
      if (this.disposed || seq !== this.fetchSeq) return;

      if (proxiesRes.status === 'rejected') {
        this.recordFetchError(proxiesRes.reason);
        return;
      }
      this.commitFetchedProxies(proxiesRes.value?.proxies, providersRes, onLoaded);
    } catch (err) {
      if (!this.disposed && seq === this.fetchSeq) {
        this.recordFetchError(err);
      }
    } finally {
      if (seq === this.fetchSeq) {
        this.clearLoadTimeout();
        if (!this.disposed) this.loading = false;
      }
    }
  }

  async selectProxy(
    groupName: string,
    proxyName: string,
    onLoaded?: (groups: ClashProxyGroup[]) => void
  ): Promise<void> {
    const groupIndex = this.groups.findIndex((g) => g.name === groupName);
    if (groupIndex === -1) return;

    ++this.fetchSeq;
    const oldProxyName = this.groups[groupIndex].now;
    this.groups[groupIndex] = { ...this.groups[groupIndex], now: proxyName };
    const tr = get(t);

    try {
      const res = await apiFetch(`/api/mihomo/proxy/proxies/${encodeURIComponent(groupName)}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: proxyName })
      });
      if (!res.ok) throw new Error(tr('proxies.select_error'));
      if (this.disposed) return;
      showToast(
        'success',
        tr('proxies.quick_select_success', { group: groupName, node: proxyName })
      );
      await this.fetchProxies(undefined, onLoaded);
      if (this.disposed) return;
      if (this.exitIpTimeoutId !== null) clearTimeout(this.exitIpTimeoutId);
      this.exitIpTimeoutId = setTimeout(() => {
        this.exitIpTimeoutId = null;
        if (!this.disposed) void fetchClientExitIP(true, get(currentLang));
      }, EXIT_IP_REFRESH_DELAY_MS);
    } catch (err) {
      const currentIdx = this.groups.findIndex((g) => g.name === groupName);
      if (currentIdx !== -1 && this.groups[currentIdx]?.now === proxyName) {
        this.groups[currentIdx] = { ...this.groups[currentIdx], now: oldProxyName };
      }
      if (this.disposed || isIgnorableError(err)) return;
      showToast('error', tr('proxies.select_error'));
    }
  }

  async testGroupLatency(group: ClashProxyGroup): Promise<void> {
    if (this.testingGroupNames.has(group.name)) return;
    this.testingGroupNames.add(group.name);
    const tr = get(t);
    const pingConfig = getCurrentPingConfig();
    const targetUrl = getTargetUrl(pingConfig);
    const timeoutMs = pingConfig.timeoutMs;

    try {
      const res = await apiFetch(
        `/api/mihomo/proxy/group/${encodeURIComponent(group.name)}/delay?url=${encodeURIComponent(targetUrl)}&timeout=${timeoutMs}`,
        { method: 'GET' }
      );
      if (res.ok) {
        const data = await res.json();
        if (data && typeof data === 'object' && !this.disposed) {
          this.applyDelayMap(data as Record<string, unknown>);
          showToast('success', tr('proxies.test_group_success'));
          return;
        }
      }

      if (this.disposed) return;
      if (this.batchTester.isActive()) {
        showToast('info', tr('proxies.test_group_busy'));
        return;
      }

      const nodes = uniqueStrings(
        group.all.filter((node) => node && !isSystemProxy(node, ownProxy(this.proxies, node)?.type))
      );
      if (nodes.length === 0) return;

      await this.batchTester.run({
        nodes,
        targetUrl,
        timeoutMs,
        onProgressChange: (state) => {
          if (!this.disposed) this.batchProgress = state;
        },
        onNodeComplete: (node, delay, rawHistoryItem) => {
          if (!this.disposed) this.applySingleDelay(node, delay ?? 0, rawHistoryItem);
        }
      });
    } catch (err) {
      if (!this.disposed && !isIgnorableError(err)) {
        showToast('error', messageOf(err, tr('proxies.test_group_error')));
      }
    } finally {
      this.testingGroupNames.delete(group.name);
      if (!this.batchTester.isActive() && !this.disposed) {
        this.batchProgress = null;
      }
    }
  }

  async testProxyLatency(
    proxyName: string,
    onLoaded?: (groups: ClashProxyGroup[]) => void
  ): Promise<void> {
    this.testingProxy = proxyName;
    const tr = get(t);
    const pingConfig = getCurrentPingConfig();
    const targetUrl = getTargetUrl(pingConfig);
    const timeoutMs = pingConfig.timeoutMs;

    try {
      const isGroup =
        this.groups.some((g) => g.name === proxyName) ||
        isProxyGroupType(ownProxy(this.proxies, proxyName)?.type);
      if (isGroup) {
        await this.testSingleGroup(proxyName, targetUrl, timeoutMs, tr);
      } else {
        await this.testSingleNode(proxyName, targetUrl, timeoutMs, tr, onLoaded);
      }
    } catch (err) {
      if (!this.disposed && !isIgnorableError(err)) {
        showToast('error', messageOf(err, tr('proxies.load_error')));
      }
    } finally {
      if (!this.disposed && this.testingProxy === proxyName) this.testingProxy = '';
    }
  }

  private async testSingleGroup(
    groupName: string,
    targetUrl: string,
    timeoutMs: number,
    tr: (key: string) => string
  ): Promise<void> {
    const res = await apiFetch(
      `/api/mihomo/proxy/group/${encodeURIComponent(groupName)}/delay?url=${encodeURIComponent(targetUrl)}&timeout=${timeoutMs}`,
      { method: 'GET' }
    );
    if (!res.ok) throw new Error(tr('proxies.load_error'));
    const data = await res.json();
    if (data && typeof data === 'object' && !this.disposed) {
      this.applyDelayMap(data as Record<string, unknown>);
    }
  }

  private async testSingleNode(
    proxyName: string,
    targetUrl: string,
    timeoutMs: number,
    tr: (key: string) => string,
    onLoaded?: (groups: ClashProxyGroup[]) => void
  ): Promise<void> {
    const res = await apiFetch(
      `/api/mihomo/proxy/proxies/${encodeURIComponent(proxyName)}/delay?url=${encodeURIComponent(targetUrl)}&timeout=${timeoutMs}`,
      { method: 'GET' }
    );
    if (!res.ok) {
      const prov = ownProxy(this.proxies, proxyName)?.provider;
      if (prov) {
        await apiFetch(
          `/api/mihomo/proxy/providers/proxies/${encodeURIComponent(prov)}/healthcheck?url=${encodeURIComponent(targetUrl)}&timeout=${timeoutMs}`,
          { method: 'GET' }
        );
        await this.fetchProxies(undefined, onLoaded);
        return;
      }
      throw new Error(tr('proxies.load_error'));
    }
    const data = await res.json();
    const delay = typeof data?.delay === 'number' ? data.delay : 0;
    if (!this.disposed) this.applySingleDelay(proxyName, delay);
  }

  cancelBatch(): void {
    this.batchTester.cancel();
  }

  getEffectiveProxy = (proxyName: string): ClashProxy | undefined => {
    let currentName = proxyName;
    const visited: string[] = [];
    while (currentName && !visited.includes(currentName)) {
      visited.push(currentName);
      const p = ownProxy(this.proxies, currentName);
      if (!p) break;
      if (isProxyGroupType(p.type) && p.now) {
        if (p.now === currentName) break;
        currentName = p.now;
        continue;
      }
      return p;
    }
    return ownProxy(this.proxies, currentName);
  };

  getProxyDelay = (proxyName: string): number | undefined => {
    const eff = this.getEffectiveProxy(proxyName);
    if (eff) {
      const d = getLastDelay(eff);
      if (d !== undefined) return d;
    }
    const proxy = ownProxy(this.proxies, proxyName);
    return proxy ? getLastDelay(proxy) : undefined;
  };

  resolveNodeSnapshot = (name: string): NodeSnapshot | undefined => {
    const p = this.getEffectiveProxy(name);
    if (!p) return undefined;
    return {
      name: p.name,
      type: p.type,
      delay: this.getProxyDelay(p.name),
      alive: isProxyAlive(p)
    };
  };

  getProxyHistory = (proxyName: string): { time: string; delay: number }[] => {
    const eff = this.getEffectiveProxy(proxyName);
    if (eff?.history && eff.history.length > 0) return eff.history;
    return ownProxy(this.proxies, proxyName)?.history ?? [];
  };

  private getProxyLastTime(proxyName: string): number | null {
    const hist = this.getProxyHistory(proxyName);
    const last = hist[hist.length - 1];
    if (!last?.time) return null;
    const ts = Date.parse(last.time);
    return Number.isNaN(ts) ? null : ts;
  }

  private isLatencyStale(proxyName: string): boolean {
    const ts = this.getProxyLastTime(proxyName);
    return ts !== null && Date.now() - ts > STALE_LATENCY_MS;
  }

  getLatencyClass = (proxyName: string): string => {
    const proxy = this.getEffectiveProxy(proxyName) ?? ownProxy(this.proxies, proxyName);
    if (!proxy || isSystemProxy(proxy.name || proxyName, proxy.type)) return 'lat dim';
    const bucket = classifyLatency(this.getProxyDelay(proxyName), isProxyAlive(proxy));
    if (bucket === 'unchecked') return 'lat dim';
    const tone = bucket === 'fast' ? 'ok' : bucket === 'mid' ? 'mid' : 'bad';
    return this.isLatencyStale(proxyName) ? `lat ${tone} latency-stale` : `lat ${tone}`;
  };

  getLatencyText = (proxyName: string): string => {
    const tr = this.trStore.current;
    const proxy = this.getEffectiveProxy(proxyName) ?? ownProxy(this.proxies, proxyName);
    if (!proxy || isSystemProxy(proxy.name || proxyName, proxy.type)) return '—';
    const delay = this.getProxyDelay(proxyName);
    const bucket = classifyLatency(delay, isProxyAlive(proxy));
    if (bucket === 'unchecked') return '—';
    if (bucket === 'bad') return tr('proxies.rt.status.timeout');
    const prefix = this.isLatencyStale(proxyName) ? '~' : '';
    return `${prefix}${delay} ${tr('app.ms')}`;
  };

  getLatencyTitle = (proxyName: string): string => {
    const tr = this.trStore.current;
    const tpFn = this.tpStore.current;
    const proxy = this.getEffectiveProxy(proxyName) ?? ownProxy(this.proxies, proxyName);
    const delay = this.getProxyDelay(proxyName);
    const parts: string[] = [];

    if (delay !== undefined) {
      parts.push(delay === 0 ? tr('proxies.timeout') : `${delay} ${tr('app.ms')}`);
    } else {
      parts.push(tr('proxies.not_tested'));
    }

    const lastTime = this.getProxyLastTime(proxyName);
    if (lastTime) parts.push(formatTimeAgo(lastTime, tr));

    const nodeCount = proxy?.all?.length ?? 0;
    if (nodeCount > 0) parts.push(`${nodeCount} ${tpFn('proxies.nodes', nodeCount)}`);

    return parts.join(' · ');
  };

  dispose(): void {
    this.disposed = true;
    this.batchTester.cancel();
    this.clearLoadTimeout();
    if (this.exitIpTimeoutId !== null) {
      clearTimeout(this.exitIpTimeoutId);
      this.exitIpTimeoutId = null;
    }
  }
}

export function createClashProxiesStore(): ClashProxiesStore {
  return new ClashProxiesStore();
}

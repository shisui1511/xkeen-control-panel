<script lang="ts">
  import { pullToRefresh } from './lib/gestures';
  import { motion } from './lib/motion.svelte';
  import { onMount, onDestroy, type Snippet } from 'svelte';
  import { SvelteSet } from 'svelte/reactivity';
  import { t, tp, currentLang } from './i18n';
  import { usePoller } from './lib/poller';
  import {
    capabilities,
    fetchCapabilities,
    showToast,
    mihomoApiReady,
    mihomoApiState,
    isMihomo
  } from './stores';
  import { canLaunchMihomo, mihomoOfflineDesc } from './lib/mihomoOffline';
  import { apiFetch, apiFetchJSON } from './lib/api';
  import { switchKernel, notifySwitchOutcome } from './lib/serviceControl';
  import Skeleton from './components/Skeleton.svelte';
  import EmptyState from './components/EmptyState.svelte';
  import PlayIcon from './lib/components/icons/Play.svelte';
  import DownloadIcon from './lib/components/icons/Download.svelte';
  import WarningIcon from './lib/components/icons/Warning.svelte';
  import FloatingProgress from './components/FloatingProgress.svelte';
  import LatencyHistoryPopover from './components/LatencyHistoryPopover.svelte';
  import PageHeader from './PageHeader.svelte';
  import {
    BatchLatencyTester,
    type BatchProgressState,
    formatTimeAgo
  } from './lib/batchLatencyTester';
  import { getTargetUrl, getCurrentPingConfig } from './lib/pingTargetStore';
  import type { PollerControls } from './lib/poller';
  import {
    splitGroupsByRole,
    classifyGroupRole,
    classifyLatency,
    isSystemProxy,
    isProxyGroupType,
    type GroupRole
  } from './lib/proxyClassification';
  import {
    readPinnedCoreGroups,
    togglePinnedCoreGroup,
    readProxiesViewMode,
    writeProxiesViewMode,
    type ProxiesViewMode
  } from './lib/proxyViewPrefs';
  import {
    getLastDelay,
    isProxyAlive,
    computeObservatoryStats,
    groupMatchesLatencyFilter,
    type ObservatoryFilter,
    type NodeSnapshot
  } from './lib/proxyStats';
  import { preserveInFlightLatency } from './lib/proxyMerge';
  import ObservatoryPanel from './components/proxies/ObservatoryPanel.svelte';
  import QuickSelectPopover, {
    type QuickSelectNode
  } from './components/proxies/QuickSelectPopover.svelte';

  // Subcomponents for proxies (Plan 122-04 / ARCH-04)
  import ProxyFilterBar from './components/proxies/ProxyFilterBar.svelte';
  import ProxyGroupCard from './components/proxies/ProxyGroupCard.svelte';
  import ClientExitIpBadge from './components/network/ClientExitIpBadge.svelte';
  import MihomoModeSwitch from './components/proxies/MihomoModeSwitch.svelte';
  import { fetchClientExitIP } from './lib/clientIp';

  interface Props {
    onSwitchTab?: (tab: string) => void;
    /** Плашка под шапкой (страница «Прокси» при слое, свой профиль Mihomo); без неё разметка прежняя. */
    notice?: Snippet;
  }

  let { onSwitchTab = () => {}, notice }: Props = $props();

  const mihomoOffline = $derived($capabilities !== null && !$capabilities.mihomo.reachable);

  interface Proxy {
    name: string;
    type: string;
    alive?: boolean;
    delay?: number;
    now?: string;
    all?: string[];
    provider?: string;
    history?: { time: string; delay: number }[];
  }

  interface ProxyGroup {
    name: string;
    type: string;
    now: string;
    all: string[];
    alive?: boolean;
    delay?: number;
    history?: { time: string; delay: number }[];
    icon?: string;
  }

  // Groups and Proxies states
  let groups = $state<ProxyGroup[]>([]);
  let proxies = $state<Record<string, Proxy>>({});
  let loading = $state(false);
  let error = $state('');
  // Потрековое состояние тестируемых групп (D-16, G-90-7): SvelteSet мутируется на
  // месте, чтения в шаблоне и в derived остаются реактивными.
  const testingGroupNames = new SvelteSet<string>();
  let testingProxy = $state('');

  function markGroupTesting(name: string) {
    testingGroupNames.add(name);
  }

  function unmarkGroupTesting(name: string) {
    testingGroupNames.delete(name);
  }
  let loadTimeoutId: ReturnType<typeof setTimeout> | null = null;
  const collapsedGroups = new SvelteSet<string>();
  let filterQuery = $state('');
  let seenGroups = $state(new Set<string>());
  const pendingTimeouts: ReturnType<typeof setTimeout>[] = [];

  // Core-routing segmentation state (D-01, D-04)
  let pinnedCoreGroups = $state<string[]>(readPinnedCoreGroups());
  let groupCardEls = $state<Record<string, HTMLElement | null>>({});

  // Interactive observatory filter (D-08)
  let observatoryFilter = $state<ObservatoryFilter>(null);

  // Quick-Select popover state (D-13)
  let quickSelect = $state<{ groupName: string; anchor: HTMLElement } | null>(null);

  // Batch testing & latency history state
  // proxiesPoller опрашивает прокси ядра и идёт только пока API Mihomo отвечает.
  let proxiesPoller = $state<PollerControls | null>(null);
  const batchTester = new BatchLatencyTester();
  let batchProgress = $state<BatchProgressState | null>(null);
  let activePopover = $state<{
    name: string;
    history: { time: string; delay: number }[];
    el: HTMLElement;
  } | null>(null);
  let popoverHoverTimeout: ReturnType<typeof setTimeout> | null = null;

  // View mode state (D-17)
  const initialViewMode = readProxiesViewMode();
  let viewMode = $state<ProxiesViewMode>(initialViewMode);
  function setViewMode(mode: ProxiesViewMode) {
    viewMode = mode;
    writeProxiesViewMode(mode);
  }
  // Первичная запись нормализует сохранённое значение; дальше пишет setViewMode.
  writeProxiesViewMode(initialViewMode);

  // Chunked rendering state (D-20)
  const NODE_RENDER_CHUNK = 50;
  let nodeRenderLimit = $state<Record<string, number>>({});

  function getRenderLimit(groupName: string): number {
    return nodeRenderLimit[groupName] ?? NODE_RENDER_CHUNK;
  }

  function increaseRenderLimit(groupName: string, total: number) {
    const current = getRenderLimit(groupName);
    const next = Math.min(total, current + NODE_RENDER_CHUNK);
    nodeRenderLimit[groupName] = next;
  }

  let searchDebouncedQuery = $state('');
  let searchTimeoutId: ReturnType<typeof setTimeout> | null = null;

  function handleSearchInput() {
    if (searchTimeoutId) clearTimeout(searchTimeoutId);
    searchTimeoutId = setTimeout(() => {
      searchDebouncedQuery = filterQuery;
    }, 200);
  }

  function collapseAll() {
    collapsedGroups.clear();
    groups.forEach((g) => collapsedGroups.add(g.name));
    nodeRenderLimit = {};
  }

  function expandAll() {
    // Сброс лимитов до NODE_RENDER_CHUNK по умолчанию для каждой группы
    nodeRenderLimit = {};
    const groupNames = groups.map((g) => g.name);
    const BATCH_SIZE = 4;

    for (let i = 0; i < groupNames.length; i += BATCH_SIZE) {
      const batch = groupNames.slice(i, i + BATCH_SIZE);
      const delay = Math.floor(i / BATCH_SIZE) * 16;
      safeTimeout(() => {
        batch.forEach((name) => collapsedGroups.delete(name));
      }, delay);
    }
  }

  function getFilteredNodes(group: ProxyGroup, query: string): string[] {
    if (query.trim() === '') return group.all;
    const groupNameMatch = group.name.toLowerCase().includes(query.trim().toLowerCase());
    if (groupNameMatch) return group.all;
    return group.all.filter((node) => node.toLowerCase().includes(query.trim().toLowerCase()));
  }

  let filteredGroups = $derived(
    groups.filter((g) => {
      const matchesFilter = groupMatchesLatencyFilter(
        g.all,
        observatoryFilter,
        resolveNodeSnapshot
      );
      if (!matchesFilter) return false;
      if (searchDebouncedQuery.trim() === '') return true;
      const groupMatch = g.name.toLowerCase().includes(searchDebouncedQuery.trim().toLowerCase());
      const nodesMatch = g.all.some((node) =>
        node.toLowerCase().includes(searchDebouncedQuery.trim().toLowerCase())
      );
      return groupMatch || nodesMatch;
    })
  );

  // Core-routing segmentation (D-01, D-04) — depends on filteredGroups above.
  let proxyTypeMap = $derived(
    Object.fromEntries(Object.entries(proxies).map(([k, v]) => [k, v?.type]))
  );
  let groupSections = $derived(
    splitGroupsByRole(filteredGroups, new Set(pinnedCoreGroups), proxyTypeMap)
  );
  let coreNodesCount = $derived(groupSections.core.reduce((s, g) => s + g.all.length, 0));
  let serviceNodesCount = $derived(groupSections.service.reduce((s, g) => s + g.all.length, 0));
  let systemNodesCount = $derived(groupSections.system.reduce((s, g) => s + g.all.length, 0));

  function getEffectiveProxy(proxyName: string): Proxy | undefined {
    let currentName = proxyName;
    const visited: string[] = [];
    while (currentName && !visited.includes(currentName)) {
      visited.push(currentName);
      const p = proxies[currentName];
      if (!p) break;
      if (isProxyGroupType(p.type) && p.now) {
        if (p.now === currentName) break;
        currentName = p.now;
        continue;
      }
      return p;
    }
    return proxies[currentName];
  }

  function updateCollapsed() {
    const current = new Set(groups.map((g) => g.name));
    for (const name of [...collapsedGroups]) {
      if (!current.has(name)) collapsedGroups.delete(name);
    }
    const pinnedNames = new Set(pinnedCoreGroups);
    for (const g of groups) {
      if (!seenGroups.has(g.name)) {
        collapsedGroups.add(g.name);
      }
      seenGroups.add(g.name);
      // Служебные мини-карточки (D-03): свернутое состояние по умолчанию, не
      // только при первом появлении — разворачивать в них нечего.
      if (classifyGroupRole(g, groups, pinnedNames, proxyTypeMap) === 'system') {
        collapsedGroups.add(g.name);
      }
    }
  }

  function toggleCollapse(groupName: string) {
    if (collapsedGroups.has(groupName)) {
      collapsedGroups.delete(groupName);
    } else {
      collapsedGroups.add(groupName);
      delete nodeRenderLimit[groupName];
    }
  }

  // .gc-head is a non-button div[role="button"] (Pitfall 1 / D-02, D-13): nested
  // interactive elements (breadcrumb chip, pin button) mark themselves with
  // D-02: scrolls to and briefly highlights the parent group's card in the
  // Core section when a breadcrumb chip in a service card is clicked.
  function focusGroupCard(name: string) {
    const el = groupCardEls[name];
    if (!el) return;
    el.scrollIntoView({ behavior: motion.reduced ? 'auto' : 'smooth', block: 'center' });
    el.classList.add('flash-highlight');
    safeTimeout(() => {
      el.classList.remove('flash-highlight');
    }, 1400);
  }

  let groupFilters = $state<Record<string, 'all' | 'working' | 'timeouts' | 'latency'>>({});

  function getFilteredGroupNodes(groupName: string, allNodes: string[]): string[] {
    const filter = groupFilters[groupName] || 'all';
    let list = [...allNodes];
    if (filter === 'working') {
      list = list.filter((name) => {
        const p = proxies[name];
        const delay = getProxyDelay(name);
        return delay !== undefined && classifyLatency(delay, isProxyAlive(p)) !== 'bad';
      });
    } else if (filter === 'timeouts') {
      list = list.filter((name) => {
        const p = proxies[name];
        const delay = getProxyDelay(name);
        return delay === undefined || classifyLatency(delay, isProxyAlive(p)) === 'bad';
      });
    } else if (filter === 'latency') {
      list.sort((a, b) => {
        const delayA = getProxyDelay(a) ?? 99999;
        const delayB = getProxyDelay(b) ?? 99999;
        return delayA - delayB;
      });
    }
    return list;
  }

  let observatoryStats = $derived(computeObservatoryStats(proxies));

  // Имена узлов, чьи поля измерения (delay/alive/history) сейчас защищены от
  // затирания ответом фонового опроса (G-90-7): сами тестируемые группы, все
  // узлы внутри них и одиночный узел из testProxyLatency(). Дешёвая при простое.
  function getProtectedNodeNames(): Set<string> {
    if (testingGroupNames.size === 0 && !testingProxy) return new Set();
    const names: string[] = [];
    for (const groupName of testingGroupNames) {
      names.push(groupName);
      const group = groups.find((g) => g.name === groupName);
      if (group) names.push(...group.all);
    }
    if (testingProxy) names.push(testingProxy);
    return new Set(names);
  }

  async function fetchProxies(signal?: AbortSignal) {
    const reqSignal = signal instanceof AbortSignal ? signal : undefined;
    if (Object.keys(proxies).length === 0) {
      loading = true;
    }
    error = '';
    if (loadTimeoutId) clearTimeout(loadTimeoutId);
    loadTimeoutId = setTimeout(() => {
      if (loading) {
        loading = false;
        error = $t('ds.empty.load_timeout');
      }
    }, 10000);
    try {
      const [proxiesRes, providersRes] = await Promise.allSettled([
        apiFetchJSON<{ proxies: Record<string, any> }>('/api/mihomo/proxy/proxies', {
          signal: reqSignal
        }),
        apiFetchJSON<{ providers: Record<string, any> }>('/api/mihomo/proxy/providers/proxies', {
          signal: reqSignal
        })
      ]);

      if (proxiesRes.status === 'rejected') {
        const e = proxiesRes.reason;
        if (e?.name !== 'AbortError' && e?.status !== 401) {
          error = e?.message || $t('proxies.load_error');
        }
      }

      const rootProxies = proxiesRes.status === 'fulfilled' ? proxiesRes.value?.proxies || {} : {};
      const providersMap =
        providersRes.status === 'fulfilled' ? providersRes.value?.providers || {} : {};

      const mergedProxies: Record<string, any> = { ...rootProxies };

      for (const [provName, provData] of Object.entries(providersMap)) {
        if (provData && Array.isArray((provData as any).proxies)) {
          for (const node of (provData as any).proxies) {
            if (!node || !node.name) continue;
            if (!mergedProxies[node.name]) {
              mergedProxies[node.name] = { ...node, provider: provName };
            } else {
              mergedProxies[node.name] = {
                ...mergedProxies[node.name],
                ...node,
                provider: provName
              };
            }
          }
        }
      }

      proxies = preserveInFlightLatency(mergedProxies, proxies, getProtectedNodeNames());

      const mappedGroups = Object.values(rootProxies)
        .filter((p: Proxy) => isProxyGroupType(p.type))
        .map((p: any) => ({
          name: p.name,
          type: p.type,
          now: p.now || '',
          all: p.all || [],
          alive: p.alive,
          delay: p.history?.[p.history.length - 1]?.delay,
          history: p.history || [],
          icon: String(p.icon || '').trim()
        }));

      const groupNames = new Set(mappedGroups.map((g) => g.name));
      const isLeaf = (g: any) => {
        if (g.name === 'GLOBAL') return false;
        return !g.all.some((member: string) => member !== g.name && groupNames.has(member));
      };

      mappedGroups.sort((a, b) => {
        if (a.name === 'GLOBAL') return 1;
        if (b.name === 'GLOBAL') return -1;

        const aLeaf = isLeaf(a);
        const bLeaf = isLeaf(b);

        if (aLeaf && !bLeaf) return -1;
        if (!aLeaf && bLeaf) return 1;

        return a.name.localeCompare(b.name);
      });

      groups = mappedGroups;
      updateCollapsed();
    } catch (e: any) {
      if (e?.name !== 'AbortError' && e?.status !== 401) {
        error = e.message;
      }
    } finally {
      if (loadTimeoutId) {
        clearTimeout(loadTimeoutId);
        loadTimeoutId = null;
      }
      loading = false;
    }
  }

  async function selectProxy(groupName: string, proxyName: string) {
    const groupIndex = groups.findIndex((g) => g.name === groupName);
    if (groupIndex === -1) return;

    const oldProxyName = groups[groupIndex].now;
    groups[groupIndex] = {
      ...groups[groupIndex],
      now: proxyName
    };

    try {
      const res = await apiFetch(`/api/mihomo/proxy/proxies/${encodeURIComponent(groupName)}`, {
        method: 'PUT',
        headers: {
          'Content-Type': 'application/json'
        },
        body: JSON.stringify({ name: proxyName })
      });
      if (!res.ok) throw new Error($t('proxies.select_error'));
      showToast(
        'success',
        $t('proxies.quick_select_success', { group: groupName, node: proxyName })
      );
      await fetchProxies();
      setTimeout(() => {
        fetchClientExitIP(true, $currentLang);
      }, 1500);
    } catch (e: any) {
      groups[groupIndex] = {
        ...groups[groupIndex],
        now: oldProxyName
      };
      if (e?.status === 401) return;
      showToast('error', $t('proxies.select_error'));
    }
  }

  function openQuickSelect(anchor: HTMLElement, groupName: string) {
    if (quickSelect?.groupName === groupName) {
      quickSelect = null;
    } else {
      quickSelect = { groupName, anchor };
    }
  }

  async function handleQuickSelect(nodeName: string) {
    if (!quickSelect) return;
    const groupName = quickSelect.groupName;
    const grp = groups.find((g) => g.name === groupName);
    quickSelect = null;
    if (!grp || grp.type.toLowerCase() !== 'selector') return;
    await selectProxy(groupName, nodeName);
  }

  function buildQuickSelectNodes(group: ProxyGroup): QuickSelectNode[] {
    return group.all.map((name) => {
      const delay = getProxyDelay(name);
      const eff = getEffectiveProxy(name);
      const alive = eff ? isProxyAlive(eff) : proxies[name] ? isProxyAlive(proxies[name]) : true;
      const bucket = classifyLatency(delay, alive);
      return {
        name,
        isGroup: !!groups.find((g) => g.name === name),
        bucket,
        delay,
        latencyText: getLatencyText(name),
        latencyClass: getLatencyClass(name)
      };
    });
  }

  function isLatencyStale(proxyName: string): boolean {
    const hist = getProxyHistory(proxyName);
    if (!hist || hist.length === 0) return false;
    const lastItem = hist[hist.length - 1];
    if (!lastItem?.time) return false;
    const timestamp = new Date(lastItem.time).getTime();
    if (isNaN(timestamp)) return false;
    return Date.now() - timestamp > 300000; // 5 minutes TTL
  }

  function getProxyLastTime(proxyName: string): number | null {
    const hist = getProxyHistory(proxyName);
    if (!hist || hist.length === 0) return null;
    const lastItem = hist[hist.length - 1];
    if (!lastItem?.time) return null;
    const t = new Date(lastItem.time).getTime();
    return isNaN(t) ? null : t;
  }

  function getLatencyTitle(proxyName: string): string {
    const eff = getEffectiveProxy(proxyName);
    const proxy = eff || proxies[proxyName];
    const delay = getProxyDelay(proxyName);
    const parts: string[] = [];

    if (delay !== undefined) {
      parts.push(delay === 0 ? $t('proxies.timeout') : `${delay} ${$t('app.ms')}`);
    } else {
      parts.push($t('proxies.not_tested'));
    }

    const lastTime = getProxyLastTime(proxyName);
    if (lastTime) {
      parts.push(formatTimeAgo(lastTime, $t));
    }

    if (proxy && (proxy.all?.length ?? 0) > 0) {
      parts.push(`${proxy.all?.length} ${$tp('proxies.nodes', proxy.all?.length ?? 0)}`);
    }

    return parts.join(' · ');
  }

  function handleBadgeMouseEnter(e: MouseEvent, proxyName: string) {
    if (popoverHoverTimeout) clearTimeout(popoverHoverTimeout);
    const target = e.currentTarget as HTMLElement;
    popoverHoverTimeout = setTimeout(() => {
      const history = getProxyHistory(proxyName);
      if (history && history.length > 0) {
        activePopover = {
          name: proxyName,
          history,
          el: target
        };
      }
    }, 400);
  }

  function handleBadgeMouseLeave() {
    if (popoverHoverTimeout) {
      clearTimeout(popoverHoverTimeout);
      popoverHoverTimeout = null;
    }
  }

  function handleBadgeClick(e: MouseEvent | KeyboardEvent, proxyName: string) {
    e.stopPropagation();
    if (popoverHoverTimeout) {
      clearTimeout(popoverHoverTimeout);
      popoverHoverTimeout = null;
    }
    const target = e.currentTarget as HTMLElement;
    const history = getProxyHistory(proxyName);
    if (activePopover?.name === proxyName) {
      activePopover = null;
    } else if (history && history.length > 0) {
      activePopover = {
        name: proxyName,
        history,
        el: target
      };
    }
  }

  async function testGroupLatency(group: ProxyGroup) {
    if (testingGroupNames.has(group.name)) return;
    markGroupTesting(group.name);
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
        if (data && typeof data === 'object') {
          for (const [nodeName, nodeDelay] of Object.entries(data)) {
            const delayNum = typeof nodeDelay === 'number' ? nodeDelay : 0;
            if (proxies[nodeName]) {
              const hist = proxies[nodeName].history ? [...proxies[nodeName].history!] : [];
              hist.push({ time: new Date().toISOString(), delay: delayNum });
              proxies[nodeName] = {
                ...proxies[nodeName],
                delay: delayNum,
                alive: delayNum > 0,
                history: hist
              };
            }
          }
          showToast('success', $t('proxies.test_group_success'));
          return;
        }
      }

      // Fallback to batch tester. Общий тестер один на всю страницу и остаётся
      // строго одиночным — если он уже занят другой группой, молчать нельзя
      // (T-90-08-05): сообщаем тостом и выходим, не плодя параллельный прогон.
      if (batchTester.isActive()) {
        showToast('info', $t('proxies.test_group_busy'));
        return;
      }

      const nodes = Array.from(
        new Set(group.all.filter((node) => node && !isSystemProxy(node, proxies[node]?.type)))
      );
      if (nodes.length === 0) return;

      await batchTester.run({
        nodes,
        targetUrl,
        timeoutMs,
        onProgressChange: (state) => {
          batchProgress = state;
        },
        onNodeComplete: (node, delay, rawHistoryItem) => {
          if (proxies[node]) {
            const currentHist = proxies[node].history ? [...proxies[node].history!] : [];
            if (rawHistoryItem) {
              currentHist.push(rawHistoryItem);
            }
            proxies[node] = {
              ...proxies[node],
              delay: delay ?? 0,
              alive: (delay ?? 0) > 0,
              history: currentHist
            };
          }
        }
      });
    } catch (err: any) {
      if (err?.name !== 'AbortError') {
        showToast('error', err?.message || $t('proxies.test_group_error'));
      }
    } finally {
      unmarkGroupTesting(group.name);
      if (!batchTester.isActive()) {
        batchProgress = null;
      }
    }
  }

  async function testProxyLatency(proxyName: string) {
    testingProxy = proxyName;
    const pingConfig = getCurrentPingConfig();
    const targetUrl = getTargetUrl(pingConfig);
    const timeoutMs = pingConfig.timeoutMs;

    try {
      const isGroup =
        groups.some((g) => g.name === proxyName) || isProxyGroupType(proxies[proxyName]?.type);

      if (isGroup) {
        const res = await apiFetch(
          `/api/mihomo/proxy/group/${encodeURIComponent(proxyName)}/delay?url=${encodeURIComponent(targetUrl)}&timeout=${timeoutMs}`,
          { method: 'GET' }
        );
        if (!res.ok) throw new Error($t('proxies.load_error'));
        const data = await res.json();
        if (data && typeof data === 'object') {
          for (const [nodeName, nodeDelay] of Object.entries(data)) {
            const delayNum = typeof nodeDelay === 'number' ? nodeDelay : 0;
            if (proxies[nodeName]) {
              const hist = proxies[nodeName].history ? [...proxies[nodeName].history!] : [];
              hist.push({ time: new Date().toISOString(), delay: delayNum });
              proxies[nodeName] = {
                ...proxies[nodeName],
                delay: delayNum,
                alive: delayNum > 0,
                history: hist
              };
            }
          }
        }
      } else {
        const res = await apiFetch(
          `/api/mihomo/proxy/proxies/${encodeURIComponent(proxyName)}/delay?url=${encodeURIComponent(targetUrl)}&timeout=${timeoutMs}`,
          { method: 'GET' }
        );
        if (!res.ok) {
          const prov = proxies[proxyName]?.provider;
          if (prov) {
            await apiFetch(
              `/api/mihomo/proxy/providers/proxies/${encodeURIComponent(prov)}/healthcheck?url=${encodeURIComponent(targetUrl)}&timeout=${timeoutMs}`,
              { method: 'GET' }
            );
            await fetchProxies();
            return;
          }
          throw new Error($t('proxies.load_error'));
        }
        const data = await res.json();
        const delay = typeof data?.delay === 'number' ? data.delay : 0;
        if (proxies[proxyName]) {
          const currentHist = proxies[proxyName].history ? [...proxies[proxyName].history!] : [];
          currentHist.push({
            time: new Date().toISOString(),
            delay
          });
          proxies[proxyName] = {
            ...proxies[proxyName],
            delay,
            alive: delay > 0,
            history: currentHist
          };
        }
      }
    } catch (e: any) {
      showToast('error', e.message);
    } finally {
      testingProxy = '';
    }
  }

  function getProxyDelay(proxyName: string): number | undefined {
    const eff = getEffectiveProxy(proxyName);
    if (eff) {
      const d = getLastDelay(eff);
      if (d !== undefined) return d;
    }
    const proxy = proxies[proxyName];
    if (!proxy) return undefined;
    return getLastDelay(proxy);
  }

  function resolveNodeSnapshot(name: string): NodeSnapshot | undefined {
    const p = getEffectiveProxy(name);
    if (!p) return undefined;
    return {
      name: p.name,
      type: p.type,
      delay: getProxyDelay(p.name),
      alive: isProxyAlive(p)
    };
  }

  function getProxyHistory(proxyName: string): { time: string; delay: number }[] {
    const eff = getEffectiveProxy(proxyName);
    if (eff && eff.history && eff.history.length > 0) {
      return eff.history;
    }
    return proxies[proxyName]?.history || [];
  }

  function getLatencyClass(proxyName: string): string {
    const eff = getEffectiveProxy(proxyName);
    const proxy = eff || proxies[proxyName];
    if (!proxy) return 'lat dim';
    if (isSystemProxy(proxy.name || proxyName, proxy.type)) return 'lat dim';
    const delay = getProxyDelay(proxyName);
    const alive = isProxyAlive(proxy);
    const bucket = classifyLatency(delay, alive);
    if (bucket === 'unchecked') return 'lat dim';
    let baseClass = 'lat';
    if (bucket === 'fast') {
      baseClass += ' ok';
    } else if (bucket === 'mid') {
      baseClass += ' mid';
    } else {
      baseClass += ' bad';
    }
    if (isLatencyStale(proxyName)) {
      baseClass += ' latency-stale';
    }
    return baseClass;
  }

  function getLatencyText(proxyName: string): string {
    const eff = getEffectiveProxy(proxyName);
    const proxy = eff || proxies[proxyName];
    if (!proxy) return '—';
    if (isSystemProxy(proxy.name || proxyName, proxy.type)) return '—';
    const delay = getProxyDelay(proxyName);
    const alive = isProxyAlive(proxy);
    const bucket = classifyLatency(delay, alive);
    if (bucket === 'unchecked') return '—';
    if (bucket === 'bad') return $t('proxies.rt.status.timeout');
    const prefix = isLatencyStale(proxyName) ? '~' : '';
    return `${prefix}${delay} ${$t('app.ms')}`;
  }

  let mihomoLaunching = $state(false);

  async function launchMihomo() {
    mihomoLaunching = true;
    try {
      const res = await switchKernel('mihomo');
      if (res.outcome !== 'switched') notifySwitchOutcome(res);
      safeTimeout(async () => {
        await fetchCapabilities();
        mihomoLaunching = false;
      }, 1500);
      safeTimeout(async () => {
        await fetchCapabilities();
      }, 4000);
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e.message);
      mihomoLaunching = false;
    }
  }

  function safeTimeout(fn: () => void | Promise<void>, ms: number): ReturnType<typeof setTimeout> {
    const id = setTimeout(fn, ms);
    pendingTimeouts.push(id);
    return id;
  }

  onMount(() => {
    // Переход в up возобновляет опрос сразу (usePoller.enabledWhen), поэтому после
    // запуска ядра прямой fetchProxies() не нужен: при ещё не поднявшемся API он
    // давал бы лишний 502.
    proxiesPoller = usePoller(fetchProxies, 10000, { enabledWhen: mihomoApiReady });

    return () => {
      proxiesPoller?.stop();
      batchTester.cancel();
      if (popoverHoverTimeout) clearTimeout(popoverHoverTimeout);
      if (loadTimeoutId) clearTimeout(loadTimeoutId);
      pendingTimeouts.forEach(clearTimeout);
    };
  });

  onDestroy(() => {
    proxiesPoller?.stop();
    batchTester.cancel();
    if (popoverHoverTimeout) clearTimeout(popoverHoverTimeout);
    if (loadTimeoutId) clearTimeout(loadTimeoutId);
    pendingTimeouts.forEach(clearTimeout);
  });
</script>

<div class="container" {@attach pullToRefresh(() => fetchProxies())}>
  <PageHeader title={$t('proxies.title')} subtitle={$t('proxies.subtitle')}>
    <ClientExitIpBadge />
    {#if mihomoOffline}
      <!-- No groups to filter, expand or refresh: the empty state below explains why. -->
    {:else}
      <MihomoModeSwitch onchanged={() => fetchProxies()} />
      <ProxyFilterBar
        bind:filterQuery
        bind:viewMode={() => viewMode, setViewMode}
        {loading}
        shownCount={groupSections.core.length +
          groupSections.service.length +
          groupSections.system.length}
        totalCount={groups.length}
        onSearchInput={handleSearchInput}
        onExpandAll={expandAll}
        onCollapseAll={collapseAll}
        onRefresh={() => fetchProxies()}
      />
    {/if}
  </PageHeader>
  {#if notice}{@render notice()}{/if}

  {#if $capabilities?.kernels?.mihomo?.installed === false}
    <EmptyState
      title={$t('ds.empty.mihomo_missing_title')}
      description={$t('ds.empty.mihomo_missing_desc')}
      icon={DownloadIcon}
      ctaText={$t('ds.empty.mihomo_missing_cta')}
      oncta={() => onSwitchTab('services')}
    />
  {:else if $capabilities !== null && !$capabilities.mihomo.reachable && !$canLaunchMihomo}
    <!-- Работает другое ядро или API запущенного Mihomo молчит: запуск не предлагается,
         действие — переход на «Службы» -->
    <EmptyState
      title={$t('ds.empty.mihomo_offline_title')}
      description={$mihomoOfflineDesc}
      icon={WarningIcon}
      ctaText={$t('apioffline.services_link')}
      oncta={() => onSwitchTab('services')}
    />
  {:else if $capabilities !== null && !$capabilities.mihomo.reachable}
    <EmptyState
      title={$t('ds.empty.mihomo_offline_title')}
      description={$isMihomo
        ? $t('ds.empty.mihomo_offline_desc_actionable')
        : $t('ds.empty.mihomo_offline_desc')}
      icon={PlayIcon}
      ctaText={mihomoLaunching
        ? $t('ds.empty.mihomo_offline_loading')
        : $t('ds.empty.mihomo_offline_cta')}
      ctaLoading={mihomoLaunching}
      oncta={launchMihomo}
    />
  {:else if error}
    <EmptyState
      title={$t('ds.empty.error_title')}
      description={error}
      icon={WarningIcon}
      ctaText={$t('app.refresh')}
      oncta={fetchProxies}
    />
  {:else}
    <!-- Observatory statistics -->
    {#if groups.length > 0 && $capabilities?.mihomo?.reachable}
      <ObservatoryPanel
        stats={observatoryStats}
        activeFilter={observatoryFilter}
        onFilterChange={(f) => (observatoryFilter = f)}
      />
    {/if}

    <!-- Groups Grid -->
    {#if (loading || $mihomoApiState === 'unknown') && groups.length === 0}
      <div class="group-grid">
        {#each Array(4) as _, i (i)}
          <div class="group-card skeleton-card">
            <div class="gc-head">
              <Skeleton width="120px" height="18px" />
              <Skeleton width="60px" height="14px" />
            </div>
            <div class="proxy-grid">
              {#each Array(3) as _, j (j)}
                <div class="proxy-card">
                  <div class="p-header">
                    <Skeleton width="70px" height="14px" />
                    <Skeleton width="30px" height="10px" />
                  </div>
                  <div class="p-footer">
                    <Skeleton width="40px" height="10px" />
                  </div>
                </div>
              {/each}
            </div>
          </div>
        {/each}
      </div>
    {:else if groups.length === 0}
      <EmptyState
        title={$t('proxies.no_proxies')}
        description={$t('proxies.no_proxies_desc')}
        icon={WarningIcon}
        ctaText={$t('app.refresh')}
        oncta={fetchProxies}
      />
    {:else if (searchDebouncedQuery.trim() !== '' || observatoryFilter !== null) && groupSections.core.length + groupSections.service.length + groupSections.system.length === 0}
      <EmptyState
        title={searchDebouncedQuery.trim() !== ''
          ? $t('proxies.search_no_matches')
          : $t('proxies.filter_no_matches')}
        description={$t('proxies.filter_no_matches_hint')}
        ctaText={$t('app.clear')}
        ctaVariant="secondary"
        oncta={() => {
          if (searchTimeoutId) {
            clearTimeout(searchTimeoutId);
            searchTimeoutId = null;
          }
          filterQuery = '';
          searchDebouncedQuery = '';
          observatoryFilter = null;
        }}
      />
    {:else}
      {#snippet renderGroup(group: ProxyGroup, role: GroupRole)}
        <ProxyGroupCard
          {group}
          {role}
          {groups}
          {proxies}
          isCollapsed={collapsedGroups.has(group.name)}
          {viewMode}
          searchQuery={searchDebouncedQuery}
          isPinned={pinnedCoreGroups.includes(group.name)}
          isAutoCore={role === 'core' && !pinnedCoreGroups.includes(group.name)}
          testingGroup={testingGroupNames.has(group.name)}
          {testingProxy}
          {batchProgress}
          groupFilter={groupFilters[group.name] ?? 'all'}
          renderLimit={getRenderLimit(group.name)}
          quickSelectGroupName={quickSelect?.groupName}
          bind:cardEl={groupCardEls[group.name]}
          onToggleCollapse={(name) => toggleCollapse(name)}
          onTogglePin={() => (pinnedCoreGroups = togglePinnedCoreGroup(group.name))}
          onSelectProxy={(gName, pName) => selectProxy(gName, pName)}
          onTestGroupLatency={() => testGroupLatency(group)}
          onTestProxyLatency={(pName) => testProxyLatency(pName)}
          onOpenQuickSelect={(anchor, gName) => openQuickSelect(anchor, gName)}
          onFocusGroupCard={(gName) => focusGroupCard(gName)}
          onSetGroupFilter={(gName, filter) => (groupFilters[gName] = filter as any)}
          onIncreaseRenderLimit={(gName, total) => increaseRenderLimit(gName, total)}
          onBadgeMouseEnter={(e, name) => handleBadgeMouseEnter(e, name)}
          onBadgeMouseLeave={() => handleBadgeMouseLeave()}
          onBadgeClick={(e, name) => handleBadgeClick(e, name)}
          {resolveNodeSnapshot}
          {getLatencyClass}
          {getLatencyText}
          {getLatencyTitle}
          {getFilteredNodes}
          {getFilteredGroupNodes}
        />
      {/snippet}

      <section class="proxy-section proxy-section-core">
        <h2 class="proxy-section-title">
          {$t('proxies.section_core')}
          <span class="proxy-section-count">
            {groupSections.core.length}
            {$tp('proxies.groups', groupSections.core.length)} ({coreNodesCount}
            {$tp('proxies.nodes', coreNodesCount)})
          </span>
        </h2>
        <div class="group-grid core-grid" class:group-list={viewMode === 'list'}>
          {#each groupSections.core as group (group.name)}
            {@render renderGroup(group, 'core')}
          {/each}
        </div>
      </section>

      {#if groupSections.service.length > 0}
        <section class="proxy-section proxy-section-service">
          <h2 class="proxy-section-title">
            {$t('proxies.section_service')}
            <span class="proxy-section-count">
              {groupSections.service.length}
              {$tp('proxies.groups', groupSections.service.length)} ({serviceNodesCount}
              {$tp('proxies.nodes', serviceNodesCount)})
            </span>
          </h2>
          <div class="group-grid" class:group-list={viewMode === 'list'}>
            {#each groupSections.service as group (group.name)}
              {@render renderGroup(group, 'service')}
            {/each}
          </div>
        </section>
      {/if}

      {#if groupSections.system.length > 0}
        <section class="proxy-section proxy-section-system">
          <h2 class="proxy-section-title">
            {$t('proxies.section_system')}
            <span class="proxy-section-count">
              {groupSections.system.length}
              {$tp('proxies.groups', groupSections.system.length)} ({systemNodesCount}
              {$tp('proxies.nodes', systemNodesCount)})
            </span>
          </h2>
          <div class="group-grid" class:group-list={viewMode === 'list'}>
            {#each groupSections.system as group (group.name)}
              {@render renderGroup(group, 'system')}
            {/each}
          </div>
        </section>
      {/if}
    {/if}
  {/if}
</div>

{#if batchProgress?.running}
  <FloatingProgress progress={batchProgress} onCancel={() => batchTester.cancel()} />
{/if}

{#if activePopover}
  <LatencyHistoryPopover
    proxyName={activePopover.name}
    history={activePopover.history}
    anchorEl={activePopover.el}
    onclose={() => (activePopover = null)}
  />
{/if}

{#if quickSelect}
  {@const selectedGrp = groups.find((g) => g.name === quickSelect?.groupName)}
  {#if selectedGrp}
    <QuickSelectPopover
      groupName={selectedGrp.name}
      groupType={selectedGrp.type}
      nodes={buildQuickSelectNodes(selectedGrp)}
      currentNode={selectedGrp.now}
      anchorEl={quickSelect.anchor}
      onSelect={handleQuickSelect}
      onclose={() => (quickSelect = null)}
      onTestAll={() => testGroupLatency(selectedGrp)}
      testing={testingGroupNames.has(selectedGrp.name)}
    />
  {/if}
{/if}

<style>
  .group-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 420px), 1fr));
    gap: var(--grid-gap);
    margin-bottom: var(--spacing-8);
    align-items: start;
  }
  .proxy-section {
    margin-bottom: var(--spacing-2);
  }
  .proxy-section-title {
    font-size: var(--font-size-sm);
    font-weight: 600;
    color: var(--fg-secondary);
    margin: 0 0 var(--spacing-2-5);
  }
  .proxy-section-count {
    margin-left: var(--spacing-2);
    font-weight: 500;
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
  }
  .proxy-section-system .group-grid {
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 240px), 1fr));
  }

  /* Group List View layout */
  .group-grid.group-list {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
  }

  /* Skeleton styles */
  .skeleton-card {
    border: 1px dashed var(--border);
    border-radius: var(--radius-lg);
    background: transparent;
    overflow: hidden;
  }
  .skeleton-card .gc-head {
    padding: var(--spacing-3-5) var(--spacing-4);
    display: flex;
    align-items: center;
    justify-content: space-between;
    border-bottom: 1px solid var(--border-strong);
  }
  .skeleton-card .proxy-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
    gap: var(--spacing-2);
    padding: var(--spacing-3);
  }
  .skeleton-card .proxy-card {
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--spacing-2-5) var(--spacing-3);
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    min-height: 84px;
  }
  .skeleton-card .p-header {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
  }
  .skeleton-card .p-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-top: auto;
  }

  @media (max-width: 768px) {
    .core-grid {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 768px) {
    :global(.page-header-actions) {
      flex-wrap: wrap;
      width: 100%;
    }
    .group-grid {
      gap: var(--spacing-2-5);
    }
  }
</style>

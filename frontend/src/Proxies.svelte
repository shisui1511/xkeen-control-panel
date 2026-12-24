<script lang="ts">
  import { pullToRefresh } from './lib/gestures';
  import { motion } from './lib/motion.svelte';
  import { onMount, untrack, type Snippet } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import { t, tp } from './i18n';
  import { usePoller } from './lib/poller';
  import { loadChunk } from './lib/lazyChunk';
  import {
    capabilities,
    fetchCapabilities,
    showToast,
    mihomoApiReady,
    mihomoApiState,
    isMihomo
  } from './stores';
  import { canLaunchMihomo, mihomoOfflineDesc } from './lib/mihomoOffline';
  import { switchKernel, notifySwitchOutcome } from './lib/serviceControl';
  import Skeleton from './components/Skeleton.svelte';
  import EmptyState from './components/EmptyState.svelte';
  import PlayIcon from './lib/components/icons/Play.svelte';
  import DownloadIcon from './lib/components/icons/Download.svelte';
  import WarningIcon from './lib/components/icons/Warning.svelte';
  import FloatingProgress from './components/FloatingProgress.svelte';
  import LatencyHistoryPopover from './components/LatencyHistoryPopover.svelte';
  import PageHeader from './PageHeader.svelte';
  import type { PollerControls } from './lib/poller';
  import {
    splitGroupsByRole,
    classifyGroupRole,
    classifyLatency,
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
    isProxyAlive,
    computeObservatoryStats,
    groupMatchesLatencyFilter,
    type ObservatoryFilter
  } from './lib/proxyStats';
  import ObservatoryPanel from './components/proxies/ObservatoryPanel.svelte';
  import QuickSelectPopover, {
    type QuickSelectNode
  } from './components/proxies/QuickSelectPopover.svelte';
  import ProxiesToolbar from './components/proxies/ProxiesToolbar.svelte';
  import ClientExitIpBadge from './components/network/ClientExitIpBadge.svelte';
  import MihomoModeSwitch from './components/proxies/MihomoModeSwitch.svelte';
  import { createClashProxiesStore, type ClashProxyGroup } from './lib/clashProxiesStore.svelte';

  interface Props {
    onSwitchTab?: (tab: string) => void;
    /** Плашка под шапкой (страница «Прокси» при слое, свой профиль Mihomo); без неё разметка прежняя. */
    notice?: Snippet;
  }

  let { onSwitchTab = () => {}, notice }: Props = $props();

  const clashStore = createClashProxiesStore();
  const clashCardChunk = loadChunk(() => import('./components/proxies/ClashGroupCard.svelte'));

  const mihomoOffline = $derived($capabilities !== null && !$capabilities.mihomo.reachable);
  const groups = $derived(clashStore.groups);
  const proxies = $derived(clashStore.proxies);
  const loading = $derived(clashStore.loading);
  const error = $derived(clashStore.error);

  const collapsedGroups = new SvelteSet<string>();
  let filterQuery = $state('');
  const seenGroups: Record<string, true> = Object.create(null);
  const pendingTimeouts = new Set<ReturnType<typeof setTimeout>>();

  // Core-routing segmentation state (D-01, D-04)
  let pinnedCoreGroups = $state<string[]>(readPinnedCoreGroups());
  let groupCardEls = $state<Record<string, HTMLElement | null>>(Object.create(null));

  // Interactive observatory filter (D-08)
  let observatoryFilter = $state<ObservatoryFilter>(null);

  // Quick-Select popover state (D-13)
  let quickSelect = $state<{ groupName: string; anchor: HTMLElement } | null>(null);

  // Poller & latency history popover
  let proxiesPoller = $state<PollerControls | null>(null);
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
  writeProxiesViewMode(initialViewMode);

  // Chunked rendering state (D-20)
  const NODE_RENDER_CHUNK = 50;
  const nodeRenderLimit = new SvelteMap<string, number>();

  function getRenderLimit(groupName: string): number {
    return nodeRenderLimit.get(groupName) ?? NODE_RENDER_CHUNK;
  }

  function increaseRenderLimit(groupName: string, total: number) {
    const current = getRenderLimit(groupName);
    nodeRenderLimit.set(groupName, Math.min(total, current + NODE_RENDER_CHUNK));
  }

  let searchDebouncedQuery = $state('');
  let searchTimeoutId: ReturnType<typeof setTimeout> | null = null;

  function handleSearchInput() {
    if (searchTimeoutId) clearTimeout(searchTimeoutId);
    searchTimeoutId = setTimeout(() => {
      searchDebouncedQuery = filterQuery;
    }, 200);
  }

  function safeTimeout(fn: () => void | Promise<void>, ms: number): ReturnType<typeof setTimeout> {
    const id = setTimeout(() => {
      pendingTimeouts.delete(id);
      void fn();
    }, ms);
    pendingTimeouts.add(id);
    return id;
  }

  function collapseAll() {
    collapsedGroups.clear();
    groups.forEach((g) => collapsedGroups.add(g.name));
    nodeRenderLimit.clear();
  }

  function expandAll() {
    nodeRenderLimit.clear();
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

  function getFilteredNodes(group: ClashProxyGroup, query: string): string[] {
    const q = query.trim().toLowerCase();
    if (q === '') return group.all;
    if (group.name.toLowerCase().includes(q)) return group.all;
    return group.all.filter((node) => node.toLowerCase().includes(q));
  }

  const filteredGroups = $derived(
    groups.filter((g) => {
      const matchesFilter = groupMatchesLatencyFilter(
        g.all,
        observatoryFilter,
        clashStore.resolveNodeSnapshot
      );
      if (!matchesFilter) return false;
      const q = searchDebouncedQuery.trim().toLowerCase();
      if (q === '') return true;
      return (
        g.name.toLowerCase().includes(q) || g.all.some((node) => node.toLowerCase().includes(q))
      );
    })
  );

  const proxyTypeMap = $derived(
    Object.fromEntries(Object.entries(proxies).map(([k, v]) => [k, v?.type]))
  );
  const groupSections = $derived(
    splitGroupsByRole(filteredGroups, new Set(pinnedCoreGroups), proxyTypeMap)
  );
  const coreNodesCount = $derived(groupSections.core.reduce((s, g) => s + g.all.length, 0));
  const serviceNodesCount = $derived(groupSections.service.reduce((s, g) => s + g.all.length, 0));
  const systemNodesCount = $derived(groupSections.system.reduce((s, g) => s + g.all.length, 0));
  const observatoryStats = $derived(computeObservatoryStats(proxies));

  function updateCollapsed() {
    const current = new Set(groups.map((g) => g.name));
    for (const name of [...collapsedGroups]) {
      if (!current.has(name)) collapsedGroups.delete(name);
    }
    const pinnedNames = new Set(pinnedCoreGroups);
    for (const g of groups) {
      if (!seenGroups[g.name]) {
        collapsedGroups.add(g.name);
      }
      seenGroups[g.name] = true;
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
      nodeRenderLimit.delete(groupName);
    }
  }

  function focusGroupCard(name: string) {
    const el = Object.prototype.hasOwnProperty.call(groupCardEls, name) ? groupCardEls[name] : null;
    if (!el) return;
    el.scrollIntoView({ behavior: motion.reduced ? 'auto' : 'smooth', block: 'center' });
    el.classList.add('flash-highlight');
    safeTimeout(() => {
      el.classList.remove('flash-highlight');
    }, 1400);
  }

  type GroupNodeFilter = 'all' | 'working' | 'timeouts' | 'latency';
  const groupFilters = new SvelteMap<string, GroupNodeFilter>();

  function ownProxy(name: string) {
    return Object.prototype.hasOwnProperty.call(proxies, name) ? proxies[name] : undefined;
  }

  function getFilteredGroupNodes(groupName: string, allNodes: string[]): string[] {
    const filter = groupFilters.get(groupName) ?? 'all';
    const list = [...allNodes];
    if (filter === 'working') {
      return list.filter((name) => {
        const delay = clashStore.getProxyDelay(name);
        return (
          delay !== undefined && classifyLatency(delay, isProxyAlive(ownProxy(name))) !== 'bad'
        );
      });
    }
    if (filter === 'timeouts') {
      return list.filter((name) => {
        const delay = clashStore.getProxyDelay(name);
        return (
          delay === undefined || classifyLatency(delay, isProxyAlive(ownProxy(name))) === 'bad'
        );
      });
    }
    if (filter === 'latency') {
      return list.sort(
        (a, b) => (clashStore.getProxyDelay(a) ?? 99999) - (clashStore.getProxyDelay(b) ?? 99999)
      );
    }
    return list;
  }

  // Делегаты к clashStore (сохраняют контракт scripts/legacy-removal-contract.json)
  async function fetchProxies(signal?: AbortSignal) {
    await clashStore.fetchProxies(signal, updateCollapsed);
  }

  async function selectProxy(groupName: string, proxyName: string) {
    await clashStore.selectProxy(groupName, proxyName, updateCollapsed);
  }

  function openQuickSelect(anchor: HTMLElement, groupName: string) {
    quickSelect = quickSelect?.groupName === groupName ? null : { groupName, anchor };
  }

  async function handleQuickSelect(nodeName: string) {
    if (!quickSelect) return;
    const groupName = quickSelect.groupName;
    const grp = groups.find((g) => g.name === groupName);
    quickSelect = null;
    if (!grp || grp.type.toLowerCase() !== 'selector') return;
    await selectProxy(groupName, nodeName);
  }

  function buildQuickSelectNodes(group: ClashProxyGroup): QuickSelectNode[] {
    return group.all.map((name) => {
      const delay = clashStore.getProxyDelay(name);
      const eff = clashStore.getEffectiveProxy(name);
      const raw = ownProxy(name);
      const alive = eff ? isProxyAlive(eff) : raw ? isProxyAlive(raw) : true;
      return {
        name,
        isGroup: !!groups.find((g) => g.name === name),
        bucket: classifyLatency(delay, alive),
        delay,
        latencyText: clashStore.getLatencyText(name),
        latencyClass: clashStore.getLatencyClass(name)
      };
    });
  }

  function handleBadgeMouseEnter(e: MouseEvent, proxyName: string) {
    if (popoverHoverTimeout) clearTimeout(popoverHoverTimeout);
    const target = e.currentTarget as HTMLElement;
    popoverHoverTimeout = setTimeout(() => {
      const history = clashStore.getProxyHistory(proxyName);
      if (history.length > 0) {
        activePopover = { name: proxyName, history, el: target };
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
    handleBadgeMouseLeave();
    const target = e.currentTarget as HTMLElement;
    const history = clashStore.getProxyHistory(proxyName);
    if (activePopover?.name === proxyName) {
      activePopover = null;
    } else if (history.length > 0) {
      activePopover = { name: proxyName, history, el: target };
    }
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
    } catch (e: unknown) {
      const err = e as { status?: number; message?: string } | null;
      if (err?.status === 401) return;
      showToast('error', err?.message || $t('proxies.load_error'));
      mihomoLaunching = false;
    }
  }

  function retryChunkLoad() {
    window.location.reload();
  }

  function reportChunkErrorAttachment(err: unknown): Attachment<HTMLElement> {
    return () => {
      untrack(() => {
        console.error('Failed to load ClashGroupCard chunk in Proxies', err);
        showToast('error', $t('app.chunk_load_failed'), 0, {
          label: $t('app.retry'),
          onClick: retryChunkLoad
        });
      });
    };
  }

  function cleanup() {
    proxiesPoller?.stop();
    clashStore.dispose();
    if (popoverHoverTimeout) clearTimeout(popoverHoverTimeout);
    if (searchTimeoutId) clearTimeout(searchTimeoutId);
    pendingTimeouts.forEach(clearTimeout);
    pendingTimeouts.clear();
  }

  onMount(() => {
    proxiesPoller = usePoller(fetchProxies, 10000, { enabledWhen: mihomoApiReady });
    return cleanup;
  });
</script>

<div class="container" {@attach pullToRefresh(() => fetchProxies())}>
  <PageHeader title={$t('proxies.title')} subtitle={$t('proxies.subtitle')}>
    <ClientExitIpBadge />
    {#if !mihomoOffline}
      <MihomoModeSwitch onchanged={() => fetchProxies()} />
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
      oncta={() => void fetchProxies()}
    />
  {:else}
    {#if groups.length > 0 && $capabilities?.mihomo?.reachable}
      <ObservatoryPanel
        stats={observatoryStats}
        activeFilter={observatoryFilter}
        onFilterChange={(f) => (observatoryFilter = f)}
      />
    {/if}

    {#if !mihomoOffline}
      <div class="proxies-toolbar-slot">
        <ProxiesToolbar
          bind:filterQuery
          bind:viewMode={() => viewMode, setViewMode}
          showViewMode={true}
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
      </div>
    {/if}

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
        oncta={() => void fetchProxies()}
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
      {#await clashCardChunk}
        <div class="group-grid" aria-busy="true">
          <Skeleton type="card" height="120px" />
          <Skeleton type="card" height="120px" />
        </div>
      {:then { default: ClashGroupCard }}
        {#snippet renderGroup(group: ClashProxyGroup, role: GroupRole)}
          <ClashGroupCard
            {group}
            {role}
            {groups}
            {proxies}
            isCollapsed={collapsedGroups.has(group.name)}
            {viewMode}
            searchQuery={searchDebouncedQuery}
            isPinned={pinnedCoreGroups.includes(group.name)}
            isAutoCore={role === 'core' && !pinnedCoreGroups.includes(group.name)}
            testingGroup={clashStore.testingGroupNames.has(group.name)}
            testingProxy={clashStore.testingProxy}
            batchProgress={clashStore.batchProgress}
            groupFilter={groupFilters.get(group.name) ?? 'all'}
            renderLimit={getRenderLimit(group.name)}
            quickSelectGroupName={quickSelect?.groupName}
            bind:cardEl={groupCardEls[group.name]}
            onToggleCollapse={toggleCollapse}
            onTogglePin={() => (pinnedCoreGroups = togglePinnedCoreGroup(group.name))}
            onSelectProxy={(gName, pName) => void selectProxy(gName, pName)}
            onTestGroupLatency={() => void clashStore.testGroupLatency(group)}
            onTestProxyLatency={(pName) => void clashStore.testProxyLatency(pName, updateCollapsed)}
            onOpenQuickSelect={openQuickSelect}
            onFocusGroupCard={focusGroupCard}
            onSetGroupFilter={(gName, filter) => groupFilters.set(gName, filter as GroupNodeFilter)}
            onIncreaseRenderLimit={increaseRenderLimit}
            onBadgeMouseEnter={handleBadgeMouseEnter}
            onBadgeMouseLeave={handleBadgeMouseLeave}
            onBadgeClick={handleBadgeClick}
            resolveNodeSnapshot={clashStore.resolveNodeSnapshot}
            getLatencyClass={clashStore.getLatencyClass}
            getLatencyText={clashStore.getLatencyText}
            getLatencyTitle={clashStore.getLatencyTitle}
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
          <div class={['group-grid core-grid', { 'group-list': viewMode === 'list' }]}>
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
            <div class={['group-grid', { 'group-list': viewMode === 'list' }]}>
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
            <div class={['group-grid', { 'group-list': viewMode === 'list' }]}>
              {#each groupSections.system as group (group.name)}
                {@render renderGroup(group, 'system')}
              {/each}
            </div>
          </section>
        {/if}
      {:catch err}
        <div {@attach reportChunkErrorAttachment(err)}>
          <EmptyState
            data-testid="chunk-error-state"
            title={$t('app.chunk_load_failed')}
            description={$t('app.chunk_load_failed_desc')}
            ctaText={$t('app.retry')}
            oncta={retryChunkLoad}
          />
        </div>
      {/await}
    {/if}
  {/if}
</div>

{#if clashStore.batchProgress?.running}
  <FloatingProgress progress={clashStore.batchProgress} onCancel={() => clashStore.cancelBatch()} />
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
      onTestAll={() => void clashStore.testGroupLatency(selectedGrp)}
      testing={clashStore.testingGroupNames.has(selectedGrp.name)}
    />
  {/if}
{/if}

<style>
  .proxies-toolbar-slot {
    margin-bottom: var(--spacing-4);
  }

  .group-grid {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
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
    font-variant-numeric: tabular-nums;
  }

  .proxy-section-system .group-grid {
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 240px), 1fr));
  }

  .group-grid.group-list {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
  }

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
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 180px), 1fr));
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

  @media (min-width: 1440px) {
    .group-grid:not(.group-list) {
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 520px), 1fr));
    }

    .proxy-section-system .group-grid:not(.group-list) {
      grid-template-columns: repeat(auto-fill, minmax(min(100%, 240px), 1fr));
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

  @media (max-width: 480px) {
    .skeleton-card .proxy-grid {
      grid-template-columns: 1fr;
    }
  }
</style>

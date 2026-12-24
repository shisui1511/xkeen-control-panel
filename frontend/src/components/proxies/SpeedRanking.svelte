<script lang="ts">
  import { tick } from 'svelte';
  import type { SvelteMap } from 'svelte/reactivity';
  import { currentLang, t, tp } from '../../i18n';
  import { ageTick } from '../../lib/clockTick';
  import { motion } from '../../lib/motion.svelte';
  import type { RuntimeClock, RuntimeGroup } from '../../lib/configProxies';
  import { speedSnapshot } from '../../lib/speedtest';
  import {
    SPEED_ALL_SCOPE,
    buildRankedRows,
    buildSourceBlocks,
    computeMaxMbps,
    formatTrafficMb,
    isFiniteMetric,
    orderRankedRows
  } from '../../lib/speedRankingModel';
  import Button from '../Button.svelte';
  import EmptyState from '../EmptyState.svelte';
  import SpeedRankingRow from './SpeedRankingRow.svelte';

  const PAGE = 60;

  let {
    selected = SPEED_ALL_SCOPE,
    groups = [],
    clock,
    selecting,
    onSelect = () => {},
    isLocked = () => false,
    focusNode = '',
    confirming = false,
    requesting = false,
    pendingKind = '',
    cancelling = false,
    directAllowed = false,
    directRunning = false,
    scopeRunning = false,
    otherBusy = false,
    saving = false,
    addressError = '',
    eligibleCount = 0,
    hintId = 'speed-direct-hint',
    statusId = 'speed-direct-status',
    addressId = 'speed-direct-url',
    unverifiedReason = '',
    onMeasureDirect = () => {},
    onShowAddress = () => {},
    onMeasureNode = () => {},
    onCancel = () => {}
  }: {
    selected?: string;
    groups?: RuntimeGroup[];
    clock?: RuntimeClock;
    selecting?: SvelteMap<string, string>;
    onSelect?: (group: RuntimeGroup, member: string) => void;
    isLocked?: (group: RuntimeGroup) => boolean;
    focusNode?: string;
    confirming?: boolean;
    requesting?: boolean;
    pendingKind?: string;
    cancelling?: boolean;
    directAllowed?: boolean;
    directRunning?: boolean;
    scopeRunning?: boolean;
    otherBusy?: boolean;
    saving?: boolean;
    addressError?: string;
    eligibleCount?: number;
    hintId?: string;
    statusId?: string;
    addressId?: string;
    unverifiedReason?: string;
    onMeasureDirect?: () => void;
    onShowAddress?: () => void;
    onMeasureNode?: (ref: string) => void;
    onCancel?: () => void;
  } = $props();

  const snapshot = $derived($speedSnapshot);
  const ageStamp = $derived($ageTick);
  const lang = $derived($currentLang);
  const catalog = $derived(snapshot?.catalog ?? { sources: [], groups: [], nodes: [] });
  const results = $derived(snapshot?.results ?? []);
  const batch = $derived(snapshot?.batch ?? null);
  const speedLimit = $derived(snapshot?.profile.limits.speed);

  let extra = $state(0);
  let extraFor = $state('');

  const runtimeGroups = $derived(
    groups.filter(
      (group) => group.mode === 'manual' || group.mode === 'auto' || group.mode === 'fallback'
    )
  );
  const catalogNodes = $derived(catalog.nodes.filter((node) => node.ref !== ''));

  const rows = $derived(buildRankedRows(catalogNodes, results, selected, SPEED_ALL_SCOPE));
  const scopeRows = $derived(orderRankedRows(rows));

  const directResult = $derived(results.find((result) => result.ref === 'direct'));
  const directComparable = $derived(
    !!directResult &&
      directResult.status === 'ok' &&
      !directResult.stale &&
      isFiniteMetric(directResult.mbps)
  );
  const directInFlight = $derived(batch?.state === 'running' && batch.current_ref === 'direct');
  const liveBatchMbps = $derived(
    batch?.state === 'running' && isFiniteMetric(batch.current_mbps) ? batch.current_mbps : null
  );
  const directLiveMbps = $derived(directInFlight ? liveBatchMbps : null);

  const maxMbps = $derived(computeMaxMbps(rows, directResult, directComparable, liveBatchMbps));

  const activeGroup = $derived(runtimeGroups.find((group) => group.id === selected));
  const manualGroup = $derived(activeGroup?.mode === 'manual' ? activeGroup : undefined);
  const queueByRef = $derived(new Map((batch?.rows ?? []).map((row) => [row.ref, row])));
  const jobRunning = $derived(batch?.state === 'running');
  const pingBusy = $derived(snapshot?.heavy.kind === 'ping');
  const launchLocked = $derived(jobRunning || pingBusy || confirming || requesting);

  const batchForList = $derived.by(() => {
    if (!batch || (batch.scope !== 'group' && batch.scope !== 'all')) return null;
    if (batch.scope === 'all') return selected === SPEED_ALL_SCOPE ? batch : null;
    return batch.group === selected ? batch : null;
  });
  const skipNames = $derived.by(() => {
    if (!batchForList) return [];
    const names: string[] = [];
    for (const row of batchForList.rows ?? []) {
      if (row.status !== 'skipped' || row.ref === 'direct') continue;
      const node = catalogNodes.find((item) => item.ref === row.ref);
      if (node?.display) names.push(node.display);
    }
    return names;
  });

  const focusIndex = $derived(
    focusNode === '' ? -1 : scopeRows.findIndex((row) => row.node.ref === focusNode)
  );
  const shown = $derived(
    Math.max(extraFor === selected ? PAGE + extra : PAGE, focusIndex >= 0 ? focusIndex + 1 : PAGE)
  );

  const blocks = $derived(
    buildSourceBlocks(scopeRows, catalog.sources, selected, shown, SPEED_ALL_SCOPE)
  );

  const totalRows = $derived(scopeRows.length);
  const shownRows = $derived(blocks.reduce((sum, block) => sum + block.rows.length, 0));
  const more = $derived(Math.max(0, totalRows - shownRows));
  const knownFocus = $derived(
    focusNode === '' || catalogNodes.some((node) => node.ref === focusNode)
  );
  const cpuBound = $derived(
    rows.some((row) => row.result?.cpu_bound === true) || directResult?.cpu_bound === true
  );

  $effect(() => {
    const ref = focusNode;
    if (ref === '' || typeof document === 'undefined') return;
    const token = `${selected}:${shown}:${ref}`;
    void token;
    void tick().then(() => {
      if (focusNode !== ref || typeof CSS === 'undefined') return;
      let row: HTMLElement | null = null;
      try {
        row = document.querySelector<HTMLElement>(`[data-speed-row="${CSS.escape(ref)}"]`);
      } catch {
        return;
      }
      if (!row) return;
      row.scrollIntoView({ block: 'nearest', behavior: motion.reduced ? 'auto' : 'smooth' });
      row.querySelector<HTMLElement>('[data-speed-focus]')?.focus({ preventScroll: true });
    });
  });

  function measureNode(ref: string) {
    if (launchLocked || ref === '') return;
    onMeasureNode(ref);
  }
</script>

{#if snapshot}
  <section class="card speed-rank" data-testid="speed-rank" aria-labelledby="speed-rank-title">
    <h2 id="speed-rank-title" class="speed-card-title">{$t('speed.rank.title')}</h2>

    {#if focusNode !== '' && !knownFocus}
      <p class="speed-note" data-testid="speed-focus-missing">{$t('speed.focus_missing')}</p>
    {/if}

    <ol class="speed-list">
      <SpeedRankingRow
        kind="direct"
        {maxMbps}
        {ageStamp}
        result={directResult}
        inFlight={directInFlight}
        liveMbps={directLiveMbps}
        {directComparable}
        {directAllowed}
        {directRunning}
        {scopeRunning}
        {otherBusy}
        {confirming}
        {requesting}
        {pendingKind}
        {cancelling}
        {saving}
        {addressError}
        {eligibleCount}
        {hintId}
        {statusId}
        {addressId}
        {speedLimit}
        {onMeasureDirect}
        {onShowAddress}
        {onCancel}
      />

      {#each blocks as block (block.id)}
        {#if selected === SPEED_ALL_SCOPE && block.title}
          <li class="speed-source-head">
            <h3>{block.title}</h3>
            <span class="speed-source-count">{block.total}</span>
          </li>
        {/if}
        {#each block.rows as row (row.node.ref)}
          {@const rowRunning = batch?.state === 'running' && batch.current_ref === row.node.ref}
          <SpeedRankingRow
            kind="node"
            {maxMbps}
            {ageStamp}
            {row}
            result={row.result}
            queueRow={queueByRef.get(row.node.ref)}
            inFlight={rowRunning}
            liveMbps={rowRunning ? liveBatchMbps : null}
            {manualGroup}
            {clock}
            {selecting}
            focused={focusNode === row.node.ref}
            {launchLocked}
            {pingBusy}
            {jobRunning}
            {requesting}
            {pendingKind}
            {isLocked}
            onMeasureNode={measureNode}
            {onSelect}
          />
        {/each}
      {/each}
    </ol>

    {#if totalRows === 0}
      <EmptyState
        title={$t('speed.empty.title')}
        description={$t('speed.empty.body')}
        ctaText={$t('speed.empty.cta')}
        ctaVariant="secondary"
        oncta={() => {
          window.location.hash = '#/proxies';
        }}
      />
    {/if}

    {#if more > 0}
      <Button
        variant="ghost"
        class="tap-zone-44"
        testid="speed-more"
        onclick={() => {
          extraFor = selected;
          extra += PAGE;
        }}
      >
        {$t('speed.more', { count: Math.min(PAGE, more) })}
      </Button>
    {/if}

    <div class="speed-footer">
      {#if activeGroup && (activeGroup.mode === 'auto' || activeGroup.mode === 'fallback')}
        <p class="speed-note" data-testid="speed-activate-unavailable">
          {$t('speed.activate_unavailable')}
        </p>
      {/if}
      {#if cpuBound}
        <p class="speed-note" data-testid="speed-cpu-bound-foot">{$t('speed.cpu_bound.hint')}</p>
      {/if}
      {#if batchForList && batchForList.skipped > 0}
        <p class="speed-note" data-testid="speed-skipped">
          {$tp('speed.skipped', batchForList.skipped)}{#if skipNames.length > 0}
            — {skipNames.join(', ')}{/if}
        </p>
      {/if}
      {#if batch && batch.actual_bytes > 0}
        <p class="speed-meta">
          <span class="speed-inline-metric">
            <span class="speed-unit">{$t('speed.traffic')}:</span>
            <span class="speed-num">{formatTrafficMb(batch.actual_bytes, lang)}</span>
            <span class="speed-unit">{$t('speed.unit_label.mb')}</span>
          </span>
        </p>
      {/if}
      <p class="speed-meta" data-testid="speed-limits-note">{$t('speed.limits_note')}</p>
      {#if unverifiedReason}
        <p class="speed-note" data-testid="speed-nodes-unverified">
          {$t(`speed.reason.${unverifiedReason}`)}
        </p>
      {/if}
    </div>
  </section>
{/if}

<style>
  .speed-rank {
    display: grid;
    gap: var(--spacing-4);
    min-width: 0;
    max-width: 100%;
    overflow-x: clip;
  }
  .speed-card-title {
    margin: 0;
    color: var(--fg-primary);
    font-size: var(--font-size-lg);
    font-weight: 600;
    line-height: 1.2;
  }
  .speed-list {
    display: grid;
    gap: var(--spacing-2);
    margin: 0;
    padding: 0;
    list-style: none;
    min-width: 0;
  }
  .speed-source-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--spacing-2);
    min-width: 0;
    padding-top: var(--spacing-2);
  }
  .speed-source-head h3 {
    margin: 0;
    color: var(--fg-secondary);
    font-size: var(--font-size-base);
    font-weight: 600;
    overflow-wrap: anywhere;
  }
  .speed-source-count {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
  }
  .speed-inline-metric {
    display: inline-flex;
    align-items: baseline;
    gap: var(--spacing-1);
  }
  .speed-num {
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
  }
  .speed-unit {
    font-family: var(--font-family-sans);
    font-weight: 400;
    color: var(--fg-dim);
  }
  .speed-note,
  .speed-meta {
    min-width: 0;
    margin: 0;
    font-size: var(--font-size-xs);
    line-height: 1.35;
    overflow-wrap: anywhere;
  }
  .speed-meta {
    color: var(--fg-dim);
  }
  .speed-note {
    color: var(--fg-secondary);
  }
  .speed-footer {
    display: grid;
    gap: var(--spacing-2);
    padding-top: var(--spacing-2);
    border-top: 1px solid var(--border);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .speed-rank {
      --input-h: 44px;
      --btn-h: 44px;
    }
  }
</style>

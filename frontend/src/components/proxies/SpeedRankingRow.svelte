<script lang="ts">
  import type { SvelteMap } from 'svelte/reactivity';
  import { currentLang, t } from '../../i18n';
  import { agoParts } from '../../lib/nodesView';
  import { kernelLabel, quotaHeld, quotaHoldParams } from '../../lib/proxyRuntimeAdapter';
  import type { RuntimeClock, RuntimeGroup, RuntimeMember } from '../../lib/configProxies';
  import { speedReasonKey, type SpeedQueueRow, type SpeedResult } from '../../lib/speedtest';
  import {
    agoUnitKey,
    barWidthPct,
    changedFingerprint,
    findRuntimeMember,
    formatSpeedNumber,
    formatTrafficMb,
    isFiniteMetric,
    resolveNodeReasonCode,
    routerClassKey,
    speedLatencyClass,
    type RankRow
  } from '../../lib/speedRankingModel';
  import Badge from '../Badge.svelte';
  import Button from '../Button.svelte';
  import Spinner from '../Spinner.svelte';
  import Icon from '../../lib/components/Icon.svelte';

  let {
    kind,
    maxMbps = 0,
    ageStamp = 0,
    result,
    inFlight = false,
    liveMbps = null,
    // Direct row props
    directComparable = false,
    directAllowed = false,
    directRunning = false,
    scopeRunning = false,
    otherBusy = false,
    confirming = false,
    requesting = false,
    pendingKind = '',
    cancelling = false,
    saving = false,
    addressError = '',
    eligibleCount = 0,
    hintId = 'speed-direct-hint',
    statusId = 'speed-direct-status',
    addressId = 'speed-direct-url',
    speedLimit,
    onMeasureDirect = () => {},
    onShowAddress = () => {},
    onCancel = () => {},
    // Node row props
    row,
    queueRow,
    manualGroup,
    clock,
    selecting,
    focused = false,
    launchLocked = false,
    pingBusy = false,
    jobRunning = false,
    isLocked = () => false,
    onMeasureNode = () => {},
    onSelect = () => {}
  }: {
    kind: 'direct' | 'node';
    maxMbps?: number;
    ageStamp?: number;
    result?: SpeedResult;
    inFlight?: boolean;
    liveMbps?: number | null;
    directComparable?: boolean;
    directAllowed?: boolean;
    directRunning?: boolean;
    scopeRunning?: boolean;
    otherBusy?: boolean;
    confirming?: boolean;
    requesting?: boolean;
    pendingKind?: string;
    cancelling?: boolean;
    saving?: boolean;
    addressError?: string;
    eligibleCount?: number;
    hintId?: string;
    statusId?: string;
    addressId?: string;
    speedLimit?: { bytes: number; seconds: number; mem_need_mb: number };
    onMeasureDirect?: () => void;
    onShowAddress?: () => void;
    onCancel?: () => void;
    row?: RankRow;
    queueRow?: SpeedQueueRow;
    manualGroup?: RuntimeGroup;
    clock?: RuntimeClock;
    selecting?: SvelteMap<string, string>;
    focused?: boolean;
    launchLocked?: boolean;
    pingBusy?: boolean;
    jobRunning?: boolean;
    isLocked?: (group: RuntimeGroup) => boolean;
    onMeasureNode?: (ref: string) => void;
    onSelect?: (group: RuntimeGroup, member: string) => void;
  } = $props();

  const isDirect = $derived(kind === 'direct');
  const lang = $derived($currentLang);

  const bypassVerified = $derived(result?.bypass === 'verified');
  const quotaVerified = $derived(result?.quota_accounting === 'excluded');
  const hasDirectHint = $derived(isDirect && (!directAllowed || !bypassVerified || !quotaVerified));

  const rowTitle = $derived(isDirect ? $t('speed.direct.name') : (row?.node.display ?? ''));
  const nodeKernelLabel = $derived(isDirect ? '' : kernelLabel(result?.kernel || ''));
  const nodeReasonCode = $derived(!isDirect && row ? resolveNodeReasonCode(row, queueRow) : '');
  const nodeReason = $derived(nodeReasonCode ? $t(speedReasonKey(nodeReasonCode)) : '');
  const nodeReasonId = $derived(row ? `speed-reason-${row.catalogIndex}` : undefined);
  const nodeStale = $derived(!isDirect && row ? changedFingerprint(row.node, result) : false);

  const showNodeMetrics = $derived(
    !isDirect &&
      !inFlight &&
      !!result &&
      result.status === 'ok' &&
      (isFiniteMetric(result.mbps) || isFiniteMetric(result.latency_ms))
  );
  const showMetrics = $derived(isDirect ? directComparable && !inFlight : showNodeMetrics);
  const hasBar = $derived(inFlight || (showMetrics && (isDirect || row?.rank != null)));
  const barFillClass = $derived(
    isDirect ? 'speed-fill-direct' : row?.rank === 1 ? 'speed-fill-best' : 'speed-fill-node'
  );
  const barValue = $derived(inFlight ? (liveMbps ?? 0) : (result?.mbps ?? 0));
  const barMax = $derived(inFlight ? Math.max(maxMbps, liveMbps ?? 0, 1) : maxMbps);
  const barWidth = $derived(barWidthPct(inFlight ? liveMbps : result?.mbps, maxMbps));

  const hasNodeTraffic = $derived(!isDirect && !inFlight && !!result && result.bytes > 0);
  const metaText = $derived.by(() => {
    void ageStamp;
    if (!result?.at) return '';
    const at = new Date(result.at);
    if (Number.isNaN(at.getTime())) return '';
    const ago = agoParts(at, new Date());
    const agoLabel =
      ago.unit === 'now'
        ? $t(agoUnitKey(ago.unit))
        : $t(agoUnitKey(ago.unit), { n: String(ago.n) });
    return $t('speed.row.meta', {
      ago: agoLabel,
      class: $t(routerClassKey(result.router_class))
    });
  });

  const member = $derived<RuntimeMember | undefined>(
    !isDirect && manualGroup && row ? findRuntimeMember(manualGroup, row.node) : undefined
  );
  const isActiveMember = $derived(
    !!manualGroup && !!member && manualGroup.current === member.member
  );
  const isSelectingMember = $derived(
    !!manualGroup && !!member && selecting?.get(manualGroup.id) === member.member
  );
  const isQuotaHeld = $derived(!!manualGroup && quotaHeld(manualGroup.hold));
  const isGroupLocked = $derived(
    !!manualGroup &&
      (manualGroup.switching ||
        isLocked(manualGroup) ||
        (!!selecting && selecting.has(manualGroup.id) && !isSelectingMember))
  );

  const directRunDisabled = $derived(
    !directAllowed || !!addressError || otherBusy || scopeRunning || confirming || saving
  );
  const directRunDescribedBy = $derived(
    otherBusy || scopeRunning
      ? statusId
      : addressError
        ? `${addressId}-error`
        : hasDirectHint
          ? hintId
          : undefined
  );
  const directRunTitle = $derived(
    otherBusy
      ? $t('speed.busy_ping')
      : scopeRunning
        ? $t('speed.busy.status')
        : !directAllowed
          ? $t('speed.direct.need_url')
          : undefined
  );
  const nodeMeasureTitle = $derived(
    pingBusy
      ? $t('speed.busy_ping')
      : jobRunning
        ? $t('speed.row.running')
        : nodeReason || undefined
  );

  const hasDirectExtra = $derived(
    isDirect && (hasDirectHint || (!!speedLimit && directAllowed) || (!!result && !inFlight))
  );
  const hasNodeExtra = $derived(!isDirect && (!!nodeReason || nodeStale || !!result?.cpu_bound));
  const hasExtra = $derived(hasDirectExtra || hasNodeExtra);

  function handleActivate(event: MouseEvent) {
    if (!manualGroup || !member) return;
    const rowEl = (event.currentTarget as HTMLElement).closest<HTMLElement>('[data-speed-row]');
    onSelect(manualGroup, member.member);
    if (isQuotaHeld || isGroupLocked || !rowEl) return;
    rowEl.tabIndex = -1;
    rowEl.focus();
  }
</script>

{#snippet rowBody()}
  <span class="speed-rank-no">{isDirect ? '' : (row?.rank ?? '')}</span>

  <div class="speed-id">
    <span class="speed-name" title={rowTitle}>{rowTitle}</span>
    <span class="speed-tags">
      {#if isDirect}
        {#if !bypassVerified}
          <Badge tone="warning" title={$t('speed.direct.unfair_note')}>
            {$t('speed.direct.maybe_proxied')}
          </Badge>
        {/if}
      {:else if row}
        {#if row.node.protocol}
          <Badge variant="tag">{row.node.protocol}</Badge>
        {/if}
        {#if nodeKernelLabel}
          <Badge variant="tag" title={result?.kernel_version || undefined}>
            {nodeKernelLabel}
          </Badge>
          {#if result?.kernel_version}
            <span class="speed-version">{result.kernel_version}</span>
          {/if}
        {/if}
      {/if}
      {#if result?.cpu_bound}
        <Badge tone="warning" title={$t('speed.cpu_bound.hint')}>
          {$t('speed.cpu_bound.badge')}
        </Badge>
      {/if}
    </span>
  </div>

  {#if hasBar}
    <div
      class="stat-bar stat-bar--meter"
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={barMax}
      aria-valuenow={barValue}
      aria-label={$t('speed.bar', { name: rowTitle })}
    >
      <div class="stat-bar-fill {barFillClass}" style:width="{barWidth}%"></div>
    </div>
  {:else}
    <span class="speed-bar" aria-hidden="true"></span>
  {/if}

  <div class="speed-metrics-line">
    <span class="speed-mbps">
      {#if inFlight}
        <Spinner size={12} />
        {#if liveMbps !== null}
          <span class="speed-num speed-num--strong">{formatSpeedNumber(liveMbps, 1, lang)}</span>
          <span class="speed-unit">{$t('speed.unit_label.mbps')}</span>
        {:else}
          <span class="speed-running-label">{$t('speed.row.running')}</span>
        {/if}
      {:else if showMetrics && isFiniteMetric(result?.mbps)}
        <span class="speed-num speed-num--strong">{formatSpeedNumber(result.mbps, 1, lang)}</span>
        <span class="speed-unit">{$t('speed.unit_label.mbps')}</span>
      {:else if !isDirect && queueRow?.status === 'pending'}
        <span class="speed-queued-label">{$t('speed.row.queued')}</span>
      {:else}
        —
      {/if}
    </span>

    <span class="speed-ms">
      {#if showMetrics && isFiniteMetric(result?.latency_ms)}
        <span class="speed-num {speedLatencyClass(result.latency_ms)}">
          {formatSpeedNumber(result.latency_ms, 0, lang)}
        </span>
        <span class="speed-unit">{$t('speed.unit_label.ms')}</span>
      {:else}
        —
      {/if}
    </span>

    <span class="speed-cpu" data-testid={isDirect ? 'speed-direct-cpu' : undefined}>
      {#if showMetrics && isFiniteMetric(result?.cpu_peak_pct)}
        <span class="speed-unit">{$t('speed.unit_label.cpu')}</span>
        <span class="speed-num">{formatSpeedNumber(result.cpu_peak_pct, 0, lang)}%</span>
      {:else}
        —
      {/if}
    </span>

    {#if hasNodeTraffic || (!isDirect && metaText)}
      <span class="speed-metrics-meta">
        {#if hasNodeTraffic && result}
          <span class="speed-inline-metric" data-testid="speed-node-traffic">
            <span class="speed-num">{formatTrafficMb(result.bytes, lang)}</span>
            <span class="speed-unit">{$t('speed.unit_label.mb')}</span>
          </span>
        {/if}
        {#if !isDirect && metaText}
          <span class="speed-meta">{metaText}</span>
        {/if}
      </span>
    {/if}
  </div>

  <div class="speed-actions">
    {#if isDirect}
      {#if directRunning}
        <span class="speed-action">
          <Button
            variant="secondary"
            size="sm"
            class="tap-zone-44"
            testid="speed-cancel"
            loading={cancelling}
            onclick={onCancel}
          >
            {$t('speed.cancel')}
          </Button>
        </span>
      {:else}
        <span class="speed-action">
          <Button
            variant={eligibleCount === 0 ? 'primary' : 'secondary'}
            size="sm"
            class="tap-zone-44"
            testid="speed-direct-run"
            loading={requesting && pendingKind === 'direct'}
            aria-disabled={directRunDisabled ? 'true' : undefined}
            ariaDescribedby={directRunDescribedBy}
            title={directRunTitle}
            onclick={onMeasureDirect}
          >
            {$t('speed.direct.run')}
          </Button>
        </span>
        {#if !directAllowed}
          <span class="speed-action">
            <Button
              variant="secondary"
              size="sm"
              class="tap-zone-44"
              testid="speed-set-url"
              onclick={onShowAddress}
            >
              {$t('speed.direct.set_url')}
            </Button>
          </span>
        {/if}
      {/if}
    {:else if row}
      <span class="speed-action">
        <Button
          variant="secondary"
          size="sm"
          class="tap-zone-44"
          data-speed-focus
          data-speed-measure
          loading={requesting && pendingKind === `node:${row.node.ref}`}
          aria-disabled={launchLocked ? 'true' : undefined}
          ariaDescribedby={nodeReason ? nodeReasonId : undefined}
          title={nodeMeasureTitle}
          onclick={() => onMeasureNode(row.node.ref)}
        >
          {result ? $t('speed.row.rerun') : $t('speed.row.run')}
        </Button>
      </span>
      {#if member && manualGroup}
        {#if isActiveMember}
          <Badge tone="success">{$t('speed.active')}</Badge>
        {:else}
          <span class="speed-action">
            <Button
              variant="secondary"
              size="sm"
              class="tap-zone-44"
              testid={`speed-activate-${row.catalogIndex}`}
              data-speed-activate
              data-node={row.node.ref}
              loading={isSelectingMember}
              aria-disabled={!isSelectingMember && (isQuotaHeld || isGroupLocked)
                ? 'true'
                : undefined}
              title={isQuotaHeld
                ? $t('proxies.rt.quota.tile_title', quotaHoldParams(manualGroup.hold!, clock))
                : undefined}
              onclick={handleActivate}
            >
              {$t('speed.activate')}
            </Button>
          </span>
        {/if}
      {/if}
    {/if}
  </div>

  {#if hasExtra}
    <div class="speed-extra">
      {#if isDirect}
        {#if hasDirectHint}
          <p id={hintId} class="speed-extra-line">
            {#if !directAllowed}<span>{$t('speed.direct.need_url')}</span>{/if}
            {#if !bypassVerified}<span>{$t('speed.direct.unfair_note')}</span>{/if}
            {#if !quotaVerified}<span>{$t('speed.direct.quota_unknown')}</span>{/if}
          </p>
        {/if}
        {#if speedLimit && directAllowed}
          <p class="speed-dense-note" data-testid="speed-direct-estimate">
            {$t('speed.direct.limits', {
              mb: formatTrafficMb(speedLimit.bytes, lang),
              sec: speedLimit.seconds
            })}
          </p>
        {/if}
        {#if result && !inFlight}
          <p class="speed-extra-line" data-testid="speed-direct-result">
            {#if result.status !== 'ok'}
              <span class={['speed-reason', { 'is-error': result.status === 'failed' }]}>
                {#if result.status === 'failed'}
                  <span class="icon-first-line" aria-hidden="true">
                    <Icon name="warning" size={14} />
                  </span>
                {/if}
                <span>{$t(speedReasonKey(result.reason || result.status))}</span>
              </span>
            {/if}
            <span class="speed-inline-metric">
              <span class="speed-unit">{$t('speed.traffic')}:</span>
              <span class="speed-num">{formatTrafficMb(result.bytes, lang)}</span>
              <span class="speed-unit">{$t('speed.unit_label.mb')}</span>
            </span>
            {#if result.kernel_version}
              <span class="speed-version">{result.kernel_version}</span>
            {/if}
            {#if metaText}<span>{metaText}</span>{/if}
            {#if result.stale}<span>{$t('speed.stale')}</span>{/if}
            {#if result.cpu_bound}
              <span class="speed-note">{$t('speed.cpu_bound.hint')}</span>
            {/if}
          </p>
        {/if}
      {:else}
        {#if nodeReason}
          <p
            id={nodeReasonId}
            class={['speed-reason', { 'is-error': result?.status === 'failed' }]}
          >
            {#if result?.status === 'failed'}
              <span class="icon-first-line" aria-hidden="true">
                <Icon name="warning" size={14} />
              </span>
            {/if}
            <span>{nodeReason}</span>
          </p>
        {/if}
        {#if nodeStale}
          <p class="speed-note">{$t('speed.stale')}</p>
        {/if}
        {#if result?.cpu_bound}
          <p class="speed-note">{$t('speed.cpu_bound.hint')}</p>
        {/if}
      {/if}
    </div>
  {/if}
{/snippet}

{#if isDirect}
  <li class="speed-direct-item" data-testid="speed-rank-direct">
    <div
      class="speed-row is-direct"
      data-testid="speed-direct"
      aria-busy={inFlight ? 'true' : undefined}
    >
      {@render rowBody()}
    </div>
  </li>
{:else if row}
  <li
    class={[
      'speed-row',
      {
        'is-muted': !row.node.availability.available && row.rank == null,
        'is-current': focused,
        'is-ranked': row.rank != null
      }
    ]}
    data-testid="speed-row"
    data-speed-row={row.node.ref}
    data-node={row.node.ref}
    data-rank={row.rank ?? undefined}
    data-unavailable={row.node.availability.available ? undefined : 'true'}
    data-queue={queueRow?.status || undefined}
    data-kernel={result?.kernel || undefined}
    aria-current={focused ? 'true' : undefined}
    aria-busy={inFlight ? 'true' : undefined}
  >
    {@render rowBody()}
  </li>
{/if}

<style>
  .speed-direct-item {
    list-style: none;
    margin: 0;
    padding: 0;
    min-width: 0;
  }
  .speed-row {
    display: grid;
    grid-template-columns: 2rem minmax(0, 1fr) minmax(4rem, 11rem) auto minmax(0, max-content);
    gap: var(--spacing-2) var(--spacing-4);
    align-items: center;
    min-width: 0;
    min-height: var(--table-row-h);
    padding: var(--spacing-2) var(--spacing-4);
    border-radius: var(--radius-md);
    transition: background var(--transition-fast);
  }
  @media (hover: hover) {
    .speed-row:hover {
      background: var(--hover);
    }
    .is-current:hover {
      background: var(--accent-soft);
    }
  }
  .is-direct {
    background: var(--bg-elevated);
  }
  .is-current {
    background: var(--accent-soft);
    box-shadow: inset 2px 0 0 var(--accent-line);
  }
  .is-muted {
    color: var(--fg-dim);
  }
  .speed-rank-no {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-sm);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    color: var(--fg-secondary);
  }
  .speed-id {
    display: grid;
    gap: var(--spacing-1);
    min-width: 0;
  }
  .speed-name,
  .speed-extra,
  .speed-reason,
  .speed-note,
  .speed-meta {
    min-width: 0;
  }
  .speed-name {
    display: block;
    overflow: hidden;
    font-size: var(--font-size-base);
    font-weight: 600;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .speed-tags,
  .speed-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
  }
  .speed-action {
    display: flex;
    min-width: 0;
  }
  .speed-metrics-line {
    display: grid;
    grid-template-columns: minmax(4.5rem, 6.25rem) minmax(3.25rem, 4.5rem) minmax(3.5rem, 4.75rem);
    column-gap: var(--spacing-3);
    row-gap: var(--spacing-0-5);
    align-items: baseline;
    min-width: 0;
  }
  .speed-metrics-meta {
    grid-column: 1 / -1;
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    column-gap: var(--spacing-2);
    row-gap: var(--spacing-0-5);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }
  .speed-mbps,
  .speed-ms,
  .speed-cpu {
    display: inline-flex;
    align-items: baseline;
    gap: var(--spacing-1);
    font-size: var(--font-size-sm);
    line-height: 1.35;
    white-space: nowrap;
  }
  .speed-inline-metric {
    display: inline-flex;
    align-items: baseline;
    gap: var(--spacing-1);
    white-space: nowrap;
  }
  .speed-num {
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
  }
  .speed-num--strong {
    font-weight: 600;
  }
  .speed-unit {
    font-family: var(--font-family-sans);
    font-weight: 400;
    color: var(--fg-dim);
  }
  .speed-running-label,
  .speed-queued-label {
    font-family: var(--font-family-sans);
    font-size: var(--font-size-sm);
    color: var(--fg-dim);
  }
  .speed-version {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
  }
  .is-ok {
    color: var(--success);
  }
  .is-mid {
    color: var(--warning);
  }
  .is-bad {
    color: var(--danger);
  }
  .speed-fill-direct {
    background: var(--border-strong);
  }
  .speed-fill-best {
    background: var(--accent);
  }
  .speed-fill-node {
    background: var(--fg-secondary);
  }
  .speed-extra {
    grid-column: 1 / -1;
    display: grid;
    gap: var(--spacing-1);
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
    line-height: 1.35;
    overflow-wrap: anywhere;
  }
  .speed-extra-line {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    column-gap: var(--spacing-2);
    row-gap: var(--spacing-1);
    margin: 0;
  }
  .speed-dense-note {
    margin: 0;
    color: var(--fg-secondary);
    font-size: var(--font-size-sm);
    line-height: 1.35;
    overflow-wrap: anywhere;
  }
  .speed-reason,
  .speed-note,
  .speed-meta {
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
  .speed-reason {
    display: inline-flex;
    align-items: flex-start;
    gap: var(--spacing-1);
    color: var(--fg-dim);
  }
  .speed-reason.is-error {
    color: var(--danger);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .speed-actions {
      --input-h: 44px;
      --btn-h: 44px;
    }
  }

  @media (max-width: 768px) {
    .speed-row {
      grid-template-columns: auto minmax(0, 1fr) auto;
      gap: var(--spacing-1-5) var(--spacing-2);
      padding: var(--spacing-2);
    }
    .speed-rank-no {
      grid-column: 1;
      grid-row: 1;
    }
    .is-direct .speed-rank-no,
    .speed-rank-no:empty {
      display: none;
    }
    .speed-id {
      grid-column: 2;
      grid-row: 1;
      gap: var(--spacing-0-5);
    }
    .is-direct .speed-id,
    .speed-row:not(.is-ranked) .speed-id {
      grid-column: 1 / 3;
    }
    .speed-name {
      display: -webkit-box;
      line-clamp: 1;
      -webkit-line-clamp: 1;
      -webkit-box-orient: vertical;
      white-space: normal;
      overflow: hidden;
    }
    .speed-tags {
      gap: var(--spacing-1);
    }
    .speed-actions {
      grid-column: 3;
      grid-row: 1;
      justify-self: end;
      justify-content: flex-end;
      gap: var(--spacing-1);
    }
    .speed-action {
      flex: 0 0 auto;
    }
    .speed-action :global(button) {
      flex: 0 0 auto;
      width: auto;
      min-width: 44px;
      min-height: 44px;
    }
    .speed-bar {
      display: none;
    }
    .stat-bar {
      grid-column: 1 / -1;
      height: var(--spacing-1);
    }
    .speed-metrics-line {
      grid-column: 1 / -1;
      display: flex;
      flex-wrap: wrap;
      align-items: baseline;
      column-gap: var(--spacing-2-5);
      row-gap: var(--spacing-1);
    }
    .speed-metrics-meta {
      display: contents;
    }
  }
</style>

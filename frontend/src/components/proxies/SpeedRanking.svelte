<script lang="ts">
  import { tick } from 'svelte';
  import type { SvelteMap } from 'svelte/reactivity';
  import { t, tp } from '../../i18n';
  import { ageTick } from '../../lib/clockTick';
  import { motion } from '../../lib/motion.svelte';
  import { agoParts } from '../../lib/nodesView';
  import { LATENCY_DEGRADED_MS, LATENCY_FAST_MS } from '../../lib/proxyClassification';
  import { kernelLabel, quotaHeld, quotaHoldParams } from '../../lib/proxyRuntimeAdapter';
  import type { RuntimeClock, RuntimeGroup, RuntimeMember } from '../../lib/configProxies';
  import {
    speedReasonKey,
    speedSnapshot,
    type SpeedCatalogNode,
    type SpeedResult
  } from '../../lib/speedtest';
  import Badge from '../Badge.svelte';
  import Button from '../Button.svelte';
  import EmptyState from '../EmptyState.svelte';
  import Spinner from '../Spinner.svelte';
  import Icon from '../../lib/components/Icon.svelte';

  const ALL = '__all__';
  const PAGE = 60;

  let {
    selected = ALL,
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
  const catalog = $derived(snapshot?.catalog ?? { sources: [], groups: [], nodes: [] });
  const results = $derived(snapshot?.results ?? []);
  const batch = $derived(snapshot?.batch ?? null);
  const speed = $derived(snapshot?.profile.limits.speed);

  let extra = $state(0);
  let extraFor = $state('');

  interface RankRow {
    node: SpeedCatalogNode;
    result?: SpeedResult;
    rank: number | null;
    catalogIndex: number;
  }

  interface Block {
    id: string;
    title: string;
    total: number;
    rows: RankRow[];
  }

  function reasonText(code: string): string {
    return $t(speedReasonKey(code));
  }

  function classText(value: string): string {
    switch (value) {
      case 'strong':
        return $t('routerclass.strong');
      case 'medium':
        return $t('routerclass.medium');
      case 'weak':
        return $t('routerclass.weak');
      case 'minimal':
        return $t('routerclass.minimal');
      default:
        return $t('routerclass.unknown');
    }
  }

  function number(value: number, precision = 1): string {
    return new Intl.NumberFormat(undefined, { maximumFractionDigits: precision }).format(value);
  }

  function finite(value: number | null | undefined): value is number {
    return value != null && Number.isFinite(value);
  }

  function changedFingerprint(node: SpeedCatalogNode, result?: SpeedResult): boolean {
    if (!result) return false;
    if (result.stale) return true;
    return (
      node.fingerprint !== '' &&
      result.fingerprint !== '' &&
      node.fingerprint !== result.fingerprint
    );
  }

  function comparable(node: SpeedCatalogNode, result?: SpeedResult): boolean {
    if (!result || result.status !== 'ok' || changedFingerprint(node, result)) return false;
    return finite(result.mbps);
  }

  function bySpeed(a: RankRow, b: RankRow): number {
    const left = a.result?.mbps;
    const right = b.result?.mbps;
    if (!finite(left) || !finite(right) || left !== right) {
      if (!finite(left) || !finite(right)) return 0;
      return right - left;
    }
    const latencyLeft = a.result?.latency_ms;
    const latencyRight = b.result?.latency_ms;
    if (!finite(latencyLeft) && !finite(latencyRight)) return 0;
    if (!finite(latencyLeft)) return 1;
    if (!finite(latencyRight)) return -1;
    return latencyLeft - latencyRight;
  }

  const runtimeGroups = $derived(
    groups.filter(
      (group) => group.mode === 'manual' || group.mode === 'auto' || group.mode === 'fallback'
    )
  );
  const catalogNodes = $derived(catalog.nodes.filter((node) => node.ref !== ''));

  const rows = $derived.by(() => {
    const byRef = new Map<string, SpeedResult>();
    for (const result of results) {
      if (!byRef.has(result.ref)) byRef.set(result.ref, result);
    }
    const subset =
      selected === ALL
        ? catalogNodes
        : catalogNodes.filter((node) => node.groups.includes(selected));
    const ranked = subset
      .map((node, catalogIndex) => ({
        node,
        result: byRef.get(node.ref),
        rank: null as number | null,
        catalogIndex
      }))
      .filter((row) => comparable(row.node, row.result))
      .sort(bySpeed);
    const rankOf = new Map(ranked.map((row, index) => [row.node.ref, index + 1]));
    return subset.map((node, catalogIndex) => ({
      node,
      result: byRef.get(node.ref),
      rank: rankOf.get(node.ref) ?? null,
      catalogIndex
    }));
  });

  const directResult = $derived(results.find((result) => result.ref === 'direct'));
  const directComparable = $derived(
    !!directResult &&
      directResult.status === 'ok' &&
      !directResult.stale &&
      finite(directResult.mbps)
  );
  const directInFlight = $derived(batch?.state === 'running' && batch.current_ref === 'direct');
  const directLiveMbps = $derived(
    directInFlight && finite(batch?.current_mbps) ? batch.current_mbps : null
  );
  const liveBatchMbps = $derived(
    batch?.state === 'running' && finite(batch.current_mbps) ? batch.current_mbps : null
  );

  const maxMbps = $derived.by(() => {
    let max = 0;
    for (const row of rows) {
      const mbps = row.result?.mbps;
      if (row.rank != null && finite(mbps)) max = Math.max(max, mbps);
    }
    const directMbps = directResult?.mbps;
    if (directComparable && finite(directMbps)) max = Math.max(max, directMbps);
    if (liveBatchMbps !== null) max = Math.max(max, liveBatchMbps);
    return max;
  });

  const activeGroup = $derived(runtimeGroups.find((group) => group.id === selected));
  const manualGroup = $derived(activeGroup?.mode === 'manual' ? activeGroup : undefined);
  const scopeRows = $derived.by(() => {
    const ranked = rows
      .filter((row) => row.rank != null)
      .sort((a, b) => (a.rank ?? 0) - (b.rank ?? 0));
    const rest = rows.filter((row) => row.rank == null);
    return [...ranked, ...rest];
  });
  const queueByRef = $derived(new Map((batch?.rows ?? []).map((row) => [row.ref, row])));
  const jobRunning = $derived(batch?.state === 'running');
  const pingBusy = $derived(snapshot?.heavy.kind === 'ping');
  const launchLocked = $derived(jobRunning || pingBusy || confirming || requesting);
  const batchForList = $derived.by(() => {
    if (!batch || (batch.scope !== 'group' && batch.scope !== 'all')) return null;
    if (batch.scope === 'all') return selected === ALL ? batch : null;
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

  const blocks = $derived.by(() => {
    const limit = shown;
    if (selected !== ALL) {
      return [
        {
          id: selected,
          title: '',
          total: scopeRows.length,
          rows: scopeRows.slice(0, limit)
        }
      ] satisfies Block[];
    }
    const groupsOf: Record<string, RankRow[]> = {};
    for (const row of scopeRows) {
      const id = row.node.source_id || row.node.source_name || row.node.ref;
      (groupsOf[id] ??= []).push(row);
    }
    const known = new Set(catalog.sources.map((source) => source.id));
    const heads = [
      ...catalog.sources.map((source) => ({
        id: source.id,
        title: source.name,
        rows: groupsOf[source.id] ?? []
      })),
      ...Object.entries(groupsOf)
        .filter(([id]) => !known.has(id))
        .map(([id, list]) => ({
          id,
          title: list[0]?.node.source_name || id,
          rows: list
        }))
    ];
    let left = limit;
    const visible: Block[] = [];
    for (const head of heads) {
      if (head.rows.length === 0 || left <= 0) continue;
      const slice = head.rows.slice(0, left);
      left -= slice.length;
      visible.push({ id: head.id, title: head.title, total: head.rows.length, rows: slice });
    }
    return visible;
  });

  const totalRows = $derived(scopeRows.length);
  const shownRows = $derived(blocks.reduce((sum, block) => sum + block.rows.length, 0));
  const more = $derived(Math.max(0, totalRows - shownRows));
  const knownFocus = $derived(
    focusNode === '' || catalogNodes.some((node) => node.ref === focusNode)
  );
  const cpuBound = $derived(
    rows.some((row) => row.result?.cpu_bound === true) || directResult?.cpu_bound === true
  );
  const bypassVerified = $derived(directResult?.bypass === 'verified');
  const quotaVerified = $derived(directResult?.quota_accounting === 'excluded');
  const hasDirectHint = $derived(!directAllowed || !bypassVerified || !quotaVerified);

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

  function activate(event: MouseEvent, group: RuntimeGroup, member: string) {
    const row = (event.currentTarget as HTMLElement).closest<HTMLElement>('[data-speed-row]');
    onSelect(group, member);
    if (!row) return;
    row.tabIndex = -1;
    row.focus();
  }

  function width(value: number | null | undefined): number {
    if (!finite(value) || maxMbps <= 0) return 0;
    return Math.min(100, (value / maxMbps) * 100);
  }

  function latencyClass(value: number | null | undefined): string {
    if (!finite(value) || value <= 0) return '';
    if (value < LATENCY_FAST_MS) return 'is-ok';
    if (value < LATENCY_DEGRADED_MS) return 'is-mid';
    return 'is-bad';
  }

  function agoText(unit: string, n: number): string {
    const value = String(n);
    switch (unit) {
      case 'minutes':
        return $t('cfg.nodes.ago_minutes', { n: value });
      case 'hours':
        return $t('cfg.nodes.ago_hours', { n: value });
      case 'days':
        return $t('cfg.nodes.ago_days', { n: value });
      default:
        return $t('cfg.nodes.ago_now');
    }
  }

  function meta(result?: SpeedResult): string {
    void ageStamp;
    if (!result?.at) return '';
    const at = new Date(result.at);
    if (Number.isNaN(at.getTime())) return '';
    const ago = agoParts(at, new Date());
    return $t('speed.row.meta', {
      ago: agoText(ago.unit, ago.n),
      class: classText(result.router_class)
    });
  }

  function memberOf(group: RuntimeGroup, node: SpeedCatalogNode): RuntimeMember | undefined {
    return group.members.find(
      (member) => member.kind === 'node' && (member.ref === node.ref || member.member === node.ref)
    );
  }

  function rowReason(row: RankRow): string {
    const queued = queueByRef.get(row.node.ref);
    if (
      queued?.reason &&
      (queued.status === 'skipped' ||
        queued.status === 'failed' ||
        queued.status === 'cancelled' ||
        queued.status === 'interrupted')
    ) {
      return reasonText(queued.reason);
    }
    const result = row.result;
    if (result?.reason) return reasonText(result.reason);
    if (result && result.status !== 'ok' && result.status !== 'running')
      return reasonText(result.status);
    if (!row.node.availability.available) {
      return reasonText(row.node.availability.reason || 'adapter_unverified');
    }
    return '';
  }

  function running(row: RankRow): boolean {
    return batch?.state === 'running' && batch.current_ref === row.node.ref;
  }

  function liveMbpsOf(row: RankRow): number | null {
    return running(row) && finite(batch?.current_mbps) ? batch.current_mbps : null;
  }

  function showMetrics(row: RankRow): boolean {
    const result = row.result;
    if (!result || running(row)) return false;
    if (result.status === 'ok') return finite(result.mbps) || finite(result.latency_ms);
    return false;
  }
</script>

{#if snapshot}
  <section class="card speed-rank" data-testid="speed-rank" aria-labelledby="speed-rank-title">
    <h2 id="speed-rank-title" class="speed-card-title">{$t('speed.rank.title')}</h2>

    {#if focusNode !== '' && !knownFocus}
      <p class="speed-note" data-testid="speed-focus-missing">{$t('speed.focus_missing')}</p>
    {/if}

    <ol class="speed-list">
      <li class="speed-direct-item" data-testid="speed-rank-direct">
        <div
          class="speed-row is-direct"
          data-testid="speed-direct"
          aria-busy={directInFlight ? 'true' : undefined}
        >
          <span class="speed-rank-no"></span>
          <div class="speed-id">
            <span class="speed-name" title={$t('speed.direct.name')}>
              {$t('speed.direct.name')}
            </span>
            <span class="speed-tags">
              {#if !bypassVerified}
                <Badge tone="warning" title={$t('speed.direct.unfair_note')}>
                  {$t('speed.direct.maybe_proxied')}
                </Badge>
              {/if}
              {#if directResult?.cpu_bound}
                <Badge tone="warning" title={$t('speed.cpu_bound.hint')}>
                  {$t('speed.cpu_bound.badge')}
                </Badge>
              {/if}
            </span>
          </div>
          {#if directInFlight}
            <div
              class="stat-bar stat-bar--meter"
              role="progressbar"
              aria-valuemin={0}
              aria-valuemax={Math.max(maxMbps, directLiveMbps ?? 0, 1)}
              aria-valuenow={directLiveMbps ?? 0}
              aria-label={$t('speed.bar', { name: $t('speed.direct.name') })}
            >
              <div
                class="stat-bar-fill speed-fill-direct"
                style:width="{width(directLiveMbps)}%"
              ></div>
            </div>
            <span class="speed-mbps">
              <Spinner size={12} />
              {#if directLiveMbps !== null}
                <span class="speed-num speed-num--strong">{number(directLiveMbps)}</span>
                <span class="speed-unit">{$t('speed.unit_label.mbps')}</span>
              {:else}
                <span class="speed-running-label">{$t('speed.row.running')}</span>
              {/if}
            </span>
            <span class="speed-ms">—</span>
            <span class="speed-cpu" data-testid="speed-direct-cpu">—</span>
          {:else if directComparable}
            <div
              class="stat-bar stat-bar--meter"
              role="progressbar"
              aria-valuemin={0}
              aria-valuemax={maxMbps}
              aria-valuenow={directResult?.mbps ?? 0}
              aria-label={$t('speed.bar', { name: $t('speed.direct.name') })}
            >
              <div
                class="stat-bar-fill speed-fill-direct"
                style:width="{width(directResult?.mbps)}%"
              ></div>
            </div>
            <span class="speed-mbps">
              <span class="speed-num speed-num--strong">{number(directResult?.mbps ?? 0)}</span>
              <span class="speed-unit">{$t('speed.unit_label.mbps')}</span>
            </span>
            <span class="speed-ms">
              {#if finite(directResult?.latency_ms)}
                <span class="speed-num {latencyClass(directResult?.latency_ms)}">
                  {number(directResult.latency_ms, 0)}
                </span>
                <span class="speed-unit">{$t('speed.unit_label.ms')}</span>
              {:else}
                —
              {/if}
            </span>
            <span class="speed-cpu" data-testid="speed-direct-cpu">
              {#if finite(directResult?.cpu_peak_pct)}
                <span class="speed-unit">{$t('speed.unit_label.cpu')}</span>
                <span class="speed-num">{number(directResult.cpu_peak_pct, 0)}%</span>
              {:else}
                —
              {/if}
            </span>
          {:else}
            <span class="speed-bar"></span>
            <span class="speed-mbps">—</span>
            <span class="speed-ms">—</span>
            <span class="speed-cpu" data-testid="speed-direct-cpu">—</span>
          {/if}

          <div class="speed-actions">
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
                  aria-disabled={!directAllowed ||
                  !!addressError ||
                  otherBusy ||
                  scopeRunning ||
                  confirming ||
                  saving
                    ? 'true'
                    : undefined}
                  ariaDescribedby={otherBusy || scopeRunning
                    ? statusId
                    : addressError
                      ? `${addressId}-error`
                      : hasDirectHint
                        ? hintId
                        : undefined}
                  title={otherBusy
                    ? $t('speed.busy_ping')
                    : scopeRunning
                      ? $t('speed.busy.status')
                      : !directAllowed
                        ? $t('speed.direct.need_url')
                        : undefined}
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
          </div>

          <div class="speed-extra">
            {#if hasDirectHint}
              <p id={hintId} class="speed-extra-line">
                {#if !directAllowed}<span>{$t('speed.direct.need_url')}</span>{/if}
                {#if !bypassVerified}<span>{$t('speed.direct.unfair_note')}</span>{/if}
                {#if !quotaVerified}<span>{$t('speed.direct.quota_unknown')}</span>{/if}
              </p>
            {/if}
            {#if speed && directAllowed}
              <p class="speed-dense-note" data-testid="speed-direct-estimate">
                {$t('speed.direct.limits', {
                  mb: number(speed.bytes / 1048576, 2),
                  sec: speed.seconds
                })}
              </p>
            {/if}
            {#if directResult && !directInFlight}
              <p class="speed-extra-line" data-testid="speed-direct-result">
                {#if directResult.status !== 'ok'}
                  <span class={['speed-reason', { 'is-error': directResult.status === 'failed' }]}>
                    {#if directResult.status === 'failed'}
                      <span class="icon-first-line" aria-hidden="true">
                        <Icon name="warning" size={14} />
                      </span>
                    {/if}
                    <span>{reasonText(directResult.reason || directResult.status)}</span>
                  </span>
                {/if}
                <span class="speed-inline-metric">
                  <span class="speed-unit">{$t('speed.traffic')}:</span>
                  <span class="speed-num">{number(directResult.bytes / 1048576, 2)}</span>
                  <span class="speed-unit">{$t('speed.unit_label.mb')}</span>
                </span>
                {#if directResult.kernel_version}
                  <span class="speed-version">{directResult.kernel_version}</span>
                {/if}
                {#if meta(directResult)}<span>{meta(directResult)}</span>{/if}
                {#if directResult.stale}<span>{$t('speed.stale')}</span>{/if}
                {#if directResult.cpu_bound}
                  <span class="speed-note">{$t('speed.cpu_bound.hint')}</span>
                {/if}
              </p>
            {/if}
          </div>
        </div>
      </li>

      {#each blocks as block (block.id)}
        {#if selected === ALL && block.title}
          <li class="speed-source-head">
            <h3>{block.title}</h3>
            <span class="speed-source-count">{block.total}</span>
          </li>
        {/if}
        {#each block.rows as row (row.node.ref)}
          {@const reason = rowReason(row)}
          {@const reasonId = `speed-reason-${row.catalogIndex}`}
          {@const member = manualGroup ? memberOf(manualGroup, row.node) : undefined}
          {@const current = !!manualGroup && !!member && manualGroup.current === member.member}
          {@const busy = !!manualGroup && selecting?.get(manualGroup.id) === member?.member}
          {@const held = !!manualGroup && quotaHeld(manualGroup.hold)}
          {@const locked =
            !!manualGroup &&
            (manualGroup.switching ||
              isLocked(manualGroup) ||
              (!!selecting && selecting.has(manualGroup.id) && !busy))}
          {@const rowRunning = running(row)}
          {@const liveMbps = liveMbpsOf(row)}
          <li
            class={[
              'speed-row',
              {
                'is-muted': !row.node.availability.available && row.rank == null,
                'is-current': focusNode === row.node.ref
              }
            ]}
            data-testid="speed-row"
            data-speed-row={row.node.ref}
            data-node={row.node.ref}
            data-rank={row.rank ?? undefined}
            data-unavailable={row.node.availability.available ? undefined : 'true'}
            data-queue={queueByRef.get(row.node.ref)?.status || undefined}
            data-kernel={row.result?.kernel || undefined}
            aria-current={focusNode === row.node.ref ? 'true' : undefined}
            aria-busy={rowRunning ? 'true' : undefined}
          >
            <span class="speed-rank-no">{row.rank ?? ''}</span>
            <div class="speed-id">
              <span class="speed-name" title={row.node.display}>{row.node.display}</span>
              <span class="speed-tags">
                {#if row.node.protocol}<span class="p-type">{row.node.protocol}</span>{/if}
                {#if kernelLabel(row.result?.kernel || '')}
                  <Badge variant="tag" title={row.result?.kernel_version || undefined}>
                    {kernelLabel(row.result?.kernel || '')}
                  </Badge>
                  {#if row.result?.kernel_version}
                    <span class="speed-version">{row.result.kernel_version}</span>
                  {/if}
                {/if}
                {#if row.result?.cpu_bound}
                  <Badge tone="warning" title={$t('speed.cpu_bound.hint')}>
                    {$t('speed.cpu_bound.badge')}
                  </Badge>
                {/if}
              </span>
            </div>
            {#if rowRunning}
              <div
                class="stat-bar stat-bar--meter"
                role="progressbar"
                aria-valuemin={0}
                aria-valuemax={Math.max(maxMbps, liveMbps ?? 0, 1)}
                aria-valuenow={liveMbps ?? 0}
                aria-label={$t('speed.bar', { name: row.node.display })}
              >
                <div class="stat-bar-fill speed-fill-node" style:width="{width(liveMbps)}%"></div>
              </div>
              <span class="speed-mbps">
                <Spinner size={12} />
                {#if liveMbps !== null}
                  <span class="speed-num speed-num--strong">{number(liveMbps)}</span>
                  <span class="speed-unit">{$t('speed.unit_label.mbps')}</span>
                {:else}
                  <span class="speed-running-label">{$t('speed.row.running')}</span>
                {/if}
              </span>
              <span class="speed-ms">—</span>
              <span class="speed-cpu">—</span>
            {:else if showMetrics(row)}
              {#if row.rank != null}
                <div
                  class="stat-bar stat-bar--meter"
                  role="progressbar"
                  aria-valuemin={0}
                  aria-valuemax={maxMbps}
                  aria-valuenow={row.result?.mbps ?? 0}
                  aria-label={$t('speed.bar', { name: row.node.display })}
                >
                  <div
                    class="stat-bar-fill {row.rank === 1 ? 'speed-fill-best' : 'speed-fill-node'}"
                    style:width="{width(row.result?.mbps)}%"
                  ></div>
                </div>
              {:else}
                <span class="speed-bar"></span>
              {/if}
              <span class="speed-mbps">
                {#if finite(row.result?.mbps)}
                  <span class="speed-num speed-num--strong">{number(row.result.mbps)}</span>
                  <span class="speed-unit">{$t('speed.unit_label.mbps')}</span>
                {:else}
                  —
                {/if}
              </span>
              <span class="speed-ms">
                {#if finite(row.result?.latency_ms)}
                  <span class="speed-num {latencyClass(row.result?.latency_ms)}">
                    {number(row.result.latency_ms, 0)}
                  </span>
                  <span class="speed-unit">{$t('speed.unit_label.ms')}</span>
                {:else}
                  —
                {/if}
              </span>
              <span class="speed-cpu">
                {#if finite(row.result?.cpu_peak_pct)}
                  <span class="speed-unit">{$t('speed.unit_label.cpu')}</span>
                  <span class="speed-num">{number(row.result.cpu_peak_pct, 0)}%</span>
                {:else}
                  —
                {/if}
              </span>
            {:else}
              <span class="speed-bar"></span>
              <span class="speed-mbps">
                {#if queueByRef.get(row.node.ref)?.status === 'pending'}
                  <span class="speed-queued-label">{$t('speed.row.queued')}</span>
                {:else}
                  —
                {/if}
              </span>
              <span class="speed-ms">—</span>
              <span class="speed-cpu">—</span>
            {/if}
            <div class="speed-actions">
              <span class="speed-action">
                <Button
                  variant="secondary"
                  size="sm"
                  class="tap-zone-44"
                  data-speed-focus
                  data-speed-measure
                  loading={requesting && pendingKind === `node:${row.node.ref}`}
                  aria-disabled={launchLocked ? 'true' : undefined}
                  ariaDescribedby={reason ? reasonId : undefined}
                  title={pingBusy
                    ? $t('speed.busy_ping')
                    : jobRunning
                      ? $t('speed.row.running')
                      : reason || undefined}
                  onclick={() => measureNode(row.node.ref)}
                >
                  {row.result ? $t('speed.row.rerun') : $t('speed.row.run')}
                </Button>
              </span>
              {#if member && manualGroup}
                {#if current}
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
                      loading={busy}
                      aria-disabled={!busy && (held || locked) ? 'true' : undefined}
                      title={held
                        ? $t(
                            'proxies.rt.quota.tile_title',
                            quotaHoldParams(manualGroup.hold!, clock)
                          )
                        : undefined}
                      onclick={(event) => activate(event, manualGroup, member.member)}
                    >
                      {$t('speed.activate')}
                    </Button>
                  </span>
                {/if}
              {/if}
            </div>
            <div class="speed-extra">
              {#if reason}
                <p
                  id={reasonId}
                  class={['speed-reason', { 'is-error': row.result?.status === 'failed' }]}
                >
                  {#if row.result?.status === 'failed'}
                    <span class="icon-first-line" aria-hidden="true">
                      <Icon name="warning" size={14} />
                    </span>
                  {/if}
                  <span>{reason}</span>
                </p>
              {/if}
              {#if changedFingerprint(row.node, row.result)}
                <p class="speed-note">{$t('speed.stale')}</p>
              {/if}
              {#if meta(row.result)}<p class="speed-meta">{meta(row.result)}</p>{/if}
              {#if row.result?.cpu_bound}<p class="speed-note">{$t('speed.cpu_bound.hint')}</p>{/if}
            </div>
          </li>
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
            <span class="speed-num">{number(batch.actual_bytes / 1048576, 2)}</span>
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
  .speed-direct-item {
    list-style: none;
    margin: 0;
    padding: 0;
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
  .speed-row {
    display: grid;
    grid-template-columns:
      2rem minmax(0, 1fr) minmax(4rem, 12.5rem) minmax(4.5rem, 6.5rem) minmax(3.25rem, 4.75rem)
      minmax(3.5rem, 5rem) minmax(0, max-content);
    gap: var(--spacing-2) var(--spacing-4);
    align-items: center;
    min-width: 0;
    min-height: var(--table-row-h);
    padding: var(--spacing-2) var(--spacing-4);
    border-radius: var(--radius-md);
    transition: background var(--transition-fast);
  }
  .speed-row:hover {
    background: var(--hover);
  }
  .is-direct {
    background: var(--bg-elevated);
  }
  .is-current {
    background: var(--accent-soft);
    box-shadow: inset 2px 0 0 var(--accent-line);
  }
  .is-current:hover {
    background: var(--accent-soft);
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
  .p-type {
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
  }
  .speed-action {
    display: flex;
    min-width: 0;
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
  .speed-footer {
    display: grid;
    gap: var(--spacing-2);
    padding-top: var(--spacing-2);
    border-top: 1px solid var(--border);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .speed-rank,
    .speed-actions {
      --input-h: 44px;
      --btn-h: 44px;
    }
  }

  @media (max-width: 768px) {
    .speed-row {
      grid-template-columns: 2rem minmax(0, 1fr) auto auto;
      padding: var(--spacing-2);
    }
    .speed-rank-no {
      grid-column: 1;
      grid-row: 1;
    }
    .speed-id {
      grid-column: 2 / -1;
      grid-row: 1;
    }
    .is-direct .speed-rank-no {
      display: none;
    }
    .is-direct .speed-id {
      grid-column: 1 / -1;
    }
    .speed-bar,
    .stat-bar {
      grid-column: 1 / -1;
      grid-row: 2;
    }
    .speed-mbps,
    .speed-ms,
    .speed-cpu {
      grid-row: 3;
      white-space: nowrap;
    }
    .speed-mbps {
      grid-column: 1 / 3;
    }
    .speed-ms {
      grid-column: 3;
    }
    .speed-cpu {
      grid-column: 4;
      justify-self: end;
    }
    .speed-actions {
      grid-column: 1 / -1;
      grid-row: 4;
    }
    .speed-action {
      flex: 1 1 auto;
    }
    .speed-action :global(button) {
      flex: 1 1 auto;
      width: 100%;
    }
    .speed-name {
      white-space: normal;
      display: -webkit-box;
      line-clamp: 2;
      -webkit-line-clamp: 2;
      -webkit-box-orient: vertical;
    }
  }
</style>

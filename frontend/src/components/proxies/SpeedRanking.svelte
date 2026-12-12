<script lang="ts">
  import { tick } from 'svelte';
  import type { SvelteMap } from 'svelte/reactivity';
  import { t, tp } from '../../i18n';
  import { motion } from '../../lib/motion.svelte';
  import { agoParts } from '../../lib/nodesView';
  import { LATENCY_DEGRADED_MS, LATENCY_FAST_MS } from '../../lib/proxyClassification';
  import { kernelLabel, quotaHeld, quotaHoldParams } from '../../lib/proxyRuntimeAdapter';
  import type { RuntimeClock, RuntimeGroup, RuntimeMember } from '../../lib/configProxies';
  import {
    speedReasonKey,
    speedSnapshot,
    type SpeedCatalogNode,
    type SpeedLaunch,
    type SpeedResult
  } from '../../lib/speedtest';
  import Badge from '../Badge.svelte';
  import Button from '../Button.svelte';
  import EmptyState from '../EmptyState.svelte';
  import Select from '../Select.svelte';
  import Spinner from '../Spinner.svelte';

  const ALL = '__all__';
  const PAGE = 60;

  let {
    groups = [],
    clock,
    selecting,
    onSelect = () => {},
    isLocked = () => false,
    focusNode = '',
    focusGroup = '',
    confirming = false,
    requesting = false,
    pendingKind = '',
    cancelling = false,
    onMeasureNode = () => {},
    onMeasureScope = () => {},
    onCancel = () => {}
  }: {
    groups?: RuntimeGroup[];
    clock?: RuntimeClock;
    selecting?: SvelteMap<string, string>;
    onSelect?: (group: RuntimeGroup, member: string) => void;
    isLocked?: (group: RuntimeGroup) => boolean;
    focusNode?: string;
    focusGroup?: string;
    confirming?: boolean;
    requesting?: boolean;
    pendingKind?: string;
    cancelling?: boolean;
    onMeasureNode?: (ref: string) => void;
    onMeasureScope?: (request: Extract<SpeedLaunch, { scope: 'group' | 'all' }>) => void;
    onCancel?: () => void;
  } = $props();

  const snapshot = $derived($speedSnapshot);
  const catalog = $derived(snapshot?.catalog ?? { sources: [], groups: [], nodes: [] });
  const results = $derived(snapshot?.results ?? []);
  const batch = $derived(snapshot?.batch ?? null);

  let picked = $state('');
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

  function modeText(mode: string): string {
    switch (mode) {
      case 'manual':
        return $t('speed.source.mode.manual');
      case 'auto':
        return $t('speed.source.mode.auto');
      case 'fallback':
        return $t('speed.source.mode.fallback');
      default:
        return mode;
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

  const rows = $derived.by(() => {
    const byRef = new Map<string, SpeedResult>();
    for (const result of results) {
      if (!byRef.has(result.ref)) byRef.set(result.ref, result);
    }
    const nodes = catalog.nodes.filter((node) => node.ref !== '');
    const ranked = nodes
      .map((node, catalogIndex) => ({
        node,
        result: byRef.get(node.ref),
        rank: null as number | null,
        catalogIndex
      }))
      .filter((row) => comparable(row.node, row.result))
      .sort(bySpeed);
    const rankOf = new Map(ranked.map((row, index) => [row.node.ref, index + 1]));
    return nodes.map((node, catalogIndex) => ({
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
  const maxMbps = $derived.by(() => {
    let max = 0;
    for (const row of rows) {
      const mbps = row.result?.mbps;
      if (row.rank != null && finite(mbps)) max = Math.max(max, mbps);
    }
    const directMbps = directResult?.mbps;
    if (directComparable && finite(directMbps)) max = Math.max(max, directMbps);
    return max;
  });

  const runtimeGroups = $derived(
    groups.filter(
      (group) => group.mode === 'manual' || group.mode === 'auto' || group.mode === 'fallback'
    )
  );

  const options = $derived.by(() => {
    const list =
      runtimeGroups.length > 0
        ? runtimeGroups.map((group) => ({
            value: group.id,
            label: $t('speed.source.group_option', {
              name: group.name,
              mode: modeText(group.mode)
            })
          }))
        : catalog.groups.map((group) => ({
            value: group.id,
            label: $t('speed.source.group_option', {
              name: group.name,
              mode: modeText(group.mode)
            })
          }));
    list.push({ value: ALL, label: $t('speed.source.all') });
    return list;
  });

  const selected = $derived.by(() => {
    const values = new Set(options.map((option) => option.value));
    if (picked !== '' && values.has(picked)) return picked;
    if (focusGroup !== '' && values.has(focusGroup)) return focusGroup;
    return options.find((option) => option.value !== ALL)?.value ?? ALL;
  });

  const activeGroup = $derived(runtimeGroups.find((group) => group.id === selected));
  const manualGroup = $derived(activeGroup?.mode === 'manual' ? activeGroup : undefined);
  const scopeRows = $derived(ordered(selected));
  const eligibleCount = $derived(scopeRows.filter((row) => row.node.availability.available).length);
  const queueByRef = $derived(new Map((batch?.rows ?? []).map((row) => [row.ref, row])));
  const jobRunning = $derived(batch?.state === 'running');
  const pingBusy = $derived(snapshot?.heavy.kind === 'ping');
  const launchLocked = $derived(jobRunning || pingBusy || confirming || requesting);
  const batchForList = $derived.by(() => {
    if (!batch || (batch.scope !== 'group' && batch.scope !== 'all')) return null;
    if (batch.scope === 'all') return selected === ALL ? batch : null;
    return batch.group === selected ? batch : null;
  });
  const perBytes = $derived(snapshot?.profile.limits.speed.bytes ?? 0);
  const plannedTargets = $derived(
    eligibleCount > 0 ? eligibleCount + (snapshot?.settings.direct_url ? 1 : 0) : 0
  );
  const dominantReason = $derived.by(() => {
    const counts = new Map<string, number>();
    for (const row of scopeRows) {
      if (row.node.availability.available) continue;
      const reason = row.node.availability.reason || 'adapter_unverified';
      counts.set(reason, (counts.get(reason) ?? 0) + 1);
    }
    let best = 'adapter_unverified';
    let seen = 0;
    for (const [reason, count] of counts) {
      if (count > seen) {
        best = reason;
        seen = count;
      }
    }
    return best;
  });
  const skipNames = $derived.by(() => {
    if (!batchForList) return [];
    const names: string[] = [];
    for (const row of batchForList.rows ?? []) {
      if (row.status !== 'skipped' || row.ref === 'direct') continue;
      const node = rows.find((item) => item.node.ref === row.ref);
      if (node?.node.display) names.push(node.node.display);
    }
    return names;
  });

  function ordered(sourceId: string): RankRow[] {
    const subset =
      sourceId === ALL ? rows : rows.filter((row) => row.node.groups.includes(sourceId));
    const ranked = subset
      .filter((row) => row.rank != null)
      .sort((a, b) => (a.rank ?? 0) - (b.rank ?? 0));
    const rest = subset.filter((row) => row.rank == null);
    return [...ranked, ...rest];
  }

  const focusIndex = $derived(
    focusNode === '' ? -1 : ordered(selected).findIndex((row) => row.node.ref === focusNode)
  );
  const shown = $derived(
    Math.max(extraFor === selected ? PAGE + extra : PAGE, focusIndex >= 0 ? focusIndex + 1 : PAGE)
  );

  const blocks = $derived.by(() => {
    const limit = shown;
    if (selected !== ALL) {
      const all = ordered(selected);
      return [
        {
          id: selected,
          title: '',
          total: all.length,
          rows: all.slice(0, limit)
        }
      ] satisfies Block[];
    }
    const groupsOf: Record<string, RankRow[]> = {};
    for (const row of ordered(ALL)) {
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

  const totalRows = $derived(ordered(selected).length);
  const shownRows = $derived(blocks.reduce((sum, block) => sum + block.rows.length, 0));
  const more = $derived(Math.max(0, totalRows - shownRows));
  const knownFocus = $derived(focusNode === '' || rows.some((row) => row.node.ref === focusNode));
  const cpuBound = $derived(
    rows.some((row) => row.result?.cpu_bound === true) || directResult?.cpu_bound === true
  );
  const bypassVerified = $derived(directResult?.bypass === 'verified');
  const quotaVerified = $derived(directResult?.quota_accounting === 'excluded');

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

  function choose(event: Event) {
    const value = (event.currentTarget as HTMLSelectElement).value;
    if (!options.some((option) => option.value === value)) return;
    if (value !== selected) {
      extra = 0;
      extraFor = value;
    }
    picked = value;
  }

  function measureScope() {
    if (launchLocked || eligibleCount === 0) return;
    if (selected === ALL) onMeasureScope({ scope: 'all' });
    else onMeasureScope({ scope: 'group', group: selected });
  }

  function measureNode(ref: string) {
    if (launchLocked || ref === '') return;
    onMeasureNode(ref);
  }

  function scopeLabel(): string {
    if (eligibleCount < scopeRows.length) {
      return $t('speed.run.available', { eligible: eligibleCount, total: scopeRows.length });
    }
    if (scopeRows.length === 1) return $t('speed.run.node');
    return selected === ALL ? $t('speed.run.list') : $t('speed.run.group');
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

  function showMetrics(row: RankRow): boolean {
    const result = row.result;
    if (!result || running(row)) return false;
    if (result.status === 'ok') return finite(result.mbps) || finite(result.latency_ms);
    return false;
  }
</script>

{#if snapshot}
  <section class="card speed-rank" data-testid="speed-rank" aria-labelledby="speed-source-label">
    <label id="speed-source-label" class="speed-source-label" for="speed-source">
      {$t('speed.source.label')}
    </label>
    <Select
      id="speed-source"
      data-testid="speed-source"
      value={selected}
      {options}
      ariaLabel={$t('speed.source.label')}
      onchange={choose}
    />

    <div class="speed-launch">
      {#if jobRunning && batch && batch.scope !== 'direct'}
        <Button
          variant="secondary"
          class="tap-zone-44"
          data-testid="speed-cancel"
          loading={cancelling}
          onclick={onCancel}
        >
          {$t('speed.cancel')}
        </Button>
      {:else if eligibleCount > 0}
        <Button
          variant="primary"
          class="tap-zone-44"
          testid="speed-scope-run"
          loading={requesting && pendingKind === 'scope'}
          aria-disabled={launchLocked ? 'true' : undefined}
          title={pingBusy
            ? $t('speed.busy_ping')
            : jobRunning
              ? $t('speed.busy.status')
              : undefined}
          onclick={measureScope}
        >
          {scopeLabel()}
        </Button>
      {:else if scopeRows.length > 0}
        <p class="speed-note" data-testid="speed-none-eligible">
          {$t('speed.none_eligible', { reason: reasonText(dominantReason) })}
        </p>
      {/if}
      {#if eligibleCount > 0 && snapshot?.settings.direct_url}
        <p class="speed-note" data-testid="speed-queue-direct">{$t('speed.queue.direct_quota')}</p>
      {/if}
      {#if batchForList && batchForList.expected_bytes > 0 && perBytes > 0}
        <p class="speed-note" data-testid="speed-scope-estimate">
          {$t('speed.estimate.many', {
            mb: number(perBytes / 1048576, 2),
            total: number(batchForList.expected_bytes / 1048576, 2)
          })}
        </p>
      {:else if eligibleCount > 0 && perBytes > 0}
        <p class="speed-note" data-testid="speed-scope-estimate">
          {plannedTargets > 1
            ? $t('speed.estimate.many', {
                mb: number(perBytes / 1048576, 2),
                total: number((plannedTargets * perBytes) / 1048576, 2)
              })
            : $t('speed.estimate.one', { mb: number(perBytes / 1048576, 2) })}
        </p>
      {/if}
    </div>

    {#if focusNode !== '' && !knownFocus}
      <p class="speed-note" data-testid="speed-focus-missing">{$t('speed.focus_missing')}</p>
    {/if}

    <ol class="speed-list">
      <li class="speed-row is-direct" data-testid="speed-rank-direct">
        <span class="speed-rank-no"></span>
        <div class="speed-id">
          <span class="speed-name" title={$t('speed.direct.name')}>{$t('speed.direct.name')}</span>
          <span class="speed-tags">
            {#if !bypassVerified}
              <Badge tone="warning" title={$t('speed.direct.unfair_note')}>
                {$t('speed.direct.maybe_proxied')}
              </Badge>
            {/if}
          </span>
        </div>
        {#if directComparable}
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
            {$t('speed.unit.mbps', { value: number(directResult?.mbps ?? 0) })}
          </span>
          <span class="speed-ms {latencyClass(directResult?.latency_ms)}">
            {finite(directResult?.latency_ms)
              ? $t('speed.unit.ms', { value: number(directResult.latency_ms, 0) })
              : '—'}
          </span>
          <span class="speed-cpu" data-testid="speed-direct-cpu">
            {finite(directResult?.cpu_peak_pct)
              ? $t('speed.cpu', { value: number(directResult.cpu_peak_pct, 0) })
              : '—'}
          </span>
        {:else}
          <span class="speed-bar"></span>
          <span class="speed-mbps">—</span>
          <span class="speed-ms">—</span>
          <span class="speed-cpu" data-testid="speed-direct-cpu">—</span>
        {/if}
        <span></span>
        <p class="speed-extra">
          {#if !bypassVerified}{$t('speed.direct.maybe_proxied')}. {$t(
              'speed.direct.unfair_note'
            )}{/if}
          {#if !quotaVerified}
            {$t('speed.direct.quota_unknown')}.
          {/if}
          {#if directResult?.kernel_version}
            <span>{directResult.kernel_version}</span>
          {/if}
          {#if meta(directResult)}<span>{meta(directResult)}</span>{/if}
          {#if directResult?.stale}<span>{$t('speed.stale')}</span>{/if}
          {#if directResult?.cpu_bound}
            <Badge tone="warning" title={$t('speed.cpu_bound.hint')}>
              {$t('speed.cpu_bound.badge')}
            </Badge>
            <span>{$t('speed.cpu_bound.hint')}</span>
          {/if}
        </p>
      </li>

      {#each blocks as block (block.id)}
        {#if selected === ALL && block.title}
          <li class="speed-source-head">
            <h3>{block.title}</h3>
            <span>{block.total}</span>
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
          <li
            class="speed-row"
            class:is-muted={!row.node.availability.available && row.rank == null}
            class:is-current={focusNode === row.node.ref}
            data-testid="speed-row"
            data-speed-row={row.node.ref}
            data-node={row.node.ref}
            data-rank={row.rank ?? undefined}
            data-unavailable={row.node.availability.available ? undefined : 'true'}
            data-queue={queueByRef.get(row.node.ref)?.status || undefined}
            data-kernel={row.result?.kernel || undefined}
            aria-current={focusNode === row.node.ref ? 'true' : undefined}
            aria-busy={running(row) ? 'true' : undefined}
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
            {#if showMetrics(row)}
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
                {finite(row.result?.mbps)
                  ? $t('speed.unit.mbps', { value: number(row.result.mbps) })
                  : '—'}
              </span>
              <span class="speed-ms {latencyClass(row.result?.latency_ms)}">
                {finite(row.result?.latency_ms)
                  ? $t('speed.unit.ms', { value: number(row.result.latency_ms, 0) })
                  : '—'}
              </span>
              <span class="speed-cpu">
                {finite(row.result?.cpu_peak_pct)
                  ? $t('speed.cpu', { value: number(row.result.cpu_peak_pct, 0) })
                  : '—'}
              </span>
            {:else}
              <span class="speed-bar"></span>
              <span class="speed-mbps">
                {running(row)
                  ? $t('speed.row.running')
                  : queueByRef.get(row.node.ref)?.status === 'pending'
                    ? $t('speed.row.queued')
                    : '—'}
              </span>
              <span class="speed-ms">—</span>
              <span class="speed-cpu">—</span>
            {/if}
            <div class="speed-actions">
              {#if running(row)}
                <Spinner size={12} />
              {/if}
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
                  class="speed-reason"
                  class:is-error={row.result?.status === 'failed'}
                >
                  {reason}
                </p>
              {/if}
              {#if changedFingerprint(row.node, row.result)}
                <p class="speed-note">{$t('speed.stale')}</p>
              {/if}
              {#if meta(row.result)}<p class="speed-note">{meta(row.result)}</p>{/if}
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
        {$tp('speed.skipped', batchForList.skipped)}
        {#if skipNames.length > 0}{skipNames.join(', ')}{/if}
      </p>
    {/if}
    {#if batch && batch.actual_bytes > 0}
      <p class="speed-note">
        {$t('speed.transferred', { mb: number(batch.actual_bytes / 1048576, 2) })}
      </p>
    {/if}
    <p class="speed-note" data-testid="speed-limits-note">{$t('speed.limits_note')}</p>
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
  .speed-source-label {
    margin: 0;
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
    font-weight: 600;
  }
  .speed-launch {
    display: grid;
    gap: var(--spacing-2);
    min-width: 0;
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
    gap: var(--spacing-3);
    min-width: 0;
  }
  .speed-source-head h3 {
    margin: 0;
    color: var(--fg-secondary);
    font-size: var(--font-size-base);
    font-weight: 600;
    overflow-wrap: anywhere;
  }
  .speed-row {
    display: grid;
    grid-template-columns:
      2rem minmax(0, 1fr) minmax(4rem, 12.5rem) minmax(4rem, 6rem) minmax(3rem, 4.5rem)
      minmax(3rem, 4.5rem) minmax(0, max-content);
    gap: var(--spacing-2) var(--spacing-4);
    align-items: center;
    min-width: 0;
    min-height: var(--table-row-h);
    padding: var(--spacing-2) var(--spacing-3);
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
    font-variant-numeric: tabular-nums;
    color: var(--fg-secondary);
  }
  .speed-id,
  .speed-name,
  .speed-extra,
  .speed-reason,
  .speed-note {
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
  .speed-actions {
    gap: var(--spacing-5);
  }
  .speed-action {
    display: flex;
    min-width: 0;
  }
  .speed-version,
  .speed-mbps,
  .speed-ms,
  .speed-cpu {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-sm);
    font-variant-numeric: tabular-nums;
  }
  .speed-mbps {
    font-weight: 600;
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
  }
  .speed-reason,
  .speed-note,
  .speed-extra {
    margin: 0;
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
    overflow-wrap: anywhere;
  }
  .speed-reason.is-error {
    color: var(--danger);
  }
  .speed-note {
    color: var(--fg-secondary);
  }

  @media (max-width: 768px) {
    .speed-rank,
    .speed-launch,
    .speed-actions {
      --input-h: 44px;
      --btn-h: 44px;
    }
    .speed-row {
      grid-template-columns: 2rem minmax(0, 1fr) auto auto;
    }
    .speed-rank-no {
      grid-column: 1;
      grid-row: 1;
    }
    .speed-id {
      grid-column: 2 / -1;
      grid-row: 1;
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
      --btn-h: 44px;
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

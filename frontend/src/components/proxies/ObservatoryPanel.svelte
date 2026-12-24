<script lang="ts">
  import { t, tp } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import type { ObservatoryStats, ObservatoryFilter } from '../../lib/proxyStats';

  interface Props {
    stats: ObservatoryStats;
    activeFilter: ObservatoryFilter;
    onFilterChange: (f: ObservatoryFilter) => void;
  }

  type MetricKey = Exclude<ObservatoryFilter, null>;

  interface StripMetric {
    key: MetricKey;
    label: string;
    count: number;
    tone: 'ok' | 'warn' | 'err' | 'dim';
  }

  let { stats, activeFilter, onFilterChange }: Props = $props();

  const uid = $props.id();
  const gridId = `obs-grid-${uid}`;
  let expanded = $state(false);

  // Плашка «Не проверено» остаётся на экране, пока её фильтр активен, даже если
  // счётчик непроверенных упал до нуля — иначе активный фильтр невозможно снять.
  const showUnchecked = $derived(stats.unchecked > 0 || activeFilter === 'unchecked');

  const stripMetrics = $derived.by((): StripMetric[] => {
    const items: StripMetric[] = [
      { key: 'healthy', label: $t('proxies.obs_healthy'), count: stats.healthy, tone: 'ok' },
      { key: 'degraded', label: $t('proxies.obs_degraded'), count: stats.degraded, tone: 'warn' },
      { key: 'down', label: $t('proxies.obs_unreachable'), count: stats.down, tone: 'err' }
    ];
    if (showUnchecked) {
      items.push({
        key: 'unchecked',
        label: $t('proxies.obs_unchecked'),
        count: stats.unchecked,
        tone: 'dim'
      });
    }
    return items;
  });

  function toggleFilter(key: MetricKey) {
    onFilterChange(activeFilter === key ? null : key);
  }
</script>

<div class="card obs-card">
  <div class="obs-strip">
    <button
      type="button"
      class="obs-expand-btn"
      data-testid="observatory-toggle"
      aria-expanded={expanded}
      aria-controls={gridId}
      title={expanded ? $t('proxies.obs_collapse') : $t('proxies.obs_expand')}
      onclick={() => (expanded = !expanded)}
    >
      <Icon name="chevron-right" size={14} class="chevron-turn" />
      <span class="obs-strip-title">{$t('proxies.observatory_title')}</span>
      <span class="obs-strip-total">{stats.totalNodes > 0 ? stats.totalNodes : '—'}</span>
    </button>

    <div class="obs-strip-metrics" role="group" aria-label={$t('proxies.obs_filters_aria')}>
      {#each stripMetrics as m (m.key)}
        <button
          type="button"
          class="obs-metric-btn"
          aria-pressed={activeFilter === m.key}
          title={`${m.label}: ${m.count}`}
          onclick={() => toggleFilter(m.key)}
        >
          <span class={['obs-dot', `obs-dot-${m.tone}`]} aria-hidden="true"></span>
          <span class="obs-metric-val">{m.count}</span>
          <span class="obs-metric-label">{m.label}</span>
        </button>
      {/each}
    </div>
  </div>

  <div id={gridId} class={['obs-grid', { 'has-unchecked': showUnchecked }]} hidden={!expanded}>
    <!-- Total (Not interactive) -->
    <div class="stat-box obs-stat-box">
      <div class="stat-label">{$t('proxies.obs_total')}</div>
      <div class="obs-val-row">
        <span class="stat-value">{stats.totalNodes > 0 ? stats.totalNodes : '—'}</span>
        <span class="res-sub">
          {stats.proxyNodes}
          {$tp('proxies.obs_proxy_nodes', stats.proxyNodes)} + {stats.systemNodes}
          {$tp('proxies.obs_system_nodes', stats.systemNodes)}
        </span>
      </div>
    </div>

    <!-- Available (Healthy / Fast) -->
    <button
      type="button"
      class="stat-box obs-stat-box obs-stat-btn"
      aria-pressed={activeFilter === 'healthy'}
      onclick={() => toggleFilter('healthy')}
    >
      <div class="stat-label">{$t('proxies.obs_healthy')}</div>
      <div class="obs-val-row">
        <span class="stat-value ok">{stats.healthy}</span>
        <span class="res-sub">{$t('proxies.obs_healthy_sub')}</span>
      </div>
    </button>

    <!-- Degraded (Mid latency) -->
    <button
      type="button"
      class="stat-box obs-stat-box obs-stat-btn"
      aria-pressed={activeFilter === 'degraded'}
      onclick={() => toggleFilter('degraded')}
    >
      <div class="stat-label">{$t('proxies.obs_degraded')}</div>
      <div class="obs-val-row">
        <span class="stat-value warn">{stats.degraded}</span>
        <span class="res-sub">{$t('proxies.obs_degraded_sub')}</span>
      </div>
    </button>

    <!-- Down / Unreachable (Bad) -->
    <button
      type="button"
      class="stat-box obs-stat-box obs-stat-btn"
      aria-pressed={activeFilter === 'down'}
      onclick={() => toggleFilter('down')}
    >
      <div class="stat-label">{$t('proxies.obs_unreachable')}</div>
      <div class="obs-val-row">
        <span class="stat-value err">{stats.down}</span>
        <span class="res-sub">{$t('proxies.obs_unreachable_sub')}</span>
      </div>
    </button>

    <!-- Unchecked (Optional / Conditional) -->
    {#if showUnchecked}
      <button
        type="button"
        class="stat-box obs-stat-box obs-stat-btn"
        aria-pressed={activeFilter === 'unchecked'}
        onclick={() => toggleFilter('unchecked')}
      >
        <div class="stat-label">{$t('proxies.obs_unchecked')}</div>
        <div class="obs-val-row">
          <span class="stat-value">{stats.unchecked}</span>
          <span class="res-sub">{$t('proxies.obs_unchecked_sub')}</span>
        </div>
      </button>
    {/if}
  </div>
</div>

<style>
  .obs-card {
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    margin-bottom: var(--spacing-4);
    overflow: hidden;
    box-shadow: var(--shadow-sm);
    padding: 0;
  }

  .obs-strip {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    min-height: 40px;
    padding: var(--spacing-1) var(--spacing-2-5);
    background: linear-gradient(135deg, var(--bg-group-head-from), var(--bg-group-head-to));
  }

  .obs-expand-btn {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    padding: var(--spacing-1) var(--spacing-1-5);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--fg-secondary);
    font: inherit;
    font-size: var(--font-size-xs);
    font-weight: 600;
    cursor: pointer;
    min-width: 0;
    transition:
      background-color var(--transition-fast),
      color var(--transition-fast);
  }

  .obs-expand-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .obs-strip-title {
    color: var(--fg-secondary);
    white-space: nowrap;
  }

  .obs-strip-total {
    color: var(--fg-primary);
    font-variant-numeric: tabular-nums;
  }

  .obs-strip-metrics {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-1-5);
    min-width: 0;
  }

  .obs-metric-btn {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    padding: var(--spacing-1) var(--spacing-2);
    border: 1px solid transparent;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--fg-secondary);
    font: inherit;
    font-size: var(--font-size-xs);
    line-height: 1.2;
    cursor: pointer;
    transition:
      background-color var(--transition-fast),
      border-color var(--transition-fast),
      color var(--transition-fast);
  }

  .obs-metric-btn[aria-pressed='true'] {
    background: var(--accent-soft);
    border-color: var(--accent);
    color: var(--fg-primary);
  }

  .obs-metric-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .obs-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  .obs-dot-ok {
    background: var(--success);
  }

  .obs-dot-warn {
    background: var(--warning);
  }

  .obs-dot-err {
    background: var(--danger);
  }

  .obs-dot-dim {
    background: var(--fg-dim);
  }

  .obs-metric-val {
    font-weight: 600;
    color: var(--fg-primary);
    font-variant-numeric: tabular-nums;
  }

  .obs-metric-label {
    white-space: nowrap;
  }

  .obs-grid {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    margin: 0;
    border-top: 1px solid var(--border-strong);
  }

  .obs-grid.has-unchecked {
    grid-template-columns: repeat(5, minmax(0, 1fr));
  }

  .obs-stat-box {
    padding: var(--spacing-2) var(--spacing-3-5) var(--spacing-2-5);
    border-right: 1px solid var(--border);
    display: flex;
    flex-direction: column;
    justify-content: center;
    background: transparent;
    min-width: 0;
  }

  .obs-stat-box:last-child {
    border-right: 0;
  }

  .obs-stat-box .stat-label {
    font-size: var(--font-size-2xs);
    letter-spacing: 0;
    margin-bottom: var(--spacing-0-5);
    line-height: 1.2;
  }

  .obs-val-row {
    display: flex;
    align-items: baseline;
    gap: var(--spacing-2);
    flex-wrap: wrap;
    min-width: 0;
  }

  .obs-stat-box .stat-value {
    font-size: var(--font-size-xl);
    font-weight: 600;
    line-height: 1.15;
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
  }

  .obs-stat-box .stat-value.ok {
    color: var(--success);
  }

  .obs-stat-box .stat-value.warn {
    color: var(--warning);
  }

  .obs-stat-box .stat-value.err {
    color: var(--danger);
  }

  .obs-stat-box .res-sub {
    font-size: var(--font-size-xs);
    margin-top: 0;
    line-height: 1.25;
    white-space: normal;
    overflow-wrap: anywhere;
    color: var(--fg-dim);
  }

  .obs-stat-btn {
    cursor: pointer;
    background: none;
    border: none;
    border-right: 1px solid var(--border);
    text-align: left;
    font: inherit;
    color: inherit;
    border-radius: 0;
    transition: background-color var(--transition-fast);
  }

  .obs-stat-btn[aria-pressed='true'] {
    background: var(--accent-soft);
    box-shadow: inset 0 0 0 1px var(--accent);
  }

  .obs-stat-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  @media (hover: hover) {
    .obs-expand-btn:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }

    .obs-metric-btn:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }

    .obs-stat-btn:hover {
      background: var(--hover);
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .obs-strip {
      min-height: 44px;
    }

    .obs-expand-btn {
      min-height: 44px;
      touch-action: manipulation;
    }

    .obs-metric-btn {
      min-width: 44px;
      min-height: 44px;
      justify-content: center;
      touch-action: manipulation;
    }

    .obs-stat-btn {
      min-height: 44px;
      touch-action: manipulation;
    }
  }

  @media (max-width: 768px) {
    .obs-strip {
      flex-wrap: wrap;
    }

    .obs-grid,
    .obs-grid.has-unchecked {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }

    .obs-stat-box:nth-child(2n) {
      border-right: 0;
    }

    .obs-stat-box:nth-child(-n + 2) {
      border-bottom: 1px solid var(--border);
    }

    .obs-grid.has-unchecked .obs-stat-box:nth-child(-n + 4) {
      border-bottom: 1px solid var(--border);
    }

    .obs-grid.has-unchecked .obs-stat-box:nth-child(5) {
      grid-column: 1 / -1;
      border-right: 0;
    }
  }

  @media (max-width: 480px) {
    .obs-strip {
      padding: var(--spacing-1) var(--spacing-2);
    }

    .obs-strip-metrics {
      gap: var(--spacing-1-5);
    }

    .obs-metric-btn {
      padding: 0 var(--spacing-2);
    }

    .obs-metric-label {
      position: absolute;
      width: 1px;
      height: 1px;
      padding: 0;
      margin: -1px;
      overflow: hidden;
      clip: rect(0, 0, 0, 0);
      white-space: nowrap;
      border: 0;
    }

    .obs-stat-box {
      padding: var(--spacing-1-5) var(--spacing-2-5) var(--spacing-2);
    }

    .obs-stat-box .stat-value {
      font-size: var(--font-size-base);
    }

    .obs-stat-box .res-sub {
      font-size: var(--font-size-xs);
    }
  }
</style>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import { t } from '../../i18n';

  // Полоса фильтрации и сортировки узлов внутри раскрытой карточки группы (PRX2-01).
  // Общая для PanelGroupCard (слой панели) и ClashGroupCard (Clash API).
  interface Props {
    mode: 'panel' | 'clash';
    activeFilter: string;
    totalCount: number;
    sorted?: boolean;
    sortTestid?: string;
    onFilterChange: (filter: string) => void;
    onToggleSort?: () => void;
    trailing?: Snippet;
  }

  let {
    mode,
    activeFilter,
    totalCount,
    sorted = false,
    sortTestid,
    onFilterChange,
    onToggleSort,
    trailing
  }: Props = $props();

  const isAllActive = $derived(
    activeFilter !== 'working' &&
      activeFilter !== 'timeouts' &&
      (mode === 'panel' || activeFilter !== 'latency')
  );
</script>

<div class="gnf-bar">
  <div class="gnf-filters">
    <button
      type="button"
      class={['gnf-btn', { active: isAllActive }]}
      aria-pressed={isAllActive}
      onclick={() => onFilterChange('all')}
    >
      {$t('proxies.filter_all')}
      <span class="gnf-count">{totalCount}</span>
    </button>
    <button
      type="button"
      class={['gnf-btn', { active: activeFilter === 'working' }]}
      aria-pressed={activeFilter === 'working'}
      onclick={() => onFilterChange('working')}
    >
      {$t('proxies.filter_working')}
    </button>
    <button
      type="button"
      class={['gnf-btn', { active: activeFilter === 'timeouts' }]}
      aria-pressed={activeFilter === 'timeouts'}
      onclick={() => onFilterChange('timeouts')}
    >
      {$t('proxies.filter_timeouts')}
    </button>
    {#if mode === 'clash'}
      <button
        type="button"
        class={['gnf-btn', { active: activeFilter === 'latency' }]}
        aria-pressed={activeFilter === 'latency'}
        onclick={() => onFilterChange('latency')}
      >
        {$t('proxies.filter_by_latency')}
      </button>
    {:else}
      <button
        type="button"
        class={['gnf-btn', { active: sorted }]}
        aria-pressed={sorted}
        data-testid={sortTestid}
        onclick={() => onToggleSort?.()}
      >
        {$t('proxies.rt.sort_by_ping')}
      </button>
    {/if}
  </div>

  {#if trailing}
    <div class="gnf-trailing">
      {@render trailing()}
    </div>
  {/if}
</div>

<style>
  .gnf-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-4) var(--spacing-2-5);
    border-bottom: 1px solid var(--border);
  }

  .gnf-filters {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-1-5);
    min-width: 0;
  }

  .gnf-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-1-5);
    padding: var(--spacing-1) var(--spacing-2-5);
    border-radius: var(--radius-full);
    font: inherit;
    font-size: var(--font-size-xs);
    font-weight: 600;
    background: var(--surface-tint);
    border: 1px solid var(--border);
    color: var(--fg-secondary);
    cursor: pointer;
    transition:
      color var(--transition-fast),
      background var(--transition-fast),
      border-color var(--transition-fast);
  }

  @media (hover: hover) {
    .gnf-btn:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }
  }

  .gnf-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .gnf-btn.active {
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    border-color: var(--accent);
    color: var(--accent);
  }

  .gnf-count {
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
  }

  .gnf-trailing {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    margin-left: auto;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .gnf-filters {
      gap: var(--spacing-2);
    }

    .gnf-btn {
      min-height: 44px;
      min-width: 44px;
      touch-action: manipulation;
    }
  }
</style>

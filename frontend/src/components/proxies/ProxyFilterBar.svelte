<script lang="ts">
  import { t } from '../../i18n';
  import Button from '../Button.svelte';
  import SegmentedControl from '../SegmentedControl.svelte';
  import PingTargetQuickMenu from '../PingTargetQuickMenu.svelte';
  import ViewGrid from '../../lib/components/icons/ViewGrid.svelte';
  import ViewList from '../../lib/components/icons/ViewList.svelte';
  import type { ProxiesViewMode } from '../../lib/proxyViewPrefs';

  interface Props {
    filterQuery: string;
    viewMode: ProxiesViewMode;
    loading: boolean;
    showViewMode?: boolean;
    onSearchInput?: () => void;
    onExpandAll?: () => void;
    onCollapseAll?: () => void;
    onRefresh?: () => void;
  }

  let {
    filterQuery = $bindable(''),
    viewMode = $bindable('grid'),
    loading = false,
    showViewMode = true,
    onSearchInput,
    onExpandAll,
    onCollapseAll,
    onRefresh
  }: Props = $props();
</script>

<div class="proxy-filter-bar">
  <input
    class="group-search"
    type="search"
    bind:value={filterQuery}
    oninput={() => onSearchInput?.()}
    placeholder={$t('proxies.filter_placeholder')}
    aria-label={$t('proxies.filter_placeholder')}
  />
  {#if showViewMode}
    <SegmentedControl
      value={viewMode}
      ariaLabel={$t('proxies.view_mode_label')}
      items={[
        {
          value: 'grid',
          label: $t('proxies.view_mode_grid'),
          ariaLabel: $t('proxies.view_mode_grid'),
          icon: ViewGrid
        },
        {
          value: 'list',
          label: $t('proxies.view_mode_list'),
          ariaLabel: $t('proxies.view_mode_list'),
          icon: ViewList
        }
      ]}
      onchange={(mode) => (viewMode = mode as ProxiesViewMode)}
    />
  {/if}
  <Button
    variant="secondary"
    onclick={() => onExpandAll?.()}
    title={$t('proxies.expand_all')}
    ariaLabel={$t('proxies.expand_all')}
  >
    <svg
      class="fb-icon"
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      aria-hidden="true"
    >
      <polyline points="6 9 12 15 18 9" />
      <polyline points="6 4 12 10 18 4" />
    </svg>
    <span class="fb-label">{$t('proxies.expand_all')}</span>
  </Button>
  <Button
    variant="secondary"
    onclick={() => onCollapseAll?.()}
    title={$t('proxies.collapse_all')}
    ariaLabel={$t('proxies.collapse_all')}
  >
    <svg
      class="fb-icon"
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      aria-hidden="true"
    >
      <polyline points="18 15 12 9 6 15" />
      <polyline points="18 20 12 14 6 20" />
    </svg>
    <span class="fb-label">{$t('proxies.collapse_all')}</span>
  </Button>
  <Button
    variant="secondary"
    onclick={() => onRefresh?.()}
    disabled={loading}
    title={$t('app.refresh')}
    ariaLabel={$t('app.refresh')}
  >
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      aria-hidden="true"
    >
      <path d="M21 12a9 9 0 1 1-3-6.7L21 8M21 3v5h-5" />
    </svg>
    <span class="fb-label">{loading ? $t('app.loading') : $t('app.refresh')}</span>
  </Button>
  <PingTargetQuickMenu />
</div>

<style>
  .proxy-filter-bar {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-wrap: wrap;
  }

  .fb-icon {
    margin-right: var(--spacing-1-5);
  }

  .group-search {
    min-height: var(--input-h);
    height: var(--input-h);
    box-sizing: border-box;
    padding: 0 var(--spacing-3);
    border: 1px solid var(--border-control);
    background: var(--bg-elevated);
    color: var(--fg-primary);
    border-radius: var(--radius-sm);
    font-size: var(--font-size-base);
    width: clamp(220px, 20vw, 320px);
    transition:
      border-color var(--transition-fast),
      box-shadow var(--transition-fast);
  }

  .group-search:focus {
    border-color: var(--accent);
    outline: 2px solid transparent;
    box-shadow: var(--shadow-focus);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .group-search {
      font-size: var(--font-size-lg);
    }
  }

  /* Телефон: поиск — отдельной строкой, остальное — одной строкой значков
     (подписи остаются для экранного диктора и во всплывающей подсказке) */
  @media (max-width: 768px) {
    .group-search {
      width: 100%;
    }

    .fb-label,
    .proxy-filter-bar :global(.seg-label) {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip: rect(0 0 0 0);
      white-space: nowrap;
    }

    .fb-icon,
    .proxy-filter-bar :global(svg) {
      margin-right: 0;
    }

    .proxy-filter-bar > :global(button) {
      min-width: var(--btn-h);
      justify-content: center;
    }
  }
</style>

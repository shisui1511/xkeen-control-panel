<script lang="ts">
  import { t } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import ViewGrid from '../../lib/components/icons/ViewGrid.svelte';
  import ViewList from '../../lib/components/icons/ViewList.svelte';
  import type { ProxiesViewMode } from '../../lib/proxyViewPrefs';
  import Button from '../Button.svelte';
  import FilterToolbar from '../FilterToolbar.svelte';
  import PingTargetQuickMenu from '../PingTargetQuickMenu.svelte';
  import SegmentedControl from '../SegmentedControl.svelte';

  interface Props {
    filterQuery: string;
    viewMode: ProxiesViewMode;
    loading: boolean;
    showViewMode?: boolean;
    shownCount?: number;
    totalCount?: number;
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
    shownCount,
    totalCount,
    onSearchInput,
    onExpandAll,
    onCollapseAll,
    onRefresh
  }: Props = $props();

  const countText = $derived(
    shownCount !== undefined &&
      totalCount !== undefined &&
      (filterQuery.trim() !== '' || shownCount < totalCount)
      ? $t('cfg.filter_count', { shown: shownCount, total: totalCount })
      : ''
  );
</script>

<FilterToolbar
  class="proxy-filter-bar"
  bind:searchValue={filterQuery}
  searchPlaceholder={$t('proxies.filter_placeholder')}
  searchAriaLabel={$t('proxies.filter_placeholder')}
  {countText}
  onsearchinput={() => onSearchInput?.()}
  onclear={() => onSearchInput?.()}
>
  {#snippet filters()}
    {#if showViewMode}
      <SegmentedControl
        bare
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
  {/snippet}

  {#snippet actions()}
    <Button
      variant="secondary"
      onclick={() => onExpandAll?.()}
      title={$t('proxies.expand_all')}
      ariaLabel={$t('proxies.expand_all')}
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
      <Icon name="refresh" size={14} />
      <span class="fb-label">{loading ? $t('app.loading') : $t('app.refresh')}</span>
    </Button>
    <PingTargetQuickMenu />
  {/snippet}
</FilterToolbar>

<style>
  /* Телефон: поиск — отдельной строкой, остальное — одной строкой значков
     (подписи остаются для экранного диктора и во всплывающей подсказке) */
  @media (max-width: 768px) {
    :global(.proxy-filter-bar) {
      width: 100%;
    }

    .fb-label,
    :global(.proxy-filter-bar .seg-label) {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip: rect(0 0 0 0);
      white-space: nowrap;
    }

    :global(.proxy-filter-bar .filter-toolbar-actions > button) {
      min-width: var(--btn-h);
      justify-content: center;
    }
  }
</style>

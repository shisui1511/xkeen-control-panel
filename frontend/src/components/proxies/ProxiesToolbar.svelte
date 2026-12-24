<script lang="ts">
  import { tick } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t, tp } from '../../i18n';
  import { formatTimeAgo } from '../../lib/batchLatencyTester';
  import { ageTick } from '../../lib/clockTick';
  import type { PingBatch, PingMemory } from '../../lib/configProxies';
  import Icon from '../../lib/components/Icon.svelte';
  import ViewGrid from '../../lib/components/icons/ViewGrid.svelte';
  import ViewList from '../../lib/components/icons/ViewList.svelte';
  import type { ProxiesViewMode } from '../../lib/proxyViewPrefs';
  import Button from '../Button.svelte';
  import FilterToolbar from '../FilterToolbar.svelte';
  import PingTargetQuickMenu from '../PingTargetQuickMenu.svelte';
  import SegmentedControl from '../SegmentedControl.svelte';

  export interface ProxiesToolbarPing {
    batch?: PingBatch;
    lastAt?: number;
    joined?: boolean;
    errorReason?: string;
    memoryError?: PingMemory;
    weakClass?: 'weak' | 'minimal';
    speedBusy?: boolean;
    restarting?: boolean;
    kernel?: string;
    onpingall: () => void;
    oncancel: () => Promise<void>;
  }

  interface Props {
    filterQuery: string;
    viewMode?: ProxiesViewMode;
    loading?: boolean;
    showViewMode?: boolean;
    shownCount?: number;
    totalCount?: number;
    ping?: ProxiesToolbarPing;
    onSearchInput?: () => void;
    onExpandAll?: () => void;
    onCollapseAll?: () => void;
    onRefresh?: () => void;
  }

  let {
    filterQuery = $bindable(''),
    viewMode = $bindable<ProxiesViewMode>('grid'),
    loading = false,
    showViewMode = false,
    shownCount,
    totalCount,
    ping,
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

  const running = $derived(ping?.batch?.state === 'running');
  const blockedTitle = $derived(
    ping?.speedBusy
      ? $t('proxies.rt.ping.busy_speed')
      : running
        ? $t('proxies.rt.ping.busy')
        : undefined
  );

  const hasLive = $derived(
    !!ping &&
      (running ||
        !!ping.speedBusy ||
        !!ping.restarting ||
        ping.batch?.state === 'done' ||
        ping.batch?.state === 'cancelled' ||
        ping.batch?.state === 'kernel_changed' ||
        (ping.batch?.excluded ?? 0) > 0)
  );

  // Ход для читалки экрана — не чаще раза в секунду
  const THROTTLE_MS = 1000;
  let shownDone = $state(0);
  let shownAt = 0;

  $effect(() => {
    const done = ping?.batch?.done ?? 0;
    const wait = THROTTLE_MS - (Date.now() - shownAt);
    if (!running || wait <= 0) {
      shownDone = done;
      shownAt = Date.now();
      return;
    }
    const timer = setTimeout(() => {
      shownDone = done;
      shownAt = Date.now();
    }, wait);
    return () => clearTimeout(timer);
  });

  // Возраст самого свежего замера обновляется общим тиком раз в 30 с (вне aria-live)
  const lastAgo = $derived.by(() => {
    void $ageTick;
    return ping?.lastAt !== undefined ? formatTimeAgo(ping.lastAt, $t) : '';
  });

  const hasStatusContent = $derived(hasLive || (!running && lastAgo !== ''));

  let root: HTMLElement | null = null;
  let cancelling = $state(false);

  const trackRoot: Attachment<HTMLElement> = (el) => {
    root = el;
    return () => {
      root = null;
    };
  };

  async function cancel() {
    if (!ping || cancelling) return;
    cancelling = true;
    try {
      await ping.oncancel();
    } finally {
      cancelling = false;
    }
    await tick();
    root?.querySelector<HTMLElement>('[data-testid="proxies-ping-all"]')?.focus();
  }

  function pingAll() {
    if (!ping || blockedTitle) return;
    ping.onpingall();
  }
</script>

{#snippet viewModeFilters()}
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
{/snippet}

<div class="proxies-toolbar-wrap" data-testid="proxies-toolbar" {@attach trackRoot}>
  <FilterToolbar
    class="proxies-toolbar"
    bind:searchValue={filterQuery}
    searchPlaceholder={$t('proxies.filter_placeholder')}
    searchAriaLabel={$t('proxies.filter_placeholder')}
    {countText}
    onsearchinput={() => onSearchInput?.()}
    filters={showViewMode ? viewModeFilters : undefined}
  >
    {#snippet actions()}
      {#if ping}
        <div class="pt-ping-cluster">
          <Button
            variant="secondary"
            size="sm"
            testid="proxies-ping-all"
            aria-disabled={blockedTitle ? 'true' : undefined}
            title={blockedTitle}
            onclick={pingAll}
          >
            <Icon name="refresh" size={14} />
            <span>{$t('proxies.rt.ping.all')}</span>
          </Button>

          {#if running}
            <Button
              variant="secondary"
              size="sm"
              loading={cancelling}
              testid="proxies-ping-cancel"
              onclick={cancel}
            >
              {$t('proxies.rt.ping.cancel')}
            </Button>
          {/if}

          <div class={['pt-ping-status', { 'is-active': hasStatusContent }]}>
            <div
              class={['pt-ping-live', { 'has-text': hasLive }]}
              data-testid="proxies-ping-status"
              role="status"
              aria-live="polite"
            >
              {#if running && ping.batch}
                {#if ping.joined}
                  <span>{$t('proxies.rt.ping.joined')}</span>
                {/if}
                <span>
                  {$t('proxies.rt.ping.progress', { done: shownDone, total: ping.batch.total })}
                </span>
              {:else if ping.speedBusy}
                <span>{$t('proxies.rt.ping.busy_speed')}</span>
                <a href="#/proxies?tab=speedtest">{$t('proxies.rt.ping.open_speed')}</a>
              {:else if ping.restarting}
                <span>{$t('proxies.rt.ping.restarting')}</span>
              {:else if ping.batch?.state === 'done'}
                <span>{$tp('proxies.rt.ping.done', ping.batch.total)}</span>
              {:else if ping.batch?.state === 'cancelled'}
                <span>
                  {$t('proxies.rt.ping.cancelled', {
                    done: ping.batch.done,
                    total: ping.batch.total
                  })}
                </span>
              {:else if ping.batch?.state === 'kernel_changed'}
                <span>
                  {$t('proxies.rt.ping.kernel_changed', {
                    kernel: ping.kernel || 'Xray / Mihomo'
                  })}
                </span>
              {/if}
              {#if ping.batch && ping.batch.excluded > 0}
                <span class="pt-ping-secondary">
                  {$tp('proxies.rt.ping.excluded', ping.batch.excluded)}
                </span>
              {/if}
            </div>
            {#if !running && lastAgo}
              <!-- Возраст обновляется по таймеру: вне живой области, чтобы читалка не зачитывала его -->
              <span class="pt-ping-last">{$t('proxies.rt.ping.last', { ago: lastAgo })}</span>
            {/if}
          </div>
        </div>
      {/if}

      <div class="pt-icon-actions" role="group" aria-label={$t('proxies.toolbar_actions_aria')}>
        <Button
          variant="secondary"
          size="sm"
          iconOnly
          onclick={() => onExpandAll?.()}
          title={$t('proxies.expand_all')}
          ariaLabel={$t('proxies.expand_all')}
        >
          <Icon name="chevrons-down" size={14} />
        </Button>
        <Button
          variant="secondary"
          size="sm"
          iconOnly
          onclick={() => onCollapseAll?.()}
          title={$t('proxies.collapse_all')}
          ariaLabel={$t('proxies.collapse_all')}
        >
          <Icon name="chevrons-up" size={14} />
        </Button>
        <Button
          variant="secondary"
          size="sm"
          iconOnly
          onclick={() => onRefresh?.()}
          {loading}
          title={$t('app.refresh')}
          ariaLabel={$t('app.refresh')}
        >
          {#if !loading}
            <Icon name="refresh" size={14} />
          {/if}
        </Button>
        <PingTargetQuickMenu />
      </div>
    {/snippet}
  </FilterToolbar>

  {#if ping?.memoryError && !running}
    <div class="alert alert-error pt-alert" role="alert" data-testid="ping-low-memory">
      <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
      {$t('proxies.rt.ping.low_memory', {
        need: ping.memoryError.need_mb,
        free: ping.memoryError.free_mb
      })}
    </div>
  {/if}

  {#if ping?.errorReason && !running && !ping.memoryError}
    <div class="alert alert-error pt-alert" role="alert">
      {$t('proxies.rt.ping.failed', { reason: ping.errorReason })}
    </div>
  {/if}

  {#if ping?.weakClass}
    <div
      class="alert alert-warning pt-alert pt-class-notice"
      data-testid="ping-class-notice"
      data-class={ping.weakClass}
    >
      <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
      <span>
        {$t('proxies.rt.ping.class_notice')}
        <a href="#/settings?tab=about">{$t('proxies.rt.ping.class_notice_link')}</a>
      </span>
    </div>
  {/if}
</div>

<style>
  .proxies-toolbar-wrap {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .proxies-toolbar-wrap :global(.proxies-toolbar) {
    flex-wrap: wrap;
  }

  .proxies-toolbar-wrap :global(.proxies-toolbar .filter-toolbar-search) {
    flex: 1 1 180px;
  }

  .proxies-toolbar-wrap :global(.proxies-toolbar .filter-toolbar-actions) {
    flex: 0 1 auto;
    flex-wrap: wrap;
    max-width: 100%;
    min-width: 0;
  }

  .pt-ping-cluster {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
    max-width: 100%;
  }

  .pt-ping-status {
    display: inline-flex;
    flex-wrap: wrap;
    align-items: center;
    column-gap: var(--spacing-2-5);
    row-gap: var(--spacing-0-5);
    font-size: var(--font-size-xs);
    line-height: 1.4;
    color: var(--fg-primary);
    font-variant-numeric: tabular-nums;
    min-width: 0;
    max-width: 100%;
    overflow-wrap: anywhere;
  }

  .pt-ping-status:not(.is-active) {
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

  .pt-ping-live {
    display: inline-flex;
    flex-wrap: wrap;
    align-items: center;
    column-gap: var(--spacing-2);
    row-gap: var(--spacing-0-5);
    min-width: 0;
  }

  .pt-ping-live:not(.has-text) {
    display: none;
  }

  .pt-ping-secondary {
    color: var(--fg-secondary);
  }

  .pt-ping-last {
    font-size: var(--font-size-xs);
    font-weight: 500;
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .pt-icon-actions {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    flex-shrink: 0;
  }

  .pt-alert {
    margin-bottom: 0;
    overflow-wrap: anywhere;
  }

  .pt-class-notice {
    font-size: var(--font-size-sm);
  }

  @media (max-width: 768px) {
    .proxies-toolbar-wrap :global(.proxies-toolbar) {
      width: 100%;
    }

    .proxies-toolbar-wrap :global(.proxies-toolbar .filter-toolbar-actions) {
      width: 100%;
      justify-content: space-between;
    }

    .proxies-toolbar-wrap :global(.proxies-toolbar .seg-label) {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip: rect(0, 0, 0, 0);
      white-space: nowrap;
    }

    .pt-ping-cluster {
      flex: 1 1 auto;
    }

    .pt-ping-status.is-active {
      flex: 1 1 100%;
    }
  }
</style>

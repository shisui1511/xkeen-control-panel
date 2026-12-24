<script lang="ts">
  import { onMount } from 'svelte';
  import { t, tp } from '../../../i18n';
  import EmptyState from '../../EmptyState.svelte';
  import Skeleton from '../../Skeleton.svelte';
  import Button from '../../Button.svelte';
  import SegmentedControl from '../../SegmentedControl.svelte';
  import { layerSnapshot } from '../../../lib/configLayer';
  import { sourcesView, sourcesStatus, loadSources } from '../../../lib/configSources';
  import type { KernelName } from '../../../lib/configSources';
  import { chosenKernel, expandedSources, toggleExpanded } from '../../../lib/nodesView';
  import AddSourceField from './AddSourceField.svelte';
  import SourceCard from './SourceCard.svelte';

  // Источники читаются при открытии вкладки; дальше представление перечитывает
  // событие SSE sources (обработчик регистрирует configSources.ts)
  onMount(() => {
    void loadSources();
  });

  const loading = $derived(
    $layerSnapshot === null || $sourcesStatus === 'idle' || $sourcesStatus === 'loading'
  );
  const failed = $derived(!loading && $sourcesStatus === 'error' && $sourcesView === null);
  const empty = $derived(!loading && !failed && ($sourcesView?.sources.length ?? 0) === 0);

  const installed = $derived($sourcesView?.installed ?? { xray: false, mihomo: false });
  const both = $derived(installed.xray && installed.mihomo);
  const kernel = $derived.by<KernelName>(() => {
    const chosen = $chosenKernel;
    if (chosen !== null && installed[chosen]) return chosen;
    const def = $sourcesView?.default_kernel;
    if ((def === 'xray' || def === 'mihomo') && installed[def]) return def;
    return installed.mihomo && !installed.xray ? 'mihomo' : 'xray';
  });
  const segmentItems = [
    { value: 'xray', label: 'Xray' },
    { value: 'mihomo', label: 'Mihomo' }
  ];
  let addField = $state<AddSourceField | undefined>();
  let tabEl = $state<HTMLElement | null>(null);
  let tabDragging = $state(false);

  function registerTab(node: HTMLElement) {
    tabEl = node;
    return () => {
      tabEl = null;
    };
  }

  function hasDragFiles(e: DragEvent): boolean {
    return Array.from(e.dataTransfer?.types ?? []).includes('Files');
  }

  function onTabDragOver(e: DragEvent) {
    if (!hasDragFiles(e)) return;
    e.preventDefault();
    tabDragging = true;
  }

  function onTabDragLeave(e: DragEvent) {
    if (e.relatedTarget instanceof Node && tabEl?.contains(e.relatedTarget)) return;
    tabDragging = false;
  }

  function onTabDrop(e: DragEvent) {
    if (!hasDragFiles(e)) return;
    e.preventDefault();
    tabDragging = false;
    addField?.acceptFiles(Array.from(e.dataTransfer?.files ?? []));
  }

  $effect(() => {
    if (!tabDragging) return;
    const clear = () => {
      tabDragging = false;
    };
    window.addEventListener('dragend', clear);
    window.addEventListener('drop', clear);
    window.addEventListener('blur', clear);
    return () => {
      window.removeEventListener('dragend', clear);
      window.removeEventListener('drop', clear);
      window.removeEventListener('blur', clear);
    };
  });

  const showList = $derived(!loading && !failed && !empty && $sourcesView !== null);
</script>

<!-- Перетаскивание файла в любое место вкладки передаёт его в AddSourceField -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  class="nodes-tab"
  data-testid="nodes-tab"
  {@attach registerTab}
  ondragenter={onTabDragOver}
  ondragover={onTabDragOver}
  ondragleave={onTabDragLeave}
  ondrop={onTabDrop}
>
  <AddSourceField
    bind:this={addField}
    externalDragging={tabDragging}
    ondropcomplete={() => (tabDragging = false)}
  />
  {#if loading}
    <div class="nodes-skeleton" aria-hidden="true">
      <Skeleton type="card" height="120px" />
      <Skeleton type="card" height="120px" />
    </div>
  {:else if failed}
    <div class="alert alert-error nodes-error" role="alert" data-testid="nodes-load-error">
      <span class="nodes-error-text">{$t('cfg.nodes.load_error')}</span>
      <Button variant="secondary" onclick={() => void loadSources()}>
        {$t('cfg.nodes.retry')}
      </Button>
    </div>
  {:else if empty}
    <EmptyState
      title={$t('cfg.nodes.empty_title')}
      description={$t('cfg.nodes.empty_body')}
      ctaText={$t('cfg.setup.open_from_empty')}
      ctaVariant="secondary"
      oncta={() => (window.location.hash = '#/config/setup')}
      plain
    />
  {:else if showList && $sourcesView}
    <!-- Строка счётчика есть всегда: сегмент появляется в ней без сдвига списка -->
    <div class="nodes-panel">
      {#if both}
        <div class="nodes-segment" data-testid="nodes-kernel-segment">
          <SegmentedControl
            items={segmentItems}
            value={kernel}
            ariaLabel={$t('cfg.nodes.kernel_segment_aria')}
            onchange={(v) => chosenKernel.set(v as KernelName)}
          />
        </div>
      {/if}
      <span class="nodes-count" data-testid="nodes-sources-count">
        {$tp('cfg.nodes.sources_count', $sourcesView.sources.length)}
      </span>
    </div>
    <div class="nodes-list">
      {#each $sourcesView.sources as source (source.id)}
        <SourceCard
          {source}
          {kernel}
          {installed}
          expanded={$expandedSources[source.id] === true}
          ontoggle={() => toggleExpanded(source.id)}
        />
      {/each}
    </div>
  {/if}
</div>

<style>
  .nodes-tab {
    display: flex;
    flex-direction: column;
    gap: var(--grid-gap);
    min-width: 0;
  }

  .nodes-skeleton {
    display: flex;
    flex-direction: column;
    gap: var(--grid-gap);
  }

  .nodes-panel {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2) var(--spacing-4);
    min-height: var(--btn-h);
  }

  .nodes-segment {
    flex-shrink: 0;
  }

  .nodes-count {
    margin-left: auto;
    font-size: var(--font-size-base);
    font-variant-numeric: tabular-nums;
    color: var(--fg-secondary);
  }

  .nodes-list {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--spacing-3);
    align-items: start;
    min-width: 0;
  }

  @media (min-width: 1440px) {
    .nodes-list {
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 520px), 1fr));
    }
  }

  .nodes-error {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: var(--spacing-3);
    margin: 0;
  }

  .nodes-error-text {
    min-width: 0;
    overflow-wrap: anywhere;
  }
</style>

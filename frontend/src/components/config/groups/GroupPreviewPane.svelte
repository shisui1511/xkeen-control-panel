<script lang="ts">
  import { t, tp } from '../../../i18n';
  import Button from '../../Button.svelte';
  import Badge from '../../Badge.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import type { KernelName } from '../../../lib/configSources';
  import type { GroupPreview } from '../../../lib/configRouting';
  import { kernelLabel } from '../../../lib/kernelState';
  import { PAGE_STEP } from '../../../lib/nodesView';

  const KERNELS: { id: KernelName; name: string }[] = [
    { id: 'xray', name: 'Xray' },
    { id: 'mihomo', name: 'Mihomo' }
  ];

  let {
    uid,
    previewData,
    previewBusy,
    previewError,
    previewLimits,
    onretry,
    onshowmore
  }: {
    uid: string;
    previewData: GroupPreview | null;
    previewBusy: boolean;
    previewError: string;
    previewLimits: Record<KernelName, number>;
    onretry: () => void;
    onshowmore: (k: KernelName) => void;
  } = $props();

  const kernelRows = $derived(
    KERNELS.map((k) => ({ ...k, p: previewData?.[k.id] ?? null })).filter(
      (r): r is { id: KernelName; name: string; p: NonNullable<typeof r.p> } => r.p !== null
    )
  );
  // Пустоту считает сервер по правилу D-36 (то же, что проверка до записи)
  const emptyKernels = $derived(kernelRows.filter((r) => r.p.empty));
  const emptyAll = $derived(kernelRows.length > 0 && emptyKernels.length === kernelRows.length);
  const emptyOne = $derived(emptyAll ? [] : emptyKernels);
  const previewLine = $derived(
    kernelRows
      .map((r) => $tp('cfg.groups.preview_nodes', r.p.count, { kernel: r.name }))
      .join(' · ')
  );
</script>

<section class="gm-preview" aria-labelledby="{uid}-preview-title" data-testid="group-preview">
  <h3 class="gm-preview-title" id="{uid}-preview-title">{$t('cfg.groups.preview_title')}</h3>
  <div class="gm-preview-status" aria-live="polite">
    {#if previewBusy}
      <span class="gm-status" data-testid="group-preview-busy">
        <span class="spinner" aria-hidden="true"></span>
        {$t('cfg.groups.computing')}
      </span>
    {:else if previewError}
      <span class="gm-status gm-status-error" data-testid="group-preview-error">
        <Icon name="warning" size={14} />
        <span>{$t('cfg.groups.preview_failed', { reason: previewError })}</span>
        <Button variant="secondary" size="sm" onclick={onretry}>
          {$t('cfg.nodes.retry')}
        </Button>
      </span>
    {/if}
  </div>
  <div class={['gm-preview-body', { 'gm-stale': previewBusy }]}>
    {#if previewLine}
      <p class="gm-preview-line" data-testid="group-preview-line">{previewLine}</p>
    {/if}
    {#each kernelRows as r (r.id)}
      {#if r.p.names.length > 0}
        <div class="gm-names" data-testid="group-preview-{r.id}">
          {#if kernelRows.length > 1}
            <span class="gm-names-title">{kernelLabel(r.id)}</span>
          {/if}
          <ul class="gm-names-list">
            {#each r.p.names.slice(0, previewLimits[r.id]) as n, i (i)}
              <li class="gm-wrap">{n}</li>
            {/each}
          </ul>
          {#if r.p.names.length > previewLimits[r.id]}
            <Button variant="secondary" size="sm" onclick={() => onshowmore(r.id)}>
              {$t('cfg.groups.preview_more', { n: PAGE_STEP })}
            </Button>
          {/if}
        </div>
      {/if}
    {/each}
  </div>
  {#if emptyAll}
    <div class="alert alert-error gm-alert" role="alert" data-testid="group-empty-all">
      <Icon name="warning" size={16} class="gm-alert-icon" />
      <span>{$t('cfg.groups.empty_all')}</span>
    </div>
  {/if}
  {#each emptyOne as r (r.id)}
    <p class="gm-warn" data-testid="group-empty-{r.id}">
      <Badge tone="warning" class="gm-warn-wrap">
        {$t('cfg.groups.empty_one_kernel', { kernel: r.name })}
      </Badge>
    </p>
  {/each}
</section>

<style>
  .gm-preview {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
    padding: var(--spacing-3);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }

  .gm-preview-title {
    margin: 0;
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
  }

  /* Строка состояния занимает место всегда: высота блока не прыгает */
  .gm-preview-status {
    min-height: 28px;
    display: flex;
    align-items: center;
  }

  .gm-status {
    display: inline-flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .gm-status-error {
    color: var(--fg-secondary);
  }

  .gm-preview-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-height: 24px;
    min-width: 0;
  }

  .gm-stale {
    color: var(--fg-dim);
  }

  .gm-preview-line {
    margin: 0;
    font-size: var(--font-size-base);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    color: inherit;
    overflow-wrap: anywhere;
  }

  .gm-names {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--spacing-1);
    min-width: 0;
  }

  .gm-names-title {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-secondary);
  }

  .gm-names-list {
    width: 100%;
    max-height: 180px;
    margin: 0;
    padding: 0 var(--spacing-2) 0 0;
    list-style: none;
    overflow-y: auto;
    scrollbar-width: thin;
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-secondary);
  }

  .gm-wrap {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .gm-alert {
    margin: 0;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .gm-alert :global(.gm-alert-icon) {
    flex-shrink: 0;
    margin-top: var(--spacing-0-5);
  }

  .gm-warn {
    margin: 0;
    font-size: var(--font-size-xs);
    overflow-wrap: anywhere;
  }

  .gm-warn :global(.gm-warn-wrap) {
    white-space: normal;
    max-width: 100%;
    overflow-wrap: anywhere;
  }
</style>

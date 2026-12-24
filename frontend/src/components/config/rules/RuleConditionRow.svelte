<script module lang="ts">
  import type { ListRef } from '../../../lib/configRouting';

  export interface CondDraft {
    key: number;
    type: string;
    /** Значения текстом: домены, IP, порты — по одному в строке или через запятую. */
    text: string;
    tcp: boolean;
    udp: boolean;
    lists: ListRef[];
    touched: boolean;
  }

  export interface DupHint {
    n: number;
    target: string;
  }

  export interface TypeOption {
    value: string;
    label: string;
    disabled: boolean;
  }
</script>

<script lang="ts">
  import { t } from '../../../i18n';
  import Button from '../../Button.svelte';
  import Checkbox from '../../Checkbox.svelte';
  import Badge from '../../Badge.svelte';
  import Select from '../../Select.svelte';
  import Icon from '../../../lib/components/Icon.svelte';

  const TEXT_TYPES = new Set(['domain', 'ip', 'src_ip', 'port']);

  let {
    uid,
    index,
    cond,
    typeOptions,
    shownError = '',
    dup = null,
    saving = false,
    ontypechange,
    onvaluesinput,
    onvaluesblur,
    onnetworkchange,
    onremovelist,
    onpicklist,
    onremove
  }: {
    uid: string;
    index: number;
    cond: CondDraft;
    typeOptions: TypeOption[];
    shownError?: string;
    dup?: DupHint | null;
    saving?: boolean;
    ontypechange: (type: string) => void;
    onvaluesinput: (text: string) => void;
    onvaluesblur: () => void;
    onnetworkchange: (field: 'tcp' | 'udp', checked: boolean) => void;
    onremovelist: (listIndex: number) => void;
    onpicklist: () => void;
    onremove: () => void;
  } = $props();

  const textLabel = $derived(
    cond.type === 'domain'
      ? 'cfg.rules.domains_label'
      : cond.type === 'ip'
        ? 'cfg.rules.ip_label'
        : cond.type === 'src_ip'
          ? 'cfg.rules.src_ip_label'
          : 'cfg.rules.ports_label'
  );

  const textPlaceholder = $derived(
    cond.type === 'domain'
      ? 'cfg.rules.domains_placeholder'
      : cond.type === 'port'
        ? 'cfg.rules.ports_placeholder'
        : 'cfg.rules.ip_placeholder'
  );
</script>

<div class="re-cond" data-testid="rule-cond-{index}">
  <div class="re-cond-head">
    <div class="re-cond-type">
      <label class="sr-only" for="{uid}-type-{cond.key}">{$t('cfg.rules.cond_type')}</label>
      <Select
        id="{uid}-type-{cond.key}"
        value={cond.type}
        options={typeOptions}
        disabled={saving}
        data-testid="rule-cond-type-{index}"
        onchange={(e) => ontypechange(e.currentTarget.value)}
      />
    </div>
    <Button
      variant="secondary"
      size="sm"
      iconOnly
      class="re-remove"
      title={$t('cfg.rules.remove_cond')}
      ariaLabel={$t('cfg.rules.remove_cond_aria', { n: index + 1 })}
      disabled={saving}
      testid="rule-cond-remove-{index}"
      onclick={onremove}
    >
      <Icon name="delete" size={14} />
    </Button>
  </div>

  {#if TEXT_TYPES.has(cond.type)}
    <div class="form-group">
      <label class="form-label" for="{uid}-values-{cond.key}">{$t(textLabel)}</label>
      <textarea
        id="{uid}-values-{cond.key}"
        name="{uid}-values-{cond.key}"
        class={['input re-text', { 'input-error': !!shownError }]}
        rows={cond.type === 'port' ? 2 : 4}
        spellcheck="false"
        autocomplete="off"
        autocapitalize="off"
        placeholder={$t(textPlaceholder)}
        disabled={saving}
        aria-invalid={shownError ? 'true' : 'false'}
        aria-describedby={shownError ? `${uid}-err-${cond.key}` : undefined}
        data-testid="rule-cond-values-{index}"
        value={cond.text}
        oninput={(e) => onvaluesinput(e.currentTarget.value)}
        onblur={onvaluesblur}></textarea>
      {#if cond.type === 'domain'}
        <p class="re-hint">{$t('cfg.rules.domains_hint')}</p>
      {/if}
    </div>
  {:else if cond.type === 'network'}
    <div class="re-net" role="group" aria-label={$t('cfg.rules.network_label')}>
      <Checkbox
        checked={cond.tcp}
        disabled={saving}
        testid="rule-net-tcp-{index}"
        label={$t('cfg.rules.network_tcp')}
        onchange={(e) => onnetworkchange('tcp', e.currentTarget.checked)}
      />
      <Checkbox
        checked={cond.udp}
        disabled={saving}
        testid="rule-net-udp-{index}"
        label={$t('cfg.rules.network_udp')}
        onchange={(e) => onnetworkchange('udp', e.currentTarget.checked)}
      />
    </div>
  {:else if cond.type === 'bittorrent'}
    <p class="re-hint">{$t('cfg.rules.bittorrent_hint')}</p>
  {:else}
    <div class="re-lists" data-testid="rule-cond-lists-{index}">
      {#each cond.lists as list, li (`${list.file}:${list.tag}`)}
        <Badge tone="neutral" class="re-list-item">
          <span class="re-mono">{list.file} · {list.tag}</span>
          <button
            type="button"
            class="re-list-remove"
            aria-label={$t('cfg.rules.remove_list', {
              name: `${list.file} · ${list.tag}`
            })}
            disabled={saving}
            data-testid="rule-list-remove-{index}-{li}"
            onclick={() => onremovelist(li)}
          >
            <Icon name="close" size={12} />
          </button>
        </Badge>
      {/each}
      <Button
        variant="secondary"
        size="sm"
        disabled={saving}
        testid="rule-cond-pick-{index}"
        onclick={onpicklist}
      >
        <Icon name="add" size={14} />
        {$t('cfg.rules.pick_list')}
      </Button>
    </div>
  {/if}

  {#if shownError}
    <span
      class="error-text re-error"
      id="{uid}-err-{cond.key}"
      role="alert"
      data-testid="rule-cond-error-{index}"
    >
      {shownError}
    </span>
  {/if}
  {#if dup}
    <p class="re-dup" data-testid="rule-cond-dup-{index}">
      <Icon name="info" size={14} />
      <span>
        {$t('cfg.rules.dup_hint', { n: dup.n, target: dup.target })}
      </span>
    </p>
  {/if}
  {#if TEXT_TYPES.has(cond.type)}
    <p class="re-hint">{$t('cfg.rules.cond_hint')}</p>
  {/if}
</div>

<style>
  /* Плоская секция условия без вложенной тени .card */
  .re-cond {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
    padding: var(--spacing-3);
    background: var(--surface-tint-faint);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }

  .re-cond :global(.form-group) {
    margin-bottom: 0;
  }

  .re-cond-head {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .re-cond-type {
    flex: 1 1 auto;
    min-width: 0;
  }

  .re-cond-head :global(.re-remove) {
    flex-shrink: 0;
    min-width: 32px;
    min-height: 32px;
    padding: 0 var(--spacing-2);
    justify-content: center;
  }

  @media (pointer: coarse), (max-width: 768px) {
    .re-cond-head :global(.re-remove) {
      min-width: 44px;
      min-height: 44px;
    }
  }

  .re-text {
    width: 100%;
    height: auto;
    padding: var(--spacing-2) var(--spacing-3);
    min-height: 0;
    resize: vertical;
    overflow-y: auto;
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    font-weight: 400;
    line-height: 1.5;
    overflow-wrap: anywhere;
    word-break: break-word;
    white-space: pre-wrap;
  }

  .re-mono {
    font-family: var(--font-family-mono);
    overflow-wrap: anywhere;
  }

  .re-hint {
    margin: var(--spacing-1) 0 0;
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .re-error {
    display: block;
    overflow-wrap: anywhere;
  }

  .re-dup {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    margin: 0;
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .re-dup :global(svg) {
    flex-shrink: 0;
    margin-top: var(--spacing-0-5);
  }

  .re-net {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-4);
  }

  .re-lists {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-1) var(--spacing-2);
  }

  .re-lists :global(.re-list-item) {
    white-space: normal;
    max-width: 100%;
  }

  .re-list-remove {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 24px;
    min-height: 24px;
    padding: 0;
    border: none;
    background: none;
    color: inherit;
    cursor: pointer;
    border-radius: var(--radius-sm);
    touch-action: manipulation;
    transition:
      background-color var(--transition-fast),
      color var(--transition-fast);
  }

  .re-list-remove:active:not(:disabled) {
    background: var(--surface-tint-strong);
    color: var(--fg-primary);
  }

  .re-list-remove:disabled {
    cursor: not-allowed;
    opacity: 0.5;
  }

  @media (hover: hover) {
    .re-list-remove:hover:not(:disabled) {
      background: var(--surface-tint);
      color: var(--fg-primary);
    }
  }

  @media (pointer: coarse), (max-width: 768px) {
    .re-list-remove {
      min-width: 44px;
      min-height: 44px;
    }
  }
</style>

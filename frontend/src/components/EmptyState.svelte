<script lang="ts">
  import type { Component } from 'svelte';
  import Button from './Button.svelte';

  let {
    title,
    description,
    icon: IconComponent = undefined,
    ctaText = '',
    ctaAriaLabel = '',
    ctaLoading = false,
    ctaVariant = 'primary',
    ctaHref = '',
    tone = 'default',
    plain = false,
    testid = undefined,
    'data-testid': dataTestid = undefined,
    oncta = undefined
  }: {
    title: string;
    description: string;
    icon?: Component<any>;
    ctaText?: string;
    ctaAriaLabel?: string;
    ctaLoading?: boolean;
    /** secondary — когда основная кнопка того же действия уже стоит на панели над пустым состоянием. */
    ctaVariant?: 'primary' | 'secondary';
    /** Переход по адресу вместо действия: рисуется ссылкой, её можно открыть в новой вкладке. */
    ctaHref?: string;
    /** warning — неполадка, а не пустой список: иконка цвета предупреждения, описание — Body 14px. */
    tone?: 'default' | 'warning';
    plain?: boolean;
    testid?: string;
    'data-testid'?: string;
    oncta?: () => void;
  } = $props();
  function sanitizeHref(raw: string): string {
    const trimmed = raw.trim();
    if (!trimmed || trimmed.startsWith('//')) return '';
    if (trimmed.startsWith('#') || trimmed.startsWith('/') || /^https?:\/\//i.test(trimmed)) {
      return trimmed;
    }
    return '';
  }

  const safeHref = $derived(sanitizeHref(ctaHref));
</script>

<div
  class={[
    'empty-state',
    { 'empty-state--plain': plain, 'empty-state--warning': tone === 'warning' }
  ]}
  role="status"
  aria-label={title}
  data-testid={testid ?? dataTestid}
>
  {#if IconComponent}
    <div class="empty-state__icon" aria-hidden="true">
      <IconComponent size={42} />
    </div>
  {/if}
  <h2 class="empty-state__title">{title}</h2>
  <p class="empty-state__description">{description}</p>
  {#if ctaText && safeHref}
    <a
      class={['btn', `btn-${ctaVariant}`, 'empty-state__cta', 'tap-zone-44']}
      href={safeHref}
      aria-label={ctaAriaLabel || undefined}
    >
      {ctaText}
    </a>
  {:else if ctaText && oncta}
    <Button
      variant={ctaVariant}
      class="empty-state__cta tap-zone-44"
      loading={ctaLoading}
      title={ctaText}
      ariaLabel={ctaAriaLabel || undefined}
      onclick={oncta}
    >
      {ctaText}
    </Button>
  {/if}
</div>

<style>
  .empty-state {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    text-align: center;
    padding: var(--spacing-10) var(--spacing-6);
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    gap: var(--spacing-3);
  }

  .empty-state.empty-state--plain,
  :global(.card) .empty-state,
  :global(.editor-empty-card) .empty-state,
  :global(.editor-main-card) .empty-state,
  :global(.table-responsive) .empty-state {
    background: transparent;
    border: none;
    border-radius: 0;
    box-shadow: none;
    padding: var(--spacing-8) var(--spacing-4);
  }

  .empty-state__icon {
    width: 64px;
    height: 64px;
    border-radius: 50%;
    display: grid;
    place-items: center;
    color: var(--accent);
    background: var(--accent-soft);
    border: 1px solid var(--accent-line);
    margin-bottom: var(--spacing-2);
    box-shadow: 0 0 24px -4px var(--accent-soft);
  }
  .empty-state--warning .empty-state__icon {
    color: var(--warning);
    background: color-mix(in srgb, var(--warning) 12%, transparent);
    border-color: color-mix(in srgb, var(--warning) 40%, transparent);
    box-shadow: none;
  }
  .empty-state__title {
    font-size: var(--font-size-lg);
    font-weight: 600;
    line-height: var(--leading-tight);
    color: var(--fg-primary);
    margin: 0;
  }
  .empty-state__cta,
  .empty-state > :global(.empty-state__cta) {
    margin-top: var(--spacing-2);
    min-height: var(--btn-h);
    text-decoration: none;
  }
  .empty-state__description {
    font-size: var(--font-size-sm);
    color: var(--fg-secondary);
    line-height: var(--leading-normal);
    max-width: 420px;
    margin: 0;
  }
  .empty-state--warning .empty-state__description {
    font-size: var(--font-size-base);
  }
</style>

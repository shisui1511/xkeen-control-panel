<script lang="ts">
  import type { Snippet } from 'svelte';

  let {
    variant = 'default',
    flat = false,
    rows = false,
    flush = false,
    as = 'div',
    title = '',
    class: className = '',
    testid,
    actions,
    footer,
    children
  }: {
    variant?: 'default' | 'flat' | 'rows' | 'flush';
    flat?: boolean;
    rows?: boolean;
    /** Без внутренних отступов: содержимое само раскладывает ячейки (строки, полосы метрик). */
    flush?: boolean;
    as?: 'div' | 'section' | 'article';
    title?: string;
    class?: string;
    testid?: string;
    actions?: Snippet;
    footer?: Snippet;
    children?: Snippet;
  } = $props();
</script>

<svelte:element
  this={as}
  class={[
    'card',
    {
      'card-flat': variant === 'flat' || flat,
      'card-rows': variant === 'rows' || rows,
      'card-flush': variant === 'flush' || flush
    },
    className
  ]}
  data-testid={testid}
>
  {#if title}
    <h2 class="card-title">
      <span class="card-title-text">{title}</span>
      {#if actions}
        <div class="card-actions">
          {@render actions()}
        </div>
      {/if}
    </h2>
  {/if}
  {@render children?.()}
  {#if footer}
    <div class="card-footer">
      {@render footer()}
    </div>
  {/if}
</svelte:element>

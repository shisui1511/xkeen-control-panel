<script lang="ts">
  import type { Snippet } from 'svelte';

  let {
    variant = 'default',
    title = '',
    flat = false,
    flush = false,
    rows = false,
    class: className = '',
    testid = '',
    actions,
    footer,
    children
  }: {
    variant?: 'default' | 'flat' | 'rows' | 'flush';
    title?: string;
    /** Обратная совместимость: плоская карточка без тени. */
    flat?: boolean;
    /** Без внутренних отступов: содержимое само раскладывает ячейки (строки, полосы метрик). */
    flush?: boolean;
    /** Обратная совместимость: списочная карточка с разделителями строк. */
    rows?: boolean;
    class?: string;
    testid?: string;
    actions?: Snippet;
    footer?: Snippet;
    children?: Snippet;
  } = $props();
</script>

<div
  class={[
    'card',
    className,
    {
      'card-flat': variant === 'flat' || flat,
      'card-rows': variant === 'rows' || rows,
      'card-flush': variant === 'flush' || flush
    }
  ]}
  data-testid={testid || undefined}
>
  {#if title}
    <h2 class="card-title">
      <span>{title}</span>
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
</div>

<script lang="ts">
  import type { Snippet } from 'svelte';

  let {
    variant = 'default',
    title = '',
    flush = false,
    class: className = '',
    testid,
    actions,
    children
  }: {
    variant?: 'default' | 'flat';
    title?: string;
    /** Без внутренних отступов: содержимое само раскладывает ячейки (строки, полосы метрик). */
    flush?: boolean;
    class?: string;
    testid?: string;
    actions?: Snippet;
    children?: Snippet;
  } = $props();
</script>

<div class={['card', `card-${variant}`, className, { 'card-flush': flush }]} data-testid={testid}>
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
</div>

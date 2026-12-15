<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from '../lib/components/Icon.svelte';

  interface Props {
    summary: string;
    open?: boolean;
    variant?: 'default' | 'subtle' | 'row';
    class?: string;
    summaryClass?: string;
    testid?: string;
    summaryTestid?: string;
    summaryContent?: Snippet;
    children?: Snippet;
  }

  let {
    summary,
    open = $bindable(false),
    variant = 'default',
    class: className = '',
    summaryClass = '',
    testid,
    summaryTestid,
    summaryContent,
    children
  }: Props = $props();
</script>

<details
  class={[
    'disclosure',
    variant === 'default' && 'disclosure--default',
    variant === 'subtle' && 'disclosure--subtle',
    variant === 'row' && 'disclosure--row',
    className
  ]}
  bind:open
  data-testid={testid || undefined}
>
  <summary class={['disclosure-summary', summaryClass]} data-testid={summaryTestid || undefined}>
    <Icon name="chevron-right" size={14} class="chevron-turn disclosure-chevron" />
    <span class="disclosure-label">{summary}</span>
    {#if summaryContent}
      <span class="disclosure-meta">{@render summaryContent()}</span>
    {/if}
  </summary>
  <div class="disclosure-body">
    {@render children?.()}
  </div>
</details>

<style>
  .disclosure {
    min-width: 0;
  }

  .disclosure-summary {
    list-style: none;
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
    cursor: pointer;
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-secondary);
    user-select: none;
    min-height: 32px;
    border-radius: var(--radius-sm);
    overflow-wrap: anywhere;
    transition: color var(--transition-fast);
  }

  .disclosure-summary::-webkit-details-marker {
    display: none;
  }

  .disclosure-summary:hover {
    color: var(--fg-primary);
  }

  .disclosure--subtle .disclosure-summary {
    color: var(--fg-dim);
  }

  .disclosure--subtle .disclosure-summary:hover {
    color: var(--fg-primary);
  }

  .disclosure--row .disclosure-summary {
    display: flex;
    width: 100%;
    padding: var(--spacing-3) var(--card-pad);
  }

  .disclosure--row .disclosure-body {
    padding: 0 var(--card-pad) var(--spacing-3);
  }

  .disclosure-label {
    min-width: 0;
  }

  .disclosure-meta {
    margin-left: auto;
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .disclosure-body {
    padding-top: var(--spacing-2);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .disclosure-summary {
      min-height: 44px;
      min-width: 44px;
    }
  }
</style>

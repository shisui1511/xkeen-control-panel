<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { ClassValue } from 'svelte/elements';
  import Icon from '../lib/components/Icon.svelte';
  import Input from './Input.svelte';

  // Единая однострочная панель фильтрации (Design System 3.0):
  //   - эластичное поле поиска (<Icon name="search" /> + <Input bare frameless type="search" clearable />)
  //   - опциональный счётчик совпадений с aria-live="polite" и tabular-nums
  //   - опциональные слоты filters (например <SegmentedControl bare />) и actions без двойных рамок
  //   - перенос в многострочный стек строго на @media (max-width: 768px), не на (pointer: coarse).
  interface Props {
    searchValue?: string;
    searchPlaceholder?: string;
    searchAriaLabel?: string;
    clearLabel?: string;
    countText?: string;
    testid?: string;
    searchTestid?: string;
    class?: ClassValue;
    onsearchinput?: (value: string) => void;
    onclear?: () => void;
    filters?: Snippet;
    actions?: Snippet;
  }

  let {
    searchValue = $bindable(''),
    searchPlaceholder = '',
    searchAriaLabel = '',
    clearLabel,
    countText = '',
    testid,
    searchTestid,
    class: className = '',
    onsearchinput,
    onclear,
    filters,
    actions
  }: Props = $props();
</script>

<div class={['filter-toolbar', className]} data-testid={testid}>
  <div class="filter-toolbar-search">
    <span class="filter-toolbar-icon" aria-hidden="true">
      <Icon name="search" size={14} />
    </span>
    <Input
      bare
      frameless
      type="search"
      clearable
      bind:value={searchValue}
      placeholder={searchPlaceholder}
      ariaLabel={searchAriaLabel || searchPlaceholder}
      {clearLabel}
      testid={searchTestid}
      oninput={(e) => onsearchinput?.(e.currentTarget.value)}
      {onclear}
    />
    {#if countText}
      <span class="filter-toolbar-count" aria-live="polite">{countText}</span>
    {/if}
  </div>

  {#if filters}
    <div class="filter-toolbar-filters">
      {@render filters()}
    </div>
  {/if}

  {#if actions}
    <div class="filter-toolbar-actions">
      {@render actions()}
    </div>
  {/if}
</div>

<style>
  .filter-toolbar {
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    padding: var(--spacing-1-5) var(--spacing-2-5);
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
    transition:
      border-color var(--transition-fast),
      box-shadow var(--transition-fast);
  }

  .filter-toolbar:focus-within {
    border-color: var(--accent);
    box-shadow: var(--shadow-focus);
  }

  .filter-toolbar-search {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex: 1 1 220px;
    min-width: 0;
  }

  .filter-toolbar-search :global(.input-frameless) {
    padding-left: 0;
  }

  .filter-toolbar-icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    color: var(--fg-dim);
  }

  .filter-toolbar-count {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    flex-shrink: 0;
  }

  .filter-toolbar-filters {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    flex-shrink: 0;
    max-width: 100%;
    min-width: 0;
    padding-left: var(--spacing-2);
    border-left: 1px solid var(--border);
  }

  .filter-toolbar-actions {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-shrink: 0;
    min-width: 0;
  }

  .filter-toolbar-filters:empty,
  .filter-toolbar-actions:empty {
    display: none;
  }

  @media (max-width: 768px) {
    .filter-toolbar {
      flex-wrap: wrap;
    }

    .filter-toolbar-search {
      flex: 1 1 100%;
    }

    .filter-toolbar-filters {
      padding-left: 0;
      border-left: 0;
    }

    .filter-toolbar-actions {
      flex-wrap: wrap;
    }
  }
</style>

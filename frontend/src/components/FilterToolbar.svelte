<script lang="ts">
  import type { Snippet } from 'svelte';
  import { t } from '../i18n';
  import Input from './Input.svelte';

  // Единая однострочная панель фильтрации: поле поиска с иконкой лупы, очисткой и
  // встроенным счётчиком, слот сегментов без двойной рамки и слот действий справа.
  interface Props {
    search?: string;
    searchId?: string;
    searchPlaceholder?: string;
    searchAriaLabel?: string;
    searchTestid?: string;
    ariaLabel?: string;
    count?: string | number;
    showSearch?: boolean;
    clearLabel?: string;
    disabled?: boolean;
    onclear?: () => void;
    onsearch?: (value: string) => void;
    segments?: Snippet;
    actions?: Snippet;
    class?: string;
    testid?: string;
  }

  let {
    search = $bindable(''),
    searchId,
    searchPlaceholder = '',
    searchAriaLabel,
    searchTestid,
    ariaLabel,
    count,
    showSearch = true,
    clearLabel,
    disabled = false,
    onclear,
    onsearch,
    segments,
    actions,
    class: className = '',
    testid
  }: Props = $props();

  const autoId = $props.id();
  const resolvedSearchId = $derived(searchId || autoId);
  const hasCount = $derived(count !== undefined && count !== '');
  const resolvedLandmarkLabel = $derived(
    ariaLabel || searchAriaLabel || searchPlaceholder || $t('app.search')
  );

  function handleSearchInput(event: Event) {
    const value = (event.currentTarget as HTMLInputElement).value;
    onsearch?.(value);
  }

  function handleClear() {
    onclear?.();
    onsearch?.('');
  }
</script>

{#snippet countSuffix()}
  <span class="ft-count mono" aria-live="polite">{count}</span>
{/snippet}

<div
  class={['filter-toolbar', className]}
  role={showSearch ? 'search' : 'region'}
  aria-label={resolvedLandmarkLabel}
  data-testid={testid || undefined}
>
  {#if showSearch}
    <div class="ft-search">
      <Input
        bare
        id={resolvedSearchId}
        type="search"
        leadingIcon="search"
        clearable
        clearLabel={clearLabel || $t('app.clear_search')}
        placeholder={searchPlaceholder}
        ariaLabel={searchAriaLabel || searchPlaceholder || $t('app.search')}
        testid={searchTestid}
        {disabled}
        bind:value={search}
        oninput={handleSearchInput}
        onclear={handleClear}
        suffix={hasCount ? countSuffix : undefined}
      />
    </div>
  {/if}

  {#if segments}
    <div class="ft-segments">
      {@render segments()}
    </div>
  {/if}

  {#if actions}
    <div class="ft-actions">
      {@render actions()}
    </div>
  {/if}
</div>

<style>
  .filter-toolbar {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-wrap: wrap;
    min-width: 0;
  }

  .ft-search {
    flex: 1 1 220px;
    min-width: 180px;
    max-width: 360px;
  }

  .ft-count {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    white-space: nowrap;
    pointer-events: none;
  }

  .ft-segments {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
    max-width: 100%;
  }

  .ft-actions {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    margin-left: auto;
    flex-wrap: wrap;
  }

  @media (max-width: 768px) {
    .ft-search {
      flex: 1 1 100%;
      max-width: none;
      min-width: 0;
    }

    .ft-segments {
      width: 100%;
    }

    .ft-actions {
      margin-left: 0;
      width: 100%;
      justify-content: flex-start;
    }
  }
</style>

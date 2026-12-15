<script module lang="ts">
  export interface FormFieldSlotProps {
    id: string;
    name: string;
    describedBy: string | undefined;
    invalid: boolean;
    warning: boolean;
    errorId: string | undefined;
    warningId: string | undefined;
    hintId: string | undefined;
  }
</script>

<script lang="ts">
  import type { Snippet } from 'svelte';

  interface Props {
    id?: string;
    name?: string;
    label: string;
    hideLabel?: boolean;
    hint?: string;
    error?: string;
    warning?: string;
    required?: boolean;
    layout?: 'stack' | 'row';
    class?: string;
    testid?: string;
    children: Snippet<[FormFieldSlotProps]>;
  }

  let {
    id,
    name,
    label,
    hideLabel = false,
    hint = '',
    error = '',
    warning = '',
    required = false,
    layout = 'stack',
    class: className = '',
    testid,
    children
  }: Props = $props();

  const autoId = $props.id();
  const resolvedId = $derived(id || autoId);
  const resolvedName = $derived(name || resolvedId);
  const errorId = $derived(error ? `${resolvedId}-error` : undefined);
  const warningId = $derived(!error && warning ? `${resolvedId}-warning` : undefined);
  const hintId = $derived(hint ? `${resolvedId}-hint` : undefined);
  const describedBy = $derived([errorId, warningId, hintId].filter(Boolean).join(' ') || undefined);
  const slotProps = $derived<FormFieldSlotProps>({
    id: resolvedId,
    name: resolvedName,
    describedBy,
    invalid: Boolean(error),
    warning: !error && Boolean(warning),
    errorId,
    warningId,
    hintId
  });
</script>

{#if layout === 'row'}
  <div class={['field-row', className]} data-testid={testid || undefined}>
    <div class="ff-row-meta">
      <label class={hideLabel ? 'sr-only' : 'lbl'} for={resolvedId}>
        {label}{#if required}<span class="ff-required" aria-hidden="true"> *</span>{/if}
      </label>
      {#if hint}
        <div class="desc" id={hintId}>{hint}</div>
      {/if}
    </div>
    <div class="ctrl ff-row-ctrl">
      {@render children(slotProps)}
      {#if error}
        <span class="error-text" id={errorId} role="alert">{error}</span>
      {:else if warning}
        <span class="warning-text" id={warningId}>{warning}</span>
      {/if}
    </div>
  </div>
{:else}
  <div class={['form-group', className]} data-testid={testid || undefined}>
    <label class={hideLabel ? 'sr-only' : 'form-label'} for={resolvedId}>
      {label}{#if required}<span class="ff-required" aria-hidden="true"> *</span>{/if}
    </label>
    {@render children(slotProps)}
    {#if error}
      <span class="error-text" id={errorId} role="alert">{error}</span>
    {:else if warning}
      <span class="warning-text" id={warningId}>{warning}</span>
    {/if}
    {#if hint}
      <span class="form-hint" id={hintId}>{hint}</span>
    {/if}
  </div>
{/if}

<style>
  .ff-required {
    color: var(--danger);
  }

  .ff-row-meta {
    min-width: 0;
  }

  .ff-row-ctrl {
    flex-direction: column;
    align-items: stretch;
    gap: var(--spacing-1);
    min-width: 0;
  }
</style>

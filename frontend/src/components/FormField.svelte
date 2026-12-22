<script module lang="ts">
  export interface FormFieldControlProps {
    id: string;
    name: string;
    describedBy: string | undefined;
    invalid: boolean;
    warned: boolean;
  }
</script>

<script lang="ts">
  import type { Snippet } from 'svelte';

  // Обёртка поля формы: гарантирует детерминированную связку <label for>, id, name и aria-describedby
  // через $props.id() и выводит единые .error-text / .warning-text / .form-hint из styles/primitives.css.
  interface Props {
    id?: string;
    name?: string;
    label?: string;
    srOnlyLabel?: boolean;
    required?: boolean;
    hint?: string;
    error?: string;
    warning?: string;
    class?: string;
    testid?: string;
    'data-testid'?: string;
    labelExtra?: Snippet;
    children?: Snippet<[FormFieldControlProps]>;
  }

  let {
    id,
    name,
    label,
    srOnlyLabel = false,
    required = false,
    hint,
    error,
    warning,
    class: className = '',
    testid,
    'data-testid': dataTestid,
    labelExtra,
    children
  }: Props = $props();

  const uid = $props.id();
  const resolvedId = $derived(id ?? uid);
  const resolvedName = $derived(name ?? resolvedId);

  const describedBy = $derived.by(() => {
    const ids: string[] = [];
    if (error) ids.push(`${resolvedId}-error`);
    else if (warning) ids.push(`${resolvedId}-warning`);
    if (hint) ids.push(`${resolvedId}-hint`);
    return ids.length > 0 ? ids.join(' ') : undefined;
  });
</script>

<div class={['form-group', className]} data-testid={testid ?? dataTestid}>
  {#if labelExtra}
    <div class="form-label-row">
      {#if label}
        <label class={['form-label', { 'sr-only': srOnlyLabel }]} for={resolvedId}>
          {label}{#if required}<span class="form-required" aria-hidden="true"> *</span>{/if}
        </label>
      {/if}
      {@render labelExtra()}
    </div>
  {:else if label}
    <label class={['form-label', { 'sr-only': srOnlyLabel }]} for={resolvedId}>
      {label}{#if required}<span class="form-required" aria-hidden="true"> *</span>{/if}
    </label>
  {/if}

  {@render children?.({
    id: resolvedId,
    name: resolvedName,
    describedBy,
    invalid: Boolean(error),
    warned: !error && Boolean(warning)
  })}

  {#if error}
    <span class="error-text" id="{resolvedId}-error" role="alert">{error}</span>
  {:else if warning}
    <span class="warning-text" id="{resolvedId}-warning" role="status">{warning}</span>
  {/if}
  {#if hint}
    <span class="form-hint" id="{resolvedId}-hint">{hint}</span>
  {/if}
</div>

<style>
  .form-label-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    margin-bottom: var(--spacing-1-5);
  }

  .form-label-row .form-label {
    margin-bottom: 0;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .form-required {
    color: var(--danger);
  }
</style>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { HTMLInputAttributes } from 'svelte/elements';

  // Флажок с подписью: выбор в форме или списке, применяется вместе с формой.
  // Мгновенное «вкл/выкл» настройки — это Toggle. Стили — .checkbox в styles/primitives.css.
  // Подпись — label (текст) или children (разметка); без них нужен ariaLabel.
  interface Props extends Omit<HTMLInputAttributes, 'class' | 'type' | 'checked' | 'id' | 'name'> {
    id?: string;
    name?: string;
    checked?: boolean;
    indeterminate?: boolean;
    label?: string;
    ariaLabel?: string;
    hint?: string;
    error?: string;
    class?: string;
    testid?: string;
    children?: Snippet;
  }

  let {
    id,
    name,
    checked = $bindable(false),
    indeterminate = false,
    disabled = false,
    label,
    ariaLabel,
    hint = '',
    error = '',
    class: className = '',
    testid,
    children,
    ...rest
  }: Props = $props();

  const uid = $props.id();
  const resolvedId = $derived(id ?? uid);
  const resolvedName = $derived(name ?? resolvedId);
  const isBare = $derived(!children && !label);
  const hasMessage = $derived(Boolean(error || hint));

  if (import.meta.env.DEV) {
    $effect(() => {
      if (isBare && !ariaLabel && !rest['aria-label'] && !rest['aria-labelledby']) {
        console.warn(`Checkbox #${resolvedId}: label-less checkbox needs ariaLabel`);
      }
    });
  }

  const describedBy = $derived.by(() => {
    const ids: string[] = [];
    if (error) ids.push(`${resolvedId}-error`);
    if (hint) ids.push(`${resolvedId}-hint`);
    if (typeof rest['aria-describedby'] === 'string') {
      for (const token of rest['aria-describedby'].split(/\s+/)) {
        if (token && !ids.includes(token)) ids.push(token);
      }
    }
    return ids.length > 0 ? ids.join(' ') : undefined;
  });
</script>

{#snippet control()}
  <label
    class={[
      'checkbox',
      !hasMessage && className,
      {
        'checkbox--bare': isBare,
        'is-disabled': Boolean(disabled)
      }
    ]}
  >
    <input
      {...rest}
      id={resolvedId}
      name={resolvedName}
      type="checkbox"
      bind:checked
      {indeterminate}
      {disabled}
      aria-label={ariaLabel ?? rest['aria-label']}
      aria-invalid={error ? 'true' : (rest['aria-invalid'] ?? undefined)}
      aria-describedby={describedBy}
      data-testid={testid ?? rest['data-testid']}
    />
    {#if children}
      {@render children()}
    {:else if label}
      <span>{label}</span>
    {/if}
  </label>
{/snippet}

{#if hasMessage}
  <div class={['checkbox-field', className]}>
    {@render control()}
    {#if error}
      <span class="error-text" id="{resolvedId}-error" role="alert">{error}</span>
    {/if}
    {#if hint}
      <span class="form-hint" id="{resolvedId}-hint">{hint}</span>
    {/if}
  </div>
{:else}
  {@render control()}
{/if}

<style>
  .checkbox-field {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
  }

  .checkbox--bare {
    justify-content: center;
    gap: 0;
  }

  .checkbox.is-disabled,
  .checkbox:has(input:disabled) {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .checkbox.is-disabled input[type='checkbox'],
  .checkbox input[type='checkbox']:disabled {
    cursor: not-allowed;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .checkbox {
      min-width: 44px;
      min-height: 44px;
    }
  }
</style>

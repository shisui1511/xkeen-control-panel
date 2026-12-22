<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { HTMLInputAttributes } from 'svelte/elements';

  // Флажок с подписью: выбор в форме или списке, применяется вместе с формой.
  // Мгновенное «вкл/выкл» настройки — это Toggle. Стили — .checkbox в styles/primitives.css.
  // Подпись — label (текст) или children (разметка); без них нужен ariaLabel.
  interface Props extends Omit<
    HTMLInputAttributes,
    'class' | 'type' | 'checked' | 'indeterminate' | 'id' | 'name'
  > {
    id?: string;
    name?: string;
    checked?: boolean;
    indeterminate?: boolean;
    label?: string;
    ariaLabel?: string;
    ariaDescribedby?: string;
    hint?: string;
    warning?: string;
    error?: string;
    invalid?: boolean;
    warned?: boolean;
    class?: string;
    testid?: string;
    children?: Snippet;
  }

  let {
    id,
    name,
    checked = $bindable(false),
    indeterminate = $bindable(false),
    disabled = false,
    label,
    ariaLabel,
    ariaDescribedby,
    hint = '',
    warning = '',
    error = '',
    invalid = false,
    warned = false,
    class: className = '',
    testid,
    children,
    ...rest
  }: Props = $props();

  const uid = $props.id();
  const resolvedId = $derived(id ?? uid);
  const resolvedName = $derived(name ?? resolvedId);
  const isBare = $derived(!children && !label);
  const hasMessage = $derived(Boolean(error || warning || hint));
  const isInvalid = $derived(
    Boolean(error || invalid || rest['aria-invalid'] === true || rest['aria-invalid'] === 'true')
  );
  const isWarned = $derived(!isInvalid && Boolean(warning || warned));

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
    else if (warning) ids.push(`${resolvedId}-warning`);
    if (hint) ids.push(`${resolvedId}-hint`);
    for (const raw of [ariaDescribedby, rest['aria-describedby']]) {
      if (typeof raw === 'string') {
        for (const token of raw.split(/\s+/)) {
          if (token && !ids.includes(token)) ids.push(token);
        }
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
        'is-invalid': isInvalid,
        'is-warned': isWarned
      }
    ]}
  >
    <input
      {...rest}
      id={resolvedId}
      name={resolvedName}
      type="checkbox"
      bind:checked
      bind:indeterminate
      {disabled}
      aria-label={ariaLabel ?? rest['aria-label']}
      aria-invalid={isInvalid ? 'true' : undefined}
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
    {:else if warning}
      <span class="warning-text" id="{resolvedId}-warning" role="status">{warning}</span>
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

  .checkbox.is-invalid input[type='checkbox'] {
    outline: 1px solid var(--danger);
    outline-offset: 2px;
  }

  .checkbox.is-warned input[type='checkbox'] {
    outline: 1px solid var(--warning);
    outline-offset: 2px;
  }
</style>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { HTMLInputAttributes } from 'svelte/elements';

  // Флажок с подписью: выбор в форме или списке, применяется вместе с формой.
  // Мгновенное «вкл/выкл» настройки — это Toggle. Стили — .checkbox в primitives.css.
  // Подпись — label (текст) или children (разметка); без них нужен ariaLabel.
  // Подсказка и ошибка рендерятся рядом с <label>, а не внутри <label>.
  interface Props extends Omit<HTMLInputAttributes, 'class' | 'type' | 'checked' | 'id'> {
    id?: string;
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
    checked = $bindable(false),
    indeterminate = false,
    label,
    ariaLabel,
    hint = '',
    error = '',
    class: className = '',
    testid,
    children,
    ...rest
  }: Props = $props();

  const autoId = $props.id();
  const inputId = $derived(id || autoId);

  const describedBy = $derived(
    [
      error ? `${inputId}-error` : '',
      hint ? `${inputId}-hint` : '',
      typeof rest['aria-describedby'] === 'string' ? rest['aria-describedby'] : ''
    ]
      .filter(Boolean)
      .join(' ') || undefined
  );

  if (import.meta.env.DEV) {
    $effect(() => {
      if (!label && !children && !ariaLabel && !rest['aria-label'] && !rest['aria-labelledby'])
        console.warn(`Checkbox #${inputId}: needs label, children, or ariaLabel`);
    });
  }
</script>

{#snippet control(extraClass: string)}
  <label class="checkbox {extraClass}">
    <input
      {...rest}
      id={inputId}
      type="checkbox"
      bind:checked
      {indeterminate}
      aria-label={ariaLabel ?? rest['aria-label']}
      aria-describedby={describedBy}
      aria-invalid={error ? 'true' : (rest['aria-invalid'] ?? undefined)}
      data-testid={testid ?? rest['data-testid']}
    />
    {#if children}
      {@render children()}
    {:else if label}
      <span>{label}</span>
    {/if}
  </label>
{/snippet}

{#if error || hint}
  <div class="checkbox-field {className}">
    {@render control('')}
    {#if error}
      <span class="error-text" id="{inputId}-error" role="alert">{error}</span>
    {/if}
    {#if hint}
      <span class="form-hint" id="{inputId}-hint">{hint}</span>
    {/if}
  </div>
{:else}
  {@render control(className)}
{/if}

<style>
  .checkbox-field {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
  }
</style>

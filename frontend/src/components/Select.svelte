<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from '../lib/components/Icon.svelte';

  interface Option {
    value: string;
    label: string;
    disabled?: boolean;
  }

  interface Props {
    value?: string;
    id?: string;
    class?: string;
    wrapperClass?: string;
    style?: string;
    disabled?: boolean;
    title?: string;
    name?: string;
    ariaLabel?: string;
    /** id подсказки или ошибки под полем (через пробел). */
    ariaDescribedby?: string;
    'aria-describedby'?: string;
    /** Значение поля неверно: скринридер называет поле ошибочным. */
    ariaInvalid?: boolean;
    invalid?: boolean;
    warned?: boolean;
    testid?: string;
    'data-testid'?: string;
    onchange?: (event: Event & { currentTarget: HTMLSelectElement }) => void;
    options?: Option[];
    children?: Snippet;
  }

  let {
    value = $bindable(),
    id,
    class: className = '',
    wrapperClass = '',
    style,
    disabled = false,
    title,
    name,
    ariaLabel,
    ariaDescribedby,
    'aria-describedby': ariaDescribedByAttr,
    ariaInvalid = false,
    invalid = false,
    warned = false,
    testid,
    'data-testid': dataTestid,
    onchange,
    options,
    children
  }: Props = $props();

  const uid = $props.id();
  const resolvedId = $derived(id ?? uid);
  const resolvedName = $derived(name ?? resolvedId);
  const isInvalid = $derived(Boolean(invalid || ariaInvalid));
  const isWarned = $derived(!isInvalid && Boolean(warned));
  const resolvedDescribedBy = $derived.by(() => {
    const ids: string[] = [];
    for (const raw of [ariaDescribedby, ariaDescribedByAttr]) {
      if (typeof raw === 'string') {
        for (const token of raw.split(/\s+/)) {
          if (token && !ids.includes(token)) ids.push(token);
        }
      }
    }
    return ids.length > 0 ? ids.join(' ') : undefined;
  });

  // wrapperClass — явный opt-in для класса на обёртке <span>. class= (className)
  // исторически предназначен только для вложенного <select> и не должен
  // неявно "утекать" на обёртку — иначе box-model-классы вроде .input или
  // :global(.form-select) применяются одновременно к двум вложенным
  // элементам, создавая визуальную рамку в рамке (120-REVIEW CR-05).
  const resolvedWrapperClass = $derived(['xcp-select', wrapperClass].filter(Boolean).join(' '));
</script>

<!-- Обёртка над нативным select (D5): appearance:none + иконка стрелки, семантика без изменений -->
<span class={resolvedWrapperClass} {style}>
  <select
    id={resolvedId}
    class={[className, { 'is-warning': isWarned }]}
    name={resolvedName}
    {disabled}
    {title}
    aria-label={ariaLabel || undefined}
    aria-describedby={resolvedDescribedBy}
    aria-invalid={isInvalid ? 'true' : undefined}
    data-testid={testid ?? dataTestid}
    bind:value
    {onchange}
  >
    {#if options}
      {#each options as option (option.value)}
        <option value={option.value} disabled={option.disabled}>{option.label}</option>
      {/each}
    {:else}
      {@render children?.()}
    {/if}
  </select>
  <Icon name="chevron-down" size={14} class="xcp-select-arrow" />
</span>

<style>
  .xcp-select {
    position: relative;
    display: inline-flex;
    width: 100%;
  }

  .xcp-select select {
    appearance: none;
    -webkit-appearance: none;
    -moz-appearance: none;
    width: 100%;
    height: var(--input-h);
    border-radius: var(--radius-md);
    border: 1px solid var(--border-control);
    background: var(--bg-elevated);
    color: var(--fg-primary);
    padding: 0 var(--spacing-10) 0 var(--spacing-3);
    text-overflow: ellipsis;
    overflow: hidden;
    white-space: nowrap;
    font-family: var(--font-family-sans);
    font-size: var(--font-size-base);
    transition:
      border-color var(--transition-fast),
      box-shadow var(--transition-fast);
    cursor: pointer;
  }

  .xcp-select select:focus {
    outline: 2px solid transparent;
    border-color: var(--accent);
    box-shadow: var(--shadow-focus);
  }

  .xcp-select select[aria-invalid='true'] {
    border-color: var(--danger);
    box-shadow: var(--shadow-focus-danger);
  }

  .xcp-select select.is-warning {
    border-color: var(--warning);
    box-shadow: var(--shadow-focus-warning);
  }

  .xcp-select select:disabled {
    background: var(--surface-tint);
    color: var(--fg-dim);
    border-color: var(--border);
    opacity: 0.65;
    cursor: not-allowed;
  }

  .xcp-select :global(.xcp-select-arrow) {
    position: absolute;
    top: 50%;
    right: var(--spacing-3);
    transform: translateY(-50%);
    pointer-events: none;
    color: var(--fg-secondary);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .xcp-select select {
      font-size: var(--font-size-lg);
    }
  }
</style>

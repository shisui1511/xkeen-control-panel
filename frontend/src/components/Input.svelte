<script lang="ts">
  import type { ClassValue, HTMLInputAttributes } from 'svelte/elements';
  import { t } from '../i18n';
  import Icon from '../lib/components/Icon.svelte';

  // Текстовое поле панели. Стили — в styles/primitives.css (.input, .input-sm, .input-frameless,
  // .input-search-wrap, .input-clear-btn, .form-group, .form-label).
  //   id        — опционален; при отсутствии генерируется стабильный $props.id() (и пробрасывается в name).
  //   label     — видимая подпись над полем; без неё обязателен ariaLabel (кроме bare={true} внутри FormField).
  //   size      — md (по умолчанию) или sm для плотных форм конструкторов.
  //   error / warning — текст под полем, поле подсвечено и связано с текстом через aria-describedby.
  //   hint      — постоянное пояснение под полем.
  //   bare      — без обёртки .form-group: поле встаёт в строку (тулбар, ячейка таблицы, FormField).
  //   frameless — модификатор .input-frameless без собственной рамки и фона (внутри FilterToolbar).
  //   invalid   — внешняя подсветка ошибки (.input-error + aria-invalid="true") для композиции с FormField.
  //   warned    — внешняя подсветка предупреждения (.input-warning) для композиции с FormField.
  //   clearable — кнопка очистки .input-clear-btn (44×44px на touch) при непустом значении с возвратом фокуса.
  interface Props extends Omit<HTMLInputAttributes, 'class' | 'type' | 'value' | 'size'> {
    id?: string;
    type?: 'text' | 'password' | 'number' | 'email' | 'search' | 'url' | 'tel' | 'time';
    label?: string;
    ariaLabel?: string;
    value?: string | number | null;
    size?: 'md' | 'sm';
    error?: string;
    warning?: string;
    hint?: string;
    bare?: boolean;
    mono?: boolean;
    frameless?: boolean;
    invalid?: boolean;
    warned?: boolean;
    clearable?: boolean;
    onclear?: () => void;
    clearLabel?: string;
    class?: ClassValue;
    wrapperClass?: ClassValue;
    testid?: string;
  }

  let {
    id,
    type = 'text',
    label,
    ariaLabel,
    value = $bindable(),
    size = 'md',
    error = '',
    warning = '',
    hint = '',
    bare = false,
    mono = false,
    frameless = false,
    invalid = false,
    warned = false,
    clearable = false,
    onclear,
    clearLabel,
    class: className = '',
    wrapperClass = '',
    testid,
    ...rest
  }: Props = $props();

  const uid = $props.id();
  const resolvedId = $derived(id ?? uid);
  const hasRenderedLabel = $derived(!bare && Boolean(label));
  const resolvedAriaLabel = $derived(
    hasRenderedLabel ? undefined : ariaLabel || label || rest['aria-label'] || undefined
  );
  let inputEl = $state<HTMLInputElement | null>(null);

  if (import.meta.env.DEV) {
    $effect(() => {
      if (
        !bare &&
        !label &&
        !resolvedAriaLabel &&
        !rest['aria-labelledby'] &&
        !document.querySelector(`label[for="${CSS.escape(resolvedId)}"]`)
      ) {
        console.warn(`Input #${resolvedId}: needs label or ariaLabel`);
      }
    });
  }

  const showClear = $derived(
    clearable && !rest.disabled && !rest.readonly && String(value ?? '').length > 0
  );

  const describedBy = $derived.by(() => {
    const ids: string[] = [];
    if (error) ids.push(`${resolvedId}-error`);
    else if (warning) ids.push(`${resolvedId}-warning`);
    if (hint) ids.push(`${resolvedId}-hint`);
    // Внешнее пояснение (общая ошибка формы под несколькими полями)
    if (typeof rest['aria-describedby'] === 'string') {
      for (const token of rest['aria-describedby'].split(/\s+/)) {
        if (token && !ids.includes(token)) ids.push(token);
      }
    }
    return ids.length > 0 ? ids.join(' ') : undefined;
  });

  function handleClear() {
    value = '';
    if (inputEl) {
      inputEl.value = '';
      inputEl.dispatchEvent(new Event('input', { bubbles: true }));
      inputEl.dispatchEvent(new Event('change', { bubbles: true }));
    }
    onclear?.();
    inputEl?.focus();
  }
</script>

{#snippet control()}
  <input
    bind:this={inputEl}
    {...rest}
    id={resolvedId}
    name={rest.name ?? resolvedId}
    {type}
    class={[
      'input',
      className,
      {
        'input-sm': size === 'sm',
        'input-frameless': frameless,
        'input-error': Boolean(error) || invalid,
        'input-warning': !error && !invalid && (Boolean(warning) || warned),
        'input-mono': mono
      }
    ]}
    bind:value
    spellcheck={rest.spellcheck ?? (mono ? false : undefined)}
    autocapitalize={rest.autocapitalize ?? (mono ? 'off' : undefined)}
    autocorrect={rest.autocorrect ?? (mono ? 'off' : undefined)}
    aria-label={resolvedAriaLabel}
    aria-invalid={error || invalid ? 'true' : (rest['aria-invalid'] ?? undefined)}
    aria-describedby={describedBy}
    data-testid={testid ?? rest['data-testid']}
  />
{/snippet}

{#snippet field()}
  {#if clearable}
    <div class={['input-search-wrap', wrapperClass, { 'has-clear': showClear }]}>
      {@render control()}
      {#if showClear}
        <button
          type="button"
          class="input-clear-btn"
          aria-label={clearLabel || $t('app.clear')}
          onclick={handleClear}
        >
          <Icon name="cross" size={14} />
        </button>
      {/if}
    </div>
  {:else}
    {@render control()}
  {/if}
  {#if error}
    <span class="error-text" id="{resolvedId}-error" role="alert">{error}</span>
  {:else if warning}
    <span class="warning-text" id="{resolvedId}-warning" role="status">{warning}</span>
  {/if}
  {#if hint}
    <span class="form-hint" id="{resolvedId}-hint">{hint}</span>
  {/if}
{/snippet}

{#if bare}
  {@render field()}
{:else}
  <div class="form-group">
    {#if label}
      <label class="form-label" for={resolvedId}>{label}</label>
    {/if}
    {@render field()}
  </div>
{/if}

<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import type { HTMLInputAttributes } from 'svelte/elements';
  import { t } from '../i18n';
  import Icon from '../lib/components/Icon.svelte';

  // Текстовое поле панели. Стили — в primitives.css (.input, .input-sm, .form-group, .form-label).
  //   label       — видимая подпись над полем; без неё обязателен ariaLabel (поле в строке, поиск).
  //   size        — md (по умолчанию) или sm для плотных форм конструкторов.
  //   error / warning — текст под полем, поле подсвечено и связано с текстом через aria-describedby.
  //   hint        — постоянное пояснение под полем.
  //   bare        — без обёртки .form-group: поле встаёт в строку (тулбар, ячейка таблицы).
  //   clearable   — кнопка очистки внутри поля (>=44px на touch) с возвратом фокуса.
  //   leadingIcon — имя иконки слева (<Icon name={leadingIcon} />).
  //   suffix      — произвольный фрагмент справа внутри поля (например, счётчик фильтра).
  interface Props extends Omit<HTMLInputAttributes, 'class' | 'type' | 'value' | 'size' | 'id'> {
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
    clearable?: boolean;
    clearLabel?: string;
    onclear?: () => void;
    leadingIcon?: string;
    suffix?: Snippet;
    class?: string;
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
    clearable = false,
    clearLabel,
    onclear,
    leadingIcon,
    suffix,
    class: className = '',
    testid,
    ...rest
  }: Props = $props();

  const autoId = $props.id();
  const inputId = $derived(id || autoId);
  let inputEl = $state<HTMLInputElement | undefined>(undefined);

  const trackInput: Attachment<HTMLInputElement> = (el) => {
    inputEl = el;
    return () => {
      if (inputEl === el) inputEl = undefined;
    };
  };

  const syncTrailingWidth: Attachment<HTMLSpanElement> = (el) => {
    const wrap = el.parentElement;
    if (!wrap) return;
    const update = () => {
      wrap.style.setProperty(
        '--input-trailing-w',
        `${Math.ceil(el.getBoundingClientRect().width)}px`
      );
    };
    update();
    if (typeof ResizeObserver === 'undefined') {
      return () => wrap.style.removeProperty('--input-trailing-w');
    }
    const observer = new ResizeObserver(update);
    observer.observe(el);
    return () => {
      observer.disconnect();
      wrap.style.removeProperty('--input-trailing-w');
    };
  };

  const hasDecor = $derived(Boolean(clearable || leadingIcon || suffix));
  const canClear = $derived(
    clearable && String(value ?? '').length > 0 && !rest.disabled && !rest.readonly
  );
  const hasVisibleLabel = $derived(!bare && !!label);
  const effectiveAriaLabel = $derived(
    hasVisibleLabel ? undefined : (ariaLabel ?? (bare ? label : undefined) ?? rest['aria-label'])
  );

  if (import.meta.env.DEV) {
    $effect(() => {
      if (!inputEl) return;
      if (
        !hasVisibleLabel &&
        !effectiveAriaLabel &&
        !rest['aria-labelledby'] &&
        !(inputEl.labels && inputEl.labels.length > 0)
      ) {
        console.warn(`Input #${inputId}: needs label or ariaLabel`);
      }
    });
  }

  const describedBy = $derived(
    [
      error ? `${inputId}-error` : warning ? `${inputId}-warning` : '',
      hint ? `${inputId}-hint` : '',
      // Внешнее пояснение (общая ошибка формы под несколькими полями)
      typeof rest['aria-describedby'] === 'string' ? rest['aria-describedby'] : ''
    ]
      .filter(Boolean)
      .join(' ') || undefined
  );

  function handleClear() {
    value = '';
    onclear?.();
    inputEl?.focus();
  }
</script>

{#snippet control()}
  <input
    {@attach trackInput}
    {...rest}
    id={inputId}
    {type}
    class={[
      'input',
      className,
      {
        'input-sm': size === 'sm',
        'input-error': !!error,
        'input-warning': !error && !!warning,
        'input-mono': mono
      }
    ]}
    bind:value
    aria-label={effectiveAriaLabel}
    aria-invalid={error ? 'true' : (rest['aria-invalid'] ?? undefined)}
    aria-describedby={describedBy}
    data-testid={testid ?? rest['data-testid']}
  />
{/snippet}

{#snippet field()}
  {#if hasDecor}
    <span
      class={[
        'input-wrap',
        {
          'has-leading': !!leadingIcon,
          'has-clear': canClear,
          'has-suffix': !!suffix
        }
      ]}
    >
      {#if leadingIcon}
        <span class="input-leading" aria-hidden="true">
          <Icon name={leadingIcon} size={15} />
        </span>
      {/if}
      {@render control()}
      {#if suffix || canClear}
        <span class="input-trailing" {@attach syncTrailingWidth}>
          {#if suffix}
            {@render suffix()}
          {/if}
          {#if canClear}
            <button
              type="button"
              class="input-clear tap-zone-44"
              aria-label={clearLabel || $t('app.clear_search')}
              onclick={handleClear}
            >
              <Icon name="close" size={14} />
            </button>
          {/if}
        </span>
      {/if}
    </span>
  {:else}
    {@render control()}
  {/if}
  {#if error}
    <span class="error-text" id="{inputId}-error" role="alert">{error}</span>
  {:else if warning}
    <span class="warning-text" id="{inputId}-warning">{warning}</span>
  {/if}
  {#if hint}
    <span class="form-hint" id="{inputId}-hint">{hint}</span>
  {/if}
{/snippet}

{#if bare}
  {@render field()}
{:else}
  <div class="form-group">
    {#if label}
      <label class="form-label" for={inputId}>{label}</label>
    {/if}
    {@render field()}
  </div>
{/if}

<style>
  .input-wrap {
    position: relative;
    display: flex;
    align-items: center;
    width: 100%;
    min-width: 0;
  }

  .input-leading {
    position: absolute;
    left: var(--spacing-3);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    color: var(--fg-dim);
    pointer-events: none;
  }

  .input-wrap.has-leading .input {
    padding-left: calc(var(--spacing-6) + var(--spacing-3));
  }

  .input-trailing {
    position: absolute;
    right: var(--spacing-1);
    top: 50%;
    transform: translateY(-50%);
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
  }

  .input-clear {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--fg-dim);
    cursor: pointer;
    transition:
      color var(--transition-fast),
      background var(--transition-fast);
  }

  .input-clear:hover {
    color: var(--fg-primary);
    background: var(--surface-tint);
  }

  .input-wrap.has-clear .input {
    padding-right: var(--spacing-10);
  }

  .input-wrap.has-suffix .input {
    padding-right: max(var(--spacing-16), calc(var(--input-trailing-w, 0px) + var(--spacing-3)));
  }

  .input-wrap.has-suffix.has-clear .input {
    padding-right: max(
      calc(var(--spacing-16) + var(--spacing-8)),
      calc(var(--input-trailing-w, 0px) + var(--spacing-3))
    );
  }

  @media (max-width: 768px), (pointer: coarse) {
    .input-wrap.has-clear .input-trailing {
      right: 0;
    }

    .input-clear {
      width: 44px;
      height: 44px;
      min-width: 44px;
      min-height: 44px;
    }

    .input-wrap.has-clear .input {
      padding-right: var(--spacing-12);
    }

    .input-wrap.has-suffix.has-clear .input {
      padding-right: max(
        calc(var(--spacing-12) + var(--spacing-16)),
        calc(var(--input-trailing-w, 0px) + var(--spacing-2))
      );
    }
  }
</style>

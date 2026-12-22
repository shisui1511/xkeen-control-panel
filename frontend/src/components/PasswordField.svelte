<script lang="ts">
  import { t } from '../i18n';
  import Icon from '../lib/components/Icon.svelte';

  // Переиспользуемое поле пароля с кнопкой «показать пароль» (D-18).
  // Используется на входе, в setup и в форме смены пароля.
  interface Props {
    id?: string;
    name?: string;
    value?: string;
    placeholder?: string;
    autocomplete: 'current-password' | 'new-password';
    disabled?: boolean;
    inputClass?: string;
    autofocus?: boolean;
    onkeydown?: (e: KeyboardEvent) => void;
    ariaDescribedby?: string;
    invalid?: boolean;
    testid?: string;
    'data-testid'?: string;
  }

  let {
    id,
    name,
    value = $bindable(''),
    placeholder,
    autocomplete,
    disabled = false,
    inputClass = 'input',
    autofocus = false,
    onkeydown,
    ariaDescribedby,
    invalid = false,
    testid,
    'data-testid': dataTestid
  }: Props = $props();

  const uid = $props.id();
  const resolvedId = $derived(id ?? uid);
  const resolvedName = $derived(name ?? resolvedId);

  let visible = $state(false);
  let clearedByInput = false;

  $effect(() => {
    if (disabled) {
      visible = false;
    } else if (!value && !clearedByInput) {
      visible = false;
    }
    clearedByInput = false;
  });

  function toggleVisible() {
    if (disabled) return;
    visible = !visible;
  }
</script>

<div class="password-field">
  <input
    id={resolvedId}
    name={resolvedName}
    type={visible ? 'text' : 'password'}
    class={[inputClass, { 'input-error': invalid }]}
    bind:value
    oninput={(e) => {
      clearedByInput = e.currentTarget.value === '';
    }}
    {placeholder}
    {autocomplete}
    {disabled}
    {onkeydown}
    spellcheck={false}
    autocapitalize="off"
    autocorrect="off"
    aria-describedby={ariaDescribedby}
    aria-invalid={invalid || undefined}
    data-testid={testid ?? dataTestid}
    {@attach (node) => {
      if (autofocus) node.focus();
    }}
  />
  <button
    type="button"
    class="password-toggle"
    {disabled}
    aria-pressed={visible}
    aria-label={visible ? $t('auth.hide_password') : $t('auth.show_password')}
    onclick={toggleVisible}
  >
    <Icon name={visible ? 'eye-off' : 'eye'} size={16} />
  </button>
</div>

<style>
  .password-field {
    position: relative;
  }

  .password-field :global(input) {
    padding-right: var(--spacing-10);
  }

  .password-toggle {
    position: absolute;
    top: 50%;
    right: var(--spacing-1-5);
    transform: translateY(-50%);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    background: transparent;
    border: none;
    border-radius: var(--radius-sm);
    color: var(--fg-dim);
    cursor: pointer;
    touch-action: manipulation;
    transition: color var(--transition-fast);
  }

  .password-toggle:disabled {
    opacity: 0.45;
    cursor: not-allowed;
    pointer-events: none;
  }

  @media (hover: hover) {
    .password-toggle:hover:not(:disabled) {
      color: var(--fg-primary);
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .password-field :global(input) {
      padding-right: var(--spacing-12);
    }

    .password-toggle {
      right: 0;
      width: 44px;
      height: 44px;
      min-width: 44px;
      min-height: 44px;
    }
  }
</style>

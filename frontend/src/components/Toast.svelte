<script lang="ts">
  import { toastStore, type ToastItem } from '../stores';
  import Icon from '../lib/components/Icon.svelte';
  import Button from './Button.svelte';
  import { t } from '../i18n';
  import { fly, flip, easeOut, DURATION } from '../lib/motion.svelte';

  function dismiss(id: number) {
    toastStore.update((items) => items.filter((t) => t.id !== id));
  }

  function getIconName(type: ToastItem['type']): string {
    if (type === 'success') return 'check';
    if (type === 'error') return 'cross';
    if (type === 'warning') return 'warning';
    return 'info';
  }

  // На телефоне тосты выезжают снизу над нижней панелью (под большим пальцем
  // и не закрывая заголовок страницы), на компьютере — справа сверху.
  const fromBottom = () =>
    typeof window !== 'undefined' && window.matchMedia('(max-width: 768px)').matches;
  const enterFrom = () => (fromBottom() ? { y: 16 } : { x: 24 });
</script>

<div class="toast-container" role="region" aria-label={$t('app.notifications')}>
  {#each $toastStore as toast (toast.id)}
    <!-- Вход справа (на телефоне — снизу), уход туда же; оставшиеся тосты съезжают
         на место ушедшего (flip), а не прыгают. -->
    <div
      class="toast toast--{toast.type}"
      in:fly={{ ...enterFrom(), duration: DURATION.enter, easing: easeOut }}
      out:fly={{ ...enterFrom(), duration: DURATION.exit, opacity: 0 }}
      animate:flip={{ duration: DURATION.move, easing: easeOut }}
      role={toast.type === 'error' ? 'alert' : 'status'}
      aria-live={toast.type === 'error' ? 'assertive' : 'polite'}
      aria-atomic="true"
    >
      <span class="toast__icon">
        <Icon name={getIconName(toast.type)} size={16} />
      </span>
      <span class="toast__message">{toast.message}</span>
      {#if toast.action}
        <Button
          variant="secondary"
          size="sm"
          class="toast__action"
          onclick={() => {
            toast.action?.onClick();
            dismiss(toast.id);
          }}
        >
          {toast.action.label}
        </Button>
      {/if}
      <button
        type="button"
        class="toast__close"
        onclick={() => dismiss(toast.id)}
        aria-label={$t('app.dismiss')}
      >
        <Icon name="close" size={14} />
      </button>
    </div>
  {/each}
</div>

<style>
  .toast-container {
    position: fixed;
    top: var(--spacing-4);
    right: var(--spacing-4);
    z-index: var(--z-toast);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    max-width: 380px;
    pointer-events: none;
  }
  .toast {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2-5);
    padding: var(--spacing-2-5) var(--spacing-3-5);
    border-radius: var(--radius-md);
    background: linear-gradient(180deg, var(--surface-overlay-from), var(--surface-overlay-to));
    color: var(--fg-primary);
    border: 1px solid var(--border);
    box-shadow: var(--shadow-lg);
    pointer-events: all;
    font-family: var(--font-family-sans);
    font-size: var(--font-size-sm);
    border-left-width: 3px;
  }
  .toast--success {
    border-left-color: var(--success);
    box-shadow:
      var(--shadow-lg),
      0 0 24px -4px color-mix(in srgb, var(--success) 25%, transparent);
  }
  .toast--error {
    border-left-color: var(--danger);
    box-shadow:
      var(--shadow-lg),
      0 0 24px -4px color-mix(in srgb, var(--danger) 25%, transparent);
  }
  .toast--warning {
    border-left-color: var(--warning);
    box-shadow:
      var(--shadow-lg),
      0 0 24px -4px color-mix(in srgb, var(--warning) 25%, transparent);
  }
  .toast--info {
    border-left-color: var(--accent);
    box-shadow:
      var(--shadow-lg),
      0 0 24px -4px var(--accent-soft);
  }
  .toast__icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    margin-top: 1px;
  }
  .toast--success .toast__icon {
    color: var(--success);
  }
  .toast--error .toast__icon {
    color: var(--danger);
  }
  .toast--warning .toast__icon {
    color: var(--warning);
  }
  .toast--info .toast__icon {
    color: var(--accent);
  }
  .toast__message {
    flex: 1;
    line-height: 1.4;
    overflow-wrap: anywhere;
  }
  .toast :global(.toast__action) {
    flex-shrink: 0;
  }
  .toast__close {
    flex-shrink: 0;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background: transparent;
    border: 0;
    cursor: pointer;
    color: var(--fg-dim);
    line-height: 1;
    padding: var(--spacing-0-5) 0 var(--spacing-0-5) var(--spacing-1-5);
    transition: color var(--transition-fast);
  }
  .toast__close:hover {
    color: var(--fg-primary);
  }

  /* Телефон: стопка во всю ширину над нижней панелью, новый тост — ближе к пальцу */
  @media (max-width: 768px) {
    .toast-container {
      top: auto;
      left: max(var(--spacing-3), env(safe-area-inset-left));
      right: max(var(--spacing-3), env(safe-area-inset-right));
      bottom: calc(var(--dock-space) + var(--spacing-3));
      max-width: none;
    }

    .toast {
      align-items: center;
      padding: var(--spacing-3) var(--spacing-2) var(--spacing-3) var(--spacing-3-5);
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .toast__close {
      min-width: 44px;
      min-height: 44px;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      padding: 0;
    }
  }
</style>

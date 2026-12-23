<script lang="ts">
  import { toastStore, dismissToast, type ToastItem } from '../stores';
  import Icon, { type IconName } from '../lib/components/Icon.svelte';
  import Button from './Button.svelte';
  import { t } from '../i18n';
  import { fly, flip, easeOut, DURATION } from '../lib/motion.svelte';

  function handleAction(item: ToastItem) {
    item.action?.onClick();
    dismissToast(item.id);
  }

  function getIconName(type: ToastItem['type']): IconName {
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
      <span class="toast__icon" aria-hidden="true">
        <Icon name={getIconName(toast.type)} size={16} />
      </span>
      <span class="toast__message">{toast.message}</span>
      {#if toast.action}
        <Button
          variant="secondary"
          size="sm"
          class="toast__action"
          onclick={() => handleAction(toast)}
        >
          {toast.action.label}
        </Button>
      {/if}
      <button
        type="button"
        class="toast__close"
        onclick={() => dismissToast(toast.id)}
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
    top: max(var(--spacing-4), var(--safe-top));
    right: max(var(--spacing-4), var(--safe-right));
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
    box-shadow: var(--shadow-xl);
    pointer-events: all;
    font-family: var(--font-family-sans);
    font-size: var(--font-size-base);
    line-height: var(--leading-normal);
    border-left-width: 3px;
  }
  .toast--success {
    border-left-color: var(--success);
    box-shadow: var(--shadow-xl), var(--toast-glow-success);
  }
  .toast--error {
    border-left-color: var(--danger);
    box-shadow: var(--shadow-xl), var(--toast-glow-error);
  }
  .toast--warning {
    border-left-color: var(--warning);
    box-shadow: var(--shadow-xl), var(--toast-glow-warning);
  }
  .toast--info {
    border-left-color: var(--accent);
    box-shadow: var(--shadow-xl), var(--toast-glow-info);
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
    min-width: 0;
    line-height: var(--leading-normal);
    overflow-wrap: anywhere;
  }
  .toast :global(.toast__action) {
    flex-shrink: 0;
    padding: var(--spacing-1) var(--spacing-2-5);
    font-size: var(--font-size-xs);
  }
  .toast__close {
    flex-shrink: 0;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background: transparent;
    border: 0;
    border-radius: var(--radius-sm);
    cursor: pointer;
    touch-action: manipulation;
    color: var(--fg-dim);
    font-size: var(--font-size-xl);
    line-height: 1;
    padding: 0 0 0 var(--spacing-1-5);
    transition: color var(--transition-fast);
  }
  @media (hover: hover) {
    .toast__close:hover {
      color: var(--fg-primary);
    }
  }

  /* Телефон: стопка во всю ширину над нижней панелью, новый тост — ближе к пальцу */
  @media (max-width: 768px) {
    .toast-container {
      top: auto;
      left: max(var(--spacing-3), var(--safe-left));
      right: max(var(--spacing-3), var(--safe-right));
      bottom: calc(var(--spacing-3) + max(var(--dock-space), var(--safe-bottom)));
      max-width: none;
    }

    .toast {
      align-items: center;
      padding: var(--spacing-3) var(--spacing-2) var(--spacing-3) var(--spacing-3-5);
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .toast :global(.toast__action) {
      min-width: 44px;
      min-height: 44px;
      touch-action: manipulation;
    }

    .toast__close {
      min-width: 44px;
      min-height: 44px;
      padding: 0;
      touch-action: manipulation;
    }
  }
</style>

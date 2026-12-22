<script module lang="ts">
  import type { IconName } from '../lib/components/Icon.svelte';

  export type ActionMenuItem = {
    id?: string;
    label?: string;
    icon?: IconName;
    disabled?: boolean;
    danger?: boolean;
    divider?: boolean;
    title?: string;
    testid?: string;
    class?: string;
    onclick?: () => void;
  };
</script>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import type { ClassValue } from 'svelte/elements';
  import Icon from '../lib/components/Icon.svelte';
  import {
    clampToViewport,
    observeViewportReposition,
    portalFocus,
    portalToBody
  } from '../lib/portal';

  // Порталируемое меню действий строк и переполнения (Design System 3.0):
  //   - рендерится в document.body на слое var(--z-popover)
  //   - стрелочная навигация ArrowDown/ArrowUp/Home/End и возврат фокуса через portalFocus
  //   - авто-flip вверх при нехватке места снизу и зажим 8px от краёв экрана (clampToViewport)
  //   - перехват Escape в capture-фазе window без закрытия родительской Modal (D-17, T-158-09).
  interface Props {
    open?: boolean;
    items?: ActionMenuItem[];
    ariaLabel: string;
    title?: string;
    disabled?: boolean;
    align?: 'start' | 'end';
    testid?: string;
    menuTestid?: string;
    triggerClass?: ClassValue;
    menuClass?: ClassValue;
    itemClass?: ClassValue;
    trigger?: Snippet<[{ open: boolean }]>;
    children?: Snippet<[{ close: () => void }]>;
  }

  let {
    open = $bindable(false),
    items = [],
    ariaLabel,
    title,
    disabled = false,
    align = 'end',
    testid,
    menuTestid,
    triggerClass = '',
    menuClass = '',
    itemClass = '',
    trigger,
    children
  }: Props = $props();

  const menuId = $props.id();
  const hasContent = $derived(Boolean(children) || items.some((it) => !it.divider));
  const isOpen = $derived(open && hasContent && !disabled);

  $effect(() => {
    if (open && (disabled || !hasContent)) {
      open = false;
    }
  });

  if (import.meta.env.DEV) {
    $effect(() => {
      if (!trigger && !ariaLabel?.trim()) {
        console.warn('ActionMenu: default icon trigger requires a non-empty ariaLabel');
      }
    });
  }

  let triggerEl: HTMLButtonElement | null = null;
  let menuEl: HTMLElement | null = null;
  let suppressFocusRestore = false;

  const trackTrigger: Attachment<HTMLButtonElement> = (el) => {
    triggerEl = el;
    return () => {
      if (triggerEl === el) triggerEl = null;
    };
  };

  function close() {
    open = false;
    const active = document.activeElement;
    if (!active || active === document.body || menuEl?.contains(active)) {
      triggerEl?.focus({ preventScroll: true });
    }
  }

  function closeAndFocusTrigger() {
    open = false;
    triggerEl?.focus({ preventScroll: true });
  }

  function toggle(e: MouseEvent) {
    e.stopPropagation();
    if (disabled || !hasContent) {
      open = false;
      return;
    }
    open = !open;
  }

  const positionAndDismiss: Attachment<HTMLElement> = (menu) => {
    menuEl = menu;
    suppressFocusRestore = false;
    const place = () => {
      if (!triggerEl) return;
      if (!triggerEl.isConnected || triggerEl.getClientRects().length === 0) {
        open = false;
        return;
      }
      const anchor = triggerEl.getBoundingClientRect();
      const rect = menu.getBoundingClientRect();
      const width = rect.width || menu.offsetWidth || 180;
      const height = rect.height || menu.offsetHeight || 160;
      const desiredLeft = align === 'end' ? anchor.right - width : anchor.left;
      let desiredTop = anchor.bottom + 4;
      if (desiredTop + height > window.innerHeight - 8 && anchor.top - height - 4 >= 8) {
        desiredTop = anchor.top - height - 4;
      }
      const pos = clampToViewport(desiredLeft, desiredTop, width, height, 8);
      menu.style.left = `${pos.left}px`;
      menu.style.top = `${pos.top}px`;
    };

    const onPointerDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (!menu.contains(target) && !triggerEl?.contains(target)) {
        if (target instanceof Element && target.classList.contains('modal-backdrop')) {
          let releaseTimer: number | undefined;
          let fallbackTimer: number | undefined;
          const clearTimers = () => {
            if (releaseTimer !== undefined) {
              window.clearTimeout(releaseTimer);
              releaseTimer = undefined;
            }
            if (fallbackTimer !== undefined) {
              window.clearTimeout(fallbackTimer);
              fallbackTimer = undefined;
            }
          };
          let onPointerEnd: (() => void) | undefined;
          const swallowBackdropClick = (clickEvent: MouseEvent) => {
            clickEvent.preventDefault();
            clickEvent.stopPropagation();
            clearTimers();
            if (onPointerEnd) {
              window.removeEventListener('pointerup', onPointerEnd, true);
              window.removeEventListener('pointercancel', onPointerEnd, true);
            }
          };
          const cleanupBackdropGuard = () => {
            clearTimers();
            window.removeEventListener('click', swallowBackdropClick, true);
            if (onPointerEnd) {
              window.removeEventListener('pointerup', onPointerEnd, true);
              window.removeEventListener('pointercancel', onPointerEnd, true);
            }
          };
          onPointerEnd = () => {
            if (onPointerEnd) {
              window.removeEventListener('pointerup', onPointerEnd, true);
              window.removeEventListener('pointercancel', onPointerEnd, true);
            }
            if (releaseTimer === undefined) {
              releaseTimer = window.setTimeout(cleanupBackdropGuard, 100);
            }
          };
          window.addEventListener('click', swallowBackdropClick, { capture: true, once: true });
          window.addEventListener('pointerup', onPointerEnd, { capture: true, once: true });
          window.addEventListener('pointercancel', onPointerEnd, { capture: true, once: true });
          fallbackTimer = window.setTimeout(cleanupBackdropGuard, 4000);
        }
        suppressFocusRestore = true;
        open = false;
      }
    };

    const onKeydown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        closeAndFocusTrigger();
      } else if (e.key === 'Tab') {
        e.preventDefault();
        closeAndFocusTrigger();
      }
    };

    const stopReposition = observeViewportReposition(place);
    let resizeObserver: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver(() => place());
      resizeObserver.observe(menu);
    }

    window.addEventListener('pointerdown', onPointerDown, true);
    window.addEventListener('keydown', onKeydown, true);

    return () => {
      if (menuEl === menu) menuEl = null;
      stopReposition();
      resizeObserver?.disconnect();
      window.removeEventListener('pointerdown', onPointerDown, true);
      window.removeEventListener('keydown', onKeydown, true);
    };
  };
</script>

<button
  {@attach trackTrigger}
  type="button"
  class={['action-menu-trigger', triggerClass]}
  aria-label={ariaLabel}
  title={title ?? ariaLabel}
  aria-haspopup="menu"
  aria-expanded={isOpen}
  aria-controls={isOpen ? menuId : undefined}
  disabled={disabled || !hasContent}
  data-testid={testid}
  onclick={toggle}
>
  {#if trigger}
    {@render trigger({ open: isOpen })}
  {:else}
    <span aria-hidden="true">⋯</span>
  {/if}
</button>

{#if isOpen}
  <div
    id={menuId}
    class={['action-menu-popover', menuClass]}
    role="menu"
    aria-label={ariaLabel}
    tabindex="-1"
    data-testid={menuTestid}
    {@attach portalToBody}
    {@attach portalFocus(() => triggerEl, { restoreFocus: () => !suppressFocusRestore })}
    {@attach positionAndDismiss}
  >
    {#each items as item, idx (item.id ?? idx)}
      {#if item.divider}
        <div class="action-menu-divider" role="separator"></div>
      {:else}
        <button
          type="button"
          role="menuitem"
          class={['action-menu-item', { 'is-danger': item.danger }, itemClass, item.class]}
          disabled={item.disabled}
          title={item.title}
          data-testid={item.testid}
          onclick={() => {
            if (item.disabled) return;
            closeAndFocusTrigger();
            item.onclick?.();
          }}
        >
          {#if item.icon}
            <Icon name={item.icon} size={15} />
          {/if}
          <span class="action-menu-label">{item.label}</span>
        </button>
      {/if}
    {/each}
    {#if children}
      {@render children({ close })}
    {/if}
  </div>
{/if}

<style>
  .action-menu-trigger {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-1-5);
    min-width: var(--btn-h);
    min-height: var(--btn-h);
    height: var(--btn-h);
    padding: 0 var(--spacing-2-5);
    background: var(--bg-elevated);
    border: 1px solid var(--border-control);
    border-radius: var(--radius-md);
    color: var(--fg-primary);
    font-family: inherit;
    font-size: var(--font-size-sm);
    font-weight: 600;
    line-height: 1;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background var(--transition-fast),
      color var(--transition-fast),
      border-color var(--transition-fast),
      box-shadow var(--transition-fast);
  }

  @media (hover: hover) {
    .action-menu-trigger:hover:not(:disabled) {
      background: var(--hover);
      border-color: var(--border-strong);
      color: var(--fg-primary);
    }
  }

  .action-menu-trigger[aria-expanded='true'] {
    background: var(--hover);
    border-color: var(--accent);
    color: var(--fg-primary);
  }

  .action-menu-trigger:focus-visible {
    outline: 2px solid transparent;
    border-color: var(--accent);
    box-shadow: var(--shadow-focus);
  }

  .action-menu-trigger:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .action-menu-popover {
    position: fixed;
    z-index: var(--z-popover);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-lg);
    padding: var(--spacing-1);
    min-width: 180px;
    max-width: min(320px, calc(100vw - 16px));
    max-height: calc(100dvh - 16px);
    overflow-y: auto;
    overscroll-behavior: contain;
    scrollbar-width: thin;
    scrollbar-color: var(--scrollbar-thumb) transparent;
  }

  .action-menu-popover:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .action-menu-item {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    width: 100%;
    min-height: 36px;
    padding: var(--spacing-1-5) var(--spacing-2-5);
    background: transparent;
    border: 0;
    border-radius: var(--radius-sm);
    color: var(--fg-primary);
    font-family: inherit;
    font-size: var(--font-size-sm);
    font-weight: 500;
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background var(--transition-fast),
      color var(--transition-fast);
  }

  @media (hover: hover) {
    .action-menu-item:hover:not(:disabled) {
      background: var(--hover);
      color: var(--fg-primary);
    }
  }

  .action-menu-item:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
    background: var(--hover);
  }

  .action-menu-item.is-danger {
    color: var(--danger);
  }

  @media (hover: hover) {
    .action-menu-item.is-danger:hover:not(:disabled) {
      background: var(--danger-soft);
      color: var(--danger);
    }
  }

  .action-menu-item.is-danger:focus-visible {
    outline-color: var(--danger);
    background: var(--danger-soft);
    color: var(--danger);
  }

  .action-menu-item:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .action-menu-label {
    flex: 1 1 auto;
    min-width: 0;
    overflow-wrap: anywhere;
    text-align: left;
  }

  .action-menu-divider {
    height: 1px;
    margin: var(--spacing-1) 0;
    background: var(--border);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .action-menu-trigger {
      min-width: 44px;
      min-height: 44px;
      touch-action: manipulation;
    }

    .action-menu-item {
      min-height: 44px;
      touch-action: manipulation;
    }
  }
</style>

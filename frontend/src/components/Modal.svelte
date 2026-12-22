<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../i18n';
  import Icon from '../lib/components/Icon.svelte';
  import { swipeToDismiss } from '../lib/gestures';
  import { motion } from '../lib/motion.svelte';
  import {
    acquireBodyScrollLock,
    getFocusableElements,
    isFocusableVisible,
    portalToBody,
    releaseBodyScrollLock
  } from '../lib/portal';
  import { trackVisualViewport } from '../lib/visualViewport';

  let {
    open: isOpen = false,
    title = '',
    maxWidth = '520px',
    class: className = '',
    ariaLabel = '',
    testid: dataTestid = '',
    closeDisabled = false,
    closeTitle = '',
    footerClass = '',
    onclose,
    children,
    footer
  }: {
    open: boolean;
    title: string;
    maxWidth?: string;
    class?: string;
    /** Overrides the accessible name when the visible `.modal-header` (and its `<h2>`) is hidden by a caller's stylesheet. */
    ariaLabel?: string;
    /** Optional `data-testid` on the container, for callers whose E2E specs target a specific dialog instance. */
    testid?: string;
    /** Крестик неактивен (идёт операция, которую нельзя прервать); причина — в `closeTitle`. */
    closeDisabled?: boolean;
    /** Подсказка неактивного крестика: почему окно сейчас не закрывается. */
    closeTitle?: string;
    footerClass?: string;
    onclose: () => void;
    children?: Snippet;
    footer?: Snippet;
  } = $props();

  // Уникальный id заголовка на экземпляр: в стеке модалей (подтверждение поверх другой
  // модали) общий id отдавал верхнему диалогу имя нижнего.
  const titleId = $props.id();

  const MODAL_SELECTOR = '.modal-backdrop > .modal-container[aria-modal="true"]';
  const EDITABLE_FIELD_SELECTOR = 'input, textarea, select, [contenteditable="true"]';
  const SWIPE_IGNORE_SELECTOR =
    'input, textarea, select, [contenteditable="true"], [role="slider"]';

  function topVisibleModal(): HTMLElement | undefined {
    return Array.from(document.querySelectorAll<HTMLElement>(MODAL_SELECTOR))
      .reverse()
      .find(
        (dialog) =>
          dialog.getClientRects().length > 0 && getComputedStyle(dialog).visibility === 'visible'
      );
  }

  function isEditableFocused(): boolean {
    const active = document.activeElement;
    return active instanceof Element && active.closest(EDITABLE_FIELD_SELECTOR) !== null;
  }

  let backdropEl: HTMLDivElement | null = null;
  let containerEl: HTMLDivElement | null = null;
  let headerEl: HTMLElement | null = null;
  let contentEl: HTMLDivElement | null = null;

  const modalBackdropLifecycle: Attachment<HTMLDivElement> = (backdropNode) => {
    backdropEl = backdropNode;
    acquireBodyScrollLock();
    return () => {
      if (backdropEl === backdropNode) {
        backdropEl = null;
      }
      releaseBodyScrollLock();
    };
  };

  // Телефон: лист тянут вниз за шапку (с ручкой) или за верх прокручиваемого контента
  const trackContainer: Attachment<HTMLDivElement> = (el) => {
    containerEl = el;
    return () => {
      if (containerEl === el) {
        containerEl = null;
      }
    };
  };

  const trackHeader: Attachment<HTMLElement> = (el) => {
    headerEl = el;
    return () => {
      if (headerEl === el) {
        headerEl = null;
      }
    };
  };

  const trackContent: Attachment<HTMLDivElement> = (el) => {
    contentEl = el;
    return () => {
      if (contentEl === el) {
        contentEl = null;
      }
    };
  };

  const applyMaxWidth: Attachment<HTMLDivElement> = (node) => {
    node.style.setProperty('--modal-max-w', maxWidth);
    return () => {
      node.style.removeProperty('--modal-max-w');
    };
  };

  function requestClose() {
    if (closeDisabled) return;
    onclose();
  }

  function handleBackdropClick(event: MouseEvent) {
    if (
      closeDisabled ||
      event.defaultPrevented ||
      event.target !== event.currentTarget ||
      topVisibleModal() !== containerEl
    ) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    requestClose();
  }

  function syncScrimProgress(progress: number) {
    if (!backdropEl) return;
    const opacity = Math.max(0.2, 1 - progress * 0.8);
    backdropEl.style.setProperty('--sheet-scrim-opacity', opacity.toFixed(3));
  }

  function resetBackdropDragState() {
    if (!backdropEl) return;
    backdropEl.removeAttribute('data-dragging');
    backdropEl.removeAttribute('data-dismissing');
    backdropEl.style.removeProperty('--sheet-scrim-opacity');
  }

  const sheetSwipe = swipeToDismiss({
    direction: 'down',
    onDismiss: requestClose,
    target: () => containerEl,
    handle: () => headerEl,
    scroller: () => contentEl,
    ignoreSelector: SWIPE_IGNORE_SELECTOR,
    animateDismiss: true,
    enabled: () =>
      !closeDisabled &&
      window.matchMedia('(max-width: 768px)').matches &&
      !backdropEl?.hasAttribute('data-keyboard-open') &&
      !isEditableFocused() &&
      topVisibleModal() === containerEl,
    onDragStart: () => {
      backdropEl?.removeAttribute('data-dismissing');
      backdropEl?.setAttribute('data-dragging', 'true');
    },
    onProgress: (progress) => {
      if (progress <= 0 && !backdropEl?.hasAttribute('data-dragging')) {
        backdropEl?.style.removeProperty('--sheet-scrim-opacity');
        return;
      }
      syncScrimProgress(progress);
    },
    onDragEnd: (outcome) => {
      backdropEl?.removeAttribute('data-dragging');
      if (outcome === 'dismiss' && !motion.reduced) {
        backdropEl?.setAttribute('data-dismissing', 'true');
      } else {
        resetBackdropDragState();
      }
    }
  });

  function findInitialFocusTarget(dialog: HTMLElement): HTMLElement | undefined {
    return Array.from(
      dialog.querySelectorAll<HTMLElement>('[data-initial-focus]:not([disabled])')
    ).find(isFocusableVisible);
  }

  // Диалог рендерится только внутри {#if isOpen}, поэтому вложения на его контейнере
  // начинают работу при открытии и снимаются при закрытии.

  // Начальный фокус при открытии и возврат фокуса на прежний элемент при закрытии.
  const manageFocus: Attachment<HTMLDivElement> = (dialog) => {
    // Native Fullscreen API paints only the fullscreened element's subtree
    // (e.g. .editor-cm-wrapper); a <Modal> always renders at its own call
    // site outside that subtree, so a dialog opened during fullscreen would
    // hold focus while being invisible on screen (G-71-29). Leave fullscreen
    // first so the dialog renders in normal document flow.
    if (document.fullscreenElement && typeof document.exitFullscreen === 'function') {
      document.exitFullscreen().catch(() => {});
    }
    const previouslyFocusedElement = document.activeElement as HTMLElement | null;
    const timerId = setTimeout(() => {
      if (!dialog.isConnected) return;
      const preferred = findInitialFocusTarget(dialog);
      if (preferred) {
        preferred.focus();
        return;
      }
      const focusables = getFocusableElements(dialog);
      if (focusables.length > 0) focusables[0].focus();
      else dialog.focus();
    }, 0);
    return () => {
      clearTimeout(timerId);
      // В очистке пропсы читаются со значениями до изменения, поэтому isOpen здесь всегда
      // true. Разметка диалога к этому моменту уже убрана: если фокус потерян (body или
      // отсоединённый узел), он возвращается на прежний элемент, пока тот в разметке.
      const active = document.activeElement;
      const focusLost = !active || active === document.body || !active.isConnected;
      if (focusLost && previouslyFocusedElement?.isConnected) {
        previouslyFocusedElement.focus({ preventScroll: true });
      }
    };
  };

  // Фокус вне диалога бывает и на body (элемент с фокусом убран из разметки при
  // перерисовке), и на вызвавшей кнопке (Tab/Escape пришёл раньше начального фокуса, который
  // ставится через setTimeout). Такой Tab/Escape не доходит до обработчика на самом диалоге.
  // Пока диалог открыт, он верхний и поверх него не открыто порталированное [role="menu"],
  // Tab возвращает фокус внутрь диалога, а Escape закрывает только верхний слой.
  const trapWindowTab: Attachment<HTMLDivElement> = (dialog) => {
    const onWindowKeydown = (event: KeyboardEvent) => {
      if (event.key !== 'Tab' || event.defaultPrevented) return;
      const active = document.activeElement;
      if (active instanceof Element && active.closest('[role="menu"]') !== null) return;
      if (dialog.contains(active) || topVisibleModal() !== dialog) return;
      event.preventDefault();
      const focusables = getFocusableElements(dialog);
      if (focusables.length === 0) dialog.focus();
      else if (event.shiftKey) focusables[focusables.length - 1].focus();
      else focusables[0].focus();
    };
    const onWindowEscape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || closeDisabled || event.defaultPrevented) return;
      if (topVisibleModal() !== dialog) return;
      const active = document.activeElement;
      if (active instanceof Element && active.closest('[role="menu"]') !== null) return;
      event.preventDefault();
      event.stopPropagation();
      requestClose();
    };
    window.addEventListener('keydown', onWindowKeydown, true);
    window.addEventListener('keydown', onWindowEscape);
    return () => {
      window.removeEventListener('keydown', onWindowKeydown, true);
      window.removeEventListener('keydown', onWindowEscape);
    };
  };

  // Перестройка содержимого может убрать элемент с фокусом (в диагностике «Повторить»
  // исчезает вместе с алертом ошибки): фокус уходит на body, и скринридер с клавиатурой
  // теряют место. Пока диалог открыт и он верхний, такой фокус возвращается на контейнер
  // (tabindex=-1): следующий Tab попадёт на первый элемент диалога.
  const refocusOnMutation: Attachment<HTMLDivElement> = (dialog) => {
    const observer = new MutationObserver(() => {
      const active = document.activeElement;
      if (active && active !== document.body) return;
      if (topVisibleModal() !== dialog) return;
      dialog.focus();
    });
    observer.observe(dialog, { childList: true, subtree: true });
    return () => observer.disconnect();
  };

  function handleKeydown(event: KeyboardEvent) {
    const dialog = event.currentTarget as HTMLElement;
    if (event.key === 'Escape') {
      if (!closeDisabled && !event.defaultPrevented && topVisibleModal() === dialog) {
        event.preventDefault();
        event.stopPropagation();
        requestClose();
      }
      return;
    }
    if (event.key === 'Tab' && !event.defaultPrevented) {
      const active = document.activeElement;
      if (active instanceof Element && active.closest('[role="menu"]') !== null) return;
      if (topVisibleModal() !== dialog) return;
      const focusables = getFocusableElements(dialog);
      if (focusables.length === 0) {
        event.preventDefault();
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      // Фокус вне списка обхода (контейнер, tabindex="-1", ставшая disabled кнопка) тоже
      // замыкается по кругу: штатный Tab увёл бы его за диалог, на страницу под бэкдропом.
      const outsideList = !focusables.includes(active as HTMLElement);
      if (outsideList || active === (event.shiftKey ? first : last)) {
        event.preventDefault();
        (event.shiftKey ? last : first).focus();
      }
    }
  }
</script>

{#if isOpen}
  <div
    class="modal-backdrop"
    role="presentation"
    {@attach portalToBody}
    {@attach modalBackdropLifecycle}
    {@attach trackVisualViewport}
    onclick={handleBackdropClick}
  >
    <div
      class={['modal-container', className]}
      {@attach trackContainer}
      {@attach applyMaxWidth}
      role="dialog"
      aria-modal="true"
      aria-label={ariaLabel || undefined}
      aria-labelledby={ariaLabel ? undefined : titleId}
      data-testid={dataTestid || undefined}
      data-close-disabled={closeDisabled ? 'true' : undefined}
      {@attach sheetSwipe}
      {@attach manageFocus}
      {@attach trapWindowTab}
      {@attach refocusOnMutation}
      onkeydown={handleKeydown}
      onclick={(e) => e.stopPropagation()}
      tabindex="-1"
    >
      <header class="modal-header" {@attach trackHeader}>
        <h2 id={titleId} class="modal-title">{title}</h2>
        <button
          type="button"
          class="modal-close-btn"
          onclick={requestClose}
          disabled={closeDisabled}
          aria-label={$t('app.close')}
          title={closeDisabled && closeTitle ? closeTitle : $t('app.close')}
        >
          <Icon name="close" size={16} />
        </button>
      </header>
      <div class="modal-content" {@attach trackContent}>
        {@render children?.()}
      </div>
      {#if footer}
        <footer class={['modal-footer', footerClass]}>
          {@render footer()}
        </footer>
      {/if}
    </div>
  </div>
{/if}

<style>
  .modal-backdrop {
    --sheet-scrim-opacity: 1;
    position: fixed;
    inset: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: var(--z-modal);
    padding: var(--spacing-6);
  }
  .modal-backdrop::before {
    content: '';
    position: absolute;
    inset: 0;
    background: var(--scrim);
    opacity: var(--sheet-scrim-opacity);
    pointer-events: none;
    animation: modal-backdrop-in var(--duration-fast) var(--ease-out);
    transition: opacity var(--duration-enter) var(--ease-out);
  }
  .modal-backdrop:global([data-dragging])::before {
    transition: none;
  }
  .modal-backdrop:global([data-dismissing])::before {
    opacity: 0;
    transition: opacity var(--duration-exit) var(--ease-out);
  }
  .modal-container {
    position: relative;
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-xl);
    width: 100%;
    max-width: var(--modal-max-w);
    max-height: 90vh;
    max-height: 90dvh;
    display: flex;
    flex-direction: column;
    overflow: hidden;
    animation: modal-in var(--duration-move) var(--ease-out);
  }
  .modal-header {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: var(--spacing-3-5) var(--spacing-5);
    border-bottom: 1px solid var(--border);
    background: linear-gradient(180deg, var(--surface-tint-faint), transparent);
  }
  .modal-title {
    font-size: var(--font-size-base);
    font-weight: 600;
    letter-spacing: 0.02em;
    margin: 0;
    color: var(--fg-primary);
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .modal-close-btn {
    flex-shrink: 0;
    background: transparent;
    border: 0;
    width: 28px;
    height: 28px;
    border-radius: var(--radius-sm);
    color: var(--fg-dim);
    cursor: pointer;
    touch-action: manipulation;
    display: grid;
    place-items: center;
    transition:
      background var(--transition-fast),
      color var(--transition-fast);
  }
  .modal-close-btn:disabled {
    cursor: not-allowed;
    opacity: 0.4;
  }
  @media (hover: hover) {
    .modal-close-btn:hover:not(:disabled) {
      background: var(--surface-tint);
      color: var(--fg-primary);
    }
  }
  .modal-content {
    flex: 1 1 auto;
    min-height: 0;
    padding: var(--spacing-5);
    overflow-y: auto;
    overscroll-behavior: contain;
    scroll-padding-block: var(--spacing-4);
    color: var(--fg-primary);
    font-size: var(--font-size-base);
  }
  .modal-footer {
    flex-shrink: 0;
    position: sticky;
    bottom: 0;
    z-index: var(--z-sticky);
    background: var(--bg-card);
    border-top: 1px solid var(--border);
    padding: var(--spacing-3-5) var(--spacing-5);
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: var(--spacing-3);
    flex-wrap: wrap;
  }

  /* Телефон: окно — нижний лист во всю ширину. Кнопки действий оказываются
     под большим пальцем, длинная форма прокручивается внутри листа, низ
     учитывает системную полосу жестов и высоту экранной клавиатуры */
  @media (max-width: 768px) {
    .modal-backdrop {
      align-items: flex-end;
      padding: max(var(--safe-top), var(--vv-offset-top)) 0 0;
    }
    .modal-backdrop:global([data-keyboard-open]) {
      padding-top: calc(var(--vv-offset-top) + var(--safe-top));
      padding-bottom: var(--vv-kb-inset);
    }
    .modal-container {
      width: 100%;
      max-width: none;
      max-height: 92vh;
      max-height: min(92dvh, calc(var(--vv-height) - var(--safe-top)));
      border-radius: var(--radius-xl) var(--radius-xl) 0 0;
      border-bottom: 0;
      animation-name: sheet-in;
    }
    .modal-header {
      position: relative;
      padding: var(--spacing-5) max(var(--spacing-2), var(--safe-right)) var(--spacing-2-5)
        max(var(--spacing-4), var(--safe-left));
      touch-action: none;
    }
    /* Ручка листа: подсказывает, что лист можно смахнуть вниз */
    .modal-header::before {
      content: '';
      position: absolute;
      top: var(--spacing-1-5);
      left: 50%;
      width: 36px;
      height: 4px;
      border-radius: var(--radius-full);
      background: var(--border-strong);
      transform: translateX(-50%);
      transition:
        transform var(--transition-fast),
        opacity var(--transition-fast),
        background-color var(--transition-fast);
    }
    .modal-backdrop:global([data-dragging]) .modal-header::before {
      background: var(--fg-dim);
      transform: translateX(-50%) scaleX(1.15);
    }
    .modal-backdrop:global([data-keyboard-open]) .modal-header::before,
    .modal-container[data-close-disabled] .modal-header::before {
      opacity: 0;
      transform: translateX(-50%) scaleX(0.75);
    }
    .modal-content {
      padding: var(--spacing-3-5) max(var(--spacing-4), var(--safe-right)) var(--spacing-5)
        max(var(--spacing-4), var(--safe-left));
    }
    .modal-container:not(:has(> .modal-footer)) > .modal-content {
      padding-bottom: calc(var(--spacing-5) + var(--safe-bottom));
    }
    .modal-footer {
      padding: var(--spacing-3-5) max(var(--spacing-4), var(--safe-right))
        calc(var(--spacing-3-5) + var(--safe-bottom)) max(var(--spacing-4), var(--safe-left));
    }
    .modal-backdrop:global([data-keyboard-open])
      .modal-container:not(:has(> .modal-footer))
      > .modal-content,
    .modal-backdrop:global([data-keyboard-open]) .modal-footer {
      padding-bottom: var(--spacing-3-5);
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .modal-close-btn {
      width: 44px;
      height: 44px;
    }
  }

  /* Только появление: закрытие мгновенное, чтобы фокус и следующий диалог
     не ждали уходящего окна. */
  @keyframes modal-backdrop-in {
    from {
      opacity: 0;
    }
  }
  @keyframes sheet-in {
    from {
      transform: translateY(24px);
      opacity: 0;
    }
  }
  @keyframes modal-in {
    from {
      opacity: 0;
      transform: translateY(10px) scale(0.98);
    }
  }
</style>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../i18n';
  import { swipeToDismiss } from '../lib/gestures';

  let {
    open: isOpen = false,
    title = '',
    maxWidth = '520px',
    class: className = '',
    ariaLabel = '',
    testid: dataTestid = '',
    closeDisabled = false,
    closeTitle = '',
    onclose,
    children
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
    onclose: () => void;
    children?: Snippet;
  } = $props();

  // Уникальный id заголовка на экземпляр: в стеке модалей (подтверждение поверх другой
  // модали) общий id отдавал верхнему диалогу имя нижнего.
  const titleId = $props.id();

  const MODAL_SELECTOR = '.modal-backdrop > .modal-container[aria-modal="true"]';

  function topVisibleModal(): HTMLElement | undefined {
    return Array.from(document.querySelectorAll<HTMLElement>(MODAL_SELECTOR))
      .reverse()
      .find(
        (dialog) =>
          dialog.getClientRects().length > 0 && getComputedStyle(dialog).visibility === 'visible'
      );
  }

  // Телефон: лист тянут вниз за шапку (с ручкой), чтобы закрыть
  let containerEl: HTMLDivElement | null = null;
  const trackContainer: Attachment<HTMLDivElement> = (el) => {
    containerEl = el;
    return () => {
      containerEl = null;
    };
  };
  function requestClose() {
    if (closeDisabled) return;
    onclose();
  }

  const sheetSwipe = swipeToDismiss({
    direction: 'down',
    onDismiss: requestClose,
    target: () => containerEl,
    enabled: () => !closeDisabled && window.matchMedia('(max-width: 768px)').matches
  });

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
      if (focusLost && previouslyFocusedElement?.isConnected) previouslyFocusedElement.focus();
    };
  };

  // Фокус вне диалога бывает и на body (элемент с фокусом убран из разметки при
  // перерисовке), и на вызвавшей кнопке (Tab пришёл раньше начального фокуса, который
  // ставится через setTimeout). Такой Tab не доходит до обработчика на самом диалоге и
  // увёл бы фокус на страницу под модалью. Пока диалог открыт и он верхний, Tab
  // возвращает фокус на первый элемент диалога, Shift+Tab ведёт на последний.
  const trapWindowTab: Attachment<HTMLDivElement> = (dialog) => {
    const onWindowKeydown = (event: KeyboardEvent) => {
      if (event.key !== 'Tab' || event.defaultPrevented) return;
      if (dialog.contains(document.activeElement) || topVisibleModal() !== dialog) return;
      event.preventDefault();
      const focusables = getFocusableElements(dialog);
      if (focusables.length === 0) dialog.focus();
      else if (event.shiftKey) focusables[focusables.length - 1].focus();
      else focusables[0].focus();
    };
    window.addEventListener('keydown', onWindowKeydown, true);
    return () => window.removeEventListener('keydown', onWindowKeydown, true);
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

  function getFocusableElements(dialog: HTMLElement): HTMLElement[] {
    const selectors = 'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])';
    // getClientRects() пуст для display:none (на самом элементе или предке) — callers
    // like the dat-drawer variant hide Modal's own header (and its close button) via
    // CSS in favor of a custom in-content header. .focus() on such an element is a
    // silent no-op, so it must be excluded here rather than merely deprioritized.
    // Проверка через offsetParent не годится: у position: fixed он null и у видимых.
    return Array.from(dialog.querySelectorAll<HTMLElement>(selectors)).filter(
      (el) => el.tabIndex >= 0 && !el.matches(':disabled') && el.getClientRects().length > 0
    );
  }

  function handleKeydown(event: KeyboardEvent) {
    if (event.key === 'Escape') {
      requestClose();
      return;
    }
    if (event.key === 'Tab' && !event.defaultPrevented) {
      const dialog = event.currentTarget as HTMLElement;
      const focusables = getFocusableElements(dialog);
      if (focusables.length === 0) {
        event.preventDefault();
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      const active = document.activeElement;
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
  <div class="modal-backdrop" role="presentation" onclick={requestClose}>
    <div
      class={['modal-container', className]}
      {@attach trackContainer}
      role="dialog"
      aria-modal="true"
      aria-label={ariaLabel || undefined}
      aria-labelledby={ariaLabel ? undefined : titleId}
      data-testid={dataTestid || undefined}
      {@attach manageFocus}
      {@attach trapWindowTab}
      {@attach refocusOnMutation}
      onkeydown={handleKeydown}
      onclick={(e) => e.stopPropagation()}
      style="max-width: {maxWidth};"
      tabindex="-1"
    >
      <header class="modal-header" {@attach sheetSwipe}>
        <h2 id={titleId} class="modal-title">{title}</h2>
        <button
          type="button"
          class="modal-close-btn"
          onclick={requestClose}
          disabled={closeDisabled}
          aria-label={$t('app.close')}
          title={closeDisabled && closeTitle ? closeTitle : $t('app.close')}
        >
          <svg
            xmlns="http://www.w3.org/2000/svg"
            width="16"
            height="16"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <line x1="18" y1="6" x2="6" y2="18" /><line x1="6" y1="6" x2="18" y2="18" />
          </svg>
        </button>
      </header>
      <div class="modal-content">
        {@render children?.()}
      </div>
    </div>
  </div>
{/if}

<style>
  .modal-backdrop {
    position: fixed;
    inset: 0;
    background: var(--scrim);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: var(--z-modal);
    padding: var(--spacing-6);
    animation: modal-backdrop-in var(--duration-fast) var(--ease-out);
  }
  .modal-container {
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-xl);
    width: 100%;
    max-width: 520px;
    max-height: 90vh;
    max-height: 90dvh;
    display: flex;
    flex-direction: column;
    overflow: hidden;
    animation: modal-in var(--duration-move) var(--ease-out);
  }
  .modal-header {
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
    padding: var(--spacing-5);
    overflow-y: auto;
    overscroll-behavior: contain;
    color: var(--fg-primary);
    font-size: var(--font-size-base);
  }

  /* Телефон: окно — нижний лист во всю ширину. Кнопки действий оказываются
     под большим пальцем, длинная форма прокручивается внутри листа, низ
     учитывает системную полосу жестов */
  @media (max-width: 768px) {
    .modal-backdrop {
      align-items: flex-end;
      padding: var(--safe-top) 0 0;
    }
    .modal-container {
      width: 100%;
      max-width: none !important;
      max-height: 92vh;
      max-height: 92dvh;
      border-radius: var(--radius-xl) var(--radius-xl) 0 0;
      border-bottom: 0;
      padding-bottom: var(--safe-bottom);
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
    }
    .modal-content {
      padding: var(--spacing-3-5) max(var(--spacing-4), var(--safe-right)) var(--spacing-5)
        max(var(--spacing-4), var(--safe-left));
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

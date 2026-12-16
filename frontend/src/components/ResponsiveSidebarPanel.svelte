<script lang="ts">
  import { onDestroy } from 'svelte';
  import { MediaQuery } from 'svelte/reactivity';
  import type { Attachment } from 'svelte/attachments';
  import { cubicIn, cubicOut } from 'svelte/easing';
  import {
    DURATION,
    fade,
    fly,
    motion,
    type EasingFunction,
    type TransitionConfig
  } from '../lib/motion.svelte';
  import { portalToBody } from '../lib/portal';
  import { t } from '../i18n';

  export interface ResponsiveSidebarProps {
    open?: boolean;
    side?: 'left' | 'right';
    storageKey?: string;
    defaultWidth?: number;
    minWidth?: number;
    maxWidth?: number;
    overlay?: boolean;
    onclose?: () => void;
    containerClass?: string;
    /** Заголовок шторки в режиме оверлея (рядом с кнопкой «Закрыть») */
    title?: string;
    children: import('svelte').Snippet;
    header?: import('svelte').Snippet;
  }

  let {
    open: show = $bindable(true),
    side = 'left',
    storageKey = 'editor_filetree_width',
    defaultWidth = 240,
    minWidth = 160,
    maxWidth = 450,
    overlay,
    onclose: onClose,
    containerClass = '',
    title,
    children,
    header
  }: ResponsiveSidebarProps = $props();

  const mediaNarrow = new MediaQuery('(max-width: 768px)');

  let isOverlay = $derived(overlay !== undefined ? overlay : mediaNarrow.current);

  // Длительность выезда и ухода шторки, мс (синхронизировано с --duration-enter)
  const SHEET_MOTION_MS = DURATION.enter;
  // Длительность берётся при каждом переходе через sheetFly и sheetFade. При смене режима уход
  // ветки оверлея видит уже новый isOverlay и длится 0: шторка и бэкдроп исчезают сразу и не
  // гаснут поверх колонки ПК. Колонка не анимируется вовсе (panel(false)).
  let sheetMotionMs = $derived(isOverlay && !motion.reduced ? SHEET_MOTION_MS : 0);
  // Шторка выезжает со своей стороны экрана
  let sheetOffset = $derived(side === 'left' ? '-100%' : '100%');

  // Svelte кеширует результат функции перехода на время жизни менеджера перехода, а у перехода
  // только на уход кеш переживает прерванный уход (шторку открыли снова, пока она уезжала):
  // ветка возобновляется вместе с менеджерами и хранит прежнюю длительность. Функция вместо
  // объекта кешируется как функция, и Svelte вызывает её при каждом выезде и уходе (в microtask
  // после обновления DOM), поэтому длительность и сторона читаются заново: после прерванного
  // закрытия действуют и смена режима, и выключенные анимации (G-142-4-WR01, D-15).
  function sheetFly(
    node: Element,
    p: { animated: boolean; easing: EasingFunction }
  ): () => TransitionConfig {
    return () =>
      fly(node, {
        x: sheetOffset,
        opacity: 1,
        duration: p.animated ? sheetMotionMs : 0,
        easing: p.easing
      });
  }

  function sheetFade(node: Element, p: { easing: EasingFunction }): () => TransitionConfig {
    return () => fade(node, { duration: sheetMotionMs, easing: p.easing });
  }

  let customWidth = $state<number | null>(null);
  let initialWidth = $derived.by(() => {
    try {
      if (typeof localStorage !== 'undefined') {
        const stored = Number(localStorage.getItem(storageKey));
        if (Number.isFinite(stored) && stored > 0) {
          return Math.max(minWidth, Math.min(maxWidth, stored));
        }
      }
    } catch {
      // localStorage may be restricted
    }
    return defaultWidth;
  });
  let panelWidth = $derived(customWidth ?? initialWidth);

  let isResizing = $state(false);
  let activeResizeCleanup: (() => void) | null = null;

  // Touch gesture tracking for swipe closing
  let touchStartX = 0;
  let touchStartY = 0;
  let touchCurrentX = 0;
  let touchCurrentY = 0;
  let isSwiping = false;

  let previousBodyOverflow: string | null = null;
  let bodyLocked = false;
  let previouslyFocusedElement: HTMLElement | null = null;

  function lockBodyScroll() {
    if (typeof document === 'undefined' || bodyLocked) return;
    previousBodyOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    bodyLocked = true;
  }

  function restoreBodyScroll() {
    if (typeof document === 'undefined' || !bodyLocked) return;
    document.body.style.overflow = previousBodyOverflow ?? '';
    previousBodyOverflow = null;
    bodyLocked = false;
  }

  function handleClose() {
    show = false;
    onClose?.();
  }

  // Поверхности диалогов, которым принадлежит Escape над шторкой
  const MODAL_SURFACES = '.modal-backdrop, .confirm-modal-backdrop';

  function handleKeydown(e: KeyboardEvent) {
    if (e.key !== 'Escape' || !isOverlay || !show) return;
    // Escape уже обработал другой слой
    if (e.defaultPrevented) return;
    // Путь события фиксируется при отправке. Svelte делегирует keydown на корень и document и
    // применяет закрытие модалки в microtask до вызова слушателя window; у Modal нет анимации
    // ухода, поэтому текущий DOM модалку уже не содержит, а путь события её помнит.
    const fromModal = e
      .composedPath()
      .some((node) => node instanceof Element && node.matches(MODAL_SURFACES));
    if (fromModal || document.querySelector(MODAL_SURFACES)) return;
    e.stopPropagation();
    e.preventDefault();
    handleClose();
  }

  function startResize(e: PointerEvent) {
    e.preventDefault();
    if (activeResizeCleanup) {
      activeResizeCleanup();
    }
    isResizing = true;
    const startX = e.clientX;
    const startWidth = panelWidth;

    function onMove(ev: PointerEvent) {
      const delta = ev.clientX - startX;
      const factor = side === 'right' ? -1 : 1;
      customWidth = Math.max(minWidth, Math.min(maxWidth, startWidth + delta * factor));
    }

    function onUp() {
      isResizing = false;
      try {
        localStorage.setItem(storageKey, String(panelWidth));
      } catch {
        // localStorage may be restricted
      }
      if (activeResizeCleanup) {
        activeResizeCleanup();
        activeResizeCleanup = null;
      }
    }

    activeResizeCleanup = () => {
      isResizing = false;
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', onUp);
    };

    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onUp);
  }

  function onTouchStart(e: TouchEvent) {
    if (!isOverlay) return;
    if (e.touches.length !== 1) return;
    touchStartX = e.touches[0].clientX;
    touchStartY = e.touches[0].clientY;
    touchCurrentX = touchStartX;
    touchCurrentY = touchStartY;
    isSwiping = true;
  }

  function onTouchMove(e: TouchEvent) {
    if (!isSwiping || !isOverlay) return;
    if (e.touches.length !== 1) return;
    touchCurrentX = e.touches[0].clientX;
    touchCurrentY = e.touches[0].clientY;
  }

  function onTouchEnd(e: TouchEvent) {
    if (!isSwiping || !isOverlay) return;
    isSwiping = false;
    if (e.changedTouches && e.changedTouches.length > 0) {
      touchCurrentX = e.changedTouches[0].clientX;
      touchCurrentY = e.changedTouches[0].clientY;
    }
    const dx = touchCurrentX - touchStartX;
    const dy = touchCurrentY - touchStartY;
    const absDx = Math.abs(dx);
    const absDy = Math.abs(dy);

    if (absDx >= 60 && absDx > 1.5 * absDy) {
      if (side === 'left' && dx <= -60) {
        handleClose();
      } else if (side === 'right' && dx >= 60) {
        handleClose();
      }
    }
  }

  // Панель шторки в разметке: от монтирования до конца анимации ухода. По ней возврат фокуса
  // отличает фокус внутри уходящей шторки от фокуса, который пользователь уже перенёс в другое место.
  // tabindex=-1 даёт панели принять фокус, когда в ней нет доступных элементов; колонке на ПК он
  // не ставится, и щелчок по пустому месту колонки фокус не переносит.
  let overlayPanelEl: HTMLElement | null = null;

  const trackOverlayPanel: Attachment<HTMLElement> = (node) => {
    overlayPanelEl = node;
    node.tabIndex = -1;
    return () => {
      if (overlayPanelEl === node) overlayPanelEl = null;
    };
  };

  // Блокировка прокрутки body и возврат фокуса, пока шторка открыта как оверлей. Вложение на
  // document перезапускается при смене isOverlay и show: ветки открытия и закрытия те же,
  // что были в $effect, а выход из оверлея возвращает фокус сразу, не дожидаясь ухода шторки.
  // Фокус возвращается, только если он потерян (body, убранный узел) или остался в оверлее
  // (шторка или бэкдроп, который получает фокус при нажатии мышью), и только на элемент, который
  // ещё в разметке: фокус в редакторе или другом месте не отнимается.
  const overlayLock: Attachment<Document> = () => {
    if (isOverlay && show) {
      lockBodyScroll();
      if (document.activeElement instanceof HTMLElement) {
        previouslyFocusedElement = document.activeElement;
      }
    } else {
      restoreBodyScroll();
      const target = previouslyFocusedElement;
      previouslyFocusedElement = null;
      const active = document.activeElement;
      const focusLost = !active || active === document.body || !active.isConnected;
      const overlayRoot = overlayPanelEl?.parentElement ?? overlayPanelEl;
      const inSheet = active !== null && overlayRoot?.contains(active) === true;
      if (target?.isConnected && (focusLost || inSheet)) target.focus();
    }

    return () => restoreBodyScroll();
  };

  const FOCUSABLE =
    'a[href], button, input:not([type="hidden"]), select, textarea, summary, [contenteditable="true"], [tabindex]';

  /** Видимые доступные элементы шторки в порядке разметки. */
  function focusablesIn(root: HTMLElement): HTMLElement[] {
    return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((el) => {
      if (el.tabIndex < 0) return false;
      if ((el as HTMLButtonElement).disabled) return false;
      if (el.closest('[inert], [aria-hidden="true"]')) return false;
      if (el.getClientRects().length === 0) return false;
      return getComputedStyle(el).visibility !== 'hidden';
    });
  }

  /** Шторка — верхняя модальная поверхность: открыта, не уходит, поверх неё нет диалога. */
  function isTopSheet(node: HTMLElement): boolean {
    return (
      isOverlay &&
      show &&
      node.isConnected &&
      !node.inert &&
      document.querySelector(MODAL_SURFACES) === null
    );
  }

  /** Фокус на первый доступный элемент шторки, без них — на саму панель. */
  function focusInto(node: HTMLElement): void {
    const first = focusablesIn(node)[0] ?? node;
    first.focus({ preventScroll: true });
  }

  // Удержание фокуса в открытой шторке (CFG-03, CFG-05): начальный фокус на первом видимом
  // элементе, цикл Tab и Shift+Tab, возврат фокуса, ушедшего наружу. Вложение читает show и
  // isOverlay: при повторном открытии во время ухода ветка возобновляется без нового монтирования,
  // и вложение перезапускается по смене show. Слушатели проверяют состояние при каждом событии:
  // уходящая шторка (inert), выход из оверлея и диалог поверх шторки клавиатуру не перехватывают;
  // после закрытия диалога шторка снова держит фокус. Вложение и trackOverlayPanel ставятся
  // только панели ветки оверлея (panel(true)), колонке на ПК — нет.
  const overlayFocus: Attachment<HTMLElement> = (node) => {
    if (!show || !isOverlay) return;

    let frame = 0;
    let tries = 0;
    // Начальный фокус после текущего события: клик или Enter по кнопке-переключателю уже
    // отработал, прежний фокус сохранён в overlayLock. Пока шторка возобновляется после
    // прерванного ухода, она ещё inert: попытка повторяется в следующих кадрах.
    const focusInitial = () => {
      frame = 0;
      if (!isTopSheet(node)) {
        if (node.isConnected && node.inert && show && isOverlay && tries++ < 10) {
          frame = requestAnimationFrame(focusInitial);
        }
        return;
      }
      if (!node.contains(document.activeElement)) focusInto(node);
    };
    const timerId = setTimeout(focusInitial, 0);

    const onKeydown = (e: KeyboardEvent) => {
      if (e.key !== 'Tab' || e.defaultPrevented || !isTopSheet(node)) return;
      const active = document.activeElement;
      const list = focusablesIn(node);
      if (list.length === 0) {
        e.preventDefault();
        node.focus({ preventScroll: true });
        return;
      }
      const first = list[0];
      const last = list[list.length - 1];
      let target: HTMLElement | null = null;
      if (!active || !node.contains(active)) {
        // фокус снаружи шторки (body, кнопка-переключатель): Tab ведёт к началу, Shift+Tab к концу
        target = e.shiftKey ? last : first;
      } else if (e.shiftKey ? active === first || active === node : active === last) {
        target = e.shiftKey ? last : first;
      } else if (!list.includes(active as HTMLElement)) {
        // фокус на элементе вне обхода (tabindex=-1): соседний по разметке, по кругу
        const following = list.filter(
          (el) => (active.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0
        );
        const preceding = list.filter(
          (el) => (active.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_PRECEDING) !== 0
        );
        target = e.shiftKey ? (preceding[preceding.length - 1] ?? last) : (following[0] ?? first);
      }
      if (target) {
        e.preventDefault();
        target.focus({ preventScroll: true });
      }
    };

    const onFocusIn = (e: FocusEvent) => {
      if (!isTopSheet(node)) return;
      const target = e.target;
      if (!(target instanceof Node)) return;
      // бэкдроп и сама шторка — часть оверлея
      if (node.contains(target) || node.parentElement?.contains(target)) return;
      // фокус в другом диалоге (aria-modal) не отнимается
      if (target instanceof Element && target.closest('[role="dialog"][aria-modal="true"]')) return;
      focusInto(node);
    };

    window.addEventListener('keydown', onKeydown, true);
    document.addEventListener('focusin', onFocusIn);
    return () => {
      clearTimeout(timerId);
      if (frame) cancelAnimationFrame(frame);
      window.removeEventListener('keydown', onKeydown, true);
      document.removeEventListener('focusin', onFocusIn);
    };
  };

  onDestroy(() => {
    if (activeResizeCleanup) {
      activeResizeCleanup();
      activeResizeCleanup = null;
    }
    restoreBodyScroll();
  });
</script>

<svelte:document {@attach overlayLock} />
<svelte:window onkeydown={handleKeydown} />

{#snippet panel(animated: boolean)}
  <div
    class={[
      'responsive-sidebar-panel file-tree-pane',
      containerClass,
      isOverlay && 'overlay',
      side === 'left' && 'side-left',
      side === 'right' && 'side-right'
    ]}
    role={isOverlay ? 'dialog' : undefined}
    aria-modal={isOverlay ? 'true' : undefined}
    aria-label={isOverlay ? (title ?? $t('editor.sidebar_panel')) : undefined}
    {@attach animated ? trackOverlayPanel : null}
    {@attach animated ? overlayFocus : null}
    ontouchstart={onTouchStart}
    ontouchmove={onTouchMove}
    ontouchend={onTouchEnd}
    ontouchcancel={() => {
      isSwiping = false;
    }}
    style={isOverlay ? undefined : `width: ${panelWidth}px;`}
    in:sheetFly={{ animated, easing: cubicOut }}
    out:sheetFly={{ animated, easing: cubicIn }}
  >
    {#if isOverlay}
      <div class="responsive-sidebar-overlay-header">
        {#if title}
          <span class="responsive-sidebar-title">{title}</span>
        {/if}
        <button
          type="button"
          class="responsive-sidebar-close"
          aria-label={$t('app.close')}
          title={$t('app.close')}
          onclick={handleClose}
        >
          <svg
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
            <line x1="18" y1="6" x2="6" y2="18"></line>
            <line x1="6" y1="6" x2="18" y2="18"></line>
          </svg>
        </button>
      </div>
    {/if}
    {#if header}
      <div class="responsive-sidebar-header">
        {@render header()}
      </div>
    {/if}
    {@render children()}
  </div>
{/snippet}

{#if show && isOverlay}
  <!-- Оверлей выносится в body: предок с transform/filter (анимация страницы) ломает position: fixed и слои -->
  <div class="responsive-sidebar-portal" {@attach portalToBody}>
    <button
      type="button"
      class="responsive-sidebar-backdrop file-tree-backdrop"
      aria-label={$t('app.close')}
      tabindex="-1"
      onclick={handleClose}
      in:sheetFade={{ easing: cubicOut }}
      out:sheetFade={{ easing: cubicIn }}
    ></button>
    {@render panel(true)}
  </div>
{:else if show}
  {#if side === 'right'}
    <button
      type="button"
      class={['editor-splitter splitter-right', isResizing && 'active']}
      aria-label={$t('editor.resize_sidebar')}
      tabindex="-1"
      onpointerdown={startResize}
    ></button>
  {/if}

  {@render panel(false)}

  {#if side === 'left'}
    <button
      type="button"
      class={['editor-splitter splitter-left', isResizing && 'active']}
      aria-label={$t('editor.resize_sidebar')}
      tabindex="-1"
      onpointerdown={startResize}
    ></button>
  {/if}
{/if}

<style>
  .responsive-sidebar-panel {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
    flex-shrink: 0;
    overflow: hidden;
    max-width: 42%;
    box-sizing: border-box;
  }

  .responsive-sidebar-portal {
    display: contents;
  }

  .responsive-sidebar-panel.overlay {
    position: fixed;
    top: 0;
    bottom: 0;
    z-index: var(--z-drawer);
    width: min(85vw, 320px);
    max-width: none;
    height: auto;
    padding-top: var(--safe-top);
    padding-bottom: var(--safe-bottom);
    overscroll-behavior: contain;
    background: var(--bg-card);
    border: none;
    box-shadow: var(--shadow-md);
  }

  .responsive-sidebar-panel.overlay.side-left {
    left: 0;
    right: auto;
    padding-left: max(var(--spacing-4), var(--safe-left));
    border-right: 1px solid var(--border);
    border-radius: 0 var(--radius-md) var(--radius-md) 0;
  }

  .responsive-sidebar-panel.overlay.side-right {
    right: 0;
    left: auto;
    padding-right: max(var(--spacing-4), var(--safe-right));
    border-left: 1px solid var(--border);
    border-radius: var(--radius-md) 0 0 var(--radius-md);
  }

  .responsive-sidebar-overlay-header {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    padding: var(--spacing-1) var(--spacing-1) var(--spacing-1) var(--spacing-3);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }

  .responsive-sidebar-title {
    flex: 1;
    min-width: 0;
    font-weight: 600;
    color: var(--fg-primary);
  }

  .responsive-sidebar-close {
    appearance: none;
    -webkit-appearance: none;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 44px;
    height: 44px;
    margin-left: auto;
    padding: 0;
    flex-shrink: 0;
    border: 0;
    background: transparent;
    color: var(--fg-secondary);
    border-radius: var(--radius-sm);
    cursor: pointer;
  }

  @media (hover: hover) {
    .responsive-sidebar-close:hover {
      background: var(--hover);
    }
  }

  .responsive-sidebar-close:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .responsive-sidebar-backdrop {
    appearance: none;
    -webkit-appearance: none;
    position: fixed;
    inset: 0;
    z-index: calc(var(--z-drawer) - 1);
    border: 0;
    padding: 0;
    margin: 0;
    background: var(--scrim);
    cursor: default;
  }

  .editor-splitter {
    appearance: none;
    -webkit-appearance: none;
    border: 0;
    padding: 0;
    margin: 0 var(--spacing-0-5);
    background: transparent;
    box-sizing: border-box;
    width: 10px;
    flex-shrink: 0;
    position: relative;
    z-index: 10;
    cursor: col-resize;
    touch-action: none;
  }

  .editor-splitter::before {
    content: '';
    position: absolute;
    inset: 0 auto;
    left: 50%;
    transform: translateX(-50%);
    width: 1px;
    height: 100%;
    background: var(--border);
    border-radius: var(--radius-xs);
    transition:
      width var(--transition-fast),
      background var(--transition-fast);
  }

  .editor-splitter:hover::before,
  .editor-splitter:active::before,
  .editor-splitter.active::before {
    width: 2px;
    background: var(--accent);
  }

  .editor-splitter:focus-visible::before {
    background: var(--accent);
    width: 2px;
  }

  /* Шторку и бэкдроп гасит motion.reduced в скрипте; здесь — переходы сплиттера (D-15) */
  @media (prefers-reduced-motion: reduce) {
    .editor-splitter::before {
      transition: none;
    }
  }

  :global(:root[data-motion='reduced']) .editor-splitter::before {
    transition: none;
  }
</style>

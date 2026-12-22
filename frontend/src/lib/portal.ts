import type { Attachment } from 'svelte/attachments';

const managedFocusNodes = new WeakSet<HTMLElement>();

let bodyScrollLockCount = 0;
let lockedScrollY = 0;

/**
 * Регистрирует DOM-узел с собственным контролем фокуса (например, Modal),
 * исключая повторный возврат фокуса в cleanup-фазе portalToBody.
 */
export function registerManagedFocus(node: HTMLElement): () => void {
  managedFocusNodes.add(node);
  return () => {
    managedFocusNodes.delete(node);
  };
}

/**
 * Стековая блокировка прокрутки документа через класс body.drawer-locked.
 * Сохраняет текущую позицию прокрутки на первом слое и увеличивает счётчик.
 */
export function acquireBodyScrollLock(): void {
  if (typeof document === 'undefined') return;
  if (bodyScrollLockCount === 0) {
    lockedScrollY = typeof window !== 'undefined' ? window.scrollY : 0;
    document.body.style.top = `-${lockedScrollY}px`;
    document.body.classList.add('drawer-locked');
  }
  bodyScrollLockCount += 1;
}

/**
 * Сбрасывает сохранённую вертикальную позицию прокрутки при смене страницы
 * под открытым модальным слоем или мобильным меню.
 */
export function resetBodyScrollLockPosition(): void {
  lockedScrollY = 0;
  if (typeof document !== 'undefined' && bodyScrollLockCount > 0) {
    document.body.style.top = '0px';
  }
}

/**
 * Освобождает один уровень стековой блокировки прокрутки документа.
 * Снимает body.drawer-locked и восстанавливает scrollY строго при возврате счётчика к 0.
 */
export function releaseBodyScrollLock(): void {
  if (typeof document === 'undefined' || bodyScrollLockCount === 0) return;
  bodyScrollLockCount -= 1;
  if (bodyScrollLockCount === 0) {
    const restoreY = lockedScrollY;
    lockedScrollY = 0;
    document.body.classList.remove('drawer-locked');
    document.body.style.top = '';
    if (typeof window !== 'undefined') {
      window.scrollTo(0, restoreY);
    }
  }
}

export const FOCUSABLE_SELECTOR =
  'button, [href], input:not([type="hidden"]), select, textarea, summary, [contenteditable="true"], [tabindex]:not([tabindex="-1"])';

/**
 * Проверяет, скрыт ли элемент в теле свёрнутого <details:not([open])>.
 * Первый прямой дочерний <summary> закрытого <details> остаётся видимым заголовком и не исключается.
 */
export function isInsideClosedDetails(el: Element): boolean {
  let cur: Element | null = el;
  while (cur) {
    const parent: Element | null = cur.parentElement;
    if (parent instanceof HTMLDetailsElement && !parent.open) {
      const firstSummary = Array.from(parent.children).find((c) => c.tagName === 'SUMMARY');
      if (cur !== firstSummary) return true;
    }
    cur = parent;
  }
  return false;
}

export function isFocusableVisible(el: HTMLElement): boolean {
  if (el.tabIndex < 0) return false;
  if (el.matches(':disabled') || (el as HTMLButtonElement).disabled) return false;
  if (el.getAttribute('aria-disabled') === 'true') return false;
  if (el.closest('[inert], [aria-hidden="true"]')) return false;
  if (isInsideClosedDetails(el)) return false;
  if (el.getClientRects().length === 0) return false;
  return typeof window === 'undefined' || getComputedStyle(el).visibility !== 'hidden';
}

export function getFocusableElements(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    isFocusableVisible
  );
}

/**
 * Переносит живой DOM-узел в document.body, выводя его из локальных контекстов
 * наложения и overflow-контейнеров, и удаляет узел при размонтировании.
 * Если внутри узла находился фокус (и узел не управляется отдельным portalFocus),
 * возвращает фокус на предыдущий активный элемент вместо сброса на document.body.
 */
export const portalToBody: Attachment<HTMLElement> = (node) => {
  if (typeof document === 'undefined') return;
  const previousActive =
    document.activeElement instanceof HTMLElement ? document.activeElement : null;
  document.body.appendChild(node);
  return () => {
    const hadFocus = !managedFocusNodes.has(node) && node.contains(document.activeElement);
    node.remove();
    if (
      hadFocus &&
      (document.activeElement === document.body || !document.activeElement) &&
      previousActive?.isConnected
    ) {
      previousActive.focus({ preventScroll: true });
    }
  };
};

/**
 * Управляет клавиатурным фокусом порталируемого меню или диалога:
 * - синхронно запоминает элемент-триггер в момент открытия;
 * - переводит начальный фокус на первый интерактивный элемент внутри слоя (или сам слой);
 * - для role="menu" поддерживает циклическую навигацию клавишами ArrowDown/ArrowUp/Home/End;
 * - при закрытии возвращает фокус на триггер, не перехватывая фокус у открывшихся модалок.
 */
export function portalFocus(
  getTrigger?: () => HTMLElement | null | undefined,
  options?: { initialFocus?: 'first' | 'container'; restoreFocus?: () => boolean }
): Attachment<HTMLElement> {
  return (node) => {
    if (typeof document === 'undefined') return;
    managedFocusNodes.add(node);
    const triggerEl =
      getTrigger?.() ??
      (document.activeElement instanceof HTMLElement ? document.activeElement : null);

    const raf = requestAnimationFrame(() => {
      if (!node.isConnected) return;
      if (options?.initialFocus === 'container') {
        if (!node.hasAttribute('tabindex')) {
          node.setAttribute('tabindex', '-1');
        }
        node.focus({ preventScroll: true });
        return;
      }
      const first = getFocusableElements(node)[0];
      if (first) {
        first.focus({ preventScroll: true });
      } else {
        if (!node.hasAttribute('tabindex')) {
          node.setAttribute('tabindex', '-1');
        }
        node.focus({ preventScroll: true });
      }
    });

    const isMenu = node.getAttribute('role') === 'menu';
    const onKeyDown = (event: KeyboardEvent) => {
      if (
        event.key !== 'ArrowDown' &&
        event.key !== 'ArrowUp' &&
        event.key !== 'Home' &&
        event.key !== 'End'
      ) {
        return;
      }
      const items = Array.from(
        node.querySelectorAll<HTMLElement>(
          '[role^="menuitem"]:not(:disabled):not([aria-disabled="true"])'
        )
      ).filter(isFocusableVisible);
      if (items.length === 0) return;
      event.preventDefault();
      const currentIdx = items.indexOf(document.activeElement as HTMLElement);
      let nextIdx = 0;
      if (event.key === 'Home') {
        nextIdx = 0;
      } else if (event.key === 'End') {
        nextIdx = items.length - 1;
      } else if (event.key === 'ArrowDown') {
        nextIdx = currentIdx < 0 ? 0 : (currentIdx + 1) % items.length;
      } else {
        nextIdx = currentIdx <= 0 ? items.length - 1 : currentIdx - 1;
      }
      items[nextIdx]?.focus({ preventScroll: true });
    };

    if (isMenu) {
      node.addEventListener('keydown', onKeyDown);
    }

    return () => {
      managedFocusNodes.delete(node);
      cancelAnimationFrame(raf);
      if (isMenu) {
        node.removeEventListener('keydown', onKeyDown);
      }
      if (options?.restoreFocus && !options.restoreFocus()) return;
      const active = document.activeElement;
      const focusLost =
        !active || active === document.body || !active.isConnected || node.contains(active);
      if (focusLost && triggerEl?.isConnected) {
        triggerEl.focus({ preventScroll: true });
      }
    };
  };
}

/**
 * Подписывается на пассивные события прокрутки (capture) и изменения размера окна,
 * коалеся пересчёт позиции не чаще одного requestAnimationFrame за кадр.
 * Немедленно вызывает place() при подключении и отменяет отложенный кадр при очистке.
 */
export function observeViewportReposition(place: () => void): () => void {
  place();
  if (typeof window === 'undefined') {
    return () => {};
  }

  let raf = 0;
  const schedule = () => {
    if (raf) return;
    raf = requestAnimationFrame(() => {
      raf = 0;
      place();
    });
  };

  window.addEventListener('scroll', schedule, { capture: true, passive: true });
  window.addEventListener('resize', schedule, { passive: true });

  return () => {
    window.removeEventListener('scroll', schedule, { capture: true });
    window.removeEventListener('resize', schedule);
    if (raf) {
      cancelAnimationFrame(raf);
      raf = 0;
    }
  };
}

/**
 * Зажимает координаты всплывающего слоя в пределах вьюпорта с отступом margin (по умолчанию 8px).
 * Если слой шире/выше вьюпорта, прижимает к минимальному отступу margin.
 */
export function clampToViewport(
  x: number,
  y: number,
  width: number,
  height: number,
  margin = 8
): { left: number; top: number } {
  if (typeof window === 'undefined') {
    return { left: Math.max(margin, x), top: Math.max(margin, y) };
  }
  const maxLeft = Math.max(margin, window.innerWidth - width - margin);
  const maxTop = Math.max(margin, window.innerHeight - height - margin);
  return {
    left: Math.min(Math.max(margin, x), maxLeft),
    top: Math.min(Math.max(margin, y), maxTop)
  };
}

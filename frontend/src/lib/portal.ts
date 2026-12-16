import type { Attachment } from 'svelte/attachments';

/**
 * Переносит живой DOM-узел в document.body, выводя его из локальных контекстов
 * наложения и overflow-контейнеров, и удаляет узел при размонтировании.
 */
export const portalToBody: Attachment<HTMLElement> = (node) => {
  if (typeof document === 'undefined') return;
  document.body.appendChild(node);
  return () => {
    node.remove();
  };
};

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

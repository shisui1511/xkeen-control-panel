import type { Attachment } from 'svelte/attachments';
import { DURATION, motion } from './motion.svelte';

// Жесты для сенсорных экранов. Всё — через Touch Events без библиотек;
// мышь и перо не участвуют (жесты только для пальца). Вертикальная прокрутка
// страницы не блокируется: { passive: false } touchmove подключается только на время
// активного касания, а запись transform/paint коалесится через requestAnimationFrame.

const SVG_NS = 'http://www.w3.org/2000/svg';

interface SwipeOptions {
  /** Направление закрытия: вниз (лист) или влево (меню, строка). */
  direction: 'down' | 'left';
  onDismiss: () => void;
  /** Элемент, который двигается вслед за пальцем; по умолчанию — сам узел. */
  target?: () => HTMLElement | null;
  /** Область шапки/ручки, за которую жест работает при любом scrollTop контента. */
  handle?: () => HTMLElement | null;
  /** Порог в пикселях; по умолчанию 80. */
  threshold?: number;
  /** Включено ли (например, только на телефоне). */
  enabled?: () => boolean;
  /** Для «вниз»: вне handle жест начинается только если содержимое прокручено к началу. */
  scroller?: () => HTMLElement | null;
  /** Исключить старт жеста вне handle на элементах по селектору (поля ввода, ползунки). */
  ignoreSelector?: string;
  /** Плавно доводить элемент за край (DURATION.exit) перед onDismiss при !motion.reduced. */
  animateDismiss?: boolean;
  /** Начало активного перетаскивания после прохождения мёртвой зоны. */
  onDragStart?: () => void;
  /** Прогресс стягивания [0..1] и смещение в px на каждом кадре rAF. */
  onProgress?: (progress: number, offsetPx: number) => void;
  /** Завершение жеста: коммит закрытия или отмена с возвратом. */
  onDragEnd?: (outcome: 'dismiss' | 'cancel') => void;
}

function hasScrolledContent(
  startTarget: EventTarget | null,
  boundary: HTMLElement,
  mainScroller: HTMLElement | null
): boolean {
  if (mainScroller && mainScroller.scrollTop > 0) return true;
  let cur = startTarget instanceof HTMLElement ? startTarget : null;
  while (cur && boundary.contains(cur) && cur !== boundary) {
    if (cur.scrollTop > 0 && cur.scrollHeight > cur.clientHeight + 1) {
      const oy = getComputedStyle(cur).overflowY;
      if (oy === 'auto' || oy === 'scroll' || oy === 'overlay') return true;
    }
    cur = cur.parentElement;
  }
  return false;
}

/**
 * Свайп-закрытие: элемент едет за пальцем, после порога (или быстрого броска)
 * вызывается onDismiss, иначе (а также при реверсе или touchcancel) возвращается на место.
 */
export function swipeToDismiss(opts: SwipeOptions): Attachment<HTMLElement> {
  return (node) => {
    const threshold = opts.threshold ?? 80;
    let startX = 0;
    let startY = 0;
    let lastAlong = 0;
    let lastMoveT = 0;
    let instantVelocity = 0;
    let dragOriginAlong = 0;
    let startedInHandle = false;
    let tracking = false;
    let engaged = false;
    let offset = 0;
    let moveRaf = 0;
    let snapTimer: ReturnType<typeof setTimeout> | null = null;
    let dismissTimer: ReturnType<typeof setTimeout> | null = null;
    let activeBound = false;
    let touchedEl: HTMLElement | null = null;
    const moving = () => opts.target?.() ?? node;

    function cancelMoveRaf() {
      if (moveRaf) {
        cancelAnimationFrame(moveRaf);
        moveRaf = 0;
      }
    }

    function clearSnapTimer() {
      if (snapTimer !== null) {
        clearTimeout(snapTimer);
        snapTimer = null;
      }
    }

    function clearDismissTimer() {
      if (dismissTimer !== null) {
        clearTimeout(dismissTimer);
        dismissTimer = null;
      }
    }

    function applyTransform() {
      moveRaf = 0;
      if (!tracking || !engaged) return;
      const el = moving();
      touchedEl = el;
      el.style.transition = 'none';
      el.style.transform =
        opts.direction === 'down' ? `translateY(${offset}px)` : `translateX(${-offset}px)`;
      const size = opts.direction === 'down' ? el.offsetHeight : el.offsetWidth;
      const span = Math.max(threshold * 2, size * 0.65);
      const progress = span > 0 ? Math.max(0, Math.min(1, offset / span)) : 0;
      opts.onProgress?.(progress, offset);
    }

    function scheduleTransform() {
      if (moveRaf) return;
      moveRaf = requestAnimationFrame(applyTransform);
    }

    // Не дотянули до порога, развернули жест или ОС прервала ввод — возврат на место
    function snapBack() {
      clearSnapTimer();
      clearDismissTimer();
      const el = moving();
      touchedEl = el;
      opts.onDragEnd?.('cancel');
      opts.onProgress?.(0, 0);
      if (motion.reduced) {
        el.style.transition = '';
        el.style.transform = '';
        return;
      }
      el.style.transition = `transform var(--duration-enter) var(--ease-out)`;
      el.style.transform = '';
      snapTimer = setTimeout(() => {
        snapTimer = null;
        el.style.transition = '';
      }, DURATION.enter + 20);
    }

    function detachActive() {
      if (!activeBound) return;
      activeBound = false;
      node.removeEventListener('touchmove', onMove);
      node.removeEventListener('touchend', onEnd);
      node.removeEventListener('touchcancel', onCancel);
    }

    function attachActive() {
      if (activeBound) return;
      activeBound = true;
      node.addEventListener('touchmove', onMove, { passive: false });
      node.addEventListener('touchend', onEnd, { passive: true });
      node.addEventListener('touchcancel', onCancel, { passive: true });
    }

    function onStart(e: TouchEvent) {
      if (e.touches.length !== 1 || dismissTimer !== null || (opts.enabled && !opts.enabled())) {
        return;
      }
      const handleEl = opts.handle?.() ?? null;
      startedInHandle = Boolean(
        handleEl && e.target instanceof Node && handleEl.contains(e.target)
      );
      if (!startedInHandle) {
        if (
          opts.ignoreSelector &&
          e.target instanceof Element &&
          e.target.closest(opts.ignoreSelector)
        ) {
          return;
        }
        if (
          opts.direction === 'down' &&
          hasScrolledContent(e.target, node, opts.scroller?.() ?? null)
        ) {
          return;
        }
      }
      clearSnapTimer();
      cancelMoveRaf();
      const t = e.touches[0];
      startX = t.clientX;
      startY = t.clientY;
      lastAlong = 0;
      lastMoveT = performance.now();
      instantVelocity = 0;
      dragOriginAlong = 0;
      tracking = true;
      engaged = false;
      offset = 0;
      attachActive();
    }

    function onMove(e: TouchEvent) {
      if (!tracking || e.touches.length !== 1) return;
      const t = e.touches[0];
      const dx = t.clientX - startX;
      const dy = t.clientY - startY;
      const along = opts.direction === 'down' ? dy : -dx;
      const across = opts.direction === 'down' ? Math.abs(dx) : Math.abs(dy);
      const now = performance.now();
      const dt = now - lastMoveT;
      if (dt > 0) {
        const inst = (along - lastAlong) / dt;
        instantVelocity = engaged ? instantVelocity * 0.35 + inst * 0.65 : inst;
        lastAlong = along;
        lastMoveT = now;
      }
      if (!engaged) {
        if (Math.abs(dx) < 8 && Math.abs(dy) < 8) return;
        if (across > Math.abs(along)) {
          tracking = false;
          detachActive();
          return;
        }
        if (along <= 0) {
          if (!startedInHandle) {
            tracking = false;
            detachActive();
          }
          return;
        }
        if (
          !startedInHandle &&
          opts.direction === 'down' &&
          hasScrolledContent(e.target, node, opts.scroller?.() ?? null)
        ) {
          tracking = false;
          detachActive();
          return;
        }
        engaged = true;
        dragOriginAlong = Math.min(along, 8);
        opts.onDragStart?.();
      }
      offset = Math.max(0, along - dragOriginAlong);
      if (e.cancelable) e.preventDefault();
      scheduleTransform();
    }

    function onCancel() {
      detachActive();
      cancelMoveRaf();
      if (!tracking) return;
      tracking = false;
      if (!engaged) return;
      engaged = false;
      snapBack();
    }

    function onEnd() {
      detachActive();
      cancelMoveRaf();
      if (!tracking) return;
      tracking = false;
      if (!engaged) return;
      engaged = false;
      const stale = performance.now() - lastMoveT > 90;
      const effectiveVelocity = stale ? 0 : instantVelocity;
      const reversed = effectiveVelocity < -0.2;
      const shouldDismiss =
        !reversed && (offset >= threshold || (effectiveVelocity > 0.6 && offset >= 24));
      if (!shouldDismiss) {
        snapBack();
        return;
      }
      const el = moving();
      touchedEl = el;
      if (motion.reduced || !opts.animateDismiss) {
        el.style.transition = '';
        el.style.transform = '';
        opts.onDragEnd?.('dismiss');
        opts.onDismiss();
        queueMicrotask(() => {
          if (el.isConnected) {
            opts.onProgress?.(0, 0);
          }
        });
        return;
      }
      opts.onDragEnd?.('dismiss');
      const size = opts.direction === 'down' ? el.offsetHeight : el.offsetWidth;
      const exitSpan = Math.max(offset + 48, size || threshold * 2);
      el.style.transition = `transform var(--duration-exit) var(--ease-out)`;
      el.style.transform =
        opts.direction === 'down' ? `translateY(${exitSpan}px)` : `translateX(${-exitSpan}px)`;
      clearDismissTimer();
      dismissTimer = setTimeout(() => {
        dismissTimer = null;
        opts.onDismiss();
        queueMicrotask(() => {
          if (el.isConnected) {
            snapBack();
          } else {
            el.style.transition = '';
            el.style.transform = '';
          }
        });
      }, DURATION.exit);
    }

    node.addEventListener('touchstart', onStart, { passive: true });
    return () => {
      const hadPending = snapTimer !== null || dismissTimer !== null;
      node.removeEventListener('touchstart', onStart);
      detachActive();
      cancelMoveRaf();
      clearSnapTimer();
      clearDismissTimer();
      if (engaged || hadPending) {
        const el = touchedEl ?? moving();
        el.style.transform = '';
        el.style.transition = '';
      }
      touchedEl = null;
    };
  };
}

function createRefreshIcon(): SVGSVGElement {
  const svg = document.createElementNS(SVG_NS, 'svg');
  svg.setAttribute('width', '20');
  svg.setAttribute('height', '20');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '2.2');
  svg.setAttribute('aria-hidden', 'true');

  const path = document.createElementNS(SVG_NS, 'path');
  path.setAttribute('d', 'M21 12a9 9 0 1 1-3-6.7L21 8M21 3v5h-5');
  svg.appendChild(path);
  return svg;
}

/**
 * Обновление потягиванием вниз от начала страницы (как в мобильных
 * приложениях). Индикатор — круглая метка под шапкой, её поворот показывает,
 * сколько осталось до порога. Работает только с пальцем и только когда
 * окно прокручено к самому верху.
 */
export function pullToRefresh(
  onRefresh: () => Promise<unknown> | unknown
): Attachment<HTMLElement> {
  return (node) => {
    const THRESHOLD = 72;
    const MAX = 110;
    let startY = 0;
    let pulling = false;
    let dist = 0;
    let busy = false;
    let paintRaf = 0;
    let activeBound = false;

    const ind = document.createElement('div');
    ind.className = 'ptr-indicator';
    ind.setAttribute('aria-hidden', 'true');
    ind.appendChild(createRefreshIcon());
    document.body.appendChild(ind);

    function cancelPaintRaf() {
      if (paintRaf) {
        cancelAnimationFrame(paintRaf);
        paintRaf = 0;
      }
    }

    function paint() {
      paintRaf = 0;
      const p = Math.min(1, dist / THRESHOLD);
      ind.style.opacity = String(p);
      ind.style.transform = `translate(-50%, ${Math.min(dist, MAX) * 0.6}px) rotate(${p * 270}deg)`;
      ind.classList.toggle('is-armed', dist >= THRESHOLD);
    }

    function schedulePaint() {
      if (paintRaf) return;
      paintRaf = requestAnimationFrame(paint);
    }

    function detachActive() {
      if (!activeBound) return;
      activeBound = false;
      node.removeEventListener('touchmove', onMove);
      node.removeEventListener('touchend', onEnd);
      node.removeEventListener('touchcancel', onEnd);
    }

    function attachActive() {
      if (activeBound) return;
      activeBound = true;
      node.addEventListener('touchmove', onMove, { passive: false });
      node.addEventListener('touchend', onEnd, { passive: true });
      node.addEventListener('touchcancel', onEnd, { passive: true });
    }

    function onStart(e: TouchEvent) {
      if (busy || e.touches.length !== 1 || window.scrollY > 0) return;
      if (!window.matchMedia('(max-width: 768px)').matches) return;
      const target = e.target as HTMLElement | null;
      if (target?.closest('input, textarea, select, [contenteditable], .cm-editor')) return;
      startY = e.touches[0].clientY;
      pulling = true;
      dist = 0;
      attachActive();
    }

    function onMove(e: TouchEvent) {
      if (!pulling) return;
      const dy = e.touches[0].clientY - startY;
      if (dy <= 0 || window.scrollY > 0) {
        pulling = dy > -4;
        dist = 0;
        schedulePaint();
        if (!pulling) detachActive();
        return;
      }
      // Сопротивление: чем дальше тянут, тем медленнее едет метка
      dist = dy * 0.55;
      if (e.cancelable) e.preventDefault();
      schedulePaint();
    }

    async function onEnd() {
      detachActive();
      cancelPaintRaf();
      if (!pulling) return;
      pulling = false;
      if (dist >= THRESHOLD) {
        busy = true;
        ind.classList.add('is-spinning');
        ind.style.transform = `translate(-50%, ${THRESHOLD * 0.6}px)`;
        try {
          await onRefresh();
        } finally {
          busy = false;
          ind.classList.remove('is-spinning', 'is-armed');
          dist = 0;
          paint();
        }
      } else {
        dist = 0;
        paint();
      }
    }

    node.addEventListener('touchstart', onStart, { passive: true });
    paint();
    return () => {
      node.removeEventListener('touchstart', onStart);
      detachActive();
      cancelPaintRaf();
      ind.remove();
    };
  };
}

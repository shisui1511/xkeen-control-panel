import { prefersReducedMotion } from 'svelte/motion';
import type { Attachment } from 'svelte/attachments';
import {
  fade as svelteFade,
  fly as svelteFly,
  scale as svelteScale,
  slide as svelteSlide,
  type EasingFunction,
  type FadeParams,
  type FlyParams,
  type ScaleParams,
  type SlideParams,
  type TransitionConfig
} from 'svelte/transition';
import { flip as svelteFlip, type AnimationConfig, type FlipParams } from 'svelte/animate';
import { cubicOut } from 'svelte/easing';

export type { EasingFunction, FadeParams, FlyParams, ScaleParams, SlideParams, TransitionConfig };

// Движение в панели. Анимации гасятся по двум причинам: системная настройка
// prefers-reduced-motion и переключатель «Анимации» в настройках (localStorage
// 'animations' = 'false'). CSS-анимации гасит атрибут data-motion="reduced" на <html>
// (правила в styles/tokens.css; первый кадр ставит public/theme-init.js). Переходы Svelte
// идут через Web Animations API и CSS-правила не видят, поэтому их обёртки ниже сами
// обнуляют длительность.

const STORAGE_KEY = 'animations';

function readDisabled(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === 'false';
  } catch {
    return false;
  }
}

let disabledBySetting = $state(readDisabled());

export const motion = {
  /** true — анимации выключены настройкой или системой. Реактивно. */
  get reduced(): boolean {
    return disabledBySetting || prefersReducedMotion.current;
  },
  get enabledBySetting(): boolean {
    return !disabledBySetting;
  }
};

function applyAttribute() {
  if (typeof document === 'undefined') return;
  const root = document.documentElement;
  const hasReduced = root.getAttribute('data-motion') === 'reduced';
  if (disabledBySetting) {
    if (!hasReduced) root.setAttribute('data-motion', 'reduced');
  } else if (hasReduced) {
    root.removeAttribute('data-motion');
  }
}

export function initMotion() {
  disabledBySetting = readDisabled();
  applyAttribute();
}

export function setAnimationsEnabled(enabled: boolean) {
  disabledBySetting = !enabled;
  try {
    localStorage.setItem(STORAGE_KEY, String(enabled));
  } catch {
    // localStorage недоступен — настройка действует до перезагрузки
  }
  applyAttribute();
}

/** Общий easing появления: быстрый старт, мягкая посадка. */
export const easeOut = cubicOut;

/**
 * Шкала длительностей для переходов Svelte (мс) — синхронизирована с токенами
 * --duration-* в styles/tokens.css.
 */
export const DURATION = {
  instant: 80,
  fast: 140,
  exit: 160,
  enter: 200,
  move: 260,
  slow: 400,
  spin: 800,
  pulse: 1600
} as const;

function still<T extends object>(params: T): T {
  return motion.reduced ? { ...params, duration: 0, delay: 0 } : params;
}

export function fade(node: Element, params: FadeParams = {}): TransitionConfig {
  return svelteFade(node, still(params));
}

export function fly(node: Element, params: FlyParams = {}): TransitionConfig {
  return svelteFly(node, still(params));
}

export function drawerFade(node: Element, params: FadeParams = {}): TransitionConfig {
  return fade(node, { duration: DURATION.fast, ...params });
}

export function drawerFly(node: Element, params: FlyParams = {}): TransitionConfig {
  return fly(node, { duration: DURATION.enter, easing: easeOut, ...params });
}

export function slide(node: Element, params: SlideParams = {}): TransitionConfig {
  return svelteSlide(node, still(params));
}

export function scale(node: Element, params: ScaleParams = {}): TransitionConfig {
  return svelteScale(node, still(params));
}

export function flip(
  node: Element,
  fromTo: { from: DOMRect; to: DOMRect },
  params: FlipParams = {}
): AnimationConfig {
  return svelteFlip(node, fromTo, still(params));
}

/**
 * Появление страницы: чистый opacity без transform (GPU-композитно и без сдвига макета).
 * Только на вход: уходящая страница исчезает сразу, иначе две страницы на
 * мгновение стоят друг под другом и макет прыгает.
 */
export function pageIn(
  _node: Element,
  { duration = DURATION.fast }: { duration?: number } = {}
): TransitionConfig {
  if (motion.reduced) return { duration: 0 };
  return {
    duration,
    easing: cubicOut,
    css: (t) => `opacity: ${t};`
  };
}

/**
 * Скользящий индикатор активного элемента (подложка сегмента, черта вкладки).
 * Пишет на контейнер --ind-x/--ind-y/--ind-w/--ind-h и data-indicator:
 * "ready" — позиция известна, "animate" — позицию можно менять с переходом
 * (ставится кадром позже, чтобы индикатор не выезжал из нуля при монтировании).
 * Кэширует последний замер геометрии, пропуская повторные style.setProperty.
 */
export function slidingIndicator(activeSelector: string): Attachment<HTMLElement> {
  return (el) => {
    let raf = 0;
    let armRaf = 0;
    let destroyed = false;
    let firstPaint = true;
    let lastX = Number.NaN;
    let lastY = Number.NaN;
    let lastW = Number.NaN;
    let lastH = Number.NaN;

    const resetCache = () => {
      lastX = Number.NaN;
      lastY = Number.NaN;
      lastW = Number.NaN;
      lastH = Number.NaN;
    };

    const measure = () => {
      if (destroyed) return;
      const active = el.querySelector<HTMLElement>(activeSelector);
      if (!active || active.offsetWidth === 0) {
        if (el.hasAttribute('data-indicator')) el.removeAttribute('data-indicator');
        firstPaint = true;
        resetCache();
        return;
      }

      const x = active.offsetLeft;
      const y = active.offsetTop;
      const w = active.offsetWidth;
      const h = active.offsetHeight;

      if (x !== lastX) {
        lastX = x;
        el.style.setProperty('--ind-x', `${x}px`);
      }
      if (y !== lastY) {
        lastY = y;
        el.style.setProperty('--ind-y', `${y}px`);
      }
      if (w !== lastW) {
        lastW = w;
        el.style.setProperty('--ind-w', `${w}px`);
      }
      if (h !== lastH) {
        lastH = h;
        el.style.setProperty('--ind-h', `${h}px`);
      }

      if (firstPaint) {
        firstPaint = false;
        el.setAttribute('data-indicator', 'ready');
        cancelAnimationFrame(armRaf);
        armRaf = requestAnimationFrame(() => {
          armRaf = requestAnimationFrame(() => {
            if (el.hasAttribute('data-indicator')) el.setAttribute('data-indicator', 'animate');
          });
        });
      }
    };

    const scheduled = () => {
      if (destroyed) return;
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(measure);
    };

    const resizeObserver =
      typeof ResizeObserver !== 'undefined' ? new ResizeObserver(scheduled) : null;
    const observeChildren = () => {
      if (!resizeObserver) return;
      resizeObserver.disconnect();
      resizeObserver.observe(el);
      for (const child of Array.from(el.children)) resizeObserver.observe(child);
    };

    // Смена класса активного элемента приходит microtask'ом до отрисовки:
    // индикатор переезжает в том же кадре, без мигания пустого состояния.
    const mutationObserver = new MutationObserver((records) => {
      if (records.some((r) => r.type === 'childList')) observeChildren();
      measure();
    });
    mutationObserver.observe(el, {
      subtree: true,
      childList: true,
      attributes: true,
      attributeFilter: ['class', 'aria-selected', 'aria-pressed', 'disabled']
    });

    measure();
    observeChildren();
    // Шрифты догружаются после первого замера и меняют ширину подписей
    document.fonts?.ready.then(scheduled).catch(() => {});

    return () => {
      destroyed = true;
      cancelAnimationFrame(raf);
      cancelAnimationFrame(armRaf);
      mutationObserver.disconnect();
      resizeObserver?.disconnect();
      resetCache();
      el.removeAttribute('data-indicator');
    };
  };
}

import type { Attachment } from 'svelte/attachments';

export const KEYBOARD_THRESHOLD_PX = 80;

const EDITABLE_FIELD_SELECTOR = 'input, textarea, select, [contenteditable="true"]';

/**
 * Отслеживает изменения window.visualViewport с коалесацией не чаще одного кадра rAF:
 * обновляет CSS-переменные --vv-height и --vv-kb-inset на целевом узле, выставляет
 * data-keyboard-open="true" при открытии экранной клавиатуры (kbInset > 80px) и
 * удерживает сфокусированное поле ввода в пределах видимой области.
 */
export const trackVisualViewport: Attachment<HTMLElement> = (node) => {
  if (typeof window === 'undefined' || !window.visualViewport) return;
  const vv = window.visualViewport;
  let raf = 0;

  const update = () => {
    raf = 0;
    const kbInset = Math.max(0, Math.round(window.innerHeight - (vv.height + vv.offsetTop)));
    const kbOpen = kbInset > KEYBOARD_THRESHOLD_PX;
    node.style.setProperty('--vv-height', `${Math.round(vv.height)}px`);
    node.style.setProperty('--vv-kb-inset', `${kbInset}px`);

    if (kbOpen) {
      node.setAttribute('data-keyboard-open', 'true');
      const active = document.activeElement;
      if (
        active instanceof HTMLElement &&
        node.contains(active) &&
        active.matches(EDITABLE_FIELD_SELECTOR)
      ) {
        active.scrollIntoView({ block: 'nearest' });
      }
    } else {
      node.removeAttribute('data-keyboard-open');
    }
  };

  const schedule = () => {
    if (raf) return;
    raf = requestAnimationFrame(update);
  };

  update();
  vv.addEventListener('resize', schedule, { passive: true });
  vv.addEventListener('scroll', schedule, { passive: true });

  return () => {
    vv.removeEventListener('resize', schedule);
    vv.removeEventListener('scroll', schedule);
    if (raf) {
      cancelAnimationFrame(raf);
      raf = 0;
    }
    node.style.removeProperty('--vv-height');
    node.style.removeProperty('--vv-kb-inset');
    node.removeAttribute('data-keyboard-open');
  };
};

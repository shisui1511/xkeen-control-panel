import type { Attachment } from 'svelte/attachments';

export const KEYBOARD_THRESHOLD_PX = 80;

const EDITABLE_FIELD_SELECTOR = 'input, textarea, select, [contenteditable="true"]';

/**
 * Прокручивает сфокусированное поле (вместе с подписью и ошибкой, если обёртка поля
 * помещается в скроллер) в видимую область над экранной клавиатурой и sticky-подвалом.
 */
function revealFocusedField(root: HTMLElement): void {
  const active = document.activeElement;
  if (
    !(active instanceof HTMLElement) ||
    !root.contains(active) ||
    !active.matches(EDITABLE_FIELD_SELECTOR)
  ) {
    return;
  }
  const fieldGroup = active.closest<HTMLElement>('.form-field, .field-group');
  const scroller = active.closest<HTMLElement>('.modal-content');
  if (
    fieldGroup &&
    root.contains(fieldGroup) &&
    (!scroller || fieldGroup.offsetHeight <= scroller.clientHeight - 24)
  ) {
    fieldGroup.scrollIntoView({ block: 'nearest', behavior: 'auto' });
  } else {
    active.scrollIntoView({ block: 'nearest', behavior: 'auto' });
  }
}

/**
 * Отслеживает изменения window.visualViewport и переключение фокуса на полях ввода
 * с коалесацией не чаще одного кадра rAF: обновляет CSS-переменные --vv-height,
 * --vv-kb-inset и --vv-offset-top на целевом узле, выставляет data-keyboard-open="true"
 * при открытии экранной клавиатуры (kbInset > 80px) и удерживает активное поле
 * (с подписью и текстом валидации) в пределах видимой области.
 */
export const trackVisualViewport: Attachment<HTMLElement> = (node) => {
  if (!window.visualViewport) return;
  const vv = window.visualViewport;
  let raf = 0;

  const update = () => {
    raf = 0;
    const offsetTop = Math.max(0, Math.round(vv.offsetTop));
    const height = Math.round(vv.height);
    const kbInset = Math.max(0, Math.round(window.innerHeight - (vv.height + vv.offsetTop)));
    const kbOpen = kbInset > KEYBOARD_THRESHOLD_PX;
    node.style.setProperty('--vv-height', `${height}px`);
    node.style.setProperty('--vv-kb-inset', `${kbInset}px`);
    node.style.setProperty('--vv-offset-top', `${offsetTop}px`);

    if (kbOpen) {
      node.setAttribute('data-keyboard-open', 'true');
      revealFocusedField(node);
    } else {
      node.removeAttribute('data-keyboard-open');
    }
  };

  const schedule = () => {
    if (raf) return;
    raf = requestAnimationFrame(update);
  };

  const onFocusIn = (event: FocusEvent) => {
    const target = event.target;
    if (target instanceof HTMLElement && target.matches(EDITABLE_FIELD_SELECTOR)) {
      schedule();
    }
  };

  update();
  vv.addEventListener('resize', schedule, { passive: true });
  vv.addEventListener('scroll', schedule, { passive: true });
  node.addEventListener('focusin', onFocusIn);

  return () => {
    vv.removeEventListener('resize', schedule);
    vv.removeEventListener('scroll', schedule);
    node.removeEventListener('focusin', onFocusIn);
    if (raf) {
      cancelAnimationFrame(raf);
      raf = 0;
    }
    node.style.removeProperty('--vv-height');
    node.style.removeProperty('--vv-kb-inset');
    node.style.removeProperty('--vv-offset-top');
    node.removeAttribute('data-keyboard-open');
  };
};

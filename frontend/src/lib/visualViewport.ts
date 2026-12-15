export interface VisualViewportMetrics {
  height: number;
  offsetTop: number;
}

/**
 * Наблюдает за `window.visualViewport` (высота и смещение при появлении
 * экранной клавиатуры) с объединением обновлений через `requestAnimationFrame`.
 * Возвращает функцию очистки всех слушателей и запланированного кадра.
 */
export function observeVisualViewport(
  onChange: (metrics: VisualViewportMetrics | null) => void
): () => void {
  if (typeof window === 'undefined') {
    return () => {};
  }

  const vv = window.visualViewport;
  if (!vv) {
    onChange(null);
    return () => {};
  }

  let rafId: number | null = null;

  const emit = () => {
    rafId = null;
    onChange({
      height: vv.height,
      offsetTop: vv.offsetTop
    });
  };

  const schedule = () => {
    if (rafId !== null) return;
    rafId = window.requestAnimationFrame(emit);
  };

  emit();
  vv.addEventListener('resize', schedule);
  vv.addEventListener('scroll', schedule);
  window.addEventListener('resize', schedule);

  return () => {
    if (rafId !== null) {
      window.cancelAnimationFrame(rafId);
      rafId = null;
    }
    vv.removeEventListener('resize', schedule);
    vv.removeEventListener('scroll', schedule);
    window.removeEventListener('resize', schedule);
  };
}

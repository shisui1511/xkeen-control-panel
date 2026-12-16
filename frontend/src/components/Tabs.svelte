<script module lang="ts">
  export interface TabItem {
    value: string;
    label: string;
    disabled?: boolean;
    testId?: string;
    id?: string;
    controls?: string;
  }

  /**
   * Вычисляет значение, которое станет активным после клика по вкладке.
   * Отключённая вкладка не меняет текущее значение. Вынесено на уровень
   * модуля, чтобы логику выбора можно было юнит-тестировать напрямую —
   * в проекте нет jsdom/@testing-library (T-120-SC запрещает новые
   * зависимости), поэтому клик по кнопке через DOM не воспроизводим.
   */
  export function resolveTabValue(item: TabItem, currentValue: string): string {
    return item.disabled ? currentValue : item.value;
  }
</script>

<script lang="ts">
  import { motion, slidingIndicator } from '../lib/motion.svelte';

  interface Props {
    items: TabItem[];
    value: string;
    variant?: 'line' | 'pill';
    ariaLabel?: string;
    onchange?: (value: string) => void;
  }

  let { items, value = $bindable(), variant = 'line', ariaLabel, onchange }: Props = $props();

  const uid = $props.id();
  const tabId = (item: TabItem) => item.id ?? `${uid}-tab-${item.value}`;
  const focusableValue = $derived(
    items.some((i) => !i.disabled && i.value === value)
      ? value
      : items.find((i) => !i.disabled)?.value
  );

  // На телефоне вкладки прокручиваются вбок: выбранная (в том числе открытая по адресу)
  // докручивается в видимую часть полосы, а не остаётся за краем.
  function revealActive(node: HTMLElement) {
    void value;
    const active = node.querySelector<HTMLElement>('.tab-btn.active');
    if (!active || node.scrollWidth <= node.clientWidth) return;
    const left = active.offsetLeft - node.offsetLeft;
    const right = left + active.offsetWidth;
    const behavior = motion.reduced ? 'auto' : 'smooth';
    if (left < node.scrollLeft + 24) {
      node.scrollTo({ left: Math.max(0, left - 24), behavior });
    } else if (right > node.scrollLeft + node.clientWidth - 24) {
      node.scrollTo({ left: right - node.clientWidth + 24, behavior });
    }
  }

  // Признак продолжения полосы: data-more-start / data-more-end стоят, пока за левым или
  // правым краем есть вкладки (допуск 1 px); маска края читает их в стилях. Расчёт в
  // скрипте, а не по шкале прокрутки CSS, поэтому работает во всех браузерах. Пересчёт — по прокрутке и по
  // смене размеров полосы и вкладок (подписи меняются вместе с items).
  function edgeFade(node: HTMLElement) {
    void items;
    let rafId = 0;
    const update = () => {
      rafId = 0;
      const max = node.scrollWidth - node.clientWidth;
      node.toggleAttribute('data-more-start', max > 1 && node.scrollLeft > 1);
      node.toggleAttribute('data-more-end', max > 1 && node.scrollLeft < max - 1);
    };
    const scheduleUpdate = () => {
      if (rafId) return;
      rafId = requestAnimationFrame(update);
    };
    const resize = new ResizeObserver(scheduleUpdate);
    resize.observe(node);
    for (const tab of node.querySelectorAll('.tab-btn')) resize.observe(tab);
    node.addEventListener('scroll', scheduleUpdate, { passive: true });
    update();
    return () => {
      if (rafId) cancelAnimationFrame(rafId);
      resize.disconnect();
      node.removeEventListener('scroll', scheduleUpdate);
    };
  }

  function handleClick(item: TabItem) {
    const next = resolveTabValue(item, value);
    if (next === value) return;
    value = next;
    onchange?.(next);
  }

  function moveFocus(event: KeyboardEvent, item: TabItem) {
    const enabled = items.filter((tab) => !tab.disabled);
    const index = enabled.findIndex((tab) => tab.value === item.value);
    if (enabled.length === 0 || index === -1) return;
    const last = enabled.length - 1;
    let next: TabItem;
    switch (event.key) {
      case 'ArrowLeft':
        next = enabled[index > 0 ? index - 1 : last];
        break;
      case 'ArrowRight':
        next = enabled[index < last ? index + 1 : 0];
        break;
      case 'Home':
        next = enabled[0];
        break;
      case 'End':
        next = enabled[last];
        break;
      default:
        return;
    }
    event.preventDefault();
    document.getElementById(tabId(next))?.focus();
    handleClick(next);
  }
</script>

{#if items.length > 0}
  <div
    class={['tabs', variant === 'pill' ? 'tabs-pill' : 'tabs-line']}
    role="tablist"
    aria-label={ariaLabel}
    {@attach slidingIndicator('.tab-btn.active')}
    {@attach revealActive}
    {@attach edgeFade}
  >
    {#each items as item (item.value)}
      <button
        type="button"
        role="tab"
        id={tabId(item)}
        aria-controls={item.controls}
        aria-selected={item.value === value}
        tabindex={item.value === focusableValue ? 0 : -1}
        class={['tab-btn', { active: item.value === value }]}
        disabled={item.disabled}
        data-testid={item.testId}
        onclick={() => handleClick(item)}
        onkeydown={(event) => moveFocus(event, item)}
      >
        {item.label}
      </button>
    {/each}
  </div>
{/if}

<style>
  .tabs {
    position: relative;
    isolation: isolate;
    display: flex;
    gap: 0;
    border-bottom: 1px solid var(--border);
    overflow-x: auto;
    overflow-y: hidden;
    overscroll-behavior-x: contain;
    flex-wrap: nowrap;
    scrollbar-width: none;
    -ms-overflow-style: none;
  }

  .tabs::-webkit-scrollbar {
    display: none;
  }

  /* Края прокручиваемой полосы растворяются, пока за ними есть вкладки: видно, что
     полоса листается. Атрибуты выставляет edgeFade; без прокрутки маски нет. */
  .tabs-line:global([data-more-start]) {
    mask-image: linear-gradient(to right, transparent 0, black var(--spacing-6));
  }

  .tabs-line:global([data-more-end]) {
    mask-image: linear-gradient(to right, black calc(100% - var(--spacing-6)), transparent 100%);
  }

  .tabs-line:global([data-more-start][data-more-end]) {
    mask-image: linear-gradient(
      to right,
      transparent 0,
      black var(--spacing-6),
      black calc(100% - var(--spacing-6)),
      transparent 100%
    );
  }

  .tabs-pill {
    border-bottom: none;
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--spacing-0-5);
    gap: var(--spacing-0-5);
    display: inline-flex;
    align-items: center;
    flex-shrink: 0;
  }

  .tab-btn {
    flex-shrink: 0;
    background: transparent;
    border: 0;
    padding: var(--spacing-2-5) var(--spacing-4);
    font-family: inherit;
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-secondary);
    cursor: pointer;
    touch-action: manipulation;
    white-space: nowrap;
    border-bottom: 2px solid transparent;
    margin-bottom: -1px;
    transition:
      color var(--transition-fast),
      border-color var(--transition-fast),
      background var(--transition-fast);
  }

  @media (hover: hover) {
    .tab-btn:hover:not(:disabled) {
      color: var(--fg-primary);
    }
  }

  .tab-btn:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .tab-btn.active {
    color: var(--accent);
    border-bottom-color: var(--accent);
  }

  .tabs-pill .tab-btn {
    border-bottom: none;
    margin-bottom: 0;
    border-radius: var(--radius-sm);
    padding: var(--spacing-1) var(--spacing-3);
    min-height: 28px;
    display: inline-flex;
    align-items: center;
    font-size: var(--font-size-xs);
  }

  @media (hover: hover) {
    .tabs-pill .tab-btn:hover:not(:disabled):not(.active) {
      background: var(--hover);
    }
  }

  /* Касание на телефоне и планшете: цель не меньше 44 px */
  @media (max-width: 768px), (pointer: coarse) {
    .tabs-line .tab-btn,
    .tabs-pill .tab-btn {
      min-height: 44px;
    }
  }

  .tabs-pill .tab-btn.active {
    background: var(--accent);
    color: var(--btn-primary-text);
    border-bottom: none;
    box-shadow: var(--shadow-sm);
  }

  /* Индикатор активной вкладки переезжает к выбранной: черта под вкладкой
     в варианте line, подложка в варианте pill. Пока позиция не измерена,
     активную вкладку рисуют её собственные border и фон. */
  .tabs::after {
    content: '';
    position: absolute;
    z-index: -1;
    left: 0;
    bottom: 0;
    width: var(--ind-w, 0);
    height: 2px;
    transform: translateX(var(--ind-x, 0));
    background: var(--accent);
    opacity: 0;
    pointer-events: none;
  }

  .tabs-pill::after {
    top: 0;
    bottom: auto;
    height: var(--ind-h, 0);
    transform: translate(var(--ind-x, 0), var(--ind-y, 0));
    border-radius: var(--radius-sm);
    box-shadow: var(--shadow-sm);
  }

  .tabs:global([data-indicator])::after {
    opacity: 1;
  }

  .tabs:global([data-indicator='animate'])::after {
    transition:
      transform var(--duration-move) var(--ease-out),
      width var(--duration-move) var(--ease-out),
      height var(--duration-move) var(--ease-out);
  }

  .tabs:global([data-indicator]) .tab-btn.active {
    border-bottom-color: transparent;
  }

  .tabs-pill:global([data-indicator]) .tab-btn.active {
    background: transparent;
    box-shadow: none;
  }
</style>

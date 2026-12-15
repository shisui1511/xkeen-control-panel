<script module lang="ts">
  import type { Component } from 'svelte';

  export interface SegmentItem {
    value: string;
    label: string;
    icon?: Component<{ size?: number }>;
    class?: string;
    /** data-testid кнопки сегмента. */
    testId?: string;
  }

  /**
   * Возвращает значение, которое станет активным после клика по сегменту.
   * Активность определяется значением, а не подписью — два сегмента с
   * одинаковым label и разными value остаются независимыми (см. тест
   * адъяцентности ниже). Вынесено на уровень модуля для юнит-тестирования
   * без DOM — в проекте нет jsdom/@testing-library (T-120-SC).
   */
  export function resolveSegmentValue(item: SegmentItem): string {
    return item.value;
  }
</script>

<script lang="ts">
  import { slidingIndicator } from '../lib/motion.svelte';

  interface Props {
    items: SegmentItem[];
    value: string;
    ariaLabel?: string;
    onchange?: (value: string) => void;
    /** Значения, показываемые в частично выбранном виде (aria-pressed="mixed"). */
    partial?: string[];
  }

  let { items, value = $bindable(), ariaLabel, onchange, partial = [] }: Props = $props();

  function pressedState(item: SegmentItem): boolean | 'mixed' {
    if (item.value === value) return true;
    return partial.includes(item.value) ? 'mixed' : false;
  }

  function handleClick(item: SegmentItem) {
    const next = resolveSegmentValue(item);
    if (next === value) return;
    value = next;
    onchange?.(next);
  }
</script>

<div class="seg" role="group" aria-label={ariaLabel} {@attach slidingIndicator('.seg-item.active')}>
  {#each items as item (item.value)}
    <button
      type="button"
      class={[
        'seg-item',
        item.class,
        {
          active: item.value === value,
          partial: item.value !== value && partial.includes(item.value)
        }
      ]}
      data-value={item.value}
      data-testid={item.testId}
      aria-pressed={pressedState(item)}
      onclick={() => handleClick(item)}
    >
      {#if item.icon}
        <item.icon size={14} />
      {/if}
      <span class="seg-label">{item.label}</span>
    </button>
  {/each}
</div>

<style>
  .seg {
    position: relative;
    isolation: isolate;
    box-sizing: border-box;
    display: inline-flex;
    align-items: center;
    min-height: var(--btn-h);
    border: 1px solid var(--border-control);
    border-radius: var(--radius-md);
    max-width: 100%;
    overflow-x: auto;
    flex-wrap: nowrap;
    padding: var(--spacing-0-5);
    gap: var(--spacing-0-5);
    scrollbar-width: none;
  }

  .seg::-webkit-scrollbar {
    display: none;
  }

  /* Не влезающие сегменты листаются; край растворяется, пока за ним есть ещё */
  @supports (animation-timeline: scroll()) {
    .seg {
      mask-image: linear-gradient(
        to right,
        transparent 0,
        black var(--tabs-fade-l),
        black calc(100% - var(--tabs-fade-r)),
        transparent 100%
      );
      animation: seg-edge-fade linear both;
      animation-timeline: scroll(self inline);
    }
  }

  @keyframes seg-edge-fade {
    0% {
      --tabs-fade-l: 0px;
      --tabs-fade-r: 28px;
    }
    8%,
    92% {
      --tabs-fade-l: 28px;
      --tabs-fade-r: 28px;
    }
    100% {
      --tabs-fade-l: 28px;
      --tabs-fade-r: 0px;
    }
  }

  .seg-item {
    flex-shrink: 0;
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    height: calc(var(--btn-h) - 6px);
    padding: 0 var(--spacing-3);
    background: transparent;
    border: 0;
    border-radius: var(--radius-md);
    font-family: inherit;
    font-size: var(--font-size-sm);
    font-weight: 600;
    color: var(--fg-secondary);
    white-space: nowrap;
    cursor: pointer;
    transition:
      background var(--transition-fast),
      color var(--transition-fast);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .seg {
      padding: 0;
      border: 0;
      box-shadow: inset 0 0 0 1px var(--border-control);
    }

    .seg-item {
      min-height: 44px;
      height: var(--btn-h);
    }
  }

  .seg-item:hover:not(.active):not(.partial) {
    color: var(--fg-primary);
  }

  .seg-item.active {
    background: var(--accent);
    color: var(--btn-primary-text);
  }

  /* Подложка активного сегмента переезжает к выбранному. Пока позиция не измерена
     (первый кадр, скрытый контейнер), фон рисует сам сегмент. */
  .seg::before {
    content: '';
    position: absolute;
    z-index: -1;
    top: 0;
    left: 0;
    width: var(--ind-w, 0);
    height: var(--ind-h, 0);
    transform: translate(var(--ind-x, 0), var(--ind-y, 0));
    border-radius: var(--radius-md);
    background: var(--accent);
    opacity: 0;
    pointer-events: none;
  }

  .seg:global([data-indicator])::before {
    opacity: 1;
  }

  .seg:global([data-indicator='animate'])::before {
    transition:
      transform var(--duration-move) var(--ease-out),
      width var(--duration-move) var(--ease-out),
      height var(--duration-move) var(--ease-out);
  }

  .seg:global([data-indicator]) .seg-item.active {
    background: transparent;
  }

  .seg:global([data-indicator='animate']) .seg-item {
    transition:
      background var(--transition-fast),
      color var(--duration-move) var(--ease-out);
  }

  .seg-item.partial {
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    box-shadow: inset 0 0 0 1px var(--accent);
    color: var(--fg-primary);
  }
</style>

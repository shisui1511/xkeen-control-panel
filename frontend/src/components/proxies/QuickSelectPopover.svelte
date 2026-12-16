<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../../i18n';
  import { getMissingCountryFlag } from '../../lib/countryFlags';
  import type { LatencyBucket } from '../../lib/proxyClassification';

  export interface QuickSelectNode {
    name: string;
    isGroup: boolean;
    bucket: LatencyBucket;
    delay?: number;
    latencyText: string;
    latencyClass: string;
  }

  interface Props {
    groupName: string;
    groupType: string;
    nodes: QuickSelectNode[];
    currentNode: string;
    anchorEl: HTMLElement | null;
    onSelect: (nodeName: string) => void;
    onclose: () => void;
    /** Проверка задержки всех узлов группы (кнопка в шапке листа на телефоне). */
    onTestAll?: () => void;
    testing?: boolean;
  }

  let {
    groupName,
    groupType,
    nodes = [],
    currentNode,
    anchorEl,
    onSelect,
    onclose: onClose,
    onTestAll,
    testing = false
  }: Props = $props();

  // popoverEl — обычная переменная: заполняется вложением popoverPosition, читается из
  // оконных обработчиков. listEl остаётся bind:this: читается только из обработчика клавиш.
  let popoverEl: HTMLElement | null = null;
  let listEl: HTMLElement | null = $state(null);
  let query = $state('');
  let highlightIndex = $state(0);
  let top = $state(0);
  let left = $state(0);
  let isBottomSheet = $state(false);

  let touchStartY = $state(0);
  let isDragging = $state(false);
  let dragTranslateY = $state(0);

  function handleTouchStart(e: TouchEvent) {
    if (!isBottomSheet || e.touches.length !== 1) return;
    const target = e.target as HTMLElement | null;
    if (target?.tagName === 'INPUT') return;

    touchStartY = e.touches[0].clientY;
    isDragging = true;
    dragTranslateY = 0;
  }

  function handleTouchMove(e: TouchEvent) {
    if (!isDragging || !isBottomSheet || e.touches.length !== 1) return;
    const currentY = e.touches[0].clientY;
    const deltaY = currentY - touchStartY;

    if (deltaY > 0) {
      dragTranslateY = deltaY;
      if (e.cancelable) {
        e.preventDefault();
      }
    } else {
      dragTranslateY = 0;
    }
  }

  function handleTouchEnd() {
    if (!isDragging || !isBottomSheet) return;
    isDragging = false;
    const threshold = 60;
    if (dragTranslateY >= threshold) {
      onClose();
    }
    dragTranslateY = 0;
  }

  let isSelector = $derived(groupType.toLowerCase() === 'selector');
  let isAuto = $derived(!isSelector);

  // Sorting (D-14):
  // 1. currentNode
  // 2. fast & mid by delay ascending
  // 3. unchecked alphabetically
  // 4. bad alphabetically
  let sortedNodes = $derived.by(() => {
    let list = [...nodes];
    if (query.trim() !== '') {
      const q = query.trim().toLowerCase();
      list = list.filter((n) => n.name.toLowerCase().includes(q));
    }

    list.sort((a, b) => {
      const aCurrent = a.name === currentNode;
      const bCurrent = b.name === currentNode;
      if (aCurrent && !bCurrent) return -1;
      if (!aCurrent && bCurrent) return 1;

      const aIsFastOrMid = a.bucket === 'fast' || a.bucket === 'mid';
      const bIsFastOrMid = b.bucket === 'fast' || b.bucket === 'mid';

      if (aIsFastOrMid && bIsFastOrMid) {
        const delayA = a.delay ?? Infinity;
        const delayB = b.delay ?? Infinity;
        if (delayA !== delayB) return delayA - delayB;
        return a.name.localeCompare(b.name);
      }
      if (aIsFastOrMid) return -1;
      if (bIsFastOrMid) return 1;

      if (a.bucket === 'unchecked' && b.bucket === 'unchecked') {
        return a.name.localeCompare(b.name);
      }
      if (a.bucket === 'unchecked') return -1;
      if (b.bucket === 'unchecked') return 1;

      if (a.bucket === 'bad' && b.bucket === 'bad') {
        return a.name.localeCompare(b.name);
      }
      if (a.bucket === 'bad') return 1;
      if (b.bucket === 'bad') return -1;

      return a.name.localeCompare(b.name);
    });

    return list;
  });

  let activeOptionId = $derived(
    sortedNodes.length > 0 && highlightIndex >= 0 && highlightIndex < sortedNodes.length
      ? `qs-opt-${highlightIndex}`
      : undefined
  );

  function updatePosition() {
    if (!anchorEl || !popoverEl || isBottomSheet) return;
    const anchorRect = anchorEl.getBoundingClientRect();
    const popoverRect = popoverEl.getBoundingClientRect();

    let newTop = anchorRect.bottom + 8;
    let newLeft = anchorRect.left + anchorRect.width / 2 - popoverRect.width / 2;

    const padding = 12;
    if (newLeft < padding) {
      newLeft = padding;
    } else if (newLeft + popoverRect.width > window.innerWidth - padding) {
      newLeft = window.innerWidth - popoverRect.width - padding;
    }

    if (newTop + popoverRect.height > window.innerHeight - padding) {
      newTop = anchorRect.top - popoverRect.height - 8;
      if (newTop < padding) {
        newTop = padding;
      }
    }

    top = newTop;
    left = newLeft;
  }

  function scrollToHighlighted() {
    if (!listEl) return;
    const itemEl = listEl.querySelector(`#qs-opt-${highlightIndex}`) as HTMLElement | null;
    if (itemEl) {
      itemEl.scrollIntoView({ block: 'nearest' });
    }
  }

  function handlePointerDown(e: PointerEvent) {
    const target = e.target as Node | null;
    if (popoverEl && !popoverEl.contains(target) && anchorEl && !anchorEl.contains(target)) {
      onClose();
    }
  }

  function handleKeyDown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      e.preventDefault();
      onClose();
      return;
    }

    if (sortedNodes.length === 0) return;

    if (e.key === 'ArrowDown') {
      e.preventDefault();
      highlightIndex = (highlightIndex + 1) % sortedNodes.length;
      scrollToHighlighted();
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      highlightIndex = (highlightIndex - 1 + sortedNodes.length) % sortedNodes.length;
      scrollToHighlighted();
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (isSelector && sortedNodes[highlightIndex]) {
        onSelect(sortedNodes[highlightIndex].name);
      }
    }
  }

  let mql: MediaQueryList | null = null;
  function handleMqlChange(e: MediaQueryListEvent) {
    isBottomSheet = e.matches;
    if (!isBottomSheet) {
      updatePosition();
    }
  }

  onMount(() => {
    if (typeof window !== 'undefined') {
      mql = window.matchMedia('(max-width: 768px)');
      isBottomSheet = mql.matches;
      mql.addEventListener('change', handleMqlChange);

      window.addEventListener('resize', updatePosition);
      window.addEventListener('scroll', updatePosition, { capture: true, passive: true });
      window.addEventListener('pointerdown', handlePointerDown, { capture: true });
      window.addEventListener('keydown', handleKeyDown);
    }
  });

  onDestroy(() => {
    if (typeof window !== 'undefined') {
      if (mql) mql.removeEventListener('change', handleMqlChange);
      window.removeEventListener('resize', updatePosition);
      window.removeEventListener('scroll', updatePosition, { capture: true });
      window.removeEventListener('pointerdown', handlePointerDown, { capture: true });
      window.removeEventListener('keydown', handleKeyDown);
    }
  });

  // Привязка к элементу: пересчёт позиции при смене якоря и режима bottom-sheet
  // (updatePosition читает anchorEl и isBottomSheet, вложение перезапускается по ним).
  const popoverPosition: Attachment<HTMLElement> = (node) => {
    popoverEl = node;
    updatePosition();
    return () => {
      popoverEl = null;
    };
  };

  // На телефоне поиск не фокусируется сам: клавиатура закрыла бы половину
  // списка, а чаще узел выбирают пальцем, не печатая
  const focusOnMount: Attachment<HTMLInputElement> = (node) => {
    if (!window.matchMedia('(max-width: 768px)').matches) node.focus();
  };
</script>

{#if isBottomSheet}
  <!-- Затемнение под листом: касание закрывает лист, как в системных листах -->
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div class="qs-scrim" aria-hidden="true" onclick={onClose}></div>
{/if}

<div
  {@attach popoverPosition}
  class="qs-popover"
  class:qs-bottom-sheet={isBottomSheet}
  style={isBottomSheet
    ? `transform: translateY(${dragTranslateY}px); transition: ${isDragging ? 'none' : 'transform var(--transition-move)'};`
    : `top: ${top}px; left: ${left}px;`}
  role="dialog"
  aria-modal="false"
  aria-label={$t('proxies.quick_select_title')}
  tabindex="-1"
>
  {#if isBottomSheet}
    <div
      class="qs-drag-handle"
      aria-hidden="true"
      ontouchstart={handleTouchStart}
      ontouchmove={handleTouchMove}
      ontouchend={handleTouchEnd}
      ontouchcancel={handleTouchEnd}
    >
      <div class="qs-drag-bar"></div>
    </div>
    <div class="qs-sheet-head">
      <span class="qs-sheet-title">{groupName}</span>
      {#if onTestAll}
        <button type="button" class="qs-test-all" disabled={testing} onclick={() => onTestAll?.()}>
          <svg
            width="14"
            height="14"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            aria-hidden="true"
          >
            <path d="M13 2 3 14h9l-1 8 10-12h-9l1-8z" />
          </svg>
          {testing ? $t('proxies.quick_select_testing') : $t('proxies.quick_select_test_all')}
        </button>
      {/if}
    </div>
  {/if}

  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div
    class="qs-header"
    ontouchstart={handleTouchStart}
    ontouchmove={handleTouchMove}
    ontouchend={handleTouchEnd}
    ontouchcancel={handleTouchEnd}
  >
    <input
      {@attach focusOnMount}
      type="search"
      class="qs-search"
      placeholder={$t('proxies.quick_select_search')}
      bind:value={query}
      oninput={() => (highlightIndex = 0)}
    />
  </div>

  {#if isAuto}
    <div class="qs-auto-note">
      {$t('proxies.quick_select_auto_note')}
    </div>
  {/if}

  <div
    bind:this={listEl}
    class="qs-list"
    role="listbox"
    tabindex="0"
    aria-label={groupName}
    aria-activedescendant={activeOptionId}
  >
    {#if sortedNodes.length === 0}
      <div class="qs-empty">
        {$t('proxies.quick_select_no_matches')}
      </div>
    {:else}
      {#each sortedNodes as node, index (node.name)}
        {@const isSelected = node.name === currentNode}
        {@const isHighlighted = index === highlightIndex}
        {@const flag = getMissingCountryFlag(node.name)}
        <button
          type="button"
          id={`qs-opt-${index}`}
          class="qs-item"
          class:qs-item-active={isHighlighted}
          class:qs-item-dim={node.bucket === 'bad'}
          role="option"
          tabindex="-1"
          aria-selected={isSelected}
          aria-disabled={!isSelector}
          onclick={() => {
            if (isSelector) {
              onSelect(node.name);
            }
          }}
          onmouseenter={() => (highlightIndex = index)}
        >
          {#if flag}
            <span class="qs-flag" aria-hidden="true">{flag}</span>
          {/if}
          <span class="qs-name" title={node.name}>{node.name}</span>
          <span class="lat {node.latencyClass}">{node.latencyText}</span>
          {#if isSelected}
            <span class="qs-check" aria-hidden="true">✓</span>
          {/if}
        </button>
      {/each}
    {/if}
  </div>
</div>

<style>
  .qs-popover {
    position: fixed;
    z-index: var(--z-popover);
    width: 280px;
    max-height: 320px;
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-md);
    display: flex;
    flex-direction: column;
    overflow: hidden;
    color: var(--fg-primary);
    animation: menuPop var(--duration-fast) var(--ease-out);
  }

  .qs-popover.qs-bottom-sheet {
    left: 0 !important;
    right: 0 !important;
    bottom: 0 !important;
    top: auto !important;
    width: 100% !important;
    max-height: 72dvh !important;
    padding-left: var(--safe-left);
    padding-right: var(--safe-right);
    border-radius: var(--radius-lg) var(--radius-lg) 0 0 !important;
    border-left: 0;
    border-right: 0;
    border-bottom: 0;
    animation: sheetUp var(--duration-move) var(--ease-out);
  }

  /* В листе список занимает всю высоту листа, низ — над полоской «домой» */
  .qs-bottom-sheet .qs-list {
    max-height: none;
    padding-bottom: calc(var(--spacing-1) + var(--safe-bottom));
  }

  .qs-scrim {
    position: fixed;
    inset: 0;
    z-index: calc(var(--z-popover) - 1);
    background: var(--scrim);
    animation: qsFade var(--duration-move) var(--ease-out);
  }

  @keyframes qsFade {
    from {
      opacity: 0;
    }
  }

  .qs-sheet-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-3);
    padding: var(--spacing-1) var(--spacing-3-5) var(--spacing-2);
    background: var(--bg-card);
  }

  .qs-sheet-title {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--font-size-lg);
    font-weight: 700;
  }

  .qs-test-all {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    flex-shrink: 0;
    min-height: 36px;
    padding: 0 var(--spacing-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-full);
    background: var(--bg-card);
    color: var(--accent-text);
    font: inherit;
    font-size: var(--font-size-sm);
    font-weight: 600;
    cursor: pointer;
  }

  .qs-test-all:disabled {
    opacity: 0.6;
    cursor: progress;
  }

  .qs-drag-handle {
    width: 100%;
    padding: var(--spacing-2) 0 var(--spacing-0-5);
    display: flex;
    justify-content: center;
    align-items: center;
    cursor: grab;
    touch-action: none;
    background: var(--bg-card);
  }

  .qs-drag-bar {
    width: 36px;
    height: 4px;
    border-radius: var(--radius-xs);
    background: var(--border-strong);
  }

  .qs-header {
    padding: var(--spacing-2) var(--spacing-2-5);
    border-bottom: 1px solid var(--border);
    background: var(--bg-card);
  }

  .qs-search {
    width: 100%;
    padding: var(--spacing-1-5) var(--spacing-2-5);
    font-size: var(--font-size-sm);
    border-radius: var(--radius-md);
    border: 1px solid var(--border);
    background: var(--bg-elevated);
    color: var(--fg-primary);
    box-sizing: border-box;
  }

  .qs-search:focus {
    border-color: var(--accent);
    box-shadow: 0 0 0 1px var(--accent);
  }

  .qs-auto-note {
    padding: var(--spacing-1-5) var(--spacing-2-5);
    font-size: var(--font-size-xs);
    color: var(--warning);
    background: color-mix(in srgb, var(--warning) 8%, transparent);
    border-bottom: 1px solid var(--border);
    line-height: 1.3;
  }

  .qs-list {
    flex: 1;
    overflow-y: auto;
    scrollbar-width: thin;
    padding: var(--spacing-1) 0;
    max-height: 260px;
  }

  .qs-list::-webkit-scrollbar {
    width: 6px;
  }

  .qs-list::-webkit-scrollbar-thumb {
    background: var(--scrollbar-thumb);
    border-radius: var(--radius-xs);
  }

  .qs-item {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    padding: var(--spacing-1-5) var(--spacing-2-5);
    min-height: 32px;
    cursor: pointer;
    font-size: var(--font-size-sm);
    transition: background var(--transition-fast);
    user-select: none;
    background: none;
    border: none;
    text-align: left;
    font: inherit;
    width: 100%;
    color: inherit;
  }

  @media (max-width: 768px) {
    .qs-item {
      min-height: 44px;
      padding: var(--spacing-2) var(--spacing-3);
    }
  }

  .qs-item:hover,
  .qs-item.qs-item-active {
    background: var(--hover);
  }

  .qs-item[aria-selected='true'] {
    color: var(--accent);
    font-weight: 600;
  }

  .qs-item[aria-disabled='true'] {
    cursor: default;
  }

  .qs-item.qs-item-dim {
    opacity: 0.6;
  }

  .qs-flag {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    font-family: 'TwemojiMozilla', var(--font-family-sans);
    font-size: var(--font-size-base);
    line-height: 1;
    flex-shrink: 0;
  }

  .qs-name {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .qs-check {
    color: var(--success);
    font-weight: bold;
    font-size: var(--font-size-base);
    margin-left: var(--spacing-1);
    flex-shrink: 0;
  }

  .qs-empty {
    padding: var(--spacing-4) var(--spacing-3);
    text-align: center;
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }

  .lat {
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
    font-size: var(--font-size-xs);
    padding: var(--spacing-0-5) var(--spacing-1);
    border-radius: var(--radius-xs);
    flex-shrink: 0;
  }

  .lat.ok {
    color: var(--success);
    background: color-mix(in srgb, var(--success) 10%, transparent);
  }

  .lat.mid {
    color: var(--warning);
    background: color-mix(in srgb, var(--warning) 10%, transparent);
  }

  .lat.bad {
    color: var(--danger);
    background: color-mix(in srgb, var(--danger) 10%, transparent);
  }

  .lat.dim {
    color: var(--fg-dim);
    background: color-mix(in srgb, var(--fg-secondary) 10%, transparent);
  }
</style>

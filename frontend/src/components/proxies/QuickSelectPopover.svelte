<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../../i18n';
  import { getMissingCountryFlag } from '../../lib/countryFlags';
  import {
    acquireBodyScrollLock,
    getFocusableElements,
    observeViewportReposition,
    portalFocus,
    portalToBody,
    releaseBodyScrollLock
  } from '../../lib/portal';
  import { swipeToDismiss } from '../../lib/gestures';
  import { trackVisualViewport } from '../../lib/visualViewport';
  import type { LatencyBucket } from '../../lib/proxyClassification';
  import Input from '../Input.svelte';
  import Icon from '../../lib/components/Icon.svelte';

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

  // popoverEl и listEl — обычные переменные: заполняются вложениями, читаются из обработчиков.
  let popoverEl: HTMLElement | null = null;
  let listEl: HTMLElement | null = null;
  let query = $state('');
  let highlightIndex = $state(0);
  let top = $state(0);
  let left = $state(0);
  let isBottomSheet = $state(
    typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(max-width: 768px)').matches
  );

  const sheetSwipe = swipeToDismiss({
    direction: 'down',
    onDismiss: () => onClose(),
    target: () => popoverEl,
    enabled: () => isBottomSheet && !popoverEl?.hasAttribute('data-keyboard-open')
  });

  let isSelector = $derived(groupType.toLowerCase() === 'selector');
  let isAuto = $derived(!isSelector);

  // Sorting (D-14):
  // 1. currentNode
  // 2. fast & mid by delay ascending
  // 3. unchecked alphabetically
  // 4. bad alphabetically
  function quickSelectTier(node: QuickSelectNode, current: string): number {
    if (node.name === current) return 0;
    if (node.bucket === 'fast' || node.bucket === 'mid') return 1;
    if (node.bucket === 'unchecked') return 2;
    if (node.bucket === 'bad') return 4;
    return 3;
  }

  function compareQuickSelectNodes(
    a: QuickSelectNode,
    b: QuickSelectNode,
    current: string
  ): number {
    const tierA = quickSelectTier(a, current);
    const tierB = quickSelectTier(b, current);
    if (tierA !== tierB) return tierA - tierB;
    if (tierA === 1) {
      const diff = (a.delay ?? Infinity) - (b.delay ?? Infinity);
      if (diff !== 0) return diff;
    }
    return a.name.localeCompare(b.name);
  }

  let sortedNodes = $derived.by(() => {
    const q = query.trim().toLowerCase();
    const list = q === '' ? [...nodes] : nodes.filter((n) => n.name.toLowerCase().includes(q));
    return list.sort((a, b) => compareQuickSelectNodes(a, b, currentNode));
  });

  const clampedIndex = $derived(
    sortedNodes.length === 0 ? 0 : Math.min(highlightIndex, sortedNodes.length - 1)
  );

  let activeOptionId = $derived(sortedNodes.length > 0 ? `qs-opt-${clampedIndex}` : undefined);

  function updatePosition() {
    if (!anchorEl || !popoverEl || isBottomSheet) return;
    const anchorRect = anchorEl.getBoundingClientRect();
    const popoverRect = popoverEl.getBoundingClientRect();
    const vw = document.documentElement.clientWidth || window.innerWidth;
    const vh = document.documentElement.clientHeight || window.innerHeight;

    let newTop = anchorRect.bottom + 8;
    let newLeft = anchorRect.left + anchorRect.width / 2 - popoverRect.width / 2;

    const padding = 12;
    if (newLeft < padding) {
      newLeft = padding;
    } else if (newLeft + popoverRect.width > vw - padding) {
      newLeft = Math.max(padding, vw - popoverRect.width - padding);
    }

    if (newTop + popoverRect.height > vh - padding) {
      newTop = anchorRect.top - popoverRect.height - 8;
      if (newTop < padding) {
        newTop = padding;
      }
    }

    top = newTop;
    left = newLeft;
  }

  function trapBottomSheetTab(e: KeyboardEvent) {
    if (!popoverEl) return;
    const focusable = getFocusableElements(popoverEl);
    if (focusable.length === 0) {
      e.preventDefault();
      popoverEl.focus({ preventScroll: true });
      return;
    }
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    const active = document.activeElement as HTMLElement | null;
    if (e.shiftKey) {
      if (!active || active === popoverEl || active === first || !popoverEl.contains(active)) {
        e.preventDefault();
        last.focus({ preventScroll: true });
      }
    } else if (!active || active === last || !popoverEl.contains(active)) {
      e.preventDefault();
      first.focus({ preventScroll: true });
    }
  }

  function scrollToHighlighted() {
    if (!listEl) return;
    const itemEl = listEl.querySelector(`#qs-opt-${clampedIndex}`) as HTMLElement | null;
    if (itemEl) {
      itemEl.scrollIntoView({ block: 'nearest' });
    }
  }

  function handlePointerDown(e: PointerEvent) {
    const target = e.target as HTMLElement | null;
    if (target?.classList?.contains('qs-scrim')) return;
    if (popoverEl && !popoverEl.contains(target) && (!anchorEl || !anchorEl.contains(target))) {
      onClose();
    }
  }

  function handleKeyDown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      e.preventDefault();
      onClose();
      return;
    }

    if (e.key === 'Tab' && isBottomSheet && popoverEl) {
      trapBottomSheetTab(e);
      return;
    }

    if (sortedNodes.length === 0) return;

    if (e.key === 'ArrowDown') {
      e.preventDefault();
      highlightIndex = (clampedIndex + 1) % sortedNodes.length;
      scrollToHighlighted();
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      highlightIndex = (clampedIndex - 1 + sortedNodes.length) % sortedNodes.length;
      scrollToHighlighted();
    } else if (e.key === 'Enter') {
      const target = e.target as HTMLElement | null;
      if (target?.closest('.qs-test-all')) return;
      e.preventDefault();
      if (isSelector && sortedNodes[clampedIndex]) {
        onSelect(sortedNodes[clampedIndex].name);
      }
    }
  }

  let mql: MediaQueryList | null = null;
  let stopReposition: (() => void) | null = null;
  function handleMqlChange(e: MediaQueryListEvent) {
    isBottomSheet = e.matches;
    if (!isBottomSheet) {
      updatePosition();
    }
  }

  onMount(() => {
    if (typeof window !== 'undefined') {
      if (typeof window.matchMedia === 'function') {
        mql = window.matchMedia('(max-width: 768px)');
        isBottomSheet = mql.matches;
        mql.addEventListener('change', handleMqlChange);
      }

      stopReposition = observeViewportReposition(updatePosition);
      window.addEventListener('pointerdown', handlePointerDown, { capture: true });
      window.addEventListener('keydown', handleKeyDown);
    }
  });

  onDestroy(() => {
    if (typeof window !== 'undefined') {
      if (mql) mql.removeEventListener('change', handleMqlChange);
      stopReposition?.();
      stopReposition = null;
      window.removeEventListener('pointerdown', handlePointerDown, { capture: true });
      window.removeEventListener('keydown', handleKeyDown);
    }
  });

  $effect(() => {
    if (!isBottomSheet) return;
    acquireBodyScrollLock();
    return () => {
      releaseBodyScrollLock();
    };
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

  const trackList: Attachment<HTMLElement> = (node) => {
    listEl = node;
    return () => {
      listEl = null;
    };
  };
</script>

{#if isBottomSheet}
  <!-- Затемнение под листом: касание закрывает лист, как в системных листах -->
  <div {@attach portalToBody} class="qs-scrim" aria-hidden="true" onclick={onClose}></div>
{/if}

<div
  {@attach portalToBody}
  {@attach portalFocus(() => anchorEl, { initialFocus: isBottomSheet ? 'container' : 'first' })}
  {@attach popoverPosition}
  {@attach trackVisualViewport}
  class={['qs-popover', { 'qs-bottom-sheet': isBottomSheet }]}
  style={isBottomSheet ? undefined : `top: ${top}px; left: ${left}px;`}
  role="dialog"
  aria-modal={isBottomSheet ? 'true' : 'false'}
  aria-label={$t('proxies.quick_select_title')}
  tabindex="-1"
>
  {#if isBottomSheet}
    <div class="qs-drag-handle" aria-hidden="true" {@attach sheetSwipe}>
      <div class="qs-drag-bar"></div>
    </div>
    <div class="qs-sheet-head" {@attach sheetSwipe}>
      <span class="qs-sheet-title">{groupName}</span>
      {#if onTestAll}
        <button type="button" class="qs-test-all" disabled={testing} onclick={() => onTestAll?.()}>
          <Icon name="activity" size={14} />
          {testing ? $t('proxies.quick_select_testing') : $t('proxies.quick_select_test_all')}
        </button>
      {/if}
    </div>
  {/if}

  <div class="qs-header" {@attach sheetSwipe}>
    <Input
      bare
      size="sm"
      type="search"
      class="qs-search"
      role="combobox"
      ariaLabel={$t('proxies.quick_select_search')}
      aria-expanded="true"
      aria-controls="qs-listbox"
      aria-activedescendant={activeOptionId}
      aria-autocomplete="list"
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
    {@attach trackList}
    id="qs-listbox"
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
        {@const isHighlighted = index === clampedIndex}
        {@const flag = getMissingCountryFlag(node.name)}
        <button
          type="button"
          id={`qs-opt-${index}`}
          class={[
            'qs-item',
            { 'qs-item-active': isHighlighted, 'qs-item-dim': node.bucket === 'bad' }
          ]}
          role="option"
          tabindex="-1"
          aria-selected={isSelected}
          aria-disabled={!isSelector ? 'true' : undefined}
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
    max-height: min(72dvh, calc(var(--vv-height) - var(--safe-top))) !important;
    padding-left: var(--safe-left);
    padding-right: var(--safe-right);
    border-radius: var(--radius-lg) var(--radius-lg) 0 0 !important;
    border-left: 0;
    border-right: 0;
    border-bottom: 0;
    animation: sheetUp var(--duration-move) var(--ease-out);
  }

  .qs-popover.qs-bottom-sheet:global([data-keyboard-open]) {
    bottom: var(--vv-kb-inset) !important;
  }

  .qs-popover.qs-bottom-sheet:global([data-keyboard-open]) .qs-drag-bar {
    opacity: 0;
    transform: scaleX(0.75);
  }

  /* В листе список занимает всю высоту листа, низ — над полоской «домой» */
  .qs-bottom-sheet .qs-list {
    max-height: none;
    padding-bottom: calc(var(--spacing-1) + var(--safe-bottom));
  }

  .qs-popover.qs-bottom-sheet:global([data-keyboard-open]) .qs-list {
    padding-bottom: var(--spacing-1);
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
    font-weight: 600;
  }

  .qs-test-all {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    flex-shrink: 0;
    min-height: 44px;
    padding: 0 var(--spacing-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-full);
    background: var(--bg-card);
    color: var(--accent-text);
    font: inherit;
    font-size: var(--font-size-sm);
    font-weight: 600;
    cursor: pointer;
    touch-action: manipulation;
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
    border-radius: var(--radius-full);
    background: var(--border-strong);
    transition:
      transform var(--transition-fast),
      opacity var(--transition-fast);
  }

  .qs-header {
    padding: var(--spacing-2) var(--spacing-2-5);
    border-bottom: 1px solid var(--border);
    background: var(--bg-card);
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

  @media (max-width: 768px), (pointer: coarse) {
    .qs-item {
      min-height: 44px;
      padding: var(--spacing-2) var(--spacing-3);
    }
  }

  .qs-item.qs-item-active {
    background: var(--hover);
  }

  @media (hover: hover) {
    .qs-item:hover {
      background: var(--hover);
    }

    .qs-test-all:hover:not(:disabled) {
      background: var(--hover);
      border-color: var(--accent);
    }
  }

  .qs-item[aria-selected='true'] {
    color: var(--accent);
    font-weight: 600;
  }

  .qs-item[aria-disabled='true'] {
    cursor: default;
  }

  .qs-item.qs-item-dim .qs-name {
    color: var(--fg-dim);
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
    font-weight: 600;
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

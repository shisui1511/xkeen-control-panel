<script lang="ts">
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../i18n';
  import { formatTimeAgo } from '../lib/batchLatencyTester';
  import {
    portalToBody,
    portalFocus,
    observeViewportReposition,
    clampToViewport
  } from '../lib/portal';

  interface HistoryItem {
    time: string;
    delay: number;
  }

  interface Props {
    proxyName: string;
    history: HistoryItem[];
    anchorEl: HTMLElement | null;
    onclose: () => void;
  }

  let { proxyName, history = [], anchorEl, onclose: onClose }: Props = $props();

  const uid = $props.id();
  const titleId = `${uid}-title`;

  let top = $state(0);
  let left = $state(0);

  let recentHistory = $derived(history.slice(-10));

  function updatePosition(popoverEl: HTMLElement) {
    if (!anchorEl) return;
    const anchorRect = anchorEl.getBoundingClientRect();
    const popoverRect = popoverEl.getBoundingClientRect();

    let desiredTop = anchorRect.bottom + 8;
    const desiredLeft = anchorRect.left + anchorRect.width / 2 - popoverRect.width / 2;

    if (desiredTop + popoverRect.height > window.innerHeight - 8) {
      // Show above anchor if bottom overflows
      desiredTop = anchorRect.top - popoverRect.height - 8;
    }

    const clamped = clampToViewport(
      desiredLeft,
      desiredTop,
      popoverRect.width,
      popoverRect.height,
      8
    );
    top = clamped.top;
    left = clamped.left;
  }

  // Позиция и закрытие всплывающего окна: слушатели живут, пока жив элемент;
  // первое позиционирование читает anchorEl, поэтому смена якоря пересчитывает позицию.
  const popover: Attachment<HTMLElement> = (popoverEl) => {
    const place = () => updatePosition(popoverEl);

    function handlePointerDown(e: PointerEvent) {
      const target = e.target as Node | null;
      if (!popoverEl.contains(target) && (!anchorEl || !anchorEl.contains(target))) {
        onClose();
      }
    }

    function handleKeyDown(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        onClose();
      }
    }

    const stopReposition = observeViewportReposition(place);
    window.addEventListener('pointerdown', handlePointerDown, true);
    window.addEventListener('keydown', handleKeyDown);

    return () => {
      stopReposition();
      window.removeEventListener('pointerdown', handlePointerDown, true);
      window.removeEventListener('keydown', handleKeyDown);
    };
  };

  function getBarHeight(delay: number): number {
    if (delay <= 0) return 100;
    return Math.max(15, Math.min(100, Math.round((delay / 800) * 100)));
  }

  function getBarColor(delay: number): string {
    if (delay <= 0) return 'var(--danger)';
    if (delay < 150) return 'var(--success)';
    if (delay <= 400) return 'var(--warning)';
    return 'var(--danger)';
  }

  function getLatencyBadgeClass(delay: number): string {
    if (delay <= 0) return 'lat bad';
    if (delay < 150) return 'lat ok';
    if (delay <= 400) return 'lat mid';
    return 'lat bad';
  }
</script>

<div
  {@attach portalToBody}
  {@attach portalFocus(() => anchorEl)}
  {@attach popover}
  class="latency-history-popover"
  style="top: {top}px; left: {left}px;"
  role="dialog"
  aria-modal="false"
  aria-labelledby={titleId}
  tabindex="-1"
>
  <div class="popover-header">
    <div class="popover-title" id={titleId} title={proxyName}>
      {$t('proxies.history_title', { nodeName: proxyName })}
    </div>
    <button type="button" class="popover-close-btn" onclick={onClose} aria-label={$t('app.close')}>
      &times;
    </button>
  </div>

  {#if recentHistory.length === 0}
    <div class="popover-empty">
      <div class="empty-title">{$t('proxies.history_empty_title')}</div>
      <div class="empty-desc">{$t('proxies.history_empty_desc')}</div>
    </div>
  {:else}
    <div class="sparkline-section">
      <div class="history-sparkline">
        {#each recentHistory as item, i (i)}
          <div
            class="sparkline-bar"
            style="height: {getBarHeight(item.delay)}%; background-color: {getBarColor(
              item.delay
            )};"
            title="{item.delay > 0
              ? `${item.delay} ${$t('app.ms')}`
              : $t('proxies.rt.status.timeout')} ({formatTimeAgo(
              new Date(item.time).getTime(),
              $t
            )})"
          ></div>
        {/each}
      </div>
    </div>

    <div class="history-list">
      {#each [...recentHistory].reverse() as item, i (i)}
        <div class="history-row">
          <span class="history-time">
            {formatTimeAgo(new Date(item.time).getTime(), $t)}
          </span>
          <span class="history-badge {getLatencyBadgeClass(item.delay)}">
            {item.delay > 0 ? `${item.delay} ${$t('app.ms')}` : $t('proxies.rt.status.timeout')}
          </span>
        </div>
      {/each}
    </div>
  {/if}
</div>

<style>
  .latency-history-popover {
    position: fixed;
    z-index: var(--z-popover);
    width: 280px;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-lg);
    padding: var(--spacing-3-5);
    color: var(--fg-primary);
    font-family: var(--font-family-sans);
    animation: popoverFadeIn var(--duration-fast) var(--ease-out) forwards;
  }

  @keyframes popoverFadeIn {
    from {
      opacity: 0;
      transform: scale(0.96) translateY(-4px);
    }
    to {
      opacity: 1;
      transform: scale(1) translateY(0);
    }
  }

  .popover-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    margin-bottom: var(--spacing-3);
    border-bottom: 1px solid var(--border);
    padding-bottom: var(--spacing-2);
  }

  .popover-title {
    font-size: var(--font-size-sm);
    font-weight: 600;
    color: var(--fg-primary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 220px;
  }

  .popover-close-btn {
    background: transparent;
    border: none;
    color: var(--fg-secondary);
    font-size: var(--font-size-xl);
    line-height: 1;
    cursor: pointer;
    touch-action: manipulation;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 0 var(--spacing-1);
    border-radius: var(--radius-sm);
    transition: color var(--transition-fast);
  }

  .popover-close-btn:hover {
    color: var(--fg-primary);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .popover-close-btn {
      min-width: 44px;
      min-height: 44px;
    }
  }

  .popover-empty {
    padding: var(--spacing-3) 0;
    text-align: center;
  }

  .empty-title {
    font-size: var(--font-size-sm);
    font-weight: 600;
    color: var(--fg-secondary);
    margin-bottom: var(--spacing-1);
  }

  .empty-desc {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    line-height: 1.4;
  }

  .sparkline-section {
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: var(--spacing-2-5);
    margin-bottom: var(--spacing-3);
  }

  .history-sparkline {
    display: flex;
    align-items: flex-end;
    gap: var(--spacing-1-5);
    height: 36px;
    width: 100%;
  }

  .sparkline-bar {
    flex: 1;
    min-width: 6px;
    border-radius: var(--radius-xs);
    transition:
      height var(--transition-move),
      opacity var(--transition-fast);
    cursor: pointer;
  }

  @media (hover: hover) {
    .sparkline-bar:hover {
      opacity: 0.8;
    }
  }

  .history-list {
    max-height: 160px;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1-5);
    padding-right: var(--spacing-1);
    scrollbar-width: thin;
    scrollbar-color: var(--border-strong) transparent;
  }

  .history-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    font-size: var(--font-size-xs);
    padding: var(--spacing-0-5) 0;
  }

  .history-time {
    color: var(--fg-secondary);
  }

  .history-badge {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    font-weight: 600;
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-sm);
  }

  .history-badge.ok {
    background: color-mix(in srgb, var(--success) 15%, transparent);
    color: var(--success);
  }

  .history-badge.mid {
    background: color-mix(in srgb, var(--warning) 15%, transparent);
    color: var(--warning);
  }

  .history-badge.bad {
    background: color-mix(in srgb, var(--danger) 15%, transparent);
    color: var(--danger);
  }
</style>

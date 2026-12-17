<script lang="ts">
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../../i18n';
  import { portalToBody, observeViewportReposition, clampToViewport } from '../../lib/portal';
  import type { GroupHealthStats } from '../../lib/proxyStats';

  interface Props {
    stats: GroupHealthStats;
    compact?: boolean;
  }

  let { stats, compact = false }: Props = $props();

  let barEl: HTMLElement | null = $state(null);
  let trackEl: HTMLElement | null = $state(null);
  let isHovered = $state(false);
  let isPinned = $state(false);

  let rows = $derived.by(() => {
    const list: { label: string; count: number; pct: number; colorClass: string }[] = [];
    if (stats.fast > 0) {
      list.push({
        label: $t('proxies.health_fast'),
        count: stats.fast,
        pct: stats.fastPct,
        colorClass: 'color-fast'
      });
    }
    if (stats.mid > 0) {
      list.push({
        label: $t('proxies.health_mid'),
        count: stats.mid,
        pct: stats.midPct,
        colorClass: 'color-mid'
      });
    }
    if (stats.bad > 0) {
      list.push({
        label: $t('proxies.health_bad'),
        count: stats.bad,
        pct: stats.badPct,
        colorClass: 'color-bad'
      });
    }
    if (stats.unchecked > 0) {
      list.push({
        label: $t('proxies.health_unchecked'),
        count: stats.unchecked,
        pct: stats.uncheckedPct,
        colorClass: 'color-unchecked'
      });
    }
    if (stats.system > 0) {
      list.push({
        label: $t('proxies.health_system'),
        count: stats.system,
        pct: stats.systemPct,
        colorClass: 'color-system'
      });
    }
    return list;
  });

  let isTooltipOpen = $derived((isHovered || isPinned) && rows.length > 0);

  let ariaSummary = $derived(
    rows.map((r) => `${r.label}: ${r.count} (${r.pct}%)`).join(', ') ||
      $t('proxies.health_unchecked')
  );

  const tooltipPosition: Attachment<HTMLElement> = (node) => {
    const place = () => {
      const anchor = trackEl ?? barEl;
      if (!anchor) return;
      const barRect = anchor.getBoundingClientRect();
      const tooltipRect = node.getBoundingClientRect();

      let desiredTop = barRect.top - tooltipRect.height - 8;
      const desiredLeft = barRect.left + barRect.width / 2 - tooltipRect.width / 2;

      if (desiredTop < 8) {
        desiredTop = barRect.bottom + 8;
      }

      const clamped = clampToViewport(
        desiredLeft,
        desiredTop,
        tooltipRect.width,
        tooltipRect.height,
        8
      );
      node.style.top = `${clamped.top}px`;
      node.style.left = `${clamped.left}px`;
    };

    const handlePointerDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (!node.contains(target) && !barEl?.contains(target)) {
        isPinned = false;
        isHovered = false;
      }
    };

    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        isPinned = false;
        isHovered = false;
      }
    };

    const stopReposition = observeViewportReposition(place);
    window.addEventListener('pointerdown', handlePointerDown, true);
    window.addEventListener('keydown', handleKeyDown);
    return () => {
      stopReposition();
      window.removeEventListener('pointerdown', handlePointerDown, true);
      window.removeEventListener('keydown', handleKeyDown);
    };
  };
</script>

<button
  type="button"
  bind:this={barEl}
  class="health-bar tap-zone-44"
  class:compact
  data-stop-head-click
  aria-label={ariaSummary}
  aria-expanded={rows.length > 0 ? isTooltipOpen : undefined}
  onpointerenter={(e) => {
    if (e.pointerType === 'mouse') isHovered = true;
  }}
  onpointerleave={(e) => {
    if (e.pointerType === 'mouse') isHovered = false;
  }}
  onfocus={() => {
    if (barEl?.matches(':focus-visible')) isHovered = true;
  }}
  onblur={() => {
    isHovered = false;
  }}
  onclick={(e) => {
    e.stopPropagation();
    isPinned = !isPinned;
    if (!isPinned) isHovered = false;
  }}
>
  <span class="health-track" bind:this={trackEl}>
    {#if stats.fastPct > 0}
      <span class="health-segment fast" style="width: {stats.fastPct}%;"></span>
    {/if}
    {#if stats.midPct > 0}
      <span class="health-segment mid" style="width: {stats.midPct}%;"></span>
    {/if}
    {#if stats.badPct > 0}
      <span class="health-segment bad" style="width: {stats.badPct}%;"></span>
    {/if}
    {#if stats.uncheckedPct > 0}
      <span class="health-segment unchecked" style="width: {stats.uncheckedPct}%;"></span>
    {/if}
    {#if stats.systemPct > 0}
      <span class="health-segment system" style="width: {stats.systemPct}%;"></span>
    {/if}
  </span>
</button>

{#if isTooltipOpen}
  <div {@attach portalToBody} {@attach tooltipPosition} class="health-tooltip">
    {#each rows as row (row.colorClass)}
      <div class="ht-row">
        <span class="ht-dot {row.colorClass}"></span>
        <span class="ht-label">{row.label}:</span>
        <span class="ht-count">{row.count}</span>
        <span class="ht-pct">({row.pct}%)</span>
      </div>
    {/each}
  </div>
{/if}

<style>
  .health-bar {
    display: flex;
    align-items: center;
    width: calc(100% - var(--spacing-8));
    margin: var(--spacing-1-5) var(--spacing-4) var(--spacing-2-5);
    border-radius: var(--radius-sm);
    height: 4px;
    overflow: visible;
    background: transparent;
    cursor: pointer;
    touch-action: manipulation;
    border: none;
    padding: 0;
    font: inherit;
    box-sizing: border-box;
  }

  .health-bar.compact {
    width: 64px;
    min-width: 64px;
    max-width: 64px;
    height: 6px;
    margin: 0 var(--spacing-1);
    flex: 0 0 64px;
  }

  .health-track {
    display: flex;
    width: 100%;
    height: 4px;
    border-radius: var(--radius-sm);
    overflow: hidden;
    background: var(--bg-elevated);
    transition: height var(--transition-fast);
  }

  .health-bar.compact .health-track {
    height: 6px;
  }

  @media (hover: hover) {
    .health-bar:hover {
      outline: 2px solid var(--accent);
      outline-offset: 2px;
    }

    .health-bar:hover .health-track {
      height: 6px;
    }
  }

  .health-bar:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .health-bar {
      min-height: 44px;
      height: auto;
      margin-top: 0;
      margin-bottom: 0;
    }

    .health-bar.compact {
      min-height: 44px;
      height: auto;
    }
  }

  .health-segment {
    display: block;
    height: 100%;
    transition: width var(--duration-slow) var(--ease-out);
  }

  .health-segment.fast {
    background-color: var(--success);
  }

  .health-segment.mid {
    background-color: var(--warning);
  }

  .health-segment.bad {
    background-color: var(--danger);
  }

  .health-segment.unchecked {
    background-color: var(--fg-dim);
  }

  .health-segment.system {
    background-color: var(--border-strong);
  }

  .health-tooltip {
    position: fixed;
    z-index: var(--z-popover);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    padding: var(--spacing-2) var(--spacing-2-5);
    font-size: var(--font-size-xs);
    color: var(--fg-primary);
    box-shadow: var(--shadow-md);
    pointer-events: none;
    white-space: nowrap;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
  }

  .ht-row {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    line-height: 1.2;
  }

  .ht-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  .ht-dot.color-fast {
    background: var(--success);
  }

  .ht-dot.color-mid {
    background: var(--warning);
  }

  .ht-dot.color-bad {
    background: var(--danger);
  }

  .ht-dot.color-unchecked {
    background: var(--fg-dim);
  }

  .ht-dot.color-system {
    background: var(--border-strong);
  }

  .ht-label {
    color: var(--fg-secondary);
  }

  .ht-count {
    font-weight: 600;
    color: var(--fg-primary);
  }

  .ht-pct {
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
  }
</style>

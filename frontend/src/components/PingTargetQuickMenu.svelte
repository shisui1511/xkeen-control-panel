<script lang="ts">
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../i18n';
  import { pingTargetStore, setPingTargetConfig, type PingPreset } from '../lib/pingTargetStore';
  import {
    clampToViewport,
    observeViewportReposition,
    portalFocus,
    portalToBody
  } from '../lib/portal';

  let isOpen = $state(false);

  let config = $derived($pingTargetStore);

  function toggleOpen() {
    isOpen = !isOpen;
  }

  function handlePresetSelect(preset: PingPreset) {
    setPingTargetConfig({ preset });
  }

  function handleTimeoutSelect(timeoutMs: number) {
    setPingTargetConfig({ timeoutMs });
  }

  function getTimeoutLabel(ms: number): string {
    switch (ms) {
      case 2000:
        return $t('settings.ping_timeout_2s');
      case 5000:
        return $t('settings.ping_timeout_5s');
      case 8000:
        return $t('settings.ping_timeout_8s');
      case 10000:
        return $t('settings.ping_timeout_10s');
      default:
        return $t('settings.ping_timeout_chip', { sec: ms / 1000 });
    }
  }

  let containerEl: HTMLDivElement | null = null;
  const trackContainer: Attachment<HTMLDivElement> = (el) => {
    containerEl = el;
    return () => {
      containerEl = null;
    };
  };

  // Выпадающее меню порталируется в body и зажимается в границах вьюпорта.
  const positionDropdown: Attachment<HTMLElement> = (dropdown) => {
    const place = () => {
      if (!containerEl) return;
      const anchor = containerEl.getBoundingClientRect();
      const rect = dropdown.getBoundingClientRect();
      const width = rect.width || 220;
      const height = rect.height || 260;
      let desiredTop = anchor.bottom + 6;
      if (desiredTop + height > window.innerHeight - 8 && anchor.top - height - 6 >= 8) {
        desiredTop = anchor.top - height - 6;
      }
      const pos = clampToViewport(anchor.right - width, desiredTop, width, height, 8);
      dropdown.style.left = `${pos.left}px`;
      dropdown.style.top = `${pos.top}px`;
    };

    function handlePointerDown(e: PointerEvent) {
      const target = e.target as Node | null;
      if (!dropdown.contains(target) && !containerEl?.contains(target)) {
        isOpen = false;
      }
    }

    function handleKeyDown(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        isOpen = false;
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
</script>

<div class="quick-ping-menu-container" {@attach trackContainer}>
  <button
    type="button"
    class="btn btn-ghost btn-icon-only ping-menu-btn {isOpen ? 'active' : ''}"
    onclick={toggleOpen}
    title={$t('settings.ping_target_title')}
    aria-label={$t('settings.ping_target_title')}
    aria-haspopup="true"
    aria-expanded={isOpen}
  >
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      <circle cx="12" cy="12" r="3"></circle>
      <path
        d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1 0 2.83 2 2 0 0 1-2.83 0l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-2 2 2 2 0 0 1-2-2v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83 0 2 2 0 0 1 0-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1-2-2 2 2 0 0 1 2-2h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 0-2.83 2 2 0 0 1 2.83 0l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 2-2 2 2 0 0 1 2 2v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 0 2 2 0 0 1 0 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 2 2 2 2 0 0 1-2 2h-.09a1.65 1.65 0 0 0-1.51 1z"
      ></path>
    </svg>
  </button>

  {#if isOpen}
    <div
      {@attach portalToBody}
      {@attach positionDropdown}
      {@attach portalFocus(() => containerEl?.querySelector<HTMLElement>('.ping-menu-btn'))}
      class="quick-ping-dropdown"
      role="menu"
      tabindex="-1"
      aria-label={$t('settings.ping_target_title')}
    >
      <div class="dropdown-header">
        {$t('settings.ping_target_title')}
      </div>

      <div class="dropdown-section" role="group" aria-label={$t('settings.ping_preset_label')}>
        <div class="section-title">{$t('settings.ping_preset_label')}</div>
        <button
          type="button"
          role="menuitemradio"
          aria-checked={config.preset === 'google'}
          class="dropdown-item {config.preset === 'google' ? 'selected' : ''}"
          onclick={() => handlePresetSelect('google')}
        >
          <span>{$t('settings.ping_preset_google')}</span>
          {#if config.preset === 'google'}<span class="check-mark" aria-hidden="true">✓</span>{/if}
        </button>
        <button
          type="button"
          role="menuitemradio"
          aria-checked={config.preset === 'cloudflare'}
          class="dropdown-item {config.preset === 'cloudflare' ? 'selected' : ''}"
          onclick={() => handlePresetSelect('cloudflare')}
        >
          <span>{$t('settings.ping_preset_cloudflare')}</span>
          {#if config.preset === 'cloudflare'}
            <span class="check-mark" aria-hidden="true">✓</span>
          {/if}
        </button>
        <button
          type="button"
          role="menuitemradio"
          aria-checked={config.preset === 'yandex'}
          class="dropdown-item {config.preset === 'yandex' ? 'selected' : ''}"
          onclick={() => handlePresetSelect('yandex')}
        >
          <span>{$t('settings.ping_preset_yandex')}</span>
          {#if config.preset === 'yandex'}<span class="check-mark" aria-hidden="true">✓</span>{/if}
        </button>
        <button
          type="button"
          role="menuitemradio"
          aria-checked={config.preset === 'custom'}
          class="dropdown-item {config.preset === 'custom' ? 'selected' : ''}"
          onclick={() => handlePresetSelect('custom')}
        >
          <span>{$t('settings.ping_preset_custom')}</span>
          {#if config.preset === 'custom'}<span class="check-mark" aria-hidden="true">✓</span>{/if}
        </button>
      </div>

      <div class="dropdown-divider" role="separator"></div>

      <div class="dropdown-section" role="group" aria-label={$t('settings.ping_timeout_label')}>
        <div class="section-title">{$t('settings.ping_timeout_label')}</div>
        <div class="timeout-chips">
          {#each [2000, 5000, 8000, 10000] as to (to)}
            <button
              type="button"
              role="menuitemradio"
              aria-checked={config.timeoutMs === to}
              title={getTimeoutLabel(to)}
              aria-label={getTimeoutLabel(to)}
              class="timeout-chip {config.timeoutMs === to ? 'selected' : ''}"
              onclick={() => handleTimeoutSelect(to)}
            >
              {$t('settings.ping_timeout_chip', { sec: to / 1000 })}
            </button>
          {/each}
        </div>
      </div>
    </div>
  {/if}
</div>

<style>
  .quick-ping-menu-container {
    position: relative;
    display: inline-flex;
  }

  .ping-menu-btn {
    color: var(--fg-secondary);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--bg-card);
    transition:
      color var(--transition-fast),
      background var(--transition-fast),
      border-color var(--transition-fast);
  }

  .ping-menu-btn.active {
    color: var(--fg-primary);
    border-color: var(--accent);
    background: var(--hover);
  }

  @media (hover: hover) {
    .ping-menu-btn:hover {
      color: var(--fg-primary);
      border-color: var(--accent);
      background: var(--hover);
    }
  }

  .quick-ping-dropdown {
    position: fixed;
    z-index: var(--z-popover);
    width: 220px;
    background: var(--bg-elevated);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-lg);
    padding: var(--spacing-2) 0;
    animation: menuSlide var(--duration-fast) var(--ease-out) forwards;
  }

  @keyframes menuSlide {
    from {
      opacity: 0;
      transform: translateY(-4px);
    }
    to {
      opacity: 1;
      transform: translateY(0);
    }
  }

  .dropdown-header {
    font-size: var(--font-size-xs);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--fg-dim);
    padding: var(--spacing-1) var(--spacing-3) var(--spacing-1-5);
  }

  .dropdown-section {
    padding: var(--spacing-0-5) var(--spacing-1-5);
  }

  .section-title {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    padding: var(--spacing-0-5) var(--spacing-1-5) var(--spacing-1);
    font-weight: 600;
  }

  .dropdown-item {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: var(--spacing-1-5) var(--spacing-2);
    background: transparent;
    border: none;
    border-radius: var(--radius-sm);
    color: var(--fg-primary);
    font-size: var(--font-size-xs);
    cursor: pointer;
    text-align: left;
    transition: background var(--transition-fast);
  }

  @media (hover: hover) {
    .dropdown-item:hover {
      background: var(--hover);
    }
  }

  .dropdown-item.selected {
    color: var(--accent);
    font-weight: 600;
    background: color-mix(in srgb, var(--accent) 8%, transparent);
  }

  .check-mark {
    font-size: var(--font-size-xs);
    color: var(--accent);
  }

  .dropdown-divider {
    height: 1px;
    background: var(--border);
    margin: var(--spacing-1-5) 0;
  }

  .timeout-chips {
    display: flex;
    gap: var(--spacing-1);
    padding: var(--spacing-0-5) var(--spacing-1);
  }

  .timeout-chip {
    flex: 1;
    padding: var(--spacing-1) 0;
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
    text-align: center;
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--fg-secondary);
    cursor: pointer;
    transition:
      color var(--transition-fast),
      background var(--transition-fast),
      border-color var(--transition-fast);
  }

  @media (hover: hover) {
    .timeout-chip:hover {
      border-color: var(--border-strong);
      color: var(--fg-primary);
    }
  }

  .timeout-chip.selected {
    background: var(--accent);
    color: var(--btn-primary-text);
    border-color: var(--accent);
    font-weight: 600;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .dropdown-item,
    .timeout-chip {
      min-height: 44px;
    }
  }
</style>

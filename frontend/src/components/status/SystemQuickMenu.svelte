<script lang="ts">
  import type { Attachment } from 'svelte/attachments';
  import { fade, DURATION } from '../../lib/motion.svelte';
  import {
    clampToViewport,
    observeViewportReposition,
    portalFocus,
    portalToBody
  } from '../../lib/portal';
  import { t } from '../../i18n';
  import {
    showToast,
    showConfirm,
    fetchCapabilities,
    capabilities,
    isConflict
  } from '../../stores';
  import { anyKernelInstalled } from '../../lib/navCaps';
  import { serviceAction } from '../../lib/serviceControl';
  import Icon from '../../lib/components/Icon.svelte';

  let {
    open: isOpen = false,
    activeKernel = '',
    isXkeenRunning = true,
    anchorEl = null,
    onclose: onClose,
    onSwitchTab
  }: {
    open: boolean;
    activeKernel?: string;
    isXkeenRunning?: boolean;
    anchorEl?: HTMLElement | null;
    onclose: () => void;
    onSwitchTab: (tab: string) => void;
  } = $props();

  // Запуск службы недоступен без XKeen и без ядер. Пока capabilities не
  // загружены (null), кнопка не блокируется: это не «нет ядер».
  const startBlockedReason = $derived(
    isXkeenRunning
      ? null
      : $isConflict
        ? $t('kernel.conflict_blocked')
        : $capabilities?.xkeen_installed === false
          ? $t('svc.start_disabled_no_xkeen')
          : anyKernelInstalled($capabilities) === false
            ? $t('svc.start_disabled_no_kernel')
            : null
  );

  const hasNamedKernel = $derived(Boolean(activeKernel && activeKernel !== 'none'));
  const kernelName = $derived(
    hasNamedKernel ? activeKernel.charAt(0).toUpperCase() + activeKernel.slice(1) : activeKernel
  );

  let isRestartingKernel = $state(false);
  let isRestartingXkeen = $state(false);
  let isTogglingService = $state(false);

  // Позиционирование поповера с зажимом к краям вьюпорта и rAF-пересчётом при scroll/resize.
  const positionMenu: Attachment<HTMLElement> = (menu) => {
    const place = () => {
      if (!anchorEl) return;
      const rect = anchorEl.getBoundingClientRect();
      const menuRect = menu.getBoundingClientRect();
      const menuWidth = menuRect.width || 256;
      const menuHeight = menuRect.height || 270;
      const vpW = window.innerWidth;
      const vpH = window.innerHeight;

      let x = rect.right + 8;
      let y = rect.top;

      if (vpW <= 768) {
        x = (vpW - menuWidth) / 2;
        y = rect.bottom + 8;
        if (y + menuHeight > vpH - 8 && rect.top - menuHeight - 8 >= 8) {
          y = rect.top - menuHeight - 8;
        }
      } else {
        if (x + menuWidth > vpW - 8) {
          x = rect.left - menuWidth - 8;
        }
        if (rect.top + menuHeight > vpH - 8) {
          y = rect.bottom - menuHeight;
        }
      }

      const pos = clampToViewport(x, y, menuWidth, menuHeight, 8);
      menu.style.left = `${pos.left}px`;
      menu.style.top = `${pos.top}px`;
    };

    return observeViewportReposition(place);
  };

  async function handleRestartKernel() {
    if (isRestartingKernel || $isConflict) return;
    isRestartingKernel = true;

    showToast(
      'info',
      hasNamedKernel
        ? $t('capsule.toast_restarting_kernel', { kernel: kernelName })
        : $t('capsule.toast_restarting_kernel_generic')
    );
    onClose();

    try {
      await serviceAction('restart');
      await fetchCapabilities();
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e?.message || $t('app.error'));
    } finally {
      isRestartingKernel = false;
    }
  }

  async function handleRestartXkeen() {
    if (isRestartingXkeen || $isConflict) return;
    isRestartingXkeen = true;

    showToast('info', $t('capsule.toast_restarting_xkeen'));
    onClose();

    try {
      await serviceAction('restart');
      await fetchCapabilities();
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e?.message || $t('app.error'));
    } finally {
      isRestartingXkeen = false;
    }
  }

  async function handleToggleService() {
    if (isTogglingService) return;
    if (!isXkeenRunning && startBlockedReason) return;

    if (isXkeenRunning) {
      const ok = await showConfirm({
        title: $t('capsule.confirm_stop_title'),
        message: $t('capsule.confirm_stop_message'),
        confirmLabel: $t('capsule.stop_service'),
        cancelLabel: $t('app.cancel'),
        variant: 'danger'
      });
      if (!ok) return;

      isTogglingService = true;
      onClose();

      try {
        await serviceAction('stop');
        await fetchCapabilities();
        showToast('warning', $t('capsule.stop_service'));
      } catch (e: any) {
        if (e?.status === 401) return;
        showToast('error', e?.message || $t('app.error'));
      } finally {
        isTogglingService = false;
      }
    } else {
      isTogglingService = true;
      onClose();

      try {
        await serviceAction('start');
        await fetchCapabilities();
        showToast('success', $t('capsule.start_service'));
      } catch (e: any) {
        if (e?.status === 401) return;
        showToast('error', e?.message || $t('app.error'));
      } finally {
        isTogglingService = false;
      }
    }
  }

  function handleKeydown(e: KeyboardEvent) {
    if (!isOpen) return;
    if (e.key === 'Escape') {
      e.stopPropagation();
      onClose();
    }
  }

  // Закрытие по Escape и по клику вне меню, пока оно открыто.
  const dismissMenu: Attachment<HTMLElement> = (menu) => {
    const handleDocumentClick = (e: MouseEvent) => {
      if (!isOpen) return;
      const target = e.target as Node;
      if (anchorEl && anchorEl.contains(target)) return;
      if (!menu.contains(target)) {
        onClose();
      }
    };
    document.addEventListener('keydown', handleKeydown, true);
    // Attach click with microtask delay so trigger click doesn't close it instantly
    const timer = setTimeout(() => {
      document.addEventListener('click', handleDocumentClick);
    }, 0);
    return () => {
      clearTimeout(timer);
      document.removeEventListener('keydown', handleKeydown, true);
      document.removeEventListener('click', handleDocumentClick);
    };
  };
</script>

{#if isOpen}
  <div
    {@attach portalToBody}
    {@attach positionMenu}
    {@attach dismissMenu}
    {@attach portalFocus(() => anchorEl)}
    class="system-quick-menu"
    role="menu"
    aria-label={$t('capsule.quick_actions')}
    tabindex="-1"
    transition:fade={{ duration: DURATION.fast }}
  >
    <div class="menu-header">
      <div class="menu-title-row">
        <span class="menu-title">{$t('capsule.quick_actions')}</span>
        {#if $isConflict}
          <span class="badge-kernel">{$t('kernel.state_conflict')}</span>
        {:else if activeKernel}
          <span class="badge-kernel">{kernelName}</span>
        {/if}
      </div>
    </div>

    <div class="menu-section" role="group">
      <button
        type="button"
        role="menuitem"
        class="menu-item action-btn"
        onclick={handleRestartKernel}
        disabled={isRestartingKernel || $isConflict}
        title={$isConflict ? $t('kernel.conflict_blocked') : undefined}
      >
        <span class={['item-icon restart-icon', isRestartingKernel && 'spinning']}>
          <Icon name="refresh" size={15} />
        </span>
        <span class="item-label">
          {hasNamedKernel
            ? $t('capsule.restart_kernel', { kernel: kernelName })
            : $t('capsule.restart_kernel_generic')}
        </span>
      </button>

      <button
        type="button"
        role="menuitem"
        class="menu-item action-btn"
        onclick={handleRestartXkeen}
        disabled={isRestartingXkeen || $isConflict}
        title={$isConflict ? $t('kernel.conflict_blocked') : undefined}
      >
        <span class={['item-icon', isRestartingXkeen && 'spinning']}>
          <Icon name="services" size={15} />
        </span>
        <span class="item-label">{$t('capsule.restart_xkeen')}</span>
      </button>

      <button
        type="button"
        role="menuitem"
        class={['menu-item action-btn', isXkeenRunning ? 'danger-btn' : 'success-btn']}
        onclick={handleToggleService}
        disabled={isTogglingService || !!startBlockedReason}
        title={startBlockedReason ?? undefined}
      >
        <span class="item-icon">
          {#if isXkeenRunning}
            <Icon name="stop" size={15} />
          {:else}
            <Icon name="play" size={15} />
          {/if}
        </span>
        <span class="item-label">
          {isXkeenRunning ? $t('capsule.stop_service') : $t('capsule.start_service')}
        </span>
      </button>
    </div>

    <div class="menu-divider" role="separator"></div>

    <div class="menu-section nav-section" role="group">
      <button
        type="button"
        role="menuitem"
        class="menu-item nav-btn"
        onclick={() => {
          onSwitchTab('logs');
          onClose();
        }}
      >
        <span class="item-icon"><Icon name="logs" size={15} /></span>
        <span class="item-label">{$t('capsule.nav_logs')}</span>
      </button>

      <button
        type="button"
        role="menuitem"
        class="menu-item nav-btn"
        onclick={() => {
          onSwitchTab('services');
          onClose();
        }}
      >
        <span class="item-icon"><Icon name="services" size={15} /></span>
        <span class="item-label">{$t('capsule.nav_services')}</span>
      </button>

      <button
        type="button"
        role="menuitem"
        class="menu-item nav-btn"
        onclick={() => {
          onSwitchTab('traffic');
          onClose();
        }}
      >
        <span class="item-icon"><Icon name="traffic" size={15} /></span>
        <span class="item-label">{$t('capsule.nav_traffic')}</span>
      </button>
    </div>
  </div>
{/if}

<style>
  .system-quick-menu {
    position: fixed;
    min-width: 256px;
    width: max-content;
    max-width: calc(100vw - var(--spacing-4));
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-lg);
    padding: var(--spacing-1-5);
    z-index: var(--z-popover);
    user-select: none;
    animation: menu-pop var(--duration-fast) var(--ease-out);
  }

  @supports (backdrop-filter: blur(1px)) or (-webkit-backdrop-filter: blur(1px)) {
    .system-quick-menu {
      background: color-mix(in srgb, var(--bg-card) 92%, transparent);
      -webkit-backdrop-filter: blur(var(--blur-chrome));
      backdrop-filter: blur(var(--blur-chrome));
    }
  }

  @media (forced-colors: active) {
    .system-quick-menu {
      background: Canvas;
      color: CanvasText;
      border-color: CanvasText;
      -webkit-backdrop-filter: none;
      backdrop-filter: none;
    }
  }

  @keyframes menu-pop {
    from {
      opacity: 0;
      transform: translateY(-4px) scale(0.98);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }

  .menu-header {
    padding: var(--spacing-1-5) var(--spacing-2-5) var(--spacing-2);
    border-bottom: 1px solid var(--border-light);
    margin-bottom: var(--spacing-1);
  }

  .menu-title-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
  }

  .menu-title {
    font-size: var(--font-size-xs);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--fg-dim);
  }

  .badge-kernel {
    font-size: var(--font-size-xs);
    font-weight: 600;
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--accent) 15%, transparent);
    color: var(--accent);
    border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
  }

  .menu-section {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
  }

  .menu-divider {
    height: 1px;
    background: var(--border-light);
    margin: var(--spacing-1) 0;
  }

  .menu-item {
    display: flex;
    align-items: center;
    gap: var(--spacing-2-5);
    width: 100%;
    padding: var(--spacing-2) var(--spacing-2-5);
    background: transparent;
    border: none;
    border-radius: var(--radius-sm);
    color: var(--fg-primary);
    font-size: var(--font-size-sm);
    font-weight: 500;
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--transition-fast),
      color var(--transition-fast),
      transform var(--transition-fast);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .menu-item {
      min-height: 44px;
    }
  }

  @media (hover: hover) {
    .menu-item:hover:not(:disabled) {
      background: var(--hover);
      color: var(--fg-primary);
    }

    .menu-item:hover:not(:disabled) .item-icon {
      color: var(--accent);
    }

    .danger-btn:hover:not(:disabled) .item-icon {
      color: var(--danger);
    }

    .success-btn:hover:not(:disabled) .item-icon {
      color: var(--success);
    }
  }

  .menu-item:active:not(:disabled) {
    transform: scale(0.99);
  }

  .menu-item:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .item-icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 18px;
    height: 18px;
    color: var(--fg-dim);
  }

  .spinning {
    animation: spin var(--duration-spin) linear infinite;
  }

  @media (prefers-reduced-motion: reduce) {
    .system-quick-menu,
    .spinning {
      animation: none;
    }
  }

  :global(:root[data-motion='reduced']) .system-quick-menu,
  :global(:root[data-motion='reduced']) .spinning {
    animation: none;
  }

  .item-label {
    flex: 1;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
</style>

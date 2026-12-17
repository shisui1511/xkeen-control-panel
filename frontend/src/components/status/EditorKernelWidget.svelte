<script lang="ts">
  import { t } from '../../i18n';
  import { showToast, fetchCapabilities, isConflict } from '../../stores';
  import { serviceAction } from '../../lib/serviceControl';
  import { isServiceRestarting } from '../../lib/serviceGrace';
  import Icon from '../../lib/components/Icon.svelte';

  let {
    activeKernel = '',
    onRestart
  }: {
    activeKernel?: string;
    onRestart?: () => void;
  } = $props();

  let isRestarting = $state(false);

  let ledClass = $derived.by(() => {
    if ($isServiceRestarting || isRestarting) return 'led-amber-pulse';
    if ($isConflict) return 'led-red';
    if (activeKernel && activeKernel !== 'none') return 'led-green';
    return 'led-gray';
  });

  let hasNamedKernel = $derived(Boolean(activeKernel && activeKernel !== 'none'));

  let kernelName = $derived.by(() => {
    if ($isConflict) return $t('kernel.state_conflict');
    if (!hasNamedKernel) return $t('capsule.kernel_generic');
    return activeKernel.charAt(0).toUpperCase() + activeKernel.slice(1);
  });

  let restartLabel = $derived(
    hasNamedKernel
      ? $t('capsule.restart_kernel', { kernel: kernelName })
      : $t('capsule.restart_kernel_generic')
  );

  async function handleQuickRestart(e: MouseEvent) {
    e.stopPropagation();
    if (isRestarting || $isServiceRestarting || $isConflict) return;

    isRestarting = true;

    showToast(
      'info',
      hasNamedKernel
        ? $t('capsule.toast_restarting_kernel', { kernel: kernelName })
        : $t('capsule.toast_restarting_kernel_generic')
    );
    if (onRestart) onRestart();

    try {
      await serviceAction('restart');
      await fetchCapabilities();
    } catch (e: any) {
      if (e?.status === 401) return;
      showToast('error', e?.message || $t('app.error'));
    } finally {
      isRestarting = false;
    }
  }
</script>

<div
  class="editor-kernel-widget"
  title={$isConflict ? $t('kernel.conflict_blocked') : restartLabel}
>
  <div class="widget-status">
    <span class="led-dot {ledClass}"></span>
    <span class="widget-name">{kernelName}</span>
  </div>
  <button
    type="button"
    class="widget-restart-btn"
    onclick={handleQuickRestart}
    disabled={isRestarting || $isServiceRestarting || $isConflict}
    title={$isConflict ? $t('kernel.conflict_blocked') : undefined}
    aria-label={$isConflict ? `${restartLabel}: ${$t('kernel.conflict_blocked')}` : restartLabel}
  >
    <span class={['icon-wrap', { spinning: isRestarting || $isServiceRestarting }]}>
      <Icon name="refresh" size={13} />
    </span>
  </button>
</div>

<style>
  .editor-kernel-widget {
    display: inline-flex;
    align-items: center;
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    height: 28px;
    padding: 0 var(--spacing-1) 0 var(--spacing-2);
    gap: var(--spacing-1-5);
    user-select: none;
  }

  .widget-status {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .widget-name {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-primary);
  }

  .led-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  .led-green {
    background-color: var(--success);
    box-shadow: 0 0 5px color-mix(in srgb, var(--success) 55%, transparent);
  }

  .led-red {
    background-color: var(--danger);
    box-shadow: 0 0 5px color-mix(in srgb, var(--danger) 55%, transparent);
  }

  .led-amber-pulse {
    background-color: var(--warning);
    box-shadow: 0 0 7px color-mix(in srgb, var(--warning) 65%, transparent);
    animation: pulse-amber var(--duration-pulse) infinite ease-in-out;
  }

  .led-gray {
    background-color: var(--fg-dim);
  }

  @keyframes pulse-amber {
    0%,
    100% {
      opacity: 1;
      transform: scale(1);
    }
    50% {
      opacity: 0.4;
      transform: scale(1.2);
    }
  }

  .widget-restart-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 20px;
    height: 20px;
    padding: 0;
    background: transparent;
    border: none;
    border-radius: var(--radius-sm);
    color: var(--fg-dim);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background var(--transition-fast),
      color var(--transition-fast);
  }

  @media (hover: hover) {
    .widget-restart-btn:hover:not(:disabled) {
      background: var(--hover);
      color: var(--accent);
    }
  }

  .widget-restart-btn:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .icon-wrap {
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .spinning {
    animation: spin var(--duration-spin) linear infinite;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .editor-kernel-widget {
      min-height: var(--btn-h);
      height: auto;
      padding: 0 0 0 var(--spacing-2);
      gap: var(--spacing-2);
    }

    .widget-restart-btn {
      min-width: 44px;
      min-height: 44px;
      width: 44px;
      height: 44px;
    }
  }
</style>

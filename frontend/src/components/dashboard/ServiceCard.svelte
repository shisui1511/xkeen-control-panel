<script lang="ts">
  import { t } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import Badge from '../Badge.svelte';
  import Button from '../Button.svelte';
  import StatusBadge from '../StatusBadge.svelte';
  import Modal from '../Modal.svelte';

  let {
    name,
    serviceId,
    status = 'loading',
    version = '',
    isActiveKernel = false,
    isInstalled = true,
    isInsecureLan = false,
    startDisabledReason = '',
    mutationBlockedReason = '',
    showInstallLink = true,
    onRestart,
    onStart,
    onStop,
    onMigrate
  }: {
    name: string;
    serviceId: string;
    status: string;
    version?: string;
    isActiveKernel?: boolean;
    isInstalled?: boolean;
    isInsecureLan?: boolean;
    /** Причина, по которой «Запустить» неактивна (например, не установлено ни одно ядро); пусто — кнопка доступна. */
    startDisabledReason?: string;
    /** Причина блокировки запуска и перезапуска, например конфликт ядер; пусто — доступны. */
    mutationBlockedReason?: string;
    /** Ссылка «Установить» в строке; скрыта, когда ту же установку уже предлагает баннер следующего шага. */
    showInstallLink?: boolean;
    onRestart?: () => Promise<void> | void;
    onStart?: () => Promise<void> | void;
    onStop?: () => Promise<void> | void;
    onMigrate?: () => void;
  } = $props();

  // Телефон: перезапуск и остановку легко задеть случайно, поэтому они живут
  // в листе действий за кнопкой «⋯»; на виду остаётся только «Запустить».
  let sheetOpen = $state(false);

  async function fromSheet(action: () => Promise<void>) {
    sheetOpen = false;
    await action();
  }

  let isRestarting = $state(false);
  let isStarting = $state(false);
  let isStopping = $state(false);

  const isBusy = $derived(isRestarting || isStarting || isStopping);

  // Блокировка запуска приоритетнее причины «нет ядра»: конфликт объясняет всё сразу.
  const startBlocked = $derived(mutationBlockedReason || startDisabledReason);

  const isRunning = $derived(status === 'running');
  const isStopped = $derived(status === 'stopped');
  const isNotInstalled = $derived(status === 'not_installed' || isInstalled === false);
  const isError = $derived(status === 'error');
  const isLoading = $derived(status === 'loading');

  const statusVariant = $derived.by(() => {
    if (isRunning) return 'running' as const;
    if (isLoading) return 'warning' as const;
    if (isNotInstalled) return 'idle' as const;
    if (isStopped || isError) return 'stopped' as const;
    return 'idle' as const;
  });

  const statusText = $derived.by(() => {
    if (isRunning) return $t('app.running');
    if (isStopped) return $t('kernel.status.stopped');
    if (isNotInstalled) return $t('kernel.status.not_installed');
    if (isError) return $t('kernel.status.error');
    if (isLoading) return $t('kernel.status.loading');
    return $t('kernel.status.unknown');
  });

  const subLabel = $derived.by(() => {
    if (serviceId === 'xkeen') return $t('dash.xkeen_sub');
    if (serviceId === 'mihomo') return $t('dash.mihomo_sub');
    if (serviceId === 'xray') return $t('dash.xray_sub');
    return '';
  });

  const formattedVersion = $derived.by(() => {
    if (!version || isNotInstalled) return '';
    const cleanVer = version.trim();
    if (!cleanVer || cleanVer === 'unknown') return '';
    // Bare semver strings ("1.19.30") get a "v" prefix; strings that already
    // carry a product name/suffix (e.g. "XKeen 2.0.1 Beta") are shown as-is,
    // otherwise "v" ends up glued onto the product name ("vXKeen 2.0.1 Beta").
    if (cleanVer.startsWith('v')) return cleanVer;
    return /^\d/.test(cleanVer) ? `v${cleanVer}` : cleanVer;
  });

  async function handleRestart() {
    if (isBusy || !onRestart || mutationBlockedReason) return;
    isRestarting = true;
    try {
      await onRestart();
    } finally {
      isRestarting = false;
    }
  }

  async function handleStart() {
    if (isBusy || !onStart || startBlocked) return;
    isStarting = true;
    try {
      await onStart();
    } finally {
      isStarting = false;
    }
  }

  async function handleStop() {
    if (isBusy || !onStop) return;
    isStopping = true;
    try {
      await onStop();
    } finally {
      isStopping = false;
    }
  }
</script>

<div
  class={[
    'service-row',
    { 'service-row-active': isActiveKernel, 'service-row-disabled': isNotInstalled }
  ]}
>
  <div class="svc-ident">
    <div class="name-row">
      <span class="service-name">{name}</span>
      {#if isActiveKernel}
        <Badge variant="tag" tone="info" title={$t('svc.active_kernel_label')}>
          {$t('svc.active_kernel_badge')}
        </Badge>
      {/if}
      {#if formattedVersion}
        <span class="version-text" title={formattedVersion}>{formattedVersion}</span>
      {/if}
    </div>
    {#if subLabel}
      <span class="sub-label" title={subLabel}>{subLabel}</span>
    {/if}
  </div>

  <div class="svc-state">
    <StatusBadge variant={statusVariant} label={statusText} pulse={isLoading} />
    {#if !formattedVersion && isInsecureLan && onMigrate}
      <Button
        variant="warning-soft"
        size="xs"
        onclick={onMigrate}
        title={$t('mihomo.migrate_banner_body')}
      >
        {$t('mihomo.controller_mode_insecure')}
      </Button>
    {/if}
  </div>

  <div class={['svc-actions', { 'has-touch-menu': !isNotInstalled && (onRestart || onStop) }]}>
    {#if isNotInstalled}
      {#if showInstallLink}
        <a href="#/services" class="install-link">
          {serviceId === 'xkeen'
            ? $t('dash.problems.xkeen_missing_cta')
            : $t('dash.problems.kernel_missing_cta')}
          <Icon name="chevron-right" size={14} />
        </a>
      {/if}
    {:else}
      {#if onRestart}
        <Button
          variant="secondary"
          class="svc-action-btn"
          onclick={handleRestart}
          disabled={isBusy || !!mutationBlockedReason}
          loading={isRestarting}
          title={mutationBlockedReason || $t('app.restart')}
          ariaLabel={mutationBlockedReason
            ? `${$t('app.restart')}: ${mutationBlockedReason}`
            : undefined}
        >
          <Icon name="refresh" size={13} />
          <span>{$t('app.restart')}</span>
        </Button>
      {/if}

      {#if isRunning && onStop}
        <Button
          variant="secondary"
          class="svc-action-btn"
          onclick={handleStop}
          disabled={isBusy}
          loading={isStopping}
          title={$t('app.stop')}
        >
          <Icon name="stop" size={13} color="var(--danger)" />
          <span>{$t('app.stop')}</span>
        </Button>
      {:else if !isRunning && onStart}
        <Button
          variant="secondary"
          class="svc-action-btn svc-action-start"
          onclick={handleStart}
          disabled={isBusy || !!startBlocked}
          loading={isStarting}
          title={startBlocked || $t('app.start')}
          ariaLabel={startBlocked ? `${$t('app.start')}: ${startBlocked}` : undefined}
        >
          <Icon name="play" size={13} color="var(--success)" />
          <span>{$t('app.start')}</span>
        </Button>
      {/if}

      {#if onRestart || (isRunning && onStop)}
        <button
          type="button"
          class="svc-more"
          aria-haspopup="dialog"
          aria-label={$t('svc.actions_for', { name })}
          disabled={isBusy}
          onclick={() => (sheetOpen = true)}
        >
          <Icon name="more" size={18} />
        </button>
      {/if}
    {/if}
  </div>
</div>

<Modal open={sheetOpen} title={name} maxWidth="420px" onclose={() => (sheetOpen = false)}>
  <div class="svc-sheet">
    {#if onRestart}
      <button
        type="button"
        class="sheet-action"
        disabled={!!mutationBlockedReason}
        onclick={() => fromSheet(handleRestart)}
      >
        <Icon name="refresh" size={18} />
        <span class="sheet-text">
          <span class="sheet-title">{$t('app.restart')}</span>
          <span class="sheet-hint">{mutationBlockedReason || $t('svc.restart_hint')}</span>
        </span>
      </button>
    {/if}
    {#if isRunning && onStop}
      <button type="button" class="sheet-action is-danger" onclick={() => fromSheet(handleStop)}>
        <Icon name="stop" size={18} />
        <span class="sheet-text">
          <span class="sheet-title">{$t('app.stop')}</span>
          <span class="sheet-hint">{$t('svc.stop_hint')}</span>
        </span>
      </button>
    {/if}
  </div>
</Modal>

<style>
  /* Строка списка сервисов: имя слева, статус и действия справа.
     Строки лежат в одной карточке и делятся тонкой линией (см. ServiceStatusGroup). */
  .service-row {
    container: svcrow / inline-size;
    position: relative;
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto auto;
    align-items: center;
    gap: var(--spacing-3) var(--spacing-4);
    padding: var(--spacing-3) var(--card-pad);
    min-height: 64px;
    transition: background-color var(--transition-fast);
  }

  @media (hover: hover) {
    .service-row:hover {
      background: var(--surface-tint-faint);
    }
  }

  /* Активное ядро: акцентная полоса у левого края вместо обводки всей плитки */
  .service-row-active::before {
    content: '';
    position: absolute;
    left: 0;
    top: var(--spacing-3);
    bottom: var(--spacing-3);
    width: 3px;
    border-radius: 0 var(--radius-xs) var(--radius-xs) 0;
    background: var(--accent);
  }

  .svc-ident {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    min-width: 0;
  }

  .name-row {
    display: flex;
    align-items: baseline;
    gap: var(--spacing-2);
    min-width: 0;
  }

  /* Имя ядра важнее номера версии: на узкой строке рядом с «Активно» сжимается версия,
     а не «Mihomo» до «Mih…» */
  .service-name {
    flex-shrink: 0;
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--font-size-base);
    font-weight: 600;
    color: var(--fg-primary);
    letter-spacing: -0.01em;
    line-height: 1.3;
  }

  .service-row-disabled .service-name {
    color: var(--fg-secondary);
  }

  .version-text {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
  }

  .sub-label {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    line-height: 1.3;
  }

  .svc-state {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    justify-self: end;
  }

  .svc-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .service-row .svc-actions :global(.svc-action-btn) {
    height: var(--btn-h);
    min-height: var(--btn-h);
    padding: 0 var(--spacing-3);
    font-size: var(--font-size-sm);
    white-space: nowrap;
  }

  @media (min-width: 769px) and (pointer: fine) {
    .svc-actions {
      --btn-h: 32px;
    }
  }

  /* Не установлено — тихая ссылка вместо третьей большой кнопки: главный призыв
     к установке стоит в баннере «Следующий шаг» над секциями. */
  .install-link {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-0-5);
    padding: var(--spacing-1-5) var(--spacing-2);
    border-radius: var(--radius-md);
    color: var(--accent-text);
    font-size: var(--font-size-sm);
    font-weight: 600;
    text-decoration: none;
    white-space: nowrap;
    transition: background-color var(--transition-fast);
  }

  @media (hover: hover) {
    .install-link:hover {
      background: var(--hover);
    }
  }

  /* Узкая строка (мобильный, узкая колонка): действия уходят под имя на всю ширину */
  @container svcrow (max-width: 520px) {
    .service-row {
      grid-template-columns: minmax(0, 1fr) auto;
    }

    .svc-actions {
      grid-column: 1 / -1;
      justify-content: flex-start;
    }

    .service-row .svc-actions :global(.svc-action-btn) {
      flex: 1 1 0;
    }
  }

  .svc-more {
    display: none;
  }

  /* Телефон: перезапуск и остановка — в листе действий, в строке только «⋯»
     (и «Запустить», если служба стоит) справа от статуса */
  @media (max-width: 768px) {
    .svc-actions.has-touch-menu {
      grid-column: auto;
      justify-content: flex-end;
    }

    .service-row .svc-actions.has-touch-menu :global(.svc-action-btn:not(.svc-action-start)) {
      display: none;
    }

    .service-row .svc-actions.has-touch-menu :global(.svc-action-btn) {
      flex: 0 0 auto;
    }

    .svc-more {
      display: inline-grid;
      place-items: center;
      width: var(--btn-h);
      height: var(--btn-h);
      touch-action: manipulation;
      border: 1px solid var(--border-control);
      border-radius: var(--radius-md);
      background: var(--bg-elevated);
      color: var(--fg-secondary);
      cursor: pointer;
      transition:
        background-color var(--transition-fast),
        border-color var(--transition-fast),
        color var(--transition-fast);
    }

    .svc-more:active:not(:disabled) {
      background: var(--surface-tint-strong);
    }

    .svc-more:disabled {
      opacity: 0.5;
      cursor: not-allowed;
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .install-link {
      min-width: 44px;
      min-height: 44px;
      touch-action: manipulation;
    }

    .svc-more {
      width: var(--btn-h);
      height: var(--btn-h);
      min-width: 44px;
      min-height: 44px;
      touch-action: manipulation;
    }
  }

  .svc-sheet {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
  }

  .sheet-action {
    display: flex;
    align-items: center;
    gap: var(--spacing-3-5);
    width: 100%;
    min-height: 56px;
    padding: var(--spacing-2-5) var(--spacing-3-5);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg-elevated);
    color: var(--fg-primary);
    font: inherit;
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--transition-fast),
      border-color var(--transition-fast);
  }

  @media (hover: hover) {
    .svc-more:hover:not(:disabled) {
      background: var(--hover);
      border-color: var(--border-strong);
      color: var(--fg-primary);
    }

    .sheet-action:hover:not(:disabled) {
      background: var(--hover);
      border-color: var(--border-strong);
    }

    .sheet-action.is-danger:hover:not(:disabled) {
      background: var(--danger-soft);
      border-color: color-mix(in srgb, var(--danger) 35%, var(--border));
    }
  }

  .sheet-action:active:not(:disabled) {
    background: var(--surface-tint-strong);
  }

  .sheet-action:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .sheet-action.is-danger {
    color: var(--danger);
  }

  .sheet-text {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    min-width: 0;
  }

  .sheet-title {
    font-weight: 600;
  }

  .sheet-hint {
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
  }
</style>

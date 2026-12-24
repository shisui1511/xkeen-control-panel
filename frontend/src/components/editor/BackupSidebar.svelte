<script lang="ts">
  import { fade, DURATION } from '../../lib/motion.svelte';
  import type { Snippet } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import Button from '../Button.svelte';
  import EmptyState from '../EmptyState.svelte';
  import Skeleton from '../Skeleton.svelte';
  import DiffView from '../config/DiffView.svelte';
  import type { DiffGroup } from './diff';

  let {
    backups = [],
    status = 'ready',
    onRetry,
    selectedBackup = '',
    diffGroups = [],
    backupLoading = false,
    restoreDisabled = false,
    panelApplies,
    onSelectBackup,
    onRestoreBackup,
    onclose: onClose
  }: {
    backups: string[];
    /** Исход запроса списка: ошибка и «копий нет» — разные состояния листа */
    status?: 'idle' | 'loading' | 'ready' | 'error';
    onRetry?: () => void;
    selectedBackup: string;
    diffGroups: DiffGroup[];
    backupLoading: boolean;
    /** Файл панели (только чтение, D-03): копию в него подставить нельзя, просмотр и сравнение остаются */
    restoreDisabled?: boolean;
    /** Список последних применений для файла панели (D-06) */
    panelApplies?: Snippet;
    onSelectBackup: (backup: string) => void;
    onRestoreBackup: (backup: string) => void;
    onclose?: () => void;
  } = $props();

  // Мобильный лист — два экрана: список копий → сравнение на весь лист
  let mobileDiffBackup = $state('');
  const showDiff = $derived(Boolean(selectedBackup) && mobileDiffBackup === selectedBackup);

  function restore(backup: string) {
    if (restoreDisabled) return;
    onRestoreBackup(backup);
  }

  function formatBackupDate(backup: string): string {
    const parts = backup.split('.backup-');
    if (parts.length < 2) return backup;
    const tsStr = parts[1];
    const yyyymmdd = tsStr.slice(0, 8); // YYYYMMDD
    const hhmmss = tsStr.slice(9, 15); // HHMMSS
    if (yyyymmdd.length === 8 && hhmmss.length === 6) {
      const y = yyyymmdd.slice(0, 4);
      const m = yyyymmdd.slice(4, 6);
      const d = yyyymmdd.slice(6, 8);
      const hh = hhmmss.slice(0, 2);
      const mm = hhmmss.slice(2, 4);
      const ss = hhmmss.slice(4, 6);
      return `${d}.${m}.${y} ${hh}:${mm}:${ss}`;
    }
    return tsStr;
  }

  const compareTitle = $derived(
    selectedBackup
      ? $t('editor.compare_with_backup', { date: formatBackupDate(selectedBackup) })
      : ''
  );

  const drawerLabel = $derived(panelApplies ? $t('cfg.files.applies_title') : $t('editor.backups'));

  const restoreFocusOnClose: Attachment<HTMLDivElement> = (node) => {
    return () => {
      if (document.querySelector('[role="dialog"][aria-modal="true"]')) return;
      const active = document.activeElement;
      const focusLost =
        !active || active === document.body || !active.isConnected || node.contains(active);
      if (!focusLost) return;
      document
        .querySelector<HTMLElement>('.editor-statusbar .backups-toggle-btn')
        ?.focus({ preventScroll: true });
    };
  };

  function handleWindowKeydown(e: KeyboardEvent) {
    if (e.key !== 'Escape' || e.defaultPrevented) return;
    if (
      document.querySelector(
        '[role="dialog"][aria-modal="true"], [role="menu"], .editor-cm-wrapper.is-fullscreen'
      )
    ) {
      return;
    }
    const active = document.activeElement;
    if (active instanceof Element && active.closest('.cm-panel') !== null) return;
    if (
      showDiff &&
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(max-width: 768px)').matches
    ) {
      e.preventDefault();
      mobileDiffBackup = '';
      return;
    }
    if (onClose) {
      e.preventDefault();
      onClose();
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

<div
  {@attach restoreFocusOnClose}
  class="editor-bottom-drawer"
  role="region"
  aria-label={drawerLabel}
  transition:fade={{ duration: DURATION.fast }}
>
  <div class="drawer-topbar">
    {#if showDiff}
      <Button
        variant="secondary"
        size="sm"
        class="drawer-back-btn"
        onclick={() => (mobileDiffBackup = '')}
      >
        <Icon name="chevron-left" size={14} />
        {$t('app.back')}
      </Button>
    {/if}
    <span class="drawer-title">{drawerLabel}</span>
    <Button variant="secondary" size="sm" class="drawer-close-btn" onclick={() => onClose?.()}>
      {$t('app.close')}
    </Button>
  </div>
  {#if panelApplies}
    <div class="drawer-applies">
      {@render panelApplies()}
    </div>
  {:else}
    <div class={['drawer-layout', { 'show-diff': showDiff }]}>
      <!-- Список бэкапов слева -->
      <div class="drawer-sidebar">
        {#if status === 'error'}
          <!-- Сбой фонового обновления не стирает уже полученный список: он остаётся под ошибкой -->
          <div class="alert alert-error backups-alert" role="alert" data-testid="backups-error">
            <span>{$t('editor.backups_error')}</span>
            <Button
              variant="secondary"
              size="sm"
              testid="backups-retry"
              onclick={() => onRetry?.()}
            >
              {$t('editor.backups_retry')}
            </Button>
          </div>
        {:else if backups.length === 0 && status === 'ready'}
          <div class="backups-empty" data-testid="backups-empty">
            <EmptyState title={$t('editor.backups_empty')} description="" plain={true} />
          </div>
        {:else if backups.length === 0}
          <div class="backups-loading" data-testid="backups-loading" aria-busy="true">
            {#each [0, 1, 2] as row (row)}
              <Skeleton type="text-line" />
            {/each}
          </div>
        {/if}
        {#each backups as backup (backup)}
          <div class={['backup-item', { active: selectedBackup === backup }]}>
            <button
              type="button"
              class="backup-select-btn"
              onclick={() => {
                onSelectBackup(backup);
                mobileDiffBackup = backup;
              }}
            >
              <span class="backup-time">{formatBackupDate(backup)}</span>
            </button>
            <Button
              variant="secondary"
              size="sm"
              class="restore-inline-btn"
              disabled={restoreDisabled}
              title={restoreDisabled ? $t('editor.restore_managed_title') : undefined}
              onclick={() => restore(backup)}
            >
              {$t('settings.restore')}
            </Button>
          </div>
        {/each}
      </div>

      <!-- Зона diff-viewer справа -->
      <div class="drawer-main">
        {#if selectedBackup}
          <div class="diff-viewer-container">
            <div class="diff-header">
              <span>{compareTitle}</span>
              <Button
                variant="primary"
                size="sm"
                class="diff-restore-btn"
                disabled={restoreDisabled}
                title={restoreDisabled ? $t('editor.restore_managed_title') : undefined}
                onclick={() => restore(selectedBackup)}
              >
                {$t('settings.restore')}
              </Button>
            </div>
            <DiffView
              groups={diffGroups}
              loading={backupLoading}
              caption={compareTitle}
              hideCaption
              horizontalMobileScroll
              fill
            />
          </div>
        {:else if backups.length > 0}
          <div class="drawer-empty-state">{$t('editor.select_backup_hint')}</div>
        {/if}
      </div>
    </div>
  {/if}
</div>

<style>
  .editor-bottom-drawer {
    height: 250px;
    background: var(--bg-card);
    border-top: 1px solid var(--border);
    overflow: hidden;
  }

  .drawer-layout {
    display: flex;
    height: 100%;
  }

  .drawer-applies {
    height: 100%;
    overflow-y: auto;
  }

  .drawer-topbar {
    display: none;
  }

  .diff-header :global(.diff-restore-btn) {
    display: none;
  }

  .drawer-sidebar {
    width: 240px;
    border-right: 1px solid var(--border);
    overflow-y: auto;
    padding: var(--spacing-1-5);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    scrollbar-width: thin;
  }

  .drawer-sidebar::-webkit-scrollbar {
    width: 4px;
    height: 4px;
  }
  .drawer-sidebar::-webkit-scrollbar-track {
    background: transparent;
  }
  .drawer-sidebar::-webkit-scrollbar-thumb {
    background: var(--border);
    border-radius: var(--radius-sm);
  }

  .backups-alert {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--spacing-2);
    margin: 0;
    padding: var(--spacing-2) var(--spacing-3);
    font-size: var(--font-size-xs);
  }

  .backups-loading {
    padding: var(--spacing-1);
  }

  .backup-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: var(--spacing-1) var(--spacing-1-5);
    background: transparent;
    color: var(--fg-dim);
    border-radius: var(--radius);
    transition:
      color var(--transition-fast),
      background var(--transition-fast);
    width: 100%;
  }

  .backup-select-btn {
    display: flex;
    align-items: center;
    flex: 1;
    background: transparent;
    border: 0;
    color: inherit;
    font: inherit;
    font-size: var(--font-size-xs);
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    padding: var(--spacing-1) var(--spacing-1);
    border-radius: var(--radius);
  }

  .backup-select-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  @media (hover: hover) {
    .backup-item:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }

    .backup-item:hover :global(.restore-inline-btn) {
      opacity: 1;
    }
  }

  .backup-item.active {
    background: color-mix(in srgb, var(--accent-2) 18%, transparent);
    color: var(--fg-primary);
  }

  .backup-time {
    overflow-wrap: anywhere;
    font-variant-numeric: tabular-nums;
  }

  .backup-item :global(.restore-inline-btn) {
    padding: var(--spacing-0-5) var(--spacing-1-5);
    font-size: var(--font-size-xs);
    opacity: 0;
    transition: opacity var(--transition-fast);
  }

  .backup-item:focus-within :global(.restore-inline-btn),
  .backup-item :global(.restore-inline-btn:focus-visible),
  .backup-item.active :global(.restore-inline-btn) {
    opacity: 1;
  }

  @media (pointer: coarse) {
    .backup-item :global(.restore-inline-btn) {
      opacity: 1;
      min-height: 44px;
    }

    .backup-select-btn {
      display: inline-flex;
      align-items: center;
      min-height: 44px;
    }
  }

  .drawer-main {
    flex: 1;
    overflow: hidden;
    display: flex;
    flex-direction: column;
  }

  .diff-viewer-container {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }

  .diff-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-3-5);
    background: var(--surface-tint);
    border-bottom: 1px solid var(--border);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    overflow-wrap: anywhere;
    font-variant-numeric: tabular-nums;
  }

  .drawer-empty-state {
    display: grid;
    place-items: center;
    height: 100%;
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
  }

  /* Узкий экран: лист закрывает всю карточку редактора; два экрана — список копий, затем сравнение */
  @media (max-width: 768px) {
    .editor-bottom-drawer {
      position: absolute;
      inset: 0;
      height: auto;
      z-index: calc(var(--z-sticky-banner) + 2);
      display: flex;
      flex-direction: column;
      border-top: none;
    }

    .drawer-topbar {
      display: flex;
      align-items: center;
      gap: var(--spacing-2);
      min-height: 52px;
      padding: var(--spacing-1) var(--spacing-2);
      border-bottom: 1px solid var(--border);
      flex-shrink: 0;
    }

    .drawer-title {
      flex: 1;
      font-weight: 600;
      color: var(--fg-primary);
    }

    .drawer-topbar :global(.drawer-back-btn),
    .drawer-topbar :global(.drawer-close-btn) {
      flex-shrink: 0;
      min-height: 44px;
      min-width: 44px;
      touch-action: manipulation;
    }

    .drawer-layout {
      flex: 1;
      min-height: 0;
      flex-direction: column;
    }

    .drawer-applies {
      flex: 1;
      min-height: 0;
      height: auto;
    }

    .drawer-layout:not(.show-diff) .drawer-main {
      display: none;
    }

    .drawer-layout.show-diff .drawer-sidebar {
      display: none;
    }

    .drawer-sidebar {
      flex: 1;
      width: 100%;
      max-height: none;
      border: none;
      overflow-y: auto;
      padding: var(--spacing-1-5);
    }

    .backup-item {
      min-height: 48px;
    }

    .backup-select-btn {
      min-height: 44px;
      font-size: var(--font-size-base);
    }

    .backups-alert {
      font-size: var(--font-size-base);
    }

    .drawer-main {
      flex: 1;
      min-height: 0;
      display: flex;
      flex-direction: column;
      overflow: hidden;
    }

    /* Восстановление только с экрана сравнения: случайный тап по списку ничего не меняет */
    .backup-item :global(.restore-inline-btn) {
      display: none;
    }

    .drawer-empty-state {
      display: none;
    }

    .diff-header {
      padding: var(--spacing-2) var(--spacing-3);
    }

    .diff-header :global(.diff-restore-btn) {
      display: inline-flex;
      min-height: 44px;
      flex-shrink: 0;
      touch-action: manipulation;
    }
  }
</style>

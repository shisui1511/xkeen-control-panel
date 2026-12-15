<script lang="ts">
  import { slide, DURATION } from '../../lib/motion.svelte';
  import type { Snippet } from 'svelte';
  import { t } from '../../i18n';
  import Button from '../Button.svelte';
  import EmptyState from '../EmptyState.svelte';
  import Skeleton from '../Skeleton.svelte';

  interface DiffGroup {
    type: 'added' | 'removed' | 'collapsed' | 'unchanged';
    lines: string[];
  }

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
  let mobileScreen = $state<'list' | 'diff'>('list');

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
</script>

<div class="editor-bottom-drawer" transition:slide={{ duration: DURATION.enter }}>
  <div class="drawer-topbar">
    {#if mobileScreen === 'diff'}
      <button type="button" class="drawer-back-btn" onclick={() => (mobileScreen = 'list')}>
        <svg
          width="14"
          height="14"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <polyline points="15 18 9 12 15 6"></polyline>
        </svg>
        {$t('app.back')}
      </button>
    {/if}
    <span class="drawer-title">
      {panelApplies ? $t('cfg.files.applies_title') : $t('editor.backups')}
    </span>
    <button type="button" class="drawer-close-btn" onclick={() => onClose?.()}>
      {$t('app.close')}
    </button>
  </div>
  {#if panelApplies}
    <div class="drawer-applies">
      {@render panelApplies()}
    </div>
  {:else}
    <div class={['drawer-layout', { 'show-diff': mobileScreen === 'diff' }]}>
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
                mobileScreen = 'diff';
              }}
            >
              <span class="backup-time">{formatBackupDate(backup)}</span>
            </button>
            <button
              type="button"
              class="btn btn-sm btn-secondary restore-inline-btn"
              disabled={restoreDisabled}
              title={restoreDisabled ? $t('editor.restore_managed_title') : undefined}
              onclick={() => restore(backup)}
            >
              {$t('settings.restore')}
            </button>
          </div>
        {/each}
      </div>

      <!-- Зона diff-viewer справа -->
      <div class="drawer-main">
        {#if selectedBackup}
          <div class="diff-viewer-container">
            <div class="diff-header">
              <span>
                {$t('editor.compare_with_backup', {
                  date: formatBackupDate(selectedBackup)
                })}
              </span>
              <button
                type="button"
                class="btn btn-primary btn-sm diff-restore-btn"
                disabled={restoreDisabled}
                title={restoreDisabled ? $t('editor.restore_managed_title') : undefined}
                onclick={() => restore(selectedBackup)}
              >
                {$t('settings.restore')}
              </button>
            </div>
            <div class="diff-body">
              {#if backupLoading}
                <div style="display:grid;place-items:center;height:100px;">
                  <div class="spinner" style="--spinner-size: 24px;"></div>
                </div>
              {:else}
                <div class="diff-lines">
                  {#each diffGroups as group, gi (gi)}
                    {#if group.type === 'added'}
                      {#each group.lines as line, li (li)}
                        <div class="diff-line diff-line-added">+ {line}</div>
                      {/each}
                    {:else if group.type === 'removed'}
                      {#each group.lines as line, li (li)}
                        <div class="diff-line diff-line-removed">- {line}</div>
                      {/each}
                    {:else if group.type === 'collapsed'}
                      <div class="diff-line diff-line-collapsed">
                        <span class="diff-collapsed-label">{group.lines[0]}</span>
                      </div>
                    {:else}
                      {#each group.lines as line, li (li)}
                        <div class="diff-line diff-line-unchanged">{line}</div>
                      {/each}
                    {/if}
                  {/each}
                </div>
              {/if}
            </div>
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

  .drawer-topbar,
  .diff-restore-btn {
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
    padding: var(--spacing-1) var(--spacing-1);
    border-radius: var(--radius);
  }

  .backup-select-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .backup-item:hover {
    background: var(--hover);
    color: var(--fg-primary);
  }

  .backup-item.active {
    background: var(--accent-dim);
    color: var(--fg-primary);
  }

  .restore-inline-btn {
    padding: var(--spacing-0-5) var(--spacing-1-5);
    font-size: var(--font-size-xs);
    opacity: 0;
    transition: opacity var(--transition-fast);
  }

  .backup-item:hover .restore-inline-btn,
  .backup-item.active .restore-inline-btn {
    opacity: 1;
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
  }

  .diff-body {
    flex: 1;
    overflow-y: auto;
    padding: var(--spacing-2-5) var(--spacing-3-5);
    background: var(--bg-page);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    line-height: 1.5;
    scrollbar-width: thin;
  }

  .diff-body::-webkit-scrollbar {
    width: 4px;
    height: 4px;
  }
  .diff-body::-webkit-scrollbar-track {
    background: transparent;
  }
  .diff-body::-webkit-scrollbar-thumb {
    background: var(--border);
    border-radius: var(--radius-sm);
  }

  .diff-line {
    white-space: pre-wrap;
    word-break: break-all;
  }

  .diff-line-added {
    background: color-mix(in srgb, var(--success) 12%, transparent);
    color: var(--success);
    border-left: 3px solid var(--success);
    padding-left: var(--spacing-1-5);
  }

  .diff-line-removed {
    background: color-mix(in srgb, var(--danger) 12%, transparent);
    color: var(--danger);
    border-left: 3px solid var(--danger);
    padding-left: var(--spacing-1-5);
  }

  .diff-line-collapsed {
    background: var(--surface-tint-faint);
    color: var(--fg-dim);
    text-align: center;
    font-style: italic;
    padding: var(--spacing-1) 0;
    border-top: 1px dashed var(--border);
    border-bottom: 1px dashed var(--border);
    margin: var(--spacing-1) 0;
  }

  .diff-line-unchanged {
    color: var(--fg-dim);
    padding-left: 9px;
  }

  .drawer-empty-state {
    display: grid;
    place-items: center;
    height: 100%;
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
  }

  /* Узкий экран: лист закрывает всю карточку редактора; два экрана — список копий, затем сравнение */
  @media (max-width: 768px) {
    .editor-bottom-drawer {
      position: absolute;
      inset: 0;
      height: auto;
      z-index: calc(var(--z-sticky) + 5);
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

    .drawer-back-btn,
    .drawer-close-btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      gap: var(--spacing-1);
      flex-shrink: 0;
      min-height: 44px;
      min-width: 44px;
      padding: var(--spacing-1-5) var(--spacing-3-5);
      font-size: var(--font-size-sm);
      background: var(--surface-tint);
      border: 1px solid var(--border);
      border-radius: var(--radius);
      color: var(--fg-secondary);
      cursor: pointer;
    }

    .drawer-layout {
      flex: 1;
      min-height: 0;
      flex-direction: column;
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
    .restore-inline-btn {
      display: none;
    }

    .drawer-empty-state {
      display: none;
    }

    .diff-header {
      padding: var(--spacing-2) var(--spacing-3);
    }

    .diff-restore-btn {
      display: inline-flex;
      min-height: 44px;
      flex-shrink: 0;
    }

    .diff-body {
      overflow-x: auto;
    }

    /* Строки растягиваются до самой длинной: фон добавленных и удалённых строк идёт на всю ширину
       прокрутки, а короткое сравнение по-прежнему занимает весь лист */
    .diff-lines {
      width: max-content;
      min-width: 100%;
    }

    /* Код в сравнении не переносится: длинная строка прокручивается внутри .diff-body
       (G-142-2, D-25, UI-SPEC E5); перебивает базовые правила переноса, которые остаются для ПК */
    .diff-line {
      white-space: pre;
      word-break: normal;
      overflow-wrap: normal;
    }

    /* Строки растянуты до самой длинной (.diff-lines), поэтому подпись по центру ушла бы за правый край.
       Подпись прижата к левому видимому краю и остаётся на виду при горизонтальной прокрутке
       (WR-02, D-25, UI-SPEC E5) */
    .diff-line-collapsed {
      text-align: left;
    }

    .diff-collapsed-label {
      position: sticky;
      left: 0;
      display: inline-block;
      padding-left: 9px;
    }
  }
</style>

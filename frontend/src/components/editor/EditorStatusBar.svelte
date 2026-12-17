<script lang="ts">
  import { t } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';

  interface Props {
    cursorLine: number;
    cursorCol: number;
    isMac?: boolean;
    schemaEnabled: boolean;
    expertMode: boolean;
    applyLoading?: boolean;
    backgroundStatusText?: string;
    backupCount?: number;
    /** Исход запроса списка копий: счётчик — только при ready, при error — «Копии: ошибка» */
    backupsStatus?: 'idle' | 'loading' | 'ready' | 'error';
    drawerOpen?: boolean;
    hasApplies?: boolean;
    onToggleSchema: () => void;
    onToggleExpertMode: () => void;
    onToggleDrawer?: () => void;
  }

  let {
    cursorLine,
    cursorCol,
    isMac = false,
    schemaEnabled,
    expertMode,
    applyLoading = false,
    backgroundStatusText = '',
    backupCount = 0,
    backupsStatus = 'ready',
    drawerOpen = false,
    hasApplies = false,
    onToggleSchema,
    onToggleExpertMode,
    onToggleDrawer
  }: Props = $props();
</script>

<div class="editor-statusbar">
  <div class="sb-left">
    <span>{$t('editor.cursor_pos', { line: cursorLine, col: cursorCol })}</span>
    <span class="status-tip status-shortcut-tip">
      <kbd>{isMac ? '⌘' : 'Ctrl'}</kbd>+<kbd>S</kbd>
      {$t('editor.to_save')}
    </span>
  </div>

  <div class="sb-right">
    <button
      class="chip-toggle tap-zone-44"
      class:active={schemaEnabled}
      onclick={onToggleSchema}
      type="button"
      aria-pressed={schemaEnabled}
      title={$t(schemaEnabled ? 'editor.schema_on' : 'editor.schema_off')}
      aria-label={$t(schemaEnabled ? 'editor.schema_on' : 'editor.schema_off')}
    >
      <span class="chip-dot"></span>
      <span class="chip-text">{$t(schemaEnabled ? 'editor.schema_on' : 'editor.schema_off')}</span>
    </button>
    <button
      class="chip-toggle tap-zone-44"
      class:active={expertMode}
      onclick={onToggleExpertMode}
      type="button"
      aria-pressed={expertMode}
      title={$t(expertMode ? 'editor.expert_on' : 'editor.expert_off')}
      aria-label={$t(expertMode ? 'editor.expert_on' : 'editor.expert_off')}
    >
      <span class="chip-dot"></span>
      <span class="chip-text">{$t(expertMode ? 'editor.expert_on' : 'editor.expert_off')}</span>
    </button>

    {#if applyLoading && backgroundStatusText}
      <div class="status-apply-indicator">
        <span class="ks-dot-spin">
          <span class="ks-dot"></span><span class="ks-dot"></span><span class="ks-dot"></span>
        </span>
        <span>{backgroundStatusText}</span>
      </div>
    {/if}

    {#if backupsStatus === 'error'}
      <button
        type="button"
        class="backups-toggle-btn backups-toggle-error tap-zone-44"
        data-testid="backups-status-error"
        aria-expanded={drawerOpen}
        onclick={() => onToggleDrawer?.()}
      >
        <Icon name="warning" size={12} />
        {$t('editor.backups_status_error')}
      </button>
    {:else if hasApplies || (backupsStatus === 'ready' && backupCount > 0)}
      <button
        type="button"
        class="backups-toggle-btn tap-zone-44"
        aria-expanded={drawerOpen}
        onclick={() => onToggleDrawer?.()}
      >
        <svg
          width="10"
          height="10"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2.5"
          class="chevron-icon"
          class:rotated={drawerOpen}
          aria-hidden="true"
        >
          <polyline points="18 15 12 9 6 15"></polyline>
        </svg>
        {hasApplies ? $t('cfg.files.applies_title') : `${$t('editor.backups')} (${backupCount})`}
      </button>
    {/if}
  </div>
</div>

<style>
  .editor-statusbar {
    padding: var(--spacing-0-5) var(--spacing-2-5);
    background: var(--surface-tint);
    border-top: 1px solid var(--border);
    display: flex;
    align-items: center;
    justify-content: space-between;
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    min-height: 26px;
    height: 28px;
    box-sizing: border-box;
    overflow: hidden;
    white-space: nowrap;
    gap: var(--spacing-2);
    flex-wrap: nowrap;
  }

  .sb-left {
    display: flex;
    align-items: center;
    gap: var(--spacing-2-5);
    flex-shrink: 0;
  }

  .sb-right {
    margin-left: auto;
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    flex-shrink: 0;
  }

  .status-shortcut-tip kbd {
    background: var(--surface-tint);
    border: 1px solid var(--border);
    border-radius: var(--radius-xs);
    padding: 1px var(--spacing-1);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
    color: var(--fg-secondary);
  }

  .chip-toggle {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    font-size: var(--font-size-xs);
    font-weight: 600;
    font-family: var(--font-family-mono);
    padding: var(--spacing-0-5) 7px;
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
    background: var(--surface-tint);
    color: var(--fg-dim);
    cursor: pointer;
    transition:
      color var(--transition-fast),
      background var(--transition-fast),
      border-color var(--transition-fast);
    line-height: 1.3;
  }

  @media (hover: hover) {
    .chip-toggle:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }
  }

  .chip-toggle.active {
    background: var(--accent-soft);
    border-color: var(--accent);
    color: var(--accent);
  }

  .chip-dot {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: currentColor;
  }

  .ks-dot-spin {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    margin-right: var(--spacing-1-5);
  }
  .ks-dot {
    width: 6px;
    height: 6px;
    background-color: currentColor;
    border-radius: 50%;
    animation: ks-dot-bounce var(--duration-pulse) infinite ease-in-out both;
  }
  .ks-dot:nth-child(1) {
    animation-delay: -0.32s;
  }
  .ks-dot:nth-child(2) {
    animation-delay: -0.16s;
  }

  @keyframes ks-dot-bounce {
    0%,
    80%,
    100% {
      transform: scale(0);
    }
    40% {
      transform: scale(1);
    }
  }

  .status-apply-indicator {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    font-size: var(--font-size-xs);
    color: var(--accent);
    padding: 0 var(--spacing-2-5);
    border-left: 1px solid var(--border);
  }

  .backups-toggle-btn {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    background: var(--surface-tint);
    border: 1px solid var(--border);
    border-radius: var(--radius);
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
    padding: 3px var(--spacing-2);
    cursor: pointer;
    font-family: var(--font-family-mono);
    transition:
      color var(--transition-fast),
      background var(--transition-fast);
    margin-left: var(--spacing-1-5);
  }

  .backups-toggle-error {
    color: var(--warning);
  }

  @media (hover: hover) {
    .backups-toggle-btn:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }
  }

  .chevron-icon {
    transition: transform var(--transition-move);
  }

  .chevron-icon.rotated {
    transform: rotate(180deg);
  }

  @media (max-width: 768px) {
    .editor-statusbar {
      padding: var(--spacing-0-5) var(--spacing-2);
    }

    .status-shortcut-tip {
      display: none !important;
    }

    .chip-toggle .chip-text {
      display: none;
    }

    .chip-toggle {
      padding: 3px var(--spacing-1-5);
      min-width: 24px;
      min-height: 24px;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      box-sizing: border-box;
    }

    .backups-toggle-btn {
      margin-left: 0;
      padding: var(--spacing-0-5) var(--spacing-1-5);
      min-width: 24px;
      min-height: 24px;
      box-sizing: border-box;
    }

    .status-apply-indicator {
      display: none;
    }
  }

  /* Сенсорная раскладка: одна строка 46 px, чтобы зоны 44 px не заходили на код (§7 D-23) */
  @media (max-width: 768px), (pointer: coarse) {
    .editor-statusbar {
      height: 46px;
      min-height: 46px;
      overflow: visible;
    }

    .sb-right {
      gap: var(--spacing-5);
    }

    .backups-toggle-btn {
      margin-left: 0;
    }
  }
</style>

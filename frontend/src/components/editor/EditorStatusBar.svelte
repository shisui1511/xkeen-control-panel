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
    <span class="sb-pos sb-pos-full">
      {$t('editor.cursor_pos', { line: cursorLine, col: cursorCol })}
    </span>
    <span class="sb-pos sb-pos-short" aria-hidden="true">{cursorLine}:{cursorCol}</span>
    <span class="status-tip status-shortcut-tip">
      <kbd>{isMac ? '⌘' : 'Ctrl'}</kbd>+<kbd>S</kbd>
      {$t('editor.to_save')}
    </span>
  </div>

  <div class="sb-right">
    <button
      class={['chip-toggle sb-mode-toggle', { active: schemaEnabled }]}
      onclick={onToggleSchema}
      type="button"
      aria-pressed={schemaEnabled}
      title={$t(schemaEnabled ? 'editor.schema_on' : 'editor.schema_off')}
      aria-label={$t(schemaEnabled ? 'editor.schema_on' : 'editor.schema_off')}
    >
      <span class="sb-mode-dot" aria-hidden="true"></span>
      <span class="sb-mode-text sb-text-full">
        {$t(schemaEnabled ? 'editor.schema_on' : 'editor.schema_off')}
      </span>
      <span class="sb-mode-text sb-text-short" aria-hidden="true">
        {$t('editor.schema_short')}
      </span>
    </button>
    <button
      class={['chip-toggle sb-mode-toggle', { active: expertMode }]}
      onclick={onToggleExpertMode}
      type="button"
      aria-pressed={expertMode}
      title={$t(expertMode ? 'editor.expert_on' : 'editor.expert_off')}
      aria-label={$t(expertMode ? 'editor.expert_on' : 'editor.expert_off')}
    >
      <span class="sb-mode-dot" aria-hidden="true"></span>
      <span class="sb-mode-text sb-text-full">
        {$t(expertMode ? 'editor.expert_on' : 'editor.expert_off')}
      </span>
      <span class="sb-mode-text sb-text-short" aria-hidden="true">
        {$t('editor.expert_short')}
      </span>
    </button>

    {#if applyLoading && backgroundStatusText}
      <div class="status-apply-indicator">
        <span class="ks-dot-spin" aria-hidden="true">
          <span class="ks-dot"></span><span class="ks-dot"></span><span class="ks-dot"></span>
        </span>
        <span>{backgroundStatusText}</span>
      </div>
    {/if}

    {#if backupsStatus === 'error'}
      <button
        type="button"
        class="backups-toggle-btn backups-toggle-error"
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
        class="backups-toggle-btn"
        aria-expanded={drawerOpen}
        onclick={() => onToggleDrawer?.()}
      >
        <span class={['sb-chevron', { rotated: drawerOpen }]} aria-hidden="true">
          <Icon name="chevron-up" size={12} />
        </span>
        <span class="sb-backups-label">
          {hasApplies ? $t('cfg.files.applies_title') : `${$t('editor.backups')} (${backupCount})`}
        </span>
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
    min-height: 28px;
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

  .sb-pos {
    font-variant-numeric: tabular-nums;
  }

  .sb-pos-short {
    display: none;
  }

  .sb-right {
    margin-left: auto;
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-shrink: 0;
    min-width: 0;
  }

  .status-shortcut-tip kbd {
    background: var(--surface-tint);
    border: 1px solid var(--border);
    border-radius: var(--radius-xs);
    padding: 0 var(--spacing-1);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
    color: var(--fg-secondary);
  }

  .sb-mode-toggle {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    font-size: var(--font-size-xs);
    font-weight: 600;
    font-family: var(--font-family-mono);
    padding: var(--spacing-0-5) var(--spacing-2);
    border-radius: var(--radius-sm);
    border: 1px solid var(--border-control);
    background: var(--surface-tint);
    color: var(--fg-dim);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      color var(--transition-fast),
      background var(--transition-fast),
      border-color var(--transition-fast);
    line-height: 1.3;
  }

  @media (hover: hover) {
    .sb-mode-toggle:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }
  }

  .sb-mode-toggle.active {
    background: var(--accent-soft);
    border-color: var(--accent);
    color: var(--accent);
  }

  .sb-mode-dot {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: currentColor;
    flex-shrink: 0;
  }

  .sb-text-short {
    display: none;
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
    gap: var(--spacing-1);
    background: var(--surface-tint);
    border: 1px solid var(--border-control);
    border-radius: var(--radius);
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
    padding: var(--spacing-0-5) var(--spacing-2);
    cursor: pointer;
    font-family: var(--font-family-mono);
    touch-action: manipulation;
    transition:
      color var(--transition-fast),
      background var(--transition-fast);
    margin-left: 0;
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

  .sb-chevron {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    transition: transform var(--transition-move);
  }

  .sb-chevron.rotated {
    transform: rotate(180deg);
  }

  @media (max-width: 768px) {
    .editor-statusbar {
      padding: 0 var(--spacing-1-5);
      gap: var(--spacing-1);
    }

    .sb-pos-full,
    .status-shortcut-tip,
    .status-apply-indicator,
    .sb-text-full {
      display: none !important;
    }

    .sb-pos-short {
      display: inline;
      font-size: var(--font-size-2xs);
    }

    .sb-text-short {
      display: inline;
      font-size: var(--font-size-2xs);
    }

    .sb-right {
      gap: var(--spacing-1);
    }

    .backups-toggle-btn {
      font-size: var(--font-size-2xs);
      max-width: 170px;
    }

    .sb-backups-label {
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
  }

  /* Сенсорные метрики: однострочный статус-бар <= 48px (46px) и физические цели >= 44px */
  @media (max-width: 768px), (pointer: coarse) {
    .editor-statusbar {
      height: 46px;
      min-height: 46px;
      padding: 0 var(--spacing-1-5);
      overflow: hidden;
    }

    .sb-mode-toggle {
      min-width: 44px;
      min-height: 44px;
      padding: 0 var(--spacing-1-5);
      display: inline-flex;
      align-items: center;
      justify-content: center;
      box-sizing: border-box;
      touch-action: manipulation;
    }

    .backups-toggle-btn {
      min-width: 44px;
      min-height: 44px;
      padding: 0 var(--spacing-1-5);
      display: inline-flex;
      align-items: center;
      justify-content: center;
      box-sizing: border-box;
      touch-action: manipulation;
    }
  }
</style>

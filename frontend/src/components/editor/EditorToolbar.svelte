<script lang="ts">
  import { t } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import ActionMenu, { type ActionMenuItem } from '../ActionMenu.svelte';
  import Button from '../Button.svelte';
  import EditorTabs, { type EditorTab } from './EditorTabs.svelte';
  import EditorHeaderActions, { type SaveStatusState } from './EditorHeaderActions.svelte';
  import EditorKernelWidget from '../status/EditorKernelWidget.svelte';

  interface Props {
    showSidebar?: boolean;
    tabs: EditorTab[];
    activeTabPath: string;
    selectedFile?: string;
    hasDraft?: boolean;
    fileType?: string;
    activeKernel?: string;
    saveStatusState?: SaveStatusState;
    loading?: boolean;
    saving?: boolean;
    applyLoading?: boolean;
    immediate?: boolean;
    saveDisabledReason?: string;
    embedded?: boolean;
    onToggleSidebar?: () => void;
    onSwitchTab: (path: string) => void;
    onPinTab: (path: string) => void;
    onCloseTab: (path: string) => void;
    onRestoreDraft?: () => void;
    onDiscardDraft?: () => void;
    onDownloadFile?: () => void;
    onRenameFile?: () => void;
    onOpenGenerator?: () => void;
    onApplyQuickFixes?: () => void;
    onDeleteFile?: () => void;
    onReloadFile?: () => void;
    onSaveFile?: () => void;
    onSaveAndApply?: () => void;
    /** Файл панели под управлением слоя: правящие действия недоступны (D-12) */
    managedReadOnly?: boolean;
  }

  let {
    showSidebar = true,
    tabs,
    activeTabPath,
    selectedFile = '',
    hasDraft = false,
    fileType = '',
    activeKernel,
    saveStatusState,
    loading = false,
    saving = false,
    applyLoading = false,
    immediate = false,
    saveDisabledReason = '',
    embedded = false,
    onToggleSidebar,
    onSwitchTab,
    onPinTab,
    onCloseTab,
    onRestoreDraft,
    onDiscardDraft,
    onDownloadFile,
    onRenameFile,
    onOpenGenerator,
    onApplyQuickFixes,
    onDeleteFile,
    onReloadFile,
    onSaveFile,
    onSaveAndApply,
    managedReadOnly = false
  }: Props = $props();

  // Навигация, скачивание и поиск остаются доступными; всё, что меняет файл, — нет
  const readOnlyHint = $derived(managedReadOnly ? $t('editor.managed_readonly_hint') : undefined);

  let showKebabMenu = $state(false);

  const kebabItems = $derived<ActionMenuItem[]>([
    {
      id: 'download',
      label: $t('editor.download_file'),
      icon: 'download',
      onclick: () => onDownloadFile?.()
    },
    {
      id: 'rename',
      label: $t('app.rename'),
      icon: 'edit',
      disabled: managedReadOnly,
      title: readOnlyHint,
      onclick: () => onRenameFile?.()
    },
    ...(fileType === 'JSON'
      ? [
          {
            id: 'generator',
            label: $t('editor.generator'),
            icon: 'settings' as const,
            disabled: managedReadOnly,
            title: readOnlyHint,
            onclick: () => onOpenGenerator?.()
          }
        ]
      : []),
    {
      id: 'quick-fixes',
      label: $t('editor.quick_fixes'),
      icon: 'settings',
      disabled: managedReadOnly,
      title: readOnlyHint,
      onclick: () => onApplyQuickFixes?.()
    },
    {
      id: 'divider-danger',
      divider: true
    },
    {
      id: 'delete',
      label: $t('app.delete'),
      icon: 'trash',
      danger: true,
      disabled: managedReadOnly,
      title: readOnlyHint,
      onclick: () => onDeleteFile?.()
    }
  ]);
</script>

<div class="editor-subhead-bar">
  <div class="toolbar-row-primary">
    <button
      type="button"
      class={['btn-sidebar-toggle', { active: showSidebar }]}
      onclick={() => onToggleSidebar?.()}
      title={showSidebar ? $t('editor.hide_sidebar') : $t('editor.show_sidebar')}
      aria-label={showSidebar ? $t('editor.hide_sidebar') : $t('editor.show_sidebar')}
      aria-expanded={showSidebar}
    >
      <Icon name={showSidebar ? 'chevron-left' : 'chevron-right'} size={13} />
    </button>

    <div class="subhead-tabs-container">
      <EditorTabs {tabs} {activeTabPath} {onSwitchTab} {onPinTab} {onCloseTab} />
    </div>

    {#if selectedFile}
      <div class="subhead-meta-container">
        {#if hasDraft}
          <div class="editor-draft-bar">
            <span class="badge badge--tag badge-warning">
              {$t('editor.has_draft')}
            </span>
            <Button size="xs" variant="secondary" onclick={() => onRestoreDraft?.()}>
              {$t('editor.restore_draft')}
            </Button>
            <Button size="xs" variant="ghost" onclick={() => onDiscardDraft?.()}>
              {$t('editor.discard_draft')}
            </Button>
          </div>
        {/if}
        <EditorKernelWidget {activeKernel} />
        <span class="subhead-file-meta">{fileType} • UTF‑8</span>
        <div class="kebab-wrap">
          <ActionMenu
            bind:open={showKebabMenu}
            ariaLabel={$t('editor.file_actions')}
            triggerClass="btn-kebab"
            menuClass="kebab-dropdown"
            itemClass="kebab-item"
            items={kebabItems}
          />
        </div>
      </div>
    {/if}
  </div>

  {#if selectedFile && saveStatusState && onReloadFile && onSaveFile && onSaveAndApply}
    <div class="toolbar-row-actions">
      <EditorHeaderActions
        {saveStatusState}
        {selectedFile}
        {loading}
        {saving}
        {applyLoading}
        {onReloadFile}
        {onSaveFile}
        {onSaveAndApply}
        {managedReadOnly}
        {immediate}
        {saveDisabledReason}
        {embedded}
      />
    </div>
  {/if}
</div>

<style>
  .editor-subhead-bar {
    display: flex;
    flex-direction: column;
    border-bottom: 1px solid var(--border);
    background: var(--bg-card);
    flex-shrink: 0;
    min-width: 0;
  }

  .toolbar-row-primary {
    display: flex;
    align-items: stretch;
    justify-content: space-between;
    min-height: 36px;
    gap: 0;
    padding-right: var(--spacing-2);
    min-width: 0;
  }

  .toolbar-row-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    padding: var(--spacing-1-5) var(--spacing-2-5);
    border-top: 1px solid var(--border);
    background: var(--surface-tint);
    min-width: 0;
  }

  .btn-sidebar-toggle {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    min-height: 36px;
    height: 100%;
    background: transparent;
    border: none;
    border-right: 1px solid var(--border);
    color: var(--fg-dim);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      color var(--transition-fast),
      background-color var(--transition-fast);
    flex-shrink: 0;
  }

  .btn-sidebar-toggle.active {
    color: var(--fg-primary);
    background: var(--surface-tint);
  }

  .editor-draft-bar {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .subhead-tabs-container {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: stretch;
    height: 100%;
    overflow: hidden;
  }

  .subhead-meta-container {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    margin-left: var(--spacing-2);
    flex-shrink: 0;
  }

  .subhead-file-meta {
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
    color: var(--fg-secondary);
    background: var(--surface-tint);
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-sm);
    border: 1px solid var(--border);
  }

  .kebab-wrap {
    position: relative;
    display: inline-flex;
    align-items: center;
  }

  .kebab-wrap :global(.btn-kebab) {
    width: 26px;
    height: 26px;
    min-width: 26px;
    min-height: 26px;
    padding: 0;
    background: transparent;
    border-radius: var(--radius-sm);
    color: var(--fg-dim);
  }

  @media (hover: hover) {
    .btn-sidebar-toggle:hover,
    .kebab-wrap :global(.btn-kebab:hover:not(:disabled)) {
      background: var(--hover);
      color: var(--fg-primary);
    }
  }

  @media (max-width: 768px) {
    .toolbar-row-primary {
      min-height: 46px;
      padding-right: var(--spacing-1-5);
    }

    .toolbar-row-actions {
      min-height: 46px;
      padding: var(--spacing-1) var(--spacing-2);
      justify-content: flex-start;
    }

    /* Тип файла и виджет ядра есть в шапке и дереве файлов; на узком экране они вытесняют вкладки и меню */
    .subhead-file-meta,
    .subhead-meta-container :global(.editor-kernel-widget) {
      display: none;
    }

    .subhead-meta-container {
      margin-left: var(--spacing-1);
      gap: var(--spacing-1-5);
    }
  }

  /* Сенсорные метрики: полоса вкладок >=46px, кнопки >=44x44px */
  @media (max-width: 768px), (pointer: coarse) {
    .toolbar-row-primary {
      min-height: 46px;
    }

    .editor-draft-bar {
      gap: var(--spacing-2);
    }

    .btn-sidebar-toggle {
      width: 44px;
      min-width: 44px;
      min-height: 44px;
    }

    .kebab-wrap :global(.btn-kebab) {
      width: 44px;
      height: 44px;
      min-width: 44px;
      min-height: 44px;
    }
  }
</style>

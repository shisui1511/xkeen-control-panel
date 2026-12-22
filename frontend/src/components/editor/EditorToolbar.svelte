<script lang="ts">
  import { t } from '../../i18n';
  import ActionMenu, { type ActionMenuItem } from '../ActionMenu.svelte';
  import EditorTabs, { type EditorTab } from './EditorTabs.svelte';
  import EditorKernelWidget from '../status/EditorKernelWidget.svelte';

  interface Props {
    showSidebar?: boolean;
    tabs: EditorTab[];
    activeTabPath: string;
    selectedFile?: string;
    hasDraft?: boolean;
    fileType?: string;
    activeKernel?: string;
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
  <button
    type="button"
    class={['btn-sidebar-toggle', { active: showSidebar }]}
    onclick={() => onToggleSidebar?.()}
    title={showSidebar ? $t('editor.hide_sidebar') : $t('editor.show_sidebar')}
    aria-label={showSidebar ? $t('editor.hide_sidebar') : $t('editor.show_sidebar')}
    aria-expanded={showSidebar}
  >
    {#if showSidebar}
      <svg
        width="13"
        height="13"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
        aria-hidden="true"
      >
        <polyline points="15 18 9 12 15 6" />
      </svg>
    {:else}
      <svg
        width="13"
        height="13"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
        aria-hidden="true"
      >
        <polyline points="9 18 15 12 9 6" />
      </svg>
    {/if}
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
          <button type="button" class="btn btn-xs btn-primary" onclick={() => onRestoreDraft?.()}>
            {$t('editor.restore_draft')}
          </button>
          <button type="button" class="btn btn-xs btn-secondary" onclick={() => onDiscardDraft?.()}>
            {$t('editor.discard_draft')}
          </button>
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

<style>
  .editor-subhead-bar {
    display: flex;
    align-items: stretch;
    justify-content: space-between;
    border-bottom: 1px solid var(--border);
    background: var(--bg-card);
    min-height: 36px;
    gap: 0;
    padding-right: var(--spacing-2);
    flex-shrink: 0;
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
    color: var(--accent);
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
    .editor-subhead-bar {
      padding-right: var(--spacing-2-5);
    }

    /* Тип файла и виджет ядра есть в шапке и дереве файлов; на узком экране они вытесняют вкладки и меню */
    .subhead-file-meta,
    .subhead-meta-container :global(.editor-kernel-widget) {
      display: none;
    }

    .subhead-meta-container {
      margin-left: var(--spacing-2-5);
      gap: var(--spacing-3);
    }
  }

  /* Сенсорные метрики: полоса вкладок >=44px, кнопки >=44x44px и пункты меню >=44px */
  @media (max-width: 768px), (pointer: coarse) {
    .editor-subhead-bar {
      min-height: 48px;
    }

    .btn-sidebar-toggle {
      width: var(--btn-h);
      min-width: var(--btn-h);
      min-height: var(--btn-h);
    }

    .kebab-wrap :global(.btn-kebab) {
      width: 44px;
      height: 44px;
      min-width: 44px;
      min-height: 44px;
    }
  }
</style>

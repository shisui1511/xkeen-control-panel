<script lang="ts">
  import { fade, DURATION } from '../../lib/motion.svelte';
  import type { Attachment } from 'svelte/attachments';
  import {
    clampToViewport,
    observeViewportReposition,
    portalFocus,
    portalToBody
  } from '../../lib/portal';
  import { t } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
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
  let kebabBtnEl: HTMLButtonElement | null = null;

  const trackKebabBtn: Attachment<HTMLButtonElement> = (el) => {
    kebabBtnEl = el;
    return () => {
      if (kebabBtnEl === el) kebabBtnEl = null;
    };
  };

  function toggleKebab(e: MouseEvent) {
    e.stopPropagation();
    showKebabMenu = !showKebabMenu;
  }

  function runKebabAction(action?: () => void) {
    showKebabMenu = false;
    action?.();
  }

  const positionKebab: Attachment<HTMLElement> = (menu) => {
    const place = () => {
      if (!kebabBtnEl) return;
      const anchor = kebabBtnEl.getBoundingClientRect();
      const rect = menu.getBoundingClientRect();
      const width = rect.width || 190;
      const height = rect.height || 220;
      let desiredTop = anchor.bottom + 4;
      if (desiredTop + height > window.innerHeight - 8 && anchor.top - height - 4 >= 8) {
        desiredTop = anchor.top - height - 4;
      }
      const pos = clampToViewport(anchor.right - width, desiredTop, width, height, 8);
      menu.style.left = `${pos.left}px`;
      menu.style.top = `${pos.top}px`;
    };

    const onPointerDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (!menu.contains(target) && !kebabBtnEl?.contains(target)) {
        showKebabMenu = false;
      }
    };

    const onKeydown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        showKebabMenu = false;
      }
    };

    const stopReposition = observeViewportReposition(place);
    window.addEventListener('pointerdown', onPointerDown, true);
    window.addEventListener('keydown', onKeydown);
    return () => {
      stopReposition();
      window.removeEventListener('pointerdown', onPointerDown, true);
      window.removeEventListener('keydown', onKeydown);
    };
  };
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
        <button
          {@attach trackKebabBtn}
          type="button"
          class="btn-kebab tap-zone-44"
          onclick={toggleKebab}
          aria-label={$t('editor.file_actions')}
          aria-haspopup="true"
          aria-expanded={showKebabMenu}
          title={$t('editor.file_actions')}
        >
          <svg
            width="14"
            height="14"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            aria-hidden="true"
          >
            <circle cx="12" cy="12" r="1" /><circle cx="12" cy="5" r="1" /><circle
              cx="12"
              cy="19"
              r="1"
            />
          </svg>
        </button>
        {#if showKebabMenu}
          <div
            {@attach portalToBody}
            {@attach positionKebab}
            {@attach portalFocus(() => kebabBtnEl)}
            class="kebab-dropdown"
            role="menu"
            tabindex="-1"
            transition:fade={{ duration: DURATION.fast }}
          >
            <button
              type="button"
              class="kebab-item"
              role="menuitem"
              onclick={() => runKebabAction(onDownloadFile)}
            >
              <Icon name="download" size={14} />
              {$t('editor.download_file')}
            </button>
            <button
              type="button"
              class="kebab-item"
              role="menuitem"
              onclick={() => runKebabAction(onRenameFile)}
              disabled={managedReadOnly}
              title={readOnlyHint}
            >
              <Icon name="edit" size={14} />
              {$t('app.rename')}
            </button>
            {#if fileType === 'JSON'}
              <button
                type="button"
                class="kebab-item"
                role="menuitem"
                onclick={() => runKebabAction(onOpenGenerator)}
                disabled={managedReadOnly}
                title={readOnlyHint}
              >
                <Icon name="settings" size={14} />
                {$t('editor.generator')}
              </button>
            {/if}
            <button
              type="button"
              class="kebab-item"
              role="menuitem"
              onclick={() => runKebabAction(onApplyQuickFixes)}
              disabled={managedReadOnly}
              title={readOnlyHint}
            >
              <Icon name="settings" size={14} />
              {$t('editor.quick_fixes')}
            </button>
            <div class="kebab-divider"></div>
            <button
              type="button"
              class="kebab-item danger"
              role="menuitem"
              onclick={() => runKebabAction(onDeleteFile)}
              disabled={managedReadOnly}
              title={readOnlyHint}
            >
              <Icon name="trash" size={14} />
              {$t('app.delete')}
            </button>
          </div>
        {/if}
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
    display: inline-block;
  }

  .btn-kebab {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    height: 26px;
    background: transparent;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--fg-dim);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      color var(--transition-fast),
      background-color var(--transition-fast);
  }

  .kebab-dropdown {
    position: fixed;
    z-index: var(--z-popover);
    max-height: calc(100vh - var(--spacing-4));
    max-height: calc(100dvh - var(--spacing-4));
    overflow-y: auto;
    overscroll-behavior: contain;
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius);
    box-shadow: var(--shadow-md);
    min-width: 180px;
    padding: var(--spacing-1);
  }

  .kebab-item {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    width: 100%;
    padding: var(--spacing-2) var(--spacing-3);
    background: transparent;
    border: none;
    border-radius: var(--radius-md);
    cursor: pointer;
    font-size: var(--font-size-xs);
    color: var(--fg-primary);
    text-align: left;
    touch-action: manipulation;
    transition: background-color var(--transition-fast);
  }

  @media (hover: hover) {
    .btn-sidebar-toggle:hover,
    .btn-kebab:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }

    .kebab-item:hover:not(:disabled) {
      background: var(--hover);
    }
  }

  .kebab-item:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .kebab-item.danger {
    color: var(--danger);
  }

  .kebab-divider {
    height: 1px;
    background: var(--border);
    margin: var(--spacing-1) 0;
  }

  @media (max-width: 768px) {
    .editor-subhead-bar {
      padding-right: var(--spacing-1-5);
    }

    /* Тип файла и виджет ядра есть в шапке и дереве файлов; на узком экране они вытесняют вкладки и меню */
    .subhead-file-meta,
    .subhead-meta-container :global(.editor-kernel-widget) {
      display: none;
    }

    .subhead-meta-container {
      margin-left: var(--spacing-1-5);
      gap: var(--spacing-3);
    }
  }

  /* Сенсорная раскладка: полоса вкладок >=44px, кнопки >=44x44px и пункты меню >=44px */
  @media (max-width: 768px), (pointer: coarse) {
    .editor-subhead-bar {
      min-height: 48px;
      padding-right: var(--spacing-2-5);
    }

    .btn-sidebar-toggle {
      width: var(--btn-h);
      min-width: var(--btn-h);
      min-height: var(--btn-h);
    }

    .kebab-item {
      min-height: 44px;
      font-size: var(--font-size-sm);
    }

    .subhead-meta-container {
      margin-left: var(--spacing-2-5);
    }
  }
</style>

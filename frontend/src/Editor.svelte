<script lang="ts">
  import { onMount, onDestroy, untrack, type Snippet } from 'svelte';
  import { MediaQuery } from 'svelte/reactivity';
  import { t } from './i18n';
  import { showToast, activeKernelName, editorOpenRequest } from './stores';
  import { filesByPath, layerSnapshot } from './lib/configLayer';
  import Icon from './lib/components/Icon.svelte';
  import EmptyState from './components/EmptyState.svelte';
  import Button from './components/Button.svelte';
  import Spinner from './components/Spinner.svelte';
  import EditorIcon from './lib/components/icons/Editor.svelte';
  import { EditorView } from '@codemirror/view';

  // Subcomponents
  import ResponsiveSidebarPanel from './components/ResponsiveSidebarPanel.svelte';
  import FileTree from './components/editor/FileTree.svelte';
  import type { SaveStatusState } from './components/editor/EditorHeaderActions.svelte';
  import CodeMirrorEditor from './components/editor/CodeMirrorEditor.svelte';
  import BackupSidebar from './components/editor/BackupSidebar.svelte';
  import FileActionModals from './components/editor/FileActionModals.svelte';
  import SaveConfirmModal from './components/editor/SaveConfirmModal.svelte';
  import OutboundGeneratorModal from './components/editor/OutboundGeneratorModal.svelte';
  import EditorToolbar from './components/editor/EditorToolbar.svelte';
  import EditorStatusBar from './components/editor/EditorStatusBar.svelte';
  import EditorBreadcrumbs from './components/editor/EditorBreadcrumbs.svelte';
  import ManagedFileBanner from './components/editor/ManagedFileBanner.svelte';
  import DraftRestoreBanner from './components/DraftRestoreBanner.svelte';
  import PreflightWarnings from './components/editor/PreflightWarnings.svelte';
  import {
    listConfigFilesScoped,
    ConfigOpError,
    type ConfigFileInfo,
    type FileListStatus
  } from './components/editor/fileOps';
  import { createEditorTabsStore } from './lib/editorTabsStore.svelte';
  import { createEditorBackupsController } from './lib/editorBackupsController.svelte';
  import {
    createEditorSaveController,
    MIHOMO_DIR,
    XKEEN_DIR
  } from './lib/editorSaveController.svelte';

  // Содержимое вкладки «Конфигурация → Файлы» (149 D-01, 151 D-11): единственный вход к файлам
  // ядер и XKeen. Отдельной страницы Редактора и режима конструктора нет.
  let {
    active = true,
    onactivefile,
    aboveCode,
    appliesFor
  }: {
    /**
     * Встроенный Редактор показан: вкладка раздела остаётся смонтированной и скрывается,
     * поэтому горячие клавиши, шторка и запрос открытия файла действуют только при показе
     */
    active?: boolean;
    /** Смена активной вкладки/файла во вкладке «Файлы» */
    onactivefile?: (path: string | null, file?: ConfigFileInfo) => void;
    /** Сниппет над редактором кода для активного файла (баннеры дрейфа, владельца) */
    aboveCode?: Snippet<[string, (ConfigFileInfo | undefined)?]>;
    /** Сниппет «Последних применений» для файла панели (D-06) */
    appliesFor?: Snippet<[string, string?]>;
  } = $props();

  let editorView = $state<EditorView | null>(null);

  // До 768 px панель файлов — выезжающий лист поверх редактора, а не колонка рядом
  const narrowQuery = new MediaQuery('(max-width: 768px)');
  const isNarrow = $derived(narrowQuery.current);
  // Следует за запросом при каждом его изменении; переключатель пользователя действует между ними
  let showSidebar = $derived(!narrowQuery.current);

  const touchLayoutQuery = new MediaQuery(
    '(max-width: 768px), (hover: none) and (pointer: coarse)'
  );
  const isTouchLayout = $derived(touchLayoutQuery.current);

  const isMac = $derived(
    typeof navigator !== 'undefined' && /Mac|iPod|iPhone|iPad/.test(navigator.platform)
  );

  // Schema assist mode
  let schemaEnabled = $state(true);
  let expertMode = $state(false);

  // CRUD modal state
  let showCreateModal = $state(false);
  let showRenameModal = $state(false);
  let showGeneratorModal = $state(false);
  let renameTarget = $state('');
  let menuTarget = $state('');

  // Dual-panel sidebar file lists
  let xrayFiles = $state<ConfigFileInfo[]>([]);
  let mihomoFiles = $state<ConfigFileInfo[]>([]);
  let xkeenFiles = $state<ConfigFileInfo[]>([]);
  let filesStatus = $state<FileListStatus>('loading');

  const tabsStore = createEditorTabsStore({
    getEditorView: () => editorView,
    isMissingPath: (path) => missingPaths.has(path),
    isNarrow: () => isNarrow,
    setShowSidebar: (open) => {
      showSidebar = open;
    },
    getPendingBackupsFor: () => backupsCtrl.pendingBackupsFor,
    onFileOpened: (path) => backupsCtrl.onFileOpened(path),
    onTabRenamed: (oldPath, newPath) => backupsCtrl.onTabRenamed(oldPath, newPath),
    onTabSwitched: () => saveCtrl.dismissWarnings(),
    onSaveForDirtyRegistry: async () => {
      if (tabsStore.selectedFile && editorView) {
        await saveCtrl.confirmSave();
        return !tabsStore.isDirty;
      }
      return true;
    }
  });

  // Слой «Конфигурация» (D-12): файл панели под управлением правится только после «Отпустить».
  const managedFile = $derived($filesByPath.get(tabsStore.selectedFile));
  const isManagedReadOnly = $derived(
    managedFile !== undefined &&
      (!managedFile.owner || managedFile.owner === 'panel') &&
      managedFile.state !== 'released' &&
      managedFile.state !== 'pending'
  );

  const saveCtrl = createEditorSaveController({
    getEditorView: () => editorView,
    getSelectedFile: () => tabsStore.selectedFile,
    getOriginalContent: () => tabsStore.originalContent,
    isReadOnly: () => isReadOnly,
    setSaveError: (v) => {
      tabsStore.saveError = v;
    },
    markSaved: (path, content) => {
      tabsStore.markSaved(path, content);
      backupsCtrl.clearSelection();
    },
    loadBackups: (path) => backupsCtrl.loadBackups(path),
    loadFiles: () => loadScopedFiles(),
    reloadFile: (path, opts) => tabsStore.reloadFile(path, opts),
    closeTab: (path, force) => tabsStore.closeTab(path, force),
    moveTabAfterRename: (oldPath, newPath, name) =>
      tabsStore.moveTabAfterRename(oldPath, newPath, name),
    getSiblingNames: (dir) => {
      const list = dir === MIHOMO_DIR ? mihomoFiles : dir === XKEEN_DIR ? xkeenFiles : xrayFiles;
      return list.map((f) => f.name);
    }
  });

  const backupsCtrl = createEditorBackupsController({
    getSelectedFile: () => tabsStore.selectedFile,
    getQueuedPickPath: () => tabsStore.queuedPickPath,
    getCurrentContent: () => (editorView ? editorView.state.doc.toString() : ''),
    isReadOnly: () => isReadOnly,
    isPanelOwned: () => managedFile?.owner === 'panel',
    isRestrictedPath: (path) => Boolean(allFiles.find((f) => f.path === path)?.restricted),
    loadFile: (path) => tabsStore.loadFile(path),
    applyRestoredContent: (path, content) => tabsStore.applyRestoredContent(path, content)
  });

  function withManifest(
    listed: ConfigFileInfo[],
    kernel: 'xray' | 'mihomo',
    dir: string
  ): ConfigFileInfo[] {
    const known = new Set(listed.map((f) => f.path));
    const extra: ConfigFileInfo[] = [];
    for (const f of $layerSnapshot?.files ?? []) {
      if (f.kernel !== kernel || !f.path.startsWith(dir + '/')) continue;
      if (known.has(f.path) || (f.alias_paths ?? []).some((a) => known.has(a))) continue;
      const rel = f.path.slice(dir.length + 1);
      const inSubdir = rel.includes('/');
      extra.push({
        name: rel,
        path: f.path,
        size: 0,
        owner: f.state === 'released' ? 'user' : 'panel',
        state: f.state,
        missing: !inSubdir || f.state === 'drift_missing' || f.state === 'pending'
      });
    }
    if (extra.length === 0) return listed;
    return [...listed, ...extra].sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  }

  const xrayList = $derived(withManifest(xrayFiles, 'xray', saveCtrl.xrayDir));
  const mihomoList = $derived(withManifest(mihomoFiles, 'mihomo', MIHOMO_DIR));
  const missingPaths = $derived(
    new Set([...xrayList, ...mihomoList].filter((f) => f.missing).map((f) => f.path))
  );
  const selectedMissing = $derived(
    tabsStore.selectedFile !== '' && missingPaths.has(tabsStore.selectedFile)
  );

  const allFiles = $derived([...xrayList, ...mihomoList, ...xkeenFiles]);
  const activeFileInfo = $derived(
    allFiles.find((f) => f.path === (tabsStore.activeTabPath || tabsStore.selectedFile))
  );

  const isDrift = $derived(
    tabsStore.selectedFile !== '' &&
      ($filesByPath.get(tabsStore.selectedFile)?.state?.startsWith('drift_') ?? false)
  );
  const isRestricted = $derived(Boolean(activeFileInfo?.restricted));
  const isReadOnly = $derived(isManagedReadOnly || selectedMissing || isDrift || isRestricted);
  const actionTarget = $derived(menuTarget || tabsStore.selectedFile);

  const saveStatusState = $derived.by<SaveStatusState>(() => {
    if (saveCtrl.saving || saveCtrl.applyLoading) {
      return { kind: 'live', label: saveCtrl.backgroundStatusText || $t('editor.saving') };
    }
    if (tabsStore.saveError) {
      return { kind: 'badge', variant: 'stopped', label: $t('editor.save_error') };
    }
    if (tabsStore.isDirty) {
      return { kind: 'badge', variant: 'warning', label: $t('editor.unsaved') };
    }
    return { kind: 'badge', variant: 'running', label: $t('editor.saved') };
  });

  $effect(() => {
    const cur = tabsStore.activeTabPath || tabsStore.selectedFile || null;
    const info = cur ? activeFileInfo : undefined;
    untrack(() => {
      onactivefile?.(cur, info);
    });
  });

  async function listScopedDir(dir: string): Promise<ConfigFileInfo[]> {
    try {
      return await listConfigFilesScoped(dir);
    } catch (e) {
      if (e instanceof ConfigOpError && (e.status === 403 || e.status === 404)) return [];
      throw e;
    }
  }

  async function loadScopedFiles(): Promise<void> {
    const shown = filesStatus === 'ready';
    if (!shown) filesStatus = 'loading';
    try {
      const [x, m, k] = await Promise.all([
        listScopedDir(saveCtrl.xrayDir),
        listScopedDir(MIHOMO_DIR),
        listScopedDir(XKEEN_DIR)
      ]);
      xrayFiles = x;
      mihomoFiles = m;
      xkeenFiles = k;
      filesStatus = 'ready';
    } catch (e: unknown) {
      if (e && typeof e === 'object' && 'status' in e && e.status === 401) return;
      if (shown) showToast('error', $t('editor.load_error'));
      else filesStatus = 'error';
    }
  }

  function jumpToSegment(pos: number): void {
    if (!editorView) return;
    editorView.focus();
    editorView.dispatch({
      selection: { anchor: pos, head: pos },
      scrollIntoView: true
    });

    const line = editorView.state.doc.lineAt(pos);
    const lineEl = editorView.dom.querySelector(`.cm-line:nth-child(${line.number})`);
    if (lineEl) {
      lineEl.classList.add('line-highlight-flash');
      setTimeout(() => {
        lineEl.classList.remove('line-highlight-flash');
      }, 1000);
    }
  }

  function handleGlobalKeydown(e: KeyboardEvent): void {
    if (!active) return;
    if (e.ctrlKey && e.key === 'Tab') {
      e.preventDefault();
      if (tabsStore.tabs.length <= 1) return;
      const currentIndex = tabsStore.tabs.findIndex((tab) => tab.path === tabsStore.activeTabPath);
      if (currentIndex === -1) return;
      const delta = e.shiftKey ? -1 : 1;
      const nextIndex = (currentIndex + delta + tabsStore.tabs.length) % tabsStore.tabs.length;
      void tabsStore.switchTab(tabsStore.tabs[nextIndex].path);
    }

    if ((e.ctrlKey || e.metaKey) && e.key === 's') {
      if (e.defaultPrevented) return;
      e.preventDefault();
      if (tabsStore.selectedFile) saveCtrl.checkBeforeSave();
    }
  }

  function handleGeneratedOutbound(content: string): void {
    if (!editorView) return;
    const cursor = editorView.state.selection.main.head;
    editorView.dispatch({ changes: { from: cursor, insert: content } });
    showGeneratorModal = false;
  }

  async function handleCreateSubmit(fileName: string): Promise<void> {
    if (await saveCtrl.createFile(fileName)) {
      showCreateModal = false;
    }
  }

  async function handleRenameSubmit(newName: string): Promise<void> {
    const oldPath = actionTarget;
    if (await saveCtrl.renameFile(oldPath, newName)) {
      showRenameModal = false;
      renameTarget = '';
      menuTarget = '';
    }
  }

  function consumeOpenRequest(requested: string): void {
    editorOpenRequest.set(null);
    void tabsStore.loadFile(requested, false);
  }

  $effect(() => {
    if (!active) return;
    const requested = $editorOpenRequest;
    if (!requested) return;
    untrack(() => consumeOpenRequest(requested));
  });

  function trackMobileWorkspaceTop(node: HTMLDivElement) {
    if (!active || !isNarrow || tabsStore.tabs.length === 0) {
      node.style.removeProperty('--editor-mobile-top');
      return () => {
        node.style.removeProperty('--editor-mobile-top');
      };
    }
    const updateTop = () => {
      const top = Math.round(node.getBoundingClientRect().top + window.scrollY);
      if (top > 0) {
        node.style.setProperty('--editor-mobile-top', `${top}px`);
      }
    };
    updateTop();
    const ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(updateTop) : null;
    const container = node.closest('.container') ?? node.parentElement;
    if (ro && container) ro.observe(container);
    window.addEventListener('resize', updateTop, { passive: true });
    return () => {
      ro?.disconnect();
      window.removeEventListener('resize', updateTop);
      node.style.removeProperty('--editor-mobile-top');
    };
  }

  onMount(() => {
    void loadScopedFiles();
    tabsStore.initDirtyRegistry();
  });

  onDestroy(() => {
    tabsStore.dispose();
    backupsCtrl.dispose();
    saveCtrl.dispose();
  });
</script>

<svelte:window onkeydown={handleGlobalKeydown} />

<div class="editor-embedded">
  {#if tabsStore.detectedDraft}
    <DraftRestoreBanner
      timestamp={tabsStore.detectedDraft.timestamp}
      onRestore={tabsStore.handleRestoreSessionDraft}
      onDiscard={tabsStore.handleDiscardSessionDraft}
    />
  {/if}

  <!-- Workspace with Resizable Splitter (EDIT-02, CFG2-04): единая внешняя карточка -->
  <div
    {@attach trackMobileWorkspaceTop}
    class={['card card-flush editor-workspace', { 'has-tabs': tabsStore.tabs.length > 0 }]}
  >
    <ResponsiveSidebarPanel
      open={showSidebar && active}
      overlay={isNarrow}
      onclose={() => (showSidebar = false)}
      title={$t('editor.tab_files')}
      storageKey="editor_filetree_width"
      defaultWidth={240}
      minWidth={160}
      maxWidth={450}
    >
      <FileTree
        xrayFiles={xrayList}
        mihomoFiles={mihomoList}
        {xkeenFiles}
        xrayDir={saveCtrl.xrayDir}
        status={filesStatus}
        onRetry={() => void loadScopedFiles()}
        selectedFile={tabsStore.selectedFile}
        activeKernel={$activeKernelName}
        loadingPath={tabsStore.treeBusyPath}
        onLoadFile={async (path, isPreviewClick) => {
          const opened = await tabsStore.loadFile(path, isPreviewClick);
          if (opened && isNarrow) showSidebar = false;
        }}
        onCreateFile={() => {
          showCreateModal = true;
        }}
        onRenameFile={(f) => {
          menuTarget = f.path;
          renameTarget = f.name;
          showRenameModal = true;
        }}
        onDuplicateFile={(f) => void saveCtrl.duplicateFile(f)}
        onDownloadFile={(f) => void saveCtrl.downloadFileByName(f)}
        onDeleteFile={(f) => {
          menuTarget = '';
          void saveCtrl.confirmDeleteFile(f.path);
        }}
        onViewBackups={async (file) => {
          const opened = await backupsCtrl.openBackupsForFile(file);
          if (opened && isNarrow) showSidebar = false;
        }}
      />
    </ResponsiveSidebarPanel>

    {#if tabsStore.tabs.length === 0}
      <div class="editor-empty-card">
        <div class="editor-empty-content">
          <EmptyState
            title={$t('editor.select_file')}
            description={isTouchLayout
              ? $t('editor.empty_state_body_touch')
              : $t('editor.empty_state_body')}
            icon={EditorIcon}
            plain={true}
          />
          <div class="editor-empty-actions">
            <!-- На ≤768 px кнопка остаётся под бэкдропом: overlayLock возвращает фокус
                 после Escape, «Закрыть» и фона только на элемент в разметке (G149-07, WR-05). -->
            {#if !showSidebar || isNarrow}
              <Button
                variant="secondary"
                aria-expanded={showSidebar}
                onclick={() => (showSidebar = true)}
              >
                <Icon name="folder" size={16} />
                {$t('editor.show_files')}
              </Button>
            {/if}
            <Button
              variant="primary"
              onclick={() => {
                showCreateModal = true;
              }}
            >
              <Icon name="add" size={16} />
              {$t('editor.create_file')}
            </Button>
          </div>

          {#if !isTouchLayout}
            <div class="editor-empty-shortcuts">
              <span class="shortcut-item">
                <kbd>{isMac ? '⌘' : 'Ctrl'}+S</kbd> <span>{$t('editor.to_save')}</span>
              </span>
              <span class="shortcut-dot" aria-hidden="true">•</span>
              <span class="shortcut-item">
                <kbd>{isMac ? '⌘' : 'Ctrl'}+F</kbd>
                <span>{$t('editor.shortcut_search')}</span>
              </span>
              <span class="shortcut-dot" aria-hidden="true">•</span>
              <span class="shortcut-item">
                <kbd>{isMac ? '⌘' : 'Ctrl'}+Z</kbd>
                <span>{$t('editor.shortcut_undo')}</span>
              </span>
            </div>
          {/if}
        </div>
      </div>
    {:else}
      <div class="editor-main-card">
        <EditorToolbar
          {showSidebar}
          tabs={tabsStore.tabs}
          activeTabPath={tabsStore.activeTabPath}
          selectedFile={tabsStore.selectedFile}
          hasDraft={tabsStore.hasDraft}
          fileType={tabsStore.fileType}
          activeKernel={$activeKernelName}
          {saveStatusState}
          loading={tabsStore.loading}
          saving={saveCtrl.saving}
          applyLoading={saveCtrl.applyLoading}
          immediate={Boolean(
            activeFileInfo && (activeFileInfo.owner === 'xkeen' || activeFileInfo.owner === 'user')
          )}
          saveDisabledReason={isRestricted ? $t('cfg.files.restricted_title') : undefined}
          embedded
          onToggleSidebar={() => (showSidebar = !showSidebar)}
          onSwitchTab={(path) => void tabsStore.switchTab(path)}
          onPinTab={tabsStore.pinTab}
          onCloseTab={(path) => void tabsStore.closeTab(path)}
          onRestoreDraft={tabsStore.restoreDraft}
          onDiscardDraft={tabsStore.discardDraft}
          onDownloadFile={saveCtrl.downloadFile}
          onRenameFile={() => {
            menuTarget = '';
            showRenameModal = true;
            renameTarget = tabsStore.selectedFile.split('/').pop() || '';
          }}
          onOpenGenerator={() => (showGeneratorModal = true)}
          onApplyQuickFixes={saveCtrl.applyQuickFixes}
          onDeleteFile={() => {
            menuTarget = '';
            void saveCtrl.confirmDeleteFile(tabsStore.selectedFile);
          }}
          onReloadFile={() => void tabsStore.reloadFile(tabsStore.selectedFile)}
          onSaveFile={saveCtrl.checkBeforeSave}
          onSaveAndApply={() => void saveCtrl.handleSaveAndApply()}
          managedReadOnly={isReadOnly}
        />

        <EditorBreadcrumbs breadcrumbs={tabsStore.breadcrumbs} onJump={jumpToSegment} />

        <PreflightWarnings warnings={saveCtrl.saveWarnings} onDismiss={saveCtrl.dismissWarnings} />

        {#if managedFile && isManagedReadOnly && !managedFile.state?.startsWith('drift_')}
          <ManagedFileBanner file={managedFile} />
        {/if}

        {#if aboveCode && (tabsStore.activeTabPath || tabsStore.selectedFile)}
          {@render aboveCode(tabsStore.activeTabPath || tabsStore.selectedFile, activeFileInfo)}
        {/if}

        <div class="editor-cm-host">
          {#if tabsStore.loading}
            <div class="editor-loading-overlay">
              <Spinner size={24} />
            </div>
          {/if}
          {#each tabsStore.tabs as tab (tab.path)}
            {#if tab.path === tabsStore.activeTabPath}
              <CodeMirrorEditor
                content={tab.currentContent}
                path={tab.path}
                {expertMode}
                {schemaEnabled}
                readOnly={isReadOnly}
                dirty={tabsStore.isDirty}
                saving={saveCtrl.saving || saveCtrl.applyLoading}
                bind:view={editorView}
                onContentChange={(newContent) => tabsStore.updateContent(tab, newContent)}
                onCursorChange={(line, col, pos, state) =>
                  tabsStore.updateCursor(tab.path, line, col, pos, state)}
                onSave={saveCtrl.checkBeforeSave}
              />
            {/if}
          {/each}
        </div>

        <EditorStatusBar
          cursorLine={tabsStore.cursorLine}
          cursorCol={tabsStore.cursorCol}
          {isMac}
          {schemaEnabled}
          {expertMode}
          applyLoading={saveCtrl.applyLoading}
          backgroundStatusText={saveCtrl.backgroundStatusText}
          backupCount={backupsCtrl.visibleBackups.length}
          backupsStatus={backupsCtrl.statusBarBackups}
          drawerOpen={backupsCtrl.drawerVisible}
          hasApplies={Boolean(managedFile?.owner === 'panel' && appliesFor)}
          onToggleSchema={() => (schemaEnabled = !schemaEnabled)}
          onToggleExpertMode={() => (expertMode = !expertMode)}
          onToggleDrawer={backupsCtrl.toggleDrawer}
        />

        {#if backupsCtrl.drawerVisible}
          {#snippet panelAppliesSnippet()}
            {#if appliesFor && tabsStore.selectedFile}
              {@render appliesFor(
                tabsStore.selectedFile,
                editorView ? editorView.state.doc.toString() : ''
              )}
            {/if}
          {/snippet}
          <BackupSidebar
            backups={backupsCtrl.visibleBackups}
            status={backupsCtrl.visibleBackupsStatus}
            onRetry={() => void backupsCtrl.retryBackups()}
            selectedBackup={backupsCtrl.selectedBackup}
            diffGroups={backupsCtrl.diffGroups}
            backupLoading={backupsCtrl.backupLoading}
            restoreDisabled={isReadOnly}
            panelApplies={managedFile?.owner === 'panel' && appliesFor
              ? panelAppliesSnippet
              : undefined}
            onSelectBackup={(b) => void backupsCtrl.selectBackup(b)}
            onRestoreBackup={(b) => void backupsCtrl.restoreBackup(b)}
            onclose={backupsCtrl.closeDrawer}
          />
        {/if}
      </div>
    {/if}
  </div>
</div>

<!-- CRUD Modals -->
<FileActionModals
  createOpen={showCreateModal}
  renameOpen={showRenameModal}
  initialRenameValue={renameTarget}
  xrayDir={saveCtrl.xrayDir}
  createDir={tabsStore.selectedFile
    ? tabsStore.selectedFile.substring(0, tabsStore.selectedFile.lastIndexOf('/'))
    : saveCtrl.xrayDir}
  renameDir={actionTarget ? actionTarget.substring(0, actionTarget.lastIndexOf('/')) : ''}
  onCreate={(name) => void handleCreateSubmit(name)}
  onRename={(name) => void handleRenameSubmit(name)}
  onCloseCreate={() => (showCreateModal = false)}
  onCloseRename={() => {
    showRenameModal = false;
    menuTarget = '';
  }}
/>

<OutboundGeneratorModal
  open={showGeneratorModal}
  onGenerate={handleGeneratedOutbound}
  onclose={() => (showGeneratorModal = false)}
/>

<SaveConfirmModal
  open={saveCtrl.showSaveConfirmModal}
  originalContent={tabsStore.originalContent}
  currentContent={editorView ? editorView.state.doc.toString() : ''}
  saving={saveCtrl.saving}
  onConfirm={() => void saveCtrl.confirmSave()}
  onclose={() => (saveCtrl.showSaveConfirmModal = false)}
/>

<style>
  .editor-embedded {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3);
    min-width: 0;
  }

  .editor-embedded .editor-workspace {
    flex: none;
    height: clamp(420px, calc(100dvh - 300px), 860px);
  }

  .editor-workspace {
    display: flex;
    flex-direction: row;
    flex: 1;
    min-height: 0;
    gap: 0;
    overflow: hidden;
    position: relative;
  }

  .editor-main-card {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
    background: var(--bg-card);
    overflow: hidden;
    position: relative;
  }

  .editor-cm-host {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 160px;
    position: relative;
    overflow: hidden;
    background: var(--cm-bg);
  }

  .editor-loading-overlay {
    display: grid;
    place-items: center;
    height: 100%;
    position: absolute;
    inset: 0;
    background: color-mix(in srgb, var(--bg-card) 75%, transparent);
    z-index: var(--z-sticky-banner);
  }

  .editor-cm-host :global(.cm-content) {
    align-self: stretch;
    min-height: 160px;
  }

  .editor-empty-card {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    height: 100%;
    min-height: 0;
    background: var(--bg-card);
    overflow: hidden;
    position: relative;
    padding: var(--spacing-8) var(--spacing-6);
    box-sizing: border-box;
  }

  .editor-empty-content {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    text-align: center;
    max-width: 520px;
    width: 100%;
  }

  .editor-empty-card :global(.empty-state) {
    justify-content: center;
    background: transparent;
    border: none;
    box-shadow: none;
    padding: 0;
    max-width: 480px;
  }

  .editor-empty-actions {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-3);
    margin-top: var(--spacing-5);
    flex-wrap: wrap;
  }

  .editor-empty-shortcuts {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-2-5);
    margin-top: var(--spacing-8);
    padding-top: var(--spacing-4);
    border-top: 1px solid color-mix(in srgb, var(--border) 65%, transparent);
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
  }

  .editor-empty-shortcuts .shortcut-item {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .editor-empty-shortcuts kbd {
    background: var(--surface-tint);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: var(--spacing-0-5) var(--spacing-1-5);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
    color: var(--fg-secondary);
    line-height: 1.3;
    box-shadow: var(--shadow-sm);
  }

  .editor-empty-shortcuts .shortcut-dot {
    color: var(--border);
    user-select: none;
  }

  @media (max-width: 768px) {
    .editor-embedded .editor-workspace:not(.has-tabs) {
      height: auto;
      min-height: max(360px, 58dvh);
    }

    .editor-embedded .editor-workspace.has-tabs {
      height: clamp(
        320px,
        calc(
          100dvh - var(--editor-mobile-top, calc(var(--mhdr-total) + 208px)) - var(--dock-space) -
            var(--spacing-3)
        ),
        780px
      );
    }

    .editor-embedded .editor-workspace.has-tabs .editor-main-card {
      height: 100%;
      min-height: 0;
      overflow: hidden;
    }

    .editor-empty-card {
      padding: var(--spacing-6) var(--spacing-4);
    }

    .editor-empty-shortcuts {
      flex-wrap: wrap;
      margin-top: var(--spacing-6);
    }
  }
</style>

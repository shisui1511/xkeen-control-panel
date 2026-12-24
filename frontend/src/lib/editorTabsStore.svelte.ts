// Реактивное хранилище вкладок, черновиков и очереди чтения Редактора (CFG2-04).
// Закрывает хвосты phase142:
//   - IN-01 (р.1): клик по уже открытой вкладке переключает её мгновенно ДО queuedPick,
//     устаревая отложенный ответ медленного чтения другого файла через readSeq;
//   - IN-02 (р.1): отдельный reloadFile(path) перечитывает файл с диска вне queuedPick.
import { tick } from 'svelte';
import { SvelteSet } from 'svelte/reactivity';
import { get } from 'svelte/store';
import type { EditorState } from '@codemirror/state';
import type { EditorView } from '@codemirror/view';
import { t as i18nStore } from '../i18n';
import { showConfirm, showToast } from '../stores';
import { buildPathAtCursor, type PathSegment } from './editor-utils';
import { registerDirtySource, getDraft, clearDraft, type DraftRecord } from './dirtyRegistry';
import { readConfigFile } from '../components/editor/fileOps';

export interface EditorTab {
  path: string;
  name: string;
  isDirty: boolean;
  isPreview: boolean;
  scrollState?: { top: number; left: number };
  cursorPos?: number;
  originalContent: string;
  currentContent: string;
}

export interface EditorTabsDeps {
  getEditorView: () => EditorView | null;
  isMissingPath: (path: string) => boolean;
  isNarrow: () => boolean;
  setShowSidebar: (open: boolean) => void;
  getPendingBackupsFor: () => string | null;
  onFileOpened: (path: string) => void;
  onTabRenamed?: (oldPath: string, newPath: string) => void;
  onTabSwitched?: () => void;
  onSaveForDirtyRegistry: () => Promise<boolean>;
}

const DRAFT_PREFIX = 'editor.draft.';

function translate(key: string, params?: Record<string, string | number>): string {
  return get(i18nStore)(key, params);
}

function errorMessage(err: unknown): string {
  if (err && typeof err === 'object' && 'message' in err && typeof err.message === 'string') {
    return err.message;
  }
  return String(err);
}

function fileNameOf(path: string): string {
  return path.split('/').pop() || '';
}

function readLocalDraft(path: string, baseline: string): { hasDraft: boolean; content: string } {
  try {
    const draft = localStorage.getItem(`${DRAFT_PREFIX}${path}`);
    if (draft && draft !== baseline) {
      return { hasDraft: true, content: draft };
    }
  } catch {
    // localStorage может быть недоступен в приватном режиме
  }
  return { hasDraft: false, content: '' };
}

function removeLocalDraft(path: string): void {
  try {
    localStorage.removeItem(`${DRAFT_PREFIX}${path}`);
  } catch {
    // игнорируем ограничения хранилища
  }
}

function writeLocalDraft(path: string, content: string): void {
  try {
    localStorage.setItem(`${DRAFT_PREFIX}${path}`, content);
  } catch {
    // квота хранилища исчерпана — редактирование продолжается без авточерновика
  }
}

export function createEditorTabsStore(deps: EditorTabsDeps) {
  let tabs = $state<EditorTab[]>([]);
  let activeTabPath = $state('');
  let selectedFile = $state('');
  let loading = $state(false);
  let loadingPath = $state<string | null>(null);
  let queuedPick = $state<{ path: string; isPreviewClick: boolean } | null>(null);
  let originalContent = $state('');
  let isDirty = $state(false);
  let saveError = $state(false);
  let hasDraft = $state(false);
  let draftContent = $state('');
  let detectedDraft = $state<DraftRecord | null>(null);
  let breadcrumbs = $state<PathSegment[]>([]);
  let cursorLine = $state(1);
  let cursorCol = $state(1);

  const pendingPins = new SvelteSet<string>();
  const treeBusyPath = $derived(queuedPick?.path ?? loadingPath ?? deps.getPendingBackupsFor());
  const fileType = $derived(
    selectedFile
      ? selectedFile.endsWith('.yaml') || selectedFile.endsWith('.yml')
        ? 'YAML'
        : 'JSON'
      : ''
  );

  let readSeq = 0;
  let disposed = false;
  let unregisterDirty: (() => void) | null = null;

  function snapshotActiveTab(): void {
    const view = deps.getEditorView();
    if (!activeTabPath || !view) return;
    const currentTab = tabs.find((tab) => tab.path === activeTabPath);
    if (!currentTab) return;
    currentTab.scrollState = {
      top: view.scrollDOM.scrollTop,
      left: view.scrollDOM.scrollLeft
    };
    currentTab.cursorPos = view.state.selection.main.head;
    currentTab.currentContent = view.state.doc.toString();
    currentTab.isDirty = currentTab.currentContent !== currentTab.originalContent;
  }

  function restoreViewState(tab: EditorTab): void {
    const view = deps.getEditorView();
    if (!view) return;
    if (tab.cursorPos !== undefined) {
      const clamped = Math.min(tab.cursorPos, view.state.doc.length);
      view.dispatch({ selection: { anchor: clamped, head: clamped } });
    }
    if (tab.scrollState) {
      view.scrollDOM.scrollTop = tab.scrollState.top;
      view.scrollDOM.scrollLeft = tab.scrollState.left;
    }
  }

  function applyDraftBanner(path: string, baseline: string): void {
    const draft = readLocalDraft(path, baseline);
    hasDraft = draft.hasDraft;
    draftContent = draft.content;
  }

  function takeQueuedPick(): { path: string; isPreviewClick: boolean } | null {
    const next = queuedPick;
    queuedPick = null;
    return next;
  }

  async function confirmUnsaved(): Promise<boolean> {
    if (disposed) return false;
    return await showConfirm({
      title: translate('editor.unsaved_changes_title'),
      message: translate('editor.unsaved_warning'),
      variant: 'warning',
      confirmLabel: translate('editor.discard_changes')
    });
  }

  function pinTab(path: string): void {
    const tab = tabs.find((item) => item.path === path);
    if (tab && tab.isPreview) {
      tab.isPreview = false;
      tabs = [...tabs];
    }
  }

  async function switchTab(path: string): Promise<void> {
    if (disposed || activeTabPath === path) return;
    snapshotActiveTab();

    const targetTab = tabs.find((tab) => tab.path === path);
    if (!targetTab) return;

    activeTabPath = path;
    selectedFile = path;
    originalContent = targetTab.originalContent;
    isDirty = targetTab.isDirty;
    saveError = false;
    breadcrumbs = [];
    deps.onTabSwitched?.();
    applyDraftBanner(path, targetTab.originalContent);
    tabs = [...tabs];

    await tick();
    if (disposed || activeTabPath !== path) return;
    restoreViewState(targetTab);
    deps.onFileOpened(path);
  }

  function abortInFlightReadFor(path: string): void {
    if (queuedPick?.path === path) queuedPick = null;
    if (loadingPath === path) {
      readSeq += 1;
      loading = false;
      loadingPath = null;
      pendingPins.delete(path);
    }
  }

  async function closeTab(path: string, force = false): Promise<void> {
    abortInFlightReadFor(path);
    const initialTab = tabs.find((tab) => tab.path === path);
    if (!initialTab) return;

    if (initialTab.isDirty && !force) {
      if (activeTabPath !== path) {
        await switchTab(path);
      }
      if (!(await confirmUnsaved()) || disposed) return;
    }

    const tabIndex = tabs.findIndex((tab) => tab.path === path);
    if (tabIndex === -1) return;

    removeLocalDraft(path);
    tabs.splice(tabIndex, 1);

    if (activeTabPath === path) {
      if (tabs.length > 0) {
        const nextTab = tabs[Math.min(tabIndex, tabs.length - 1)];
        activeTabPath = '';
        await switchTab(nextTab.path);
      } else {
        activeTabPath = '';
        selectedFile = '';
        originalContent = '';
        isDirty = false;
        saveError = false;
        hasDraft = false;
        draftContent = '';
        breadcrumbs = [];
        deps.onTabSwitched?.();
        deps.setShowSidebar(!deps.isNarrow());
      }
    }

    tabs = [...tabs];
    if (tabs.length === 0) {
      deps.setShowSidebar(!deps.isNarrow());
    }
  }

  function upsertOpenedTab(
    path: string,
    content: string,
    isPreview: boolean,
    previewTab: EditorTab | undefined
  ): EditorTab {
    if (isPreview && previewTab) {
      previewTab.path = path;
      previewTab.name = fileNameOf(path);
      previewTab.originalContent = content;
      previewTab.currentContent = content;
      previewTab.isDirty = false;
      previewTab.isPreview = true;
      previewTab.scrollState = undefined;
      previewTab.cursorPos = undefined;
      return previewTab;
    }
    const created: EditorTab = {
      path,
      name: fileNameOf(path),
      originalContent: content,
      currentContent: content,
      isDirty: false,
      isPreview
    };
    tabs.push(created);
    return created;
  }

  async function commitLoadedContent(
    path: string,
    content: string,
    isPreviewClick: boolean,
    reqSeq: number
  ): Promise<boolean> {
    snapshotActiveTab();

    const previewTab = tabs.find((tab) => tab.isPreview);
    const isPreview = isPreviewClick && !pendingPins.has(path);
    pendingPins.delete(path);

    if (isPreview && previewTab?.isDirty) {
      // Если во время диалога подтверждения пользователь переключил вкладку или ушёл,
      // устаревшая загрузка отменяется без изменения состояния.
      const confirmed = await confirmUnsaved();
      if (disposed || reqSeq !== readSeq) return false;
      if (!confirmed) {
        loading = false;
        loadingPath = null;
        queuedPick = null;
        return false;
      }
      removeLocalDraft(previewTab.path);
      // Если пока висело подтверждение пользователь кликнул другой файл — открываем его.
      const pending = takeQueuedPick();
      if (pending && pending.path !== path) {
        loading = false;
        loadingPath = null;
        return loadFile(pending.path, pending.isPreviewClick);
      }
    }

    const openedTab = upsertOpenedTab(path, content, isPreview, previewTab);
    activeTabPath = path;
    selectedFile = path;
    originalContent = content;
    isDirty = false;
    applyDraftBanner(path, content);
    tabs = [...tabs];
    loading = false;
    loadingPath = null;

    await tick();
    if (disposed || reqSeq !== readSeq) return false;
    restoreViewState(openedTab);
    deps.onFileOpened(path);

    const next = takeQueuedPick();
    if (next) return loadFile(next.path, next.isPreviewClick);
    return true;
  }

  async function activateExistingTab(
    existingTab: EditorTab,
    path: string,
    isPreviewClick: boolean
  ): Promise<boolean> {
    saveError = false;
    queuedPick = null;
    readSeq += 1;
    loading = false;
    loadingPath = null;
    pendingPins.clear();
    if (!isPreviewClick && existingTab.isPreview) {
      existingTab.isPreview = false;
      tabs = [...tabs];
    }
    await switchTab(path);
    return true;
  }

  function tryEnqueueLoad(path: string, isPreviewClick: boolean): boolean {
    if (loadingPath !== null && loadingPath !== path) {
      const keepPreview =
        queuedPick?.path === path ? queuedPick.isPreviewClick && isPreviewClick : isPreviewClick;
      queuedPick = { path, isPreviewClick: keepPreview };
      return true;
    }
    if (loading && loadingPath === path) {
      if (!isPreviewClick) pendingPins.add(path);
      queuedPick = null;
      return true;
    }
    return loading;
  }

  async function fetchAndCommitLoad(
    path: string,
    isPreviewClick: boolean,
    reqSeq: number
  ): Promise<boolean> {
    try {
      const content = deps.isMissingPath(path) ? '' : await readConfigFile(path);
      if (disposed || reqSeq !== readSeq) return false;

      const next = takeQueuedPick();
      if (next) {
        loading = false;
        loadingPath = null;
        pendingPins.delete(path);
        return loadFile(next.path, next.isPreviewClick);
      }
      return await commitLoadedContent(path, content, isPreviewClick, reqSeq);
    } catch (e: unknown) {
      if (disposed || reqSeq !== readSeq) return false;
      console.error('loadFile error:', e);
      showToast('error', `${translate('editor.file_load_error')}: ${errorMessage(e)}`);
      loading = false;
      loadingPath = null;
      pendingPins.delete(path);
      const next = takeQueuedPick();
      if (next) return loadFile(next.path, next.isPreviewClick);
      return false;
    }
  }

  /**
   * Открывает файл во вкладке (phase142 IN-01 р.1): уже открытая вкладка
   * переключается мгновенно ДО проверки loading/queuedPick, чтобы клик по
   * открытому файлу не ждал долгого чтения другого файла.
   */
  async function loadFile(path: string, isPreviewClick = true): Promise<boolean> {
    if (!path || disposed) return false;

    const existingTab = tabs.find((tab) => tab.path === path);
    if (existingTab) {
      return activateExistingTab(existingTab, path, isPreviewClick);
    }
    if (tryEnqueueLoad(path, isPreviewClick)) {
      return false;
    }

    saveError = false;
    loading = true;
    loadingPath = path;
    if (!isPreviewClick) pendingPins.add(path);
    const reqSeq = ++readSeq;
    return fetchAndCommitLoad(path, isPreviewClick, reqSeq);
  }

  async function applyReloadedExistingTab(
    existingTab: EditorTab,
    path: string,
    content: string,
    reqSeq: number
  ): Promise<boolean> {
    existingTab.originalContent = content;
    existingTab.currentContent = content;
    existingTab.isDirty = false;
    activeTabPath = path;
    selectedFile = path;
    originalContent = content;
    isDirty = false;
    removeLocalDraft(path);
    hasDraft = false;
    draftContent = '';
    tabs = [...tabs];
    loading = false;
    loadingPath = null;
    await tick();
    if (disposed || reqSeq !== readSeq) return false;
    deps.onFileOpened(path);
    return true;
  }

  async function fetchAndCommitReload(
    existingTab: EditorTab | undefined,
    path: string,
    reqSeq: number
  ): Promise<boolean> {
    try {
      const content = deps.isMissingPath(path) ? '' : await readConfigFile(path);
      if (disposed || reqSeq !== readSeq) return false;
      if (existingTab) {
        return await applyReloadedExistingTab(existingTab, path, content, reqSeq);
      }
      return await commitLoadedContent(path, content, false, reqSeq);
    } catch (e: unknown) {
      if (disposed || reqSeq !== readSeq) return false;
      console.error('reloadFile error:', e);
      showToast('error', `${translate('editor.file_load_error')}: ${errorMessage(e)}`);
      loading = false;
      loadingPath = null;
      return false;
    }
  }

  /**
   * Принудительно перечитывает файл с диска вне очереди queuedPick (phase142 IN-02 р.1).
   * Используется кнопкой «Перезагрузить» и программным обновлением после create/rename/duplicate.
   */
  async function reloadFile(path: string, opts: { skipConfirm?: boolean } = {}): Promise<boolean> {
    if (!path || loading || disposed) return false;

    const existingTab = tabs.find((tab) => tab.path === path);
    if (!opts.skipConfirm && existingTab?.isDirty) {
      if (!(await confirmUnsaved()) || disposed) return false;
    }

    saveError = false;
    queuedPick = null;
    pendingPins.clear();
    loading = true;
    loadingPath = path;
    const reqSeq = ++readSeq;
    return fetchAndCommitReload(existingTab, path, reqSeq);
  }

  async function moveTabAfterRename(
    oldPath: string,
    newPath: string,
    fallbackName: string
  ): Promise<boolean> {
    const oldTab = tabs.find((tab) => tab.path === oldPath);
    const movedActive = oldTab !== undefined && activeTabPath === oldPath;
    if (!oldTab) return false;

    if (movedActive) snapshotActiveTab();
    const staleIndex = tabs.findIndex((tab) => tab.path === newPath);
    if (staleIndex !== -1) tabs.splice(staleIndex, 1);

    oldTab.path = newPath;
    oldTab.name = fileNameOf(newPath) || fallbackName;
    try {
      const draft = localStorage.getItem(`${DRAFT_PREFIX}${oldPath}`);
      if (draft !== null) localStorage.setItem(`${DRAFT_PREFIX}${newPath}`, draft);
      localStorage.removeItem(`${DRAFT_PREFIX}${oldPath}`);
    } catch {
      // игнорируем ограничения хранилища
    }

    if (movedActive) {
      activeTabPath = newPath;
      selectedFile = newPath;
    }
    deps.onTabRenamed?.(oldPath, newPath);
    tabs = [...tabs];

    if (movedActive) {
      await tick();
      if (!disposed) {
        restoreViewState(oldTab);
        deps.onFileOpened(newPath);
      }
    }
    return movedActive;
  }

  function markSaved(path: string, savedContent: string): void {
    const tab = tabs.find((item) => item.path === path);
    const view = deps.getEditorView();
    const isActive = path === activeTabPath;
    const liveContent =
      isActive && view ? view.state.doc.toString() : (tab?.currentContent ?? savedContent);
    const stillDirty = liveContent !== savedContent;

    if (!stillDirty) {
      removeLocalDraft(path);
    }
    if (tab) {
      tab.originalContent = savedContent;
      tab.currentContent = liveContent;
      tab.isDirty = stillDirty;
      tabs = [...tabs];
    }
    if (isActive) {
      originalContent = savedContent;
      isDirty = stillDirty;
      saveError = false;
      if (!stillDirty) {
        hasDraft = false;
        draftContent = '';
      }
    }
  }

  function applyRestoredContent(path: string, content: string): void {
    const view = deps.getEditorView();
    if (!view) return;
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: content }
    });
    const activeTab = tabs.find((tab) => tab.path === path);
    if (activeTab) {
      activeTab.currentContent = content;
      activeTab.isDirty = content !== activeTab.originalContent;
      isDirty = activeTab.isDirty;
      tabs = [...tabs];
    }
  }

  function updateContent(tab: EditorTab, newContent: string): void {
    tab.currentContent = newContent;
    tab.isDirty = newContent !== tab.originalContent;
    isDirty = tab.isDirty;
    saveError = false;

    if (tab.isPreview) {
      tab.isPreview = false;
      tabs = [...tabs];
    }

    if (isDirty) {
      writeLocalDraft(tab.path, newContent);
    } else {
      removeLocalDraft(tab.path);
    }
  }

  function updateCursor(
    tabPath: string,
    line: number,
    col: number,
    pos: number,
    state: EditorState
  ) {
    cursorLine = line;
    cursorCol = col;
    const isYaml = tabPath.endsWith('.yaml') || tabPath.endsWith('.yml');
    breadcrumbs = buildPathAtCursor(state, pos, isYaml);
  }

  function restoreDraft(): void {
    const view = deps.getEditorView();
    if (!view || !draftContent) return;
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: draftContent }
    });
    isDirty = true;
    hasDraft = false;
    showToast('success', translate('editor.draft_restored'));
  }

  function discardDraft(): void {
    if (!selectedFile) return;
    removeLocalDraft(selectedFile);
    hasDraft = false;
    draftContent = '';
    showToast('info', translate('editor.draft_discarded'));
  }

  function handleRestoreSessionDraft(): void {
    if (!detectedDraft?.data) return;
    const draftData = detectedDraft.data;
    if (Array.isArray(draftData.tabs) && draftData.tabs.length > 0) {
      tabs = draftData.tabs.map((item: Record<string, unknown>) => {
        const p = String(item.path ?? '');
        return {
          path: p,
          name: String(item.name || fileNameOf(p)),
          isDirty: item.isDirty !== undefined ? Boolean(item.isDirty) : true,
          isPreview: false,
          originalContent: String(item.originalContent ?? ''),
          currentContent: String(item.currentContent ?? '')
        };
      });
      if (typeof draftData.selectedFile === 'string' && draftData.selectedFile) {
        activeTabPath =
          typeof draftData.activeTabPath === 'string' && draftData.activeTabPath
            ? draftData.activeTabPath
            : draftData.selectedFile;
        selectedFile = activeTabPath;
        const cur = tabs.find((tab) => tab.path === activeTabPath);
        originalContent = cur?.originalContent ?? '';
        isDirty = cur?.isDirty ?? false;
        const view = deps.getEditorView();
        if (cur && view) {
          view.dispatch({
            changes: { from: 0, to: view.state.doc.length, insert: cur.currentContent }
          });
        }
        deps.onFileOpened(selectedFile);
      } else {
        isDirty = false;
      }
    }
    clearDraft('editor');
    detectedDraft = null;
    showToast('success', translate('draft.restored_toast'));
  }

  function handleDiscardSessionDraft(): void {
    clearDraft('editor');
    detectedDraft = null;
    showToast('info', translate('draft.discarded_toast'));
  }

  function initDirtyRegistry(): void {
    const draft = getDraft('editor');
    if (draft) detectedDraft = draft;

    unregisterDirty = registerDirtySource('editor', {
      name: translate('cfg.tab.files'),
      isDirty: () => isDirty || tabs.some((tab) => tab.isDirty),
      onSave: deps.onSaveForDirtyRegistry,
      getDraft: () => {
        const view = deps.getEditorView();
        return {
          selectedFile,
          activeTabPath,
          tabs: tabs.map((tab) => ({
            path: tab.path,
            name: tab.name,
            currentContent:
              tab.path === selectedFile && view ? view.state.doc.toString() : tab.currentContent,
            originalContent: tab.originalContent,
            isDirty: tab.isDirty
          }))
        };
      },
      restoreDraft: (draftRecord) => {
        if (draftRecord?.data) {
          detectedDraft = draftRecord;
          handleRestoreSessionDraft();
        }
      }
    });
  }

  function dispose(): void {
    disposed = true;
    readSeq += 1;
    queuedPick = null;
    loading = false;
    loadingPath = null;
    pendingPins.clear();
    if (unregisterDirty) {
      unregisterDirty();
      unregisterDirty = null;
    }
  }

  return {
    get tabs() {
      return tabs;
    },
    get activeTabPath() {
      return activeTabPath;
    },
    get selectedFile() {
      return selectedFile;
    },
    get loading() {
      return loading;
    },
    get loadingPath() {
      return loadingPath;
    },
    get queuedPickPath() {
      return queuedPick?.path ?? null;
    },
    get treeBusyPath() {
      return treeBusyPath;
    },
    get originalContent() {
      return originalContent;
    },
    get isDirty() {
      return isDirty;
    },
    get saveError() {
      return saveError;
    },
    set saveError(v: boolean) {
      saveError = v;
    },
    get hasDraft() {
      return hasDraft;
    },
    get fileType() {
      return fileType;
    },
    get detectedDraft() {
      return detectedDraft;
    },
    get breadcrumbs() {
      return breadcrumbs;
    },
    get cursorLine() {
      return cursorLine;
    },
    get cursorCol() {
      return cursorCol;
    },
    pinTab,
    switchTab,
    closeTab,
    loadFile,
    reloadFile,
    moveTabAfterRename,
    markSaved,
    applyRestoredContent,
    updateContent,
    updateCursor,
    restoreDraft,
    discardDraft,
    handleRestoreSessionDraft,
    handleDiscardSessionDraft,
    initDirtyRegistry,
    dispose
  };
}

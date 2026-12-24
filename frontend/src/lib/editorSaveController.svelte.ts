// Реактивный контроллер сохранения, применения и файловых операций Редактора (CFG2-04).
// Закрывает хвосты phase135:
//   - IN-02: отдельные локали стоп-списка для шаблона круглых скобок `()` без совета `.bak`;
//   - IN-03: корень каталога Xray берётся из $capabilities?.xray?.conf_dir (с фолбэком);
//   - IN-04: duplicateFile идёт через createConfigFile (409 file_exists) с сохранением err.code;
//   - IN-06: confirmSave и handleSaveAndApply идут через saveConfigFile + withStoplistConfirm
//     с перехватом 409 xkeen_stoplist_name и сохранением err.code (включая file_managed).
import { tick } from 'svelte';
import { fromStore, get } from 'svelte/store';
import type { EditorView } from '@codemirror/view';
import { currentLang, t as i18nStore } from '../i18n';
import { capabilities, showConfirm, showToast } from '../stores';
import { handleLayerError } from './configLayer';
import { parseValidationError } from './errorParser';
import { applyToKernel, notifyApplyOutcome, type ApplyResult } from './serviceApply';
import { KERNEL_GATE_CODES } from './kernelGateError';
import { isXrayRootPath, matchXKeenStoplist, XKEEN_PAREN_WORD } from './xkeenStoplist';
import { getDiff } from '../components/editor/diff';
import { computeQuickFixes } from '../components/editor/quickFixes';
import { startServiceStatusPolling } from '../components/editor/serviceChecker';
import type { PreflightWarning } from '../components/editor/PreflightWarnings.svelte';
import {
  ConfigOpError,
  createConfigFile,
  deleteConfigFile,
  downloadConfigFile,
  downloadContent,
  duplicateConfigFile,
  nextDuplicateName,
  renameConfigFile,
  saveConfigFile,
  type ConfigFileInfo,
  type ConfigOpOptions
} from '../components/editor/fileOps';

export const DEFAULT_XRAY_DIR = '/opt/etc/xray/configs';
export const MIHOMO_DIR = '/opt/etc/mihomo';
export const XKEEN_DIR = '/opt/etc/xkeen';

const STOPLIST_CANCELLED = Symbol('stoplist-cancelled');

export interface EditorSaveDeps {
  getEditorView: () => EditorView | null;
  getSelectedFile: () => string;
  getOriginalContent: () => string;
  isReadOnly: () => boolean;
  setSaveError: (v: boolean) => void;
  markSaved: (path: string, content: string) => void;
  loadBackups: (path: string) => Promise<unknown>;
  loadFiles: () => Promise<void>;
  reloadFile: (path: string, opts?: { skipConfirm?: boolean }) => Promise<boolean>;
  closeTab: (path: string, force?: boolean) => Promise<void>;
  moveTabAfterRename: (oldPath: string, newPath: string, fallbackName: string) => Promise<boolean>;
  getSiblingNames: (dir: string) => string[];
}

function translate(key: string, params?: Record<string, string | number>): string {
  return get(i18nStore)(key, params);
}

function errorMessage(err: unknown): string {
  if (err && typeof err === 'object' && 'message' in err && typeof err.message === 'string') {
    return err.message;
  }
  return String(err);
}

function extractWarnings(saveJson: unknown): PreflightWarning[] {
  if (!saveJson || typeof saveJson !== 'object') return [];
  const root = saveJson as { data?: { warnings?: unknown }; warnings?: unknown };
  const warnings = root.data?.warnings ?? root.warnings;
  return Array.isArray(warnings) ? (warnings as PreflightWarning[]) : [];
}

function isUnauthorized(err: unknown): boolean {
  return Boolean(err && typeof err === 'object' && 'status' in err && err.status === 401);
}

function errorCodeOf(err: unknown): string | undefined {
  if (err && typeof err === 'object' && 'code' in err && typeof err.code === 'string') {
    return err.code;
  }
  return undefined;
}

export function createEditorSaveController(deps: EditorSaveDeps) {
  const caps = fromStore(capabilities);
  const xrayDir = $derived.by(() => {
    const raw = caps.current?.xray?.conf_dir?.trim();
    if (!raw) return DEFAULT_XRAY_DIR;
    return raw.length > 1 && raw.endsWith('/') ? raw.slice(0, -1) : raw;
  });

  let saving = $state(false);
  let applyLoading = $state(false);
  let backgroundStatusText = $state('');
  let saveWarnings = $state<PreflightWarning[]>([]);
  let showSaveConfirmModal = $state(false);

  let stopPollingStatus: (() => void) | null = null;
  let disposed = false;

  async function confirmStoplistName(
    name: string,
    word: string,
    confirmLabelKey: string,
    serverMessage?: string
  ): Promise<boolean> {
    if (disposed) return false;
    const consequence =
      serverMessage ||
      (word === XKEEN_PAREN_WORD
        ? translate('stoplist.confirm_consequence_parens')
        : translate('stoplist.confirm_consequence', { word }));
    return await showConfirm({
      title: translate('stoplist.confirm_title'),
      objectName: name,
      consequence,
      variant: 'warning',
      confirmLabel: translate(confirmLabelKey),
      cancelLabel: translate('app.cancel')
    });
  }

  async function withStoplistConfirm<T>(
    name: string,
    targetPath: string,
    confirmLabelKey: string,
    run: (opts: ConfigOpOptions) => Promise<T>
  ): Promise<T | typeof STOPLIST_CANCELLED> {
    const word = isXrayRootPath(targetPath, xrayDir) ? matchXKeenStoplist(name) : null;
    if (word) {
      if (!(await confirmStoplistName(name, word, confirmLabelKey))) return STOPLIST_CANCELLED;
      return await run({ confirmStoplist: true });
    }
    try {
      return await run({});
    } catch (e) {
      if (e instanceof ConfigOpError && e.code === 'xkeen_stoplist_name') {
        if (!(await confirmStoplistName(name, '', confirmLabelKey, e.message))) {
          return STOPLIST_CANCELLED;
        }
        return await run({ confirmStoplist: true });
      }
      throw e;
    }
  }

  function reportSaveError(err: unknown): void {
    if (disposed || isUnauthorized(err)) return;
    deps.setSaveError(true);
    if (errorCodeOf(err) === 'file_managed') {
      handleLayerError(err);
      return;
    }
    const lang = get(currentLang) === 'ru' ? 'ru' : 'en';
    const rawMsg = errorMessage(err);
    const parsed = parseValidationError(rawMsg, lang) || rawMsg;
    const fallback = translate('editor.file_save_error');
    const toastMsg =
      !parsed || parsed === fallback ? fallback : `${translate('editor.save_error')}: ${parsed}`;
    showToast('error', toastMsg);
  }

  async function saveWithStoplist(
    path: string,
    content: string
  ): Promise<{ saved: boolean; warnings: PreflightWarning[] }> {
    const name = path.split('/').pop() || path;
    const outcome = await withStoplistConfirm(name, path, 'stoplist.confirm_save', (opts) =>
      saveConfigFile(path, content, opts)
    );
    if (outcome === STOPLIST_CANCELLED) {
      return { saved: false, warnings: [] };
    }
    return { saved: true, warnings: extractWarnings(outcome) };
  }

  function checkBeforeSave(): void {
    const selectedFile = deps.getSelectedFile();
    const view = deps.getEditorView();
    if (!selectedFile || !view || deps.isReadOnly()) return;

    const content = view.state.doc.toString();
    const diffChanges = getDiff(deps.getOriginalContent(), content);
    if (diffChanges.filter((c) => c.type !== 'unchanged').length === 0) {
      showToast('info', translate('editor.no_changes'));
      return;
    }
    showSaveConfirmModal = true;
  }

  async function confirmSave(): Promise<void> {
    const selectedFile = deps.getSelectedFile();
    const view = deps.getEditorView();
    if (!selectedFile || !view || deps.isReadOnly() || disposed) return;

    saving = true;
    deps.setSaveError(false);
    saveWarnings = [];

    try {
      const content = view.state.doc.toString();
      const result = await saveWithStoplist(selectedFile, content);
      if (disposed || !result.saved) return;

      saveWarnings = result.warnings;
      showSaveConfirmModal = false;
      showToast('success', translate('editor.file_saved'));
      deps.markSaved(selectedFile, content);
      await deps.loadBackups(selectedFile);
    } catch (e: unknown) {
      reportSaveError(e);
    } finally {
      saving = false;
    }
  }

  function startBackgroundStatusCheck(): void {
    if (stopPollingStatus) {
      stopPollingStatus();
      stopPollingStatus = null;
    }

    stopPollingStatus = startServiceStatusPolling({
      onStatusChange: (text) => {
        if (!disposed) backgroundStatusText = text;
      },
      onSuccess: () => {
        if (!disposed) {
          applyLoading = false;
          backgroundStatusText = '';
        }
        stopPollingStatus = null;
      },
      onError: () => {
        if (!disposed) {
          applyLoading = false;
          backgroundStatusText = '';
        }
        stopPollingStatus = null;
      }
    });
  }

  async function runApplyAfterSave(path: string): Promise<void> {
    backgroundStatusText = translate('editor.restarting');
    let result: ApplyResult;
    try {
      result = await applyToKernel({ path });
    } catch (applyErr: unknown) {
      if (disposed || isUnauthorized(applyErr)) {
        applyLoading = false;
        backgroundStatusText = '';
        return;
      }
      console.error('handleSaveAndApply apply error:', applyErr);
      const code = errorCodeOf(applyErr);
      if (code && (KERNEL_GATE_CODES as readonly string[]).includes(code)) {
        showToast('error', errorMessage(applyErr));
        applyLoading = false;
        backgroundStatusText = '';
        return;
      }
      const msg = errorMessage(applyErr);
      const reason = parseValidationError(msg, get(currentLang)) || msg;
      showToast('error', translate('apply.restart_failed', { reason }), 10000, {
        label: translate('apply.open_logs'),
        onClick: () => {
          window.location.hash = '#/logs';
        }
      });
      applyLoading = false;
      backgroundStatusText = '';
      return;
    }

    if (disposed) return;
    if (result.outcome === 'restarted') {
      startBackgroundStatusCheck();
    } else {
      notifyApplyOutcome(result);
      applyLoading = false;
      backgroundStatusText = '';
    }
  }

  async function handleSaveAndApply(): Promise<void> {
    const selectedFile = deps.getSelectedFile();
    const view = deps.getEditorView();
    if (!selectedFile || !view || deps.isReadOnly() || disposed) return;

    applyLoading = true;
    deps.setSaveError(false);
    saveWarnings = [];
    await tick();
    if (disposed) return;
    backgroundStatusText = translate('editor.saving');

    try {
      const content = view.state.doc.toString();
      const result = await saveWithStoplist(selectedFile, content);
      if (disposed || !result.saved) {
        applyLoading = false;
        backgroundStatusText = '';
        return;
      }

      saveWarnings = result.warnings;
      deps.markSaved(selectedFile, content);
      await deps.loadBackups(selectedFile);
      if (disposed) return;
      await runApplyAfterSave(selectedFile);
    } catch (e: unknown) {
      applyLoading = false;
      backgroundStatusText = '';
      console.error('handleSaveAndApply error:', e);
      reportSaveError(e);
    }
  }

  async function createFile(fileName: string): Promise<boolean> {
    if (!fileName || disposed) return false;
    const selectedFile = deps.getSelectedFile();
    const path = selectedFile
      ? selectedFile.substring(0, selectedFile.lastIndexOf('/') + 1) + fileName
      : `${xrayDir}/${fileName}`;

    try {
      const outcome = await withStoplistConfirm(fileName, path, 'stoplist.confirm_create', (opts) =>
        createConfigFile(path, opts)
      );
      if (outcome === STOPLIST_CANCELLED || disposed) return false;
      showToast('success', translate('editor.create_file'));
      await deps.loadFiles();
      await deps.reloadFile(path, { skipConfirm: true });
      return true;
    } catch (e: unknown) {
      if (disposed || isUnauthorized(e)) return false;
      if (errorCodeOf(e) === 'file_managed') {
        handleLayerError(e);
        return false;
      }
      showToast('error', `${translate('editor.create_error')}: ${errorMessage(e)}`);
      return false;
    }
  }

  async function confirmDeleteFile(fileToDelete: string): Promise<void> {
    if (!fileToDelete || disposed) return;
    const fileName = fileToDelete.split('/').pop() || fileToDelete;
    const confirmed = await showConfirm({
      variant: 'danger',
      title: translate('editor.delete_file'),
      message: translate('cfg.files.delete_message', { filename: fileName }),
      confirmLabel: translate('editor.delete_file'),
      cancelLabel: translate('app.cancel')
    });
    if (!confirmed || disposed) return;

    try {
      await deleteConfigFile(fileToDelete);
      if (disposed) return;
      showToast('success', translate('editor.file_deleted'));
      await deps.closeTab(fileToDelete, true);
      await deps.loadFiles();
    } catch (e: unknown) {
      if (disposed || isUnauthorized(e)) return;
      if (errorCodeOf(e) === 'file_managed') {
        handleLayerError(e);
        return;
      }
      showToast('error', `${translate('editor.delete_error')}: ${errorMessage(e)}`);
    }
  }

  async function renameFile(oldPath: string, newName: string): Promise<boolean> {
    if (!newName || !oldPath || disposed) return false;
    const newPath = oldPath.substring(0, oldPath.lastIndexOf('/') + 1) + newName;

    try {
      const outcome = await withStoplistConfirm(
        newName,
        newPath,
        'stoplist.confirm_rename',
        (opts) => renameConfigFile(oldPath, newPath, opts)
      );
      if (outcome === STOPLIST_CANCELLED || disposed) return false;

      showToast('success', translate('app.rename'));
      const movedActive = await deps.moveTabAfterRename(oldPath, newPath, newName);
      await deps.loadFiles();
      if (!movedActive) {
        await deps.reloadFile(newPath, { skipConfirm: true });
      }
      return true;
    } catch (e: unknown) {
      if (disposed || isUnauthorized(e)) return false;
      if (errorCodeOf(e) === 'file_managed') {
        handleLayerError(e);
        return false;
      }
      showToast('error', `${translate('editor.rename_error')}: ${errorMessage(e)}`);
      return false;
    }
  }

  async function duplicateFile(file: ConfigFileInfo): Promise<void> {
    if (disposed) return;
    const dir = file.path.substring(0, file.path.lastIndexOf('/'));
    const siblings = deps.getSiblingNames(dir);
    const copyName = nextDuplicateName(file.name, siblings);
    const copyPath = `${dir}/${copyName}`;

    try {
      const outcome = await withStoplistConfirm(
        copyName,
        copyPath,
        'stoplist.confirm_duplicate',
        (opts) => duplicateConfigFile(file, siblings, opts)
      );
      if (outcome === STOPLIST_CANCELLED || disposed) return;
      showToast('success', translate('editor.duplicate_file'));
      await deps.loadFiles();
      await deps.reloadFile(outcome, { skipConfirm: true });
    } catch (e: unknown) {
      if (disposed || isUnauthorized(e)) return;
      if (errorCodeOf(e) === 'file_managed') {
        handleLayerError(e);
        return;
      }
      showToast('error', errorMessage(e) || translate('editor.duplicate_error'));
    }
  }

  function downloadFile(): void {
    const selectedFile = deps.getSelectedFile();
    const view = deps.getEditorView();
    if (!selectedFile || !view) return;
    downloadContent(selectedFile.split('/').pop() || 'config', view.state.doc.toString());
  }

  async function downloadFileByName(file: ConfigFileInfo): Promise<void> {
    if (file.path === deps.getSelectedFile() && deps.getEditorView()) {
      downloadFile();
      return;
    }
    try {
      await downloadConfigFile(file);
    } catch (err: unknown) {
      if (!disposed) {
        showToast('error', errorMessage(err) || translate('editor.download_error'));
      }
    }
  }

  function applyQuickFixes(): void {
    const view = deps.getEditorView();
    const selectedFile = deps.getSelectedFile();
    if (!view || !selectedFile || deps.isReadOnly()) return;

    try {
      const content = view.state.doc.toString();
      const { fixed, fixesApplied } = computeQuickFixes(content, selectedFile);
      if (fixesApplied > 0) {
        view.dispatch({
          changes: { from: 0, to: view.state.doc.length, insert: fixed }
        });
        showToast('success', translate('editor.quick_fixes_applied', { count: fixesApplied }));
      } else {
        showToast('info', translate('editor.no_quick_fixes_needed'));
      }
    } catch (e: unknown) {
      showToast('error', translate('editor.quick_fix_error', { message: errorMessage(e) }));
    }
  }

  function dismissWarnings(): void {
    saveWarnings = [];
  }

  function dispose(): void {
    disposed = true;
    if (stopPollingStatus) {
      stopPollingStatus();
      stopPollingStatus = null;
    }
  }

  return {
    get xrayDir() {
      return xrayDir;
    },
    get saving() {
      return saving;
    },
    get applyLoading() {
      return applyLoading;
    },
    get backgroundStatusText() {
      return backgroundStatusText;
    },
    get saveWarnings() {
      return saveWarnings;
    },
    get showSaveConfirmModal() {
      return showSaveConfirmModal;
    },
    set showSaveConfirmModal(v: boolean) {
      showSaveConfirmModal = v;
    },
    checkBeforeSave,
    confirmSave,
    handleSaveAndApply,
    createFile,
    confirmDeleteFile,
    renameFile,
    duplicateFile,
    downloadFile,
    downloadFileByName,
    applyQuickFixes,
    dismissWarnings,
    dispose
  };
}

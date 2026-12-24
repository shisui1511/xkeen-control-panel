// Реактивный контроллер истории резервных копий и сравнения Редактора (CFG2-04).
// Закрывает хвосты phase142 (раунд 2):
//   - IN-01: backupLoading сбрасывается в finally строго только для актуального запроса
//     (selectedFile === forPath && selectedBackup === backupPath);
//   - IN-02: дедупликация параллельных запросов списка копий через inflightBackups (Map)
//     и pendingBackupsFor с подсветкой treeBusyPath, открывающий шторку после очереди чтения.
import { SvelteMap } from 'svelte/reactivity';
import { get } from 'svelte/store';
import { t as i18nStore } from '../i18n';
import { showConfirm, showToast } from '../stores';
import { getDiffGroups, type DiffGroup } from '../components/editor/diff';
import {
  fetchBackupContent,
  fetchBackupsList,
  type ConfigFileInfo
} from '../components/editor/fileOps';

export type BackupsStatus = 'idle' | 'loading' | 'ready' | 'error';

export type BackupsLoadResult =
  | { kind: 'ok' }
  | { kind: 'stale' }
  | { kind: 'unauthorized' }
  | { kind: 'error'; message: string };

export interface EditorBackupsDeps {
  getSelectedFile: () => string;
  getQueuedPickPath: () => string | null;
  getCurrentContent: () => string;
  isReadOnly: () => boolean;
  isPanelOwned: () => boolean;
  isRestrictedPath: (path: string) => boolean;
  loadFile: (path: string) => Promise<boolean>;
  applyRestoredContent: (path: string, content: string) => void;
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

export function createEditorBackupsController(deps: EditorBackupsDeps) {
  let backups = $state<string[]>([]);
  let backupsPath = $state('');
  let backupsStatus = $state<BackupsStatus>('idle');
  let backupsStatusPath = $state('');
  let drawerOpen = $state(false);
  let drawerPath = $state('');
  let selectedBackupRaw = $state('');
  let selectedBackupFor = $state('');
  let diffGroupsRaw = $state<DiffGroup[]>([]);
  let diffGroupsFor = $state('');
  let backupLoadingRaw = $state(false);
  let backupLoadingFor = $state('');
  let pendingBackupsFor = $state<string | null>(null);

  const inflightBackups = new SvelteMap<string, Promise<BackupsLoadResult>>();
  let disposed = false;

  const visibleBackups = $derived(backupsPath === deps.getSelectedFile() ? backups : []);
  const visibleBackupsStatus = $derived<BackupsStatus>(
    backupsStatusPath === deps.getSelectedFile() ? backupsStatus : 'idle'
  );
  const statusBarBackups = $derived<BackupsStatus>(
    visibleBackupsStatus === 'error'
      ? 'error'
      : visibleBackups.length > 0
        ? 'ready'
        : visibleBackupsStatus
  );
  const drawerVisible = $derived(
    drawerOpen &&
      (visibleBackups.length > 0 ||
        (drawerPath !== '' && drawerPath === deps.getSelectedFile()) ||
        deps.isPanelOwned())
  );
  const selectedBackup = $derived(
    selectedBackupFor === deps.getSelectedFile() ? selectedBackupRaw : ''
  );
  const diffGroups = $derived<DiffGroup[]>(
    diffGroupsFor === deps.getSelectedFile() ? diffGroupsRaw : []
  );
  const backupLoading = $derived(backupLoadingRaw && backupLoadingFor === deps.getSelectedFile());

  function clearSelection(): void {
    selectedBackupRaw = '';
    selectedBackupFor = '';
    diffGroupsRaw = [];
    diffGroupsFor = '';
    backupLoadingRaw = false;
    backupLoadingFor = '';
  }

  async function runFetchBackups(path: string): Promise<BackupsLoadResult> {
    if (path === deps.getSelectedFile()) {
      backupsStatus = 'loading';
      backupsStatusPath = path;
    }

    if (deps.isRestrictedPath(path)) {
      if (disposed || path !== deps.getSelectedFile()) return { kind: 'stale' };
      backups = [];
      backupsPath = path;
      backupsStatus = 'ready';
      backupsStatusPath = path;
      return { kind: 'ok' };
    }

    try {
      const list = await fetchBackupsList(path);
      if (disposed || path !== deps.getSelectedFile()) return { kind: 'stale' };
      backups = list;
      backupsPath = path;
      backupsStatus = 'ready';
      backupsStatusPath = path;
      return { kind: 'ok' };
    } catch (e: unknown) {
      if (e && typeof e === 'object' && 'status' in e && e.status === 401) {
        return { kind: 'unauthorized' };
      }
      if (!disposed && path === deps.getSelectedFile()) {
        backupsStatus = 'error';
        backupsStatusPath = path;
      }
      return { kind: 'error', message: errorMessage(e) };
    }
  }

  /**
   * Загружает список резервных копий с дедупликацией параллельных запросов по пути (IN-02 р.2).
   */
  function loadBackups(path: string): Promise<BackupsLoadResult> {
    if (!path || disposed) return Promise.resolve({ kind: 'stale' });
    const existing = inflightBackups.get(path);
    if (existing) return existing;

    const req = runFetchBackups(path).finally(() => {
      if (inflightBackups.get(path) === req) {
        inflightBackups.delete(path);
      }
    });
    inflightBackups.set(path, req);
    return req;
  }

  async function retryBackups(): Promise<void> {
    const current = deps.getSelectedFile();
    if (!current || disposed) return;
    await loadBackups(current);
  }

  /**
   * Загружает выбранную резервную копию для diff (IN-01 р.2):
   * backupLoading снимается строго только если выбранные файл и копия всё ещё актуальны.
   */
  async function selectBackup(backupPath: string): Promise<void> {
    if (disposed || selectedBackup === backupPath) return;
    const forPath = deps.getSelectedFile();
    selectedBackupRaw = backupPath;
    selectedBackupFor = forPath;
    backupLoadingRaw = true;
    backupLoadingFor = forPath;
    diffGroupsRaw = [];
    diffGroupsFor = forPath;

    try {
      const backupContent = await fetchBackupContent(backupPath);
      if (disposed || deps.getSelectedFile() !== forPath || selectedBackupRaw !== backupPath) {
        return;
      }
      diffGroupsRaw = getDiffGroups(backupContent, deps.getCurrentContent());
      diffGroupsFor = forPath;
    } catch (e: unknown) {
      if (!disposed && deps.getSelectedFile() === forPath && selectedBackupRaw === backupPath) {
        showToast('error', `${translate('editor.restore_error')}: ${errorMessage(e)}`);
      }
    } finally {
      if (backupLoadingFor === forPath && selectedBackupRaw === backupPath) {
        backupLoadingRaw = false;
      }
    }
  }

  async function restoreBackup(backupPath: string): Promise<void> {
    if (disposed) return;
    if (deps.isReadOnly()) {
      showToast('warning', translate('editor.managed_readonly_hint'));
      return;
    }

    const forPath = deps.getSelectedFile();
    const stillValid = () =>
      !disposed && deps.getSelectedFile() === forPath && visibleBackups.includes(backupPath);
    const abortStale = () => showToast('info', translate('editor.restore_stale'));

    if (!stillValid()) {
      abortStale();
      return;
    }

    const filename = backupPath.split('/').pop() || backupPath;
    const confirmed = await showConfirm({
      title: translate('editor.restore_backup_title'),
      objectName: filename,
      consequence: translate('editor.restore_confirm'),
      variant: 'warning',
      confirmLabel: translate('editor.restore')
    });
    if (!confirmed || disposed) return;
    if (!stillValid()) {
      abortStale();
      return;
    }

    try {
      const content = await fetchBackupContent(backupPath);
      if (!stillValid()) {
        abortStale();
        return;
      }
      if (deps.isReadOnly()) {
        showToast('warning', translate('editor.managed_readonly_hint'));
        return;
      }

      deps.applyRestoredContent(forPath, content);
      drawerOpen = false;
      clearSelection();
      showToast('success', translate('editor.backup_restored'));
    } catch (e: unknown) {
      if (!disposed) {
        showToast('error', `${translate('editor.restore_error')}: ${errorMessage(e)}`);
      }
    }
  }

  /**
   * Открывает файл и шторку его копий (IN-02 р.2): если файл попал в очередь queuedPick,
   * pendingBackupsFor держит индикацию treeBusyPath и открывает шторку после чтения.
   */
  async function openBackupsForFile(file: ConfigFileInfo): Promise<boolean> {
    if (disposed) return false;
    pendingBackupsFor = file.path;
    const opened = await deps.loadFile(file.path);
    if (disposed) {
      pendingBackupsFor = null;
      return false;
    }
    if (!opened) {
      if (deps.getQueuedPickPath() !== file.path && pendingBackupsFor === file.path) {
        pendingBackupsFor = null;
      }
      return false;
    }
    if (deps.getSelectedFile() !== file.path) {
      if (pendingBackupsFor === file.path) pendingBackupsFor = null;
      return true;
    }
    pendingBackupsFor = null;
    drawerPath = file.path;
    drawerOpen = true;
    await loadBackups(file.path);
    return true;
  }

  function onFileOpened(openedPath: string): void {
    if (disposed) return;
    if (selectedBackupFor !== '' && selectedBackupFor !== openedPath) {
      clearSelection();
    }
    if (pendingBackupsFor === openedPath) {
      pendingBackupsFor = null;
      drawerPath = openedPath;
      drawerOpen = true;
    } else if (pendingBackupsFor !== null && deps.getQueuedPickPath() !== pendingBackupsFor) {
      pendingBackupsFor = null;
    }
    void loadBackups(openedPath);
  }

  function onTabRenamed(oldPath: string, newPath: string): void {
    if (drawerPath === oldPath) drawerPath = newPath;
    if (pendingBackupsFor === oldPath) pendingBackupsFor = newPath;
    if (selectedBackupFor === oldPath) clearSelection();
  }

  function toggleDrawer(): void {
    const current = deps.getSelectedFile();
    if (!current) return;
    drawerPath = current;
    drawerOpen = !drawerVisible;
  }

  function closeDrawer(): void {
    drawerOpen = false;
  }

  function dispose(): void {
    disposed = true;
    pendingBackupsFor = null;
    inflightBackups.clear();
  }

  return {
    get visibleBackups() {
      return visibleBackups;
    },
    get visibleBackupsStatus() {
      return visibleBackupsStatus;
    },
    get statusBarBackups() {
      return statusBarBackups;
    },
    get drawerVisible() {
      return drawerVisible;
    },
    get selectedBackup() {
      return selectedBackup;
    },
    get diffGroups() {
      return diffGroups;
    },
    get backupLoading() {
      return backupLoading;
    },
    get pendingBackupsFor() {
      return pendingBackupsFor;
    },
    loadBackups,
    clearSelection,
    retryBackups,
    selectBackup,
    restoreBackup,
    openBackupsForFile,
    onFileOpened,
    onTabRenamed,
    toggleDrawer,
    closeDrawer,
    dispose
  };
}

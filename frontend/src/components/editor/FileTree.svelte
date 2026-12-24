<script lang="ts">
  import type { Attachment } from 'svelte/attachments';
  import { t } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import {
    clampToViewport,
    observeViewportReposition,
    portalFocus,
    portalToBody
  } from '../../lib/portal';
  import { matchXKeenStoplist, XKEEN_PAREN_WORD } from '../../lib/xkeenStoplist';
  import { filesByPath, type FileState } from '../../lib/configLayer';
  import Badge, { type BadgeTone } from '../Badge.svelte';
  import Button from '../Button.svelte';
  import EmptyState from '../EmptyState.svelte';
  import Input from '../Input.svelte';
  import Skeleton from '../Skeleton.svelte';
  import OwnerBadge from './OwnerBadge.svelte';
  import type { ConfigFileInfo, FileListStatus, FileOwner } from './fileOps';

  let {
    xrayFiles = [],
    mihomoFiles = [],
    xkeenFiles,
    xrayDir = '/opt/etc/xray/configs',
    status = 'ready',
    selectedFile = '',
    loadingPath = null,
    activeKernel = '',
    onLoadFile,
    onCreateFile,
    onRenameFile,
    onDuplicateFile,
    onDownloadFile,
    onDeleteFile,
    onViewBackups,
    onRetry
  }: {
    xrayFiles: ConfigFileInfo[];
    mihomoFiles: ConfigFileInfo[];
    /**
     * Файлы каталога XKeen: задан только во вкладке «Файлы» раздела (D-04); без него
     * список — прежние две группы Редактора
     */
    xkeenFiles?: ConfigFileInfo[];
    /** Корневой каталог конфигов Xray из capabilities (с фолбэком). */
    xrayDir?: string;
    /** Исход загрузки списка: скелетон, ошибка с «Повторить» или группы */
    status?: FileListStatus;
    selectedFile: string;
    /** Путь файла, который сейчас открывается: его строка помечена aria-busy и подсвечена */
    loadingPath?: string | null;
    activeKernel: string;
    onLoadFile: (path: string, isPreviewClick: boolean) => void;
    onCreateFile: () => void;
    onRenameFile: (file: ConfigFileInfo) => void;
    onDuplicateFile: (file: ConfigFileInfo) => void;
    onDownloadFile: (file: ConfigFileInfo) => void;
    onDeleteFile: (file: ConfigFileInfo) => void;
    onViewBackups: (file: ConfigFileInfo) => void;
    onRetry?: () => void;
  } = $props();

  let fileSearchQuery = $state('');

  const scoped = $derived(xkeenFiles !== undefined);
  const query = $derived(fileSearchQuery.toLowerCase());
  const matches = (file: ConfigFileInfo) => file.name.toLowerCase().includes(query);

  let filteredXrayFiles = $derived(xrayFiles.filter(matches));
  let filteredMihomoFiles = $derived(mihomoFiles.filter(matches));
  let filteredXkeenFiles = $derived((xkeenFiles ?? []).filter(matches));

  // Фильтр не нашёл ни одного файла: вместо пустых групп — одно пустое состояние
  const nothingFound = $derived(
    scoped &&
      query !== '' &&
      filteredXrayFiles.length + filteredMihomoFiles.length + filteredXkeenFiles.length === 0
  );

  // Владелец (D-05): поле ответа scope=files, без него — по манифесту слоя (файл манифеста —
  // «Панель», отпущенный — «Пользователь»).
  function ownerOf(file: ConfigFileInfo): FileOwner | null {
    if (file.owner) return file.owner;
    const f = $filesByPath.get(file.path);
    if (!f) return null;
    return f.state === 'released' ? 'user' : 'panel';
  }

  function stateOf(file: ConfigFileInfo): FileState | undefined {
    return file.state ?? $filesByPath.get(file.path)?.state;
  }

  const DRIFT_STATES: readonly FileState[] = [
    'drift_modified',
    'drift_renamed',
    'drift_empty',
    'drift_missing'
  ];

  /** Бейдж статуса файла (D-07): у совпадающего файла бейджа статуса нет */
  function statusOf(
    file: ConfigFileInfo
  ): { state: FileState; tone: BadgeTone; label: string } | null {
    const state = stateOf(file);
    if (state === 'drift_missing') {
      return { state, tone: 'warning', label: $t('cfg.files.badge_missing') };
    }
    if (state && DRIFT_STATES.includes(state)) {
      return { state, tone: 'warning', label: $t('cfg.files.badge_drift') };
    }
    if (state === 'pending') {
      return { state, tone: 'neutral', label: $t('cfg.files.badge_pending') };
    }
    return null;
  }

  function driftCount(list: ConfigFileInfo[]): number {
    return list.filter((f) => {
      const state = stateOf(f);
      return state !== undefined && DRIFT_STATES.includes(state);
    }).length;
  }

  const mihomoDir = '/opt/etc/mihomo';
  const xkeenDir = '/opt/etc/xkeen';

  /** Части имени для переноса строки после «.», «_», «-», «/» (разделитель остаётся в конце части) */
  function breakableParts(name: string): string[] {
    return name.split(/(?<=[._\-/])/);
  }

  function formatBytes(bytes: number): string {
    if (bytes === 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
  }

  function getFormatTag(name: string): { label: string; cls: string } {
    const lower = name.toLowerCase();
    if (lower.endsWith('.yaml') || lower.endsWith('.yml')) {
      return { label: 'YML', cls: 'fmt-yaml' };
    }
    if (lower.endsWith('.json')) {
      return { label: 'JSON', cls: 'fmt-json' };
    }
    if (lower.endsWith('.conf')) {
      return { label: 'CONF', cls: 'fmt-conf' };
    }
    return { label: 'FILE', cls: 'fmt-other' };
  }

  function isActiveRunningConfig(file: ConfigFileInfo): boolean {
    if (activeKernel === 'mihomo' && file.name === 'config.yaml') return true;
    if (activeKernel === 'xray' && file.path.startsWith(`${xrayDir}/`)) return true;
    return false;
  }

  function isFileReadOnly(file: ConfigFileInfo): boolean {
    const owner = ownerOf(file);
    const state = stateOf(file);
    const managedLocked = owner === 'panel' && state !== 'released' && state !== 'pending';
    return (
      managedLocked ||
      Boolean(file.missing) ||
      (state?.startsWith('drift_') ?? false) ||
      Boolean(file.restricted)
    );
  }

  function stoplistMarkTitle(word: string): string {
    return word === XKEEN_PAREN_WORD
      ? $t('stoplist.badge_title_parens')
      : $t('stoplist.badge_title', { word });
  }

  // Context Menu State
  interface ContextMenuState {
    visible: boolean;
    x: number;
    y: number;
    file: ConfigFileInfo | null;
  }
  let ctxMenu = $state<ContextMenuState>({ visible: false, x: 0, y: 0, file: null });
  let ctxTriggerEl: HTMLElement | null = null;

  function handleContextMenu(e: MouseEvent, file: ConfigFileInfo) {
    e.preventDefault();
    ctxTriggerEl = e.currentTarget instanceof HTMLElement ? e.currentTarget : null;
    ctxMenu = {
      visible: true,
      x: e.clientX,
      y: e.clientY,
      file
    };
  }

  function openContextMenuFromButton(e: MouseEvent, file: ConfigFileInfo) {
    e.stopPropagation();
    if (ctxMenu.visible && ctxMenu.file?.path === file.path) {
      closeContextMenu();
      return;
    }
    const btn = e.currentTarget instanceof HTMLElement ? e.currentTarget : null;
    ctxTriggerEl = btn;
    const rect = btn?.getBoundingClientRect();
    ctxMenu = {
      visible: true,
      x: rect ? rect.right : e.clientX,
      y: rect ? rect.bottom + 4 : e.clientY,
      file
    };
  }

  function closeContextMenu() {
    ctxMenu = { visible: false, x: 0, y: 0, file: null };
  }

  // Позиционирование контекстного меню в body с зажимом к краям вьюпорта и rAF-пересчётом при scroll/resize.
  const positionContextMenu: Attachment<HTMLElement> = (menu) => {
    const x = ctxMenu.x;
    const y = ctxMenu.y;
    const place = () => {
      const rect = menu.getBoundingClientRect();
      const width = rect.width || 180;
      const height = rect.height || 200;
      const pos = clampToViewport(x, y, width, height, 8);
      menu.style.left = `${pos.left}px`;
      menu.style.top = `${pos.top}px`;
    };
    return observeViewportReposition(place);
  };
</script>

<svelte:window
  onclick={closeContextMenu}
  onkeydown={(e) => e.key === 'Escape' && closeContextMenu()}
/>

<div class="file-tree-card">
  <!-- File Search & Actions Bar -->
  <div class="file-tree-search-bar">
    <Input
      type="search"
      size="sm"
      bare
      clearable
      ariaLabel={$t('editor.search_files')}
      placeholder={$t('editor.search_files')}
      bind:value={fileSearchQuery}
      class="file-search-input"
      wrapperClass="search-input-wrapper"
    />
    <button
      type="button"
      class="btn-new-file"
      onclick={onCreateFile}
      title={$t('editor.new_file')}
      aria-label={$t('editor.new_file')}
    >
      <Icon name="add" size={14} />
    </button>
  </div>

  <div class={['file-tree-body', { scoped }]}>
    {#if status === 'loading'}
      <div class="ft-skeleton" aria-busy="true">
        {#each [0, 1, 2, 3, 4, 5] as i (i)}
          <Skeleton height="28px" />
        {/each}
      </div>
    {:else if status === 'error'}
      <div class="alert alert-error ft-error" role="alert">
        <span>{$t('cfg.files.list_error')}</span>
        <Button variant="secondary" size="sm" onclick={() => onRetry?.()}>
          {$t('cfg.files.retry')}
        </Button>
      </div>
    {:else if nothingFound}
      <EmptyState
        title={$t('cfg.files.empty_title')}
        description={$t('cfg.files.empty_body')}
        plain
      />
    {:else}
      <!-- Xray Section (EDIT-03) -->
      {@render group(
        scoped ? $t('cfg.files.group_xray') : 'Xray',
        xrayDir,
        filteredXrayFiles,
        activeKernel === 'xray' || filteredXrayFiles.length > 0,
        true
      )}
      <!-- Mihomo Section (EDIT-03) -->
      {@render group(
        scoped ? $t('cfg.files.group_mihomo') : 'Mihomo',
        mihomoDir,
        filteredMihomoFiles,
        activeKernel === 'mihomo' || filteredMihomoFiles.length > 0,
        false
      )}
      <!-- XKeen Section: только во вкладке «Файлы» раздела (D-04) -->
      {#if scoped}
        {@render group(
          $t('cfg.files.group_xkeen'),
          xkeenDir,
          filteredXkeenFiles,
          filteredXkeenFiles.length > 0,
          false
        )}
      {/if}
    {/if}
  </div>
</div>

{#snippet group(
  title: string,
  dir: string,
  list: ConfigFileInfo[],
  open: boolean,
  xrayRoot: boolean
)}
  {@const drift = driftCount(list)}
  <details class="editor-files nav-group" {open}>
    <summary class="editor-files-head">
      <div class="group-ttl-wrap">
        <span class="group-ttl">{title}</span>
        <span class="group-count">({list.length})</span>
        {#if drift > 0}
          <Badge tone="warning">{$t('cfg.files.drift_count', { k: drift })}</Badge>
        {/if}
      </div>
      <span class="group-path-wrap">
        <span class="group-path" title={dir}>
          {#each breakableParts(dir) as part, i (i)}{part}<wbr />{/each}
        </span>
        <span class="nav-group-arrow" aria-hidden="true">›</span>
      </span>
    </summary>
    <div class="file-list">
      {#each list as file (file.path)}
        {@render row(file, xrayRoot)}
      {:else}
        <span class="sb-empty">—</span>
      {/each}
    </div>
  </details>
{/snippet}

{#snippet row(file: ConfigFileInfo, xrayRoot: boolean)}
  {@const fmt = getFormatTag(file.name)}
  {@const stopWord = xrayRoot ? file.stoplist_word || matchXKeenStoplist(file.name) : null}
  {@const activeConfig = isActiveRunningConfig(file)}
  {@const busy = file.path === loadingPath}
  {@const isActive = loadingPath ? busy : file.path === selectedFile}
  {@const owner = ownerOf(file)}
  {@const fileStatus = statusOf(file)}
  <div class={['file-row-wrap', { active: isActive, busy }]}>
    <button
      type="button"
      class={['file-row', { active: isActive, busy }]}
      aria-busy={busy ? 'true' : undefined}
      data-path={file.path}
      onclick={() => onLoadFile(file.path, true)}
      ondblclick={() => onLoadFile(file.path, false)}
      oncontextmenu={(e) => handleContextMenu(e, file)}
    >
      <span class="fr-main">
        <span class="fr-left">
          <span class="fr-fmt {fmt.cls}">{fmt.label}</span>
          {#if activeConfig}
            <span class="active-dot" title={$t('editor.active_config')}></span>
          {/if}
          <span class="fr-name file-name" title={file.name}>
            {#each breakableParts(file.name) as part, i (i)}{part}<wbr />{/each}
          </span>
          {#if file.restricted}
            {@const markTitle = $t('cfg.files.restricted_title')}
            <span class="stoplist-mark" title={markTitle} aria-label={markTitle} role="img">
              <Icon name="warning" size={12} />
            </span>
          {:else if stopWord}
            {@const markTitle = stoplistMarkTitle(stopWord)}
            <span class="stoplist-mark" title={markTitle} aria-label={markTitle} role="img">
              <Icon name="warning" size={12} />
            </span>
          {/if}
        </span>
        {#if !file.missing}
          <span class="fr-meta">{formatBytes(file.size)}</span>
        {/if}
      </span>
      {#if owner || fileStatus}
        <span class="fr-labels">
          {#if owner}
            <OwnerBadge {owner} />
          {/if}
          {#if fileStatus}
            <Badge
              variant="status"
              tone={fileStatus.tone}
              testid="files-drift-badge"
              data-state={fileStatus.state}
            >
              {fileStatus.label}
            </Badge>
          {/if}
        </span>
      {/if}
    </button>
    <button
      type="button"
      class="file-row-menu-btn"
      data-testid="file-row-menu"
      aria-haspopup="menu"
      aria-expanded={ctxMenu.visible && ctxMenu.file?.path === file.path}
      aria-label={$t('editor.file_row_actions', { name: file.name })}
      title={$t('editor.file_actions')}
      onclick={(e) => openContextMenuFromButton(e, file)}
    >
      <Icon name="more" size={14} />
    </button>
  </div>
{/snippet}

<!-- Context Menu (EDIT-03). Обработчик вызывается до closeContextMenu(): после закрытия f обнуляется. -->
{#if ctxMenu.visible && ctxMenu.file}
  {@const f = ctxMenu.file}
  {@const fLocked = isFileReadOnly(f)}
  <div
    {@attach portalToBody}
    {@attach positionContextMenu}
    {@attach portalFocus(() => ctxTriggerEl)}
    class="file-context-menu"
    role="menu"
    tabindex="-1"
    onclick={(e) => e.stopPropagation()}
    onkeydown={(e) => {
      e.stopPropagation();
      if (e.key === 'Escape') closeContextMenu();
    }}
  >
    <div class="ctx-header monospace">{f.name}</div>
    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      disabled={fLocked}
      onclick={() => {
        onRenameFile(f);
        closeContextMenu();
      }}
    >
      <Icon name="edit" size={13} />
      <span>{$t('editor.rename_file')}</span>
    </button>
    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      onclick={() => {
        onDuplicateFile(f);
        closeContextMenu();
      }}
    >
      <Icon name="copy" size={13} />
      <span>{$t('editor.duplicate_file')}</span>
    </button>
    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      onclick={() => {
        onDownloadFile(f);
        closeContextMenu();
      }}
    >
      <Icon name="download" size={13} />
      <span>{$t('editor.download_file')}</span>
    </button>
    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      onclick={() => {
        onViewBackups(f);
        closeContextMenu();
      }}
    >
      <Icon name="refresh" size={13} />
      <span>{$t('editor.compare_backup')}</span>
    </button>
    <div class="ctx-divider"></div>
    <button
      type="button"
      class="ctx-item ctx-danger"
      role="menuitem"
      disabled={fLocked}
      onclick={() => {
        onDeleteFile(f);
        closeContextMenu();
      }}
    >
      <Icon name="trash" size={13} />
      <span>{$t('editor.delete_file')}</span>
    </button>
  </div>
{/if}

<style>
  .file-tree-card {
    background: var(--bg-card);
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
    overflow: hidden;
    box-sizing: border-box;
  }

  .file-tree-search-bar {
    padding: var(--spacing-2) var(--spacing-2-5);
    border-bottom: 1px solid var(--border);
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    background: var(--bg-group-head-from);
  }

  .file-tree-search-bar :global(.search-input-wrapper) {
    flex: 1;
    min-width: 0;
  }

  .file-tree-search-bar :global(.file-search-input) {
    height: 28px;
    font-size: var(--font-size-xs);
  }

  .btn-new-file {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    background: var(--accent);
    color: var(--btn-primary-text);
    border: none;
    border-radius: var(--radius-sm);
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition: opacity var(--transition-fast);
  }

  @media (hover: hover) {
    .btn-new-file:hover {
      opacity: 0.9;
    }
  }

  .file-tree-body {
    flex: 1;
    overflow-y: auto;
    scrollbar-width: thin;
    padding: var(--spacing-1-5) 0;
  }

  .editor-files {
    border-bottom: 1px solid var(--border);
  }

  .editor-files-head {
    padding: var(--spacing-2) var(--spacing-3);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    cursor: pointer;
    user-select: none;
    font-size: var(--font-size-xs);
    /* .nav-group brings the sidebar's uppercase tracking; directory paths are
       case-sensitive and must render as-is. */
    text-transform: none;
    letter-spacing: normal;
    background: var(--surface-tint);
    transition: background var(--transition-fast);
  }

  @media (hover: hover) {
    .editor-files-head:hover {
      background: var(--hover);
    }
  }

  .group-ttl-wrap {
    display: flex;
    align-items: center;
    gap: var(--spacing-1);
    flex-shrink: 0;
  }

  .group-ttl {
    font-weight: 600;
    color: var(--fg-primary);
  }

  .group-count {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .group-path-wrap {
    display: flex;
    align-items: center;
    gap: var(--spacing-1);
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }

  .group-path {
    max-width: 140px;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-family: var(--font-family-mono);
  }

  .file-list {
    display: flex;
    flex-direction: column;
    padding: var(--spacing-1) var(--spacing-1-5);
    gap: var(--spacing-0-5);
  }

  .file-row-wrap {
    display: flex;
    align-items: stretch;
    gap: var(--spacing-0-5);
    border-radius: var(--radius-sm);
    min-width: 0;
    transition: background-color var(--transition-fast);
  }

  .file-row-wrap.active {
    background: var(--accent-soft);
  }

  .file-row {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    align-items: stretch;
    justify-content: center;
    gap: var(--spacing-1);
    padding: var(--spacing-1-5) var(--spacing-2);
    border-radius: var(--radius-sm);
    border: none;
    background: transparent;
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
    cursor: pointer;
    text-align: left;
    touch-action: manipulation;
    transition:
      color var(--transition-fast),
      background-color var(--transition-fast);
  }

  .file-row-menu-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    min-width: 26px;
    min-height: 26px;
    padding: 0;
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--fg-dim);
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    opacity: 0;
    transition:
      opacity var(--transition-fast),
      color var(--transition-fast),
      background-color var(--transition-fast);
  }

  .file-row-wrap.active .file-row-menu-btn,
  .file-row-wrap:focus-within .file-row-menu-btn,
  .file-row-menu-btn:focus-visible {
    opacity: 1;
  }

  @media (hover: hover) {
    .file-row-wrap:hover {
      background: var(--hover);
    }

    .file-row-wrap.active:hover {
      background: var(--accent-soft);
    }

    .file-row-wrap:hover .file-row {
      color: var(--fg-primary);
    }

    .file-row-wrap:hover .file-row-menu-btn {
      opacity: 1;
    }

    .file-row-menu-btn:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }
  }

  .file-row.active {
    color: var(--accent);
    font-weight: 600;
  }

  .file-row-menu-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  /* Файл открывается: подсветка и aria-busy ставятся сразу, пульс — после 150 мс, поэтому
     быстрое чтение не мигает; раскладка строки не меняется (G-142-4-WR02) */
  .file-row.busy {
    cursor: progress;
    animation: fr-busy-pulse var(--duration-pulse) ease-in-out var(--duration-fast) infinite
      alternate;
  }

  @keyframes fr-busy-pulse {
    from {
      opacity: 1;
    }
    to {
      opacity: 0.55;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .file-row.busy,
    .file-context-menu {
      animation: none;
    }
  }

  :global(:root[data-motion='reduced']) .file-row.busy,
  :global(:root[data-motion='reduced']) .file-context-menu {
    animation: none;
  }

  .fr-main {
    display: flex;
    align-items: center;
    justify-content: space-between;
    min-width: 0;
  }

  .fr-left {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    min-width: 0;
    flex: 1;
  }

  .fr-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .fr-meta {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
    margin-left: var(--spacing-1-5);
    flex-shrink: 0;
  }

  .fr-fmt {
    font-size: var(--font-size-xs);
    font-weight: 600;
    padding: 1px var(--spacing-1);
    border-radius: var(--radius-xs);
    flex-shrink: 0;
    font-family: var(--font-family-mono);
  }

  .fmt-yaml {
    background: color-mix(in srgb, var(--seq-1) 15%, transparent);
    color: var(--seq-1);
  }

  .fmt-json {
    background: color-mix(in srgb, var(--seq-2) 15%, transparent);
    color: var(--seq-2);
  }

  .fmt-conf {
    background: color-mix(in srgb, var(--seq-3) 15%, transparent);
    color: var(--seq-3);
  }

  .fmt-other {
    background: color-mix(in srgb, var(--seq-4) 15%, transparent);
    color: var(--seq-4);
  }

  .active-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--success);
    box-shadow: var(--shadow-glow-success);
    flex-shrink: 0;
  }

  /* Второй ряд строки: владелец и статус файла; бейджи не сжимают имя */
  .fr-labels {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-1);
    min-width: 0;
  }

  /* Подложка бейджа поверх выбранной строки (--accent-soft) складывалась бы с собственной:
     контраст ниже 4.5:1. Плотная подложка карточки держит его в норме в обеих темах. */
  .file-row.active .fr-labels :global(.badge) {
    background: var(--bg-card);
  }

  .ft-skeleton {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-3);
  }

  .ft-error {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--spacing-2);
    margin: var(--spacing-2) var(--spacing-3);
    overflow-wrap: anywhere;
  }

  /* Вкладка «Файлы»: длинное имя переносится по «.», «_», «-», «/», а не обрезается */
  .file-tree-body.scoped .fr-name {
    white-space: normal;
    overflow-wrap: anywhere;
    min-width: 0;
  }

  .stoplist-mark {
    display: inline-flex;
    align-items: center;
    flex-shrink: 0;
    color: var(--warning);
  }

  .sb-empty {
    padding: var(--spacing-1-5) var(--spacing-3);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }

  /* Context Menu */
  .file-context-menu {
    position: fixed;
    z-index: var(--z-popover);
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    box-shadow: var(--shadow-md);
    padding: var(--spacing-1);
    min-width: 170px;
    max-width: calc(100vw - var(--spacing-4));
    display: flex;
    flex-direction: column;
    gap: 1px;
    animation: menuPop var(--duration-fast) var(--ease-out);
  }

  .ctx-header {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    padding: var(--spacing-1) var(--spacing-2);
    border-bottom: 1px solid var(--border);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .ctx-item {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    padding: var(--spacing-1-5) var(--spacing-2);
    font-size: var(--font-size-xs);
    color: var(--fg-primary);
    background: transparent;
    border: none;
    border-radius: var(--radius-xs);
    cursor: pointer;
    text-align: left;
    touch-action: manipulation;
    transition: background-color var(--transition-fast);
  }

  .ctx-item:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }

  @media (hover: hover) {
    .ctx-item:hover:not(:disabled) {
      background: var(--hover);
    }

    .ctx-danger:hover:not(:disabled) {
      background: color-mix(in srgb, var(--danger) 15%, transparent);
    }
  }

  .ctx-danger {
    color: var(--danger);
  }

  .ctx-divider {
    height: 1px;
    background: var(--border);
    margin: var(--spacing-1) 0;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .file-row {
      min-height: 44px;
    }

    .file-row-menu-btn {
      opacity: 1;
      width: 44px;
      min-width: 44px;
      min-height: 44px;
      align-self: center;
      color: var(--fg-secondary);
    }

    .ctx-item {
      min-height: 44px;
    }

    .file-tree-search-bar :global(.file-search-input) {
      min-height: var(--input-h);
      height: var(--input-h);
      font-size: var(--font-size-lg);
    }

    .btn-new-file {
      width: var(--btn-h);
      height: var(--btn-h);
    }
  }

  @media (max-width: 768px) {
    .file-row {
      padding: var(--spacing-2-5) var(--spacing-2) var(--spacing-2-5) var(--spacing-3);
      gap: var(--spacing-2);
      font-size: var(--font-size-sm);
    }

    .ctx-item {
      font-size: var(--font-size-sm);
    }

    .fr-name {
      white-space: normal;
      overflow-wrap: anywhere;
      display: -webkit-box;
      -webkit-box-orient: vertical;
      -webkit-line-clamp: 2;
      line-clamp: 2;
      overflow: hidden;
      line-height: 1.3;
      min-width: 0;
    }

    .fr-meta {
      align-self: center;
    }

    .group-path-wrap {
      min-width: 0;
      flex: 1;
      justify-content: flex-end;
    }

    .group-path {
      max-width: none;
      white-space: normal;
      overflow-wrap: anywhere;
      text-align: right;
    }
  }
</style>

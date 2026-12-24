<script lang="ts">
  import { onDestroy, onMount, tick } from 'svelte';
  import { t, tp } from '../../../i18n';
  import Button from '../../Button.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import { applyRunning, handleLayerError } from '../../../lib/configLayer';
  import {
    previewInput,
    addPreview,
    type PreviewFile,
    type PreviewView,
    type SourceErrorPayload,
    type AddResult
  } from '../../../lib/configSources';
  import { errorFromThrown } from '../../../lib/sourceErrors';
  import AddPreview from './AddPreview.svelte';

  // Распознавание запускается без отдельной кнопки: сразу после вставки и после
  // паузы в наборе. Предпросмотр ничего не пишет в черновик — только «Добавить».
  const DEBOUNCE_MS = 600;
  // Сервер ограничивает ввод (вставку и файлы вместе) 1 МиБ; больший файл не читается,
  // а ввод больше предела не отправляется
  const MAX_INPUT_BYTES = 1024 * 1024;
  const encoder = new TextEncoder();

  function tooLarge(): SourceErrorPayload {
    return { code: 'too_large', params: { unit: 'bytes', limit: String(MAX_INPUT_BYTES) } };
  }

  // Размер ввода в байтах UTF-8 — так его считает сервер
  function inputBytes(input: string, list: PreviewFile[]): number {
    return list.reduce(
      (sum, f) => sum + encoder.encode(f.content).length,
      encoder.encode(input).length
    );
  }

  interface Props {
    /** Перетаскивание файла над всей вкладкой «Узлы» раскрывает и подсвечивает поле. */
    externalDragging?: boolean;
    /** Уведомление родителя о сбросе файлов прямо на карточку. */
    ondropcomplete?: () => void;
  }

  let { externalDragging = false, ondropcomplete }: Props = $props();

  let text = $state('');
  let files = $state<PreviewFile[]>([]);
  let dragging = $state(false);
  let focused = $state(false);
  let isTouch = $state(false);
  const uid = $props.id();

  onMount(() => {
    if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
      isTouch = window.matchMedia('(hover: none) and (pointer: coarse)').matches;
    }
  });
  let preview = $state<PreviewView | null>(null);
  let loading = $state(false);
  let error = $state<SourceErrorPayload | null>(null);
  let adding = $state(false);
  let announce = $state('');
  let inputEl = $state<HTMLTextAreaElement | null>(null);
  let fileEl = $state<HTMLInputElement | null>(null);
  let cardEl = $state<HTMLElement | null>(null);
  let filesListEl = $state<HTMLUListElement | null>(null);

  let timer: ReturnType<typeof setTimeout> | null = null;
  let controller: AbortController | null = null;
  // Номер последнего запроса: ответ устаревшего ввода игнорируется
  let seq = 0;
  let pasted = false;

  const hasInput = $derived(text.trim() !== '' || files.length > 0);
  // Ошибка без ввода (слишком большой файл) тоже показывается в области предпросмотра
  const showPreview = $derived(hasInput || error !== null);
  const isDragging = $derived(!adding && (dragging || externalDragging));
  const isExpanded = $derived(focused || hasInput || isDragging || showPreview || announce !== '');
  const nothingRecognized = $derived(
    !loading &&
      preview !== null &&
      preview.subscriptions.length === 0 &&
      (!preview.my_nodes || preview.my_nodes.nodes.length === 0)
  );
  const hasTextError = $derived(text.trim() !== '' && (error !== null || nothingRecognized));
  const canAdd = $derived(
    !loading && !adding && preview !== null && preview.addable > 0 && !$applyRunning
  );

  /** В поле есть ввод или идёт добавление: мастер не сворачивает шаг под пользователем. */
  export function isBusy(): boolean {
    return hasInput || adding;
  }

  /** Принять файлы из перетаскивания на всей вкладке «Узлы». */
  export function acceptFiles(list: File[]): void {
    if (adding || list.length === 0) return;
    void addFiles(list);
  }

  function cancel() {
    seq++;
    if (timer !== null) clearTimeout(timer);
    timer = null;
    controller?.abort();
    controller = null;
  }

  async function run() {
    cancel();
    const mine = seq;
    if (!hasInput) {
      loading = false;
      return;
    }
    controller = new AbortController();
    const signal = controller.signal;
    loading = true;
    error = null;
    preview = null;
    if (inputBytes(text, files) > MAX_INPUT_BYTES) {
      // Вставка и файлы вместе больше предела: запрос не отправляется
      controller = null;
      loading = false;
      error = tooLarge();
      return;
    }
    try {
      const res = await previewInput(text, files, signal);
      if (mine !== seq) return;
      preview = res;
    } catch (e) {
      if (mine !== seq) return;
      error = errorFromThrown(e);
    } finally {
      if (mine === seq) loading = false;
    }
  }

  function onInput(e: Event) {
    text = (e.currentTarget as HTMLTextAreaElement).value;
    announce = '';
    cancel();
    preview = null;
    error = null;
    if (!hasInput) {
      loading = false;
      pasted = false;
      return;
    }
    // Старый результат скрыт до нового ответа: «Добавить» не должна класть устаревший токен
    loading = true;
    if (pasted) {
      pasted = false;
      void run();
    } else {
      timer = setTimeout(() => void run(), DEBOUNCE_MS);
    }
  }

  async function addFiles(list: File[]) {
    if (list.length === 0) return;
    announce = '';
    if (list.some((f) => f.size > MAX_INPUT_BYTES)) {
      // Слишком большой файл не читается и не отправляется (T-145-35)
      cancel();
      preview = null;
      loading = false;
      error = tooLarge();
      return;
    }
    cancel();
    const mine = seq;
    loading = true;
    const read: PreviewFile[] = [];
    try {
      for (const f of list) {
        const content = await f.text();
        if (mine !== seq) return;
        read.push({ name: f.name, content });
      }
    } catch (e) {
      if (mine !== seq) return;
      loading = false;
      error = errorFromThrown(e);
      return;
    }
    if (mine !== seq) return;
    files = [...files, ...read];
    void run();
  }

  function onPickFiles(e: Event) {
    const el = e.currentTarget as HTMLInputElement;
    const list = Array.from(el.files ?? []);
    el.value = '';
    void addFiles(list);
  }

  async function removeFile(index: number) {
    if (adding) return;
    files = files.filter((_, i) => i !== index);
    announce = '';
    cancel();
    preview = null;
    error = null;
    if (!hasInput) {
      loading = false;
    } else {
      void run();
    }
    await tick();
    if (files.length > 0) {
      const buttons = filesListEl?.querySelectorAll<HTMLButtonElement>('.add-file-remove');
      const target = buttons?.[Math.min(index, buttons.length - 1)];
      target?.focus();
    } else {
      inputEl?.focus();
    }
  }

  // Перетаскивание: только файлы; перетаскивание текста в поле работает как обычно
  function hasFiles(e: DragEvent): boolean {
    return Array.from(e.dataTransfer?.types ?? []).includes('Files');
  }

  function onDragOver(e: DragEvent) {
    if (adding || !hasFiles(e)) return;
    e.preventDefault();
    dragging = true;
  }

  function onDragLeave(e: DragEvent) {
    if (e.relatedTarget instanceof Node && cardEl?.contains(e.relatedTarget)) return;
    dragging = false;
  }

  function onDrop(e: DragEvent) {
    if (adding || !hasFiles(e)) return;
    e.preventDefault();
    e.stopPropagation();
    dragging = false;
    ondropcomplete?.();
    void addFiles(Array.from(e.dataTransfer?.files ?? []));
  }

  function onFocusIn() {
    focused = true;
  }

  function onFocusOut(e: FocusEvent) {
    if (e.relatedTarget instanceof Node && cardEl?.contains(e.relatedTarget)) return;
    focused = false;
  }

  function onPaste() {
    // Текст в поле появится позже события paste — распознаём в обработчике input
    pasted = true;
  }

  async function clearInput(refocus = true) {
    cancel();
    text = '';
    files = [];
    preview = null;
    error = null;
    loading = false;
    pasted = false;
    if (refocus) {
      await tick();
      inputEl?.focus();
    }
  }

  function onClear() {
    announce = '';
    void clearInput();
  }

  function summaryOf(res: AddResult): string {
    const parts: string[] = [];
    if (res.subscriptions > 0) parts.push($tp('cfg.nodes.added_subs', res.subscriptions));
    if (res.nodes > 0) parts.push($tp('cfg.nodes.added_nodes', res.nodes));
    return parts.join(', ');
  }

  async function add() {
    if (!canAdd || preview === null) return;
    adding = true;
    try {
      const res = await addPreview(preview.token);
      await clearInput();
      announce = $t('cfg.nodes.added_toast', { summary: summaryOf(res) });
    } catch (e) {
      const code = (e as { code?: unknown })?.code;
      if (code === 'preview_expired') {
        // Токен живёт 10 минут: распознаём тот же ввод заново, без сообщения об ошибке
        void run();
      } else {
        handleLayerError(e);
      }
    } finally {
      adding = false;
    }
  }

  function registerCard(node: HTMLElement) {
    cardEl = node;
    return () => {
      cardEl = null;
    };
  }

  function registerFile(node: HTMLInputElement) {
    fileEl = node;
    return () => {
      fileEl = null;
    };
  }

  function registerInput(node: HTMLTextAreaElement) {
    inputEl = node;
    return () => {
      inputEl = null;
    };
  }

  function registerFilesList(node: HTMLUListElement) {
    filesListEl = node;
    return () => {
      filesListEl = null;
    };
  }

  // В свёрнутой полосе поле однострочное; в раскрытом состоянии растёт от 3 до 8 строк
  $effect(() => {
    void text;
    const expanded = isExpanded;
    const el = inputEl;
    if (!el) return;
    if (!expanded) {
      el.style.height = '';
      return;
    }
    el.style.height = 'auto';
    el.style.height = `${el.scrollHeight}px`;
  });

  onDestroy(cancel);
</script>

<!-- Вся карточка — зона перетаскивания файла; клавиатурная замена — кнопка «Выбрать файл» -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<section
  class={['card add-card', { 'add-compact': !isExpanded, 'add-dragging': isDragging }]}
  data-testid="nodes-add"
  {@attach registerCard}
  onfocusin={onFocusIn}
  onfocusout={onFocusOut}
  ondragenter={onDragOver}
  ondragover={onDragOver}
  ondragleave={onDragLeave}
  ondrop={onDrop}
>
  <label class={['add-label', { 'sr-only': !isExpanded }]} for="nodes-add-input">
    {$t('cfg.nodes.add_title')}
  </label>

  <input
    {@attach registerFile}
    id="{uid}-file"
    name="nodes-add-file"
    type="file"
    class="add-file-input"
    accept=".conf,.vpn,.yaml,.yml,.json,.txt"
    multiple
    disabled={adding}
    tabindex="-1"
    aria-hidden="true"
    data-testid="nodes-add-file"
    onchange={onPickFiles}
  />

  <div class={['add-input-row', { 'add-input-row-compact': !isExpanded }]}>
    <textarea
      id="nodes-add-input"
      name="nodes-add-input"
      class={['input add-input', { 'add-input-compact': !isExpanded }]}
      rows={isExpanded ? 3 : 1}
      readonly={adding}
      spellcheck="false"
      autocomplete="off"
      autocapitalize="off"
      aria-describedby="nodes-add-hint"
      aria-invalid={hasTextError ? 'true' : undefined}
      placeholder={$t(isTouch ? 'cfg.nodes.add_placeholder_touch' : 'cfg.nodes.add_placeholder')}
      value={text}
      {@attach registerInput}
      oninput={onInput}
      onpaste={onPaste}></textarea>

    <div class={['add-files-row', { 'add-files-row-compact': !isExpanded }]}>
      <Button
        variant="secondary"
        size={isExpanded ? 'md' : 'sm'}
        class={isExpanded ? undefined : 'add-pick-compact'}
        disabled={adding}
        testid="nodes-add-pick"
        onclick={() => fileEl?.click()}
      >
        <Icon name="upload" size={14} />
        {$t('cfg.nodes.btn_choose_file')}
      </Button>
      <span
        id="nodes-add-hint"
        class={isExpanded ? 'add-formats' : 'sr-only'}
        data-testid="nodes-add-hint"
      >
        {isDragging ? $t('cfg.nodes.drop_hint') : $t('cfg.nodes.add_formats')}
      </span>
    </div>
  </div>

  {#if isExpanded}
    <p class="add-amnezia-hint" data-testid="nodes-add-amnezia-hint">
      {$t('cfg.nodes.add_amnezia_hint')}
    </p>

    {#if files.length > 0}
      <ul class="add-files" data-testid="nodes-add-files" {@attach registerFilesList}>
        {#each files as f, i (i)}
          <li class="badge badge-neutral add-file">
            <span class="add-file-name">{f.name}</span>
            <button
              type="button"
              class="add-file-remove"
              disabled={adding}
              aria-label={$t('cfg.nodes.file_remove', { name: f.name })}
              onclick={() => void removeFile(i)}
            >
              <Icon name="close" size={12} />
            </button>
          </li>
        {/each}
      </ul>
    {/if}

    {#if showPreview}
      <AddPreview {preview} {loading} {error} />
    {/if}

    <div class="add-actions">
      <Button
        variant="primary"
        disabled={!canAdd}
        loading={adding}
        title={$applyRunning ? $t('cfg.nodes.apply_running') : undefined}
        testid="nodes-add-submit"
        onclick={() => void add()}
      >
        {$t('cfg.nodes.add_btn')}
      </Button>
      <Button
        variant="secondary"
        disabled={!showPreview || adding}
        testid="nodes-add-clear"
        onclick={onClear}
      >
        {$t('cfg.nodes.btn_clear')}
      </Button>
    </div>
  {/if}

  <p
    class={['add-done', { 'sr-only': !announce }]}
    role="status"
    aria-live="polite"
    data-testid="nodes-add-announce"
  >
    {#if announce}
      <Icon name="check" size={14} />
      <span>{announce}</span>
    {/if}
  </p>
</section>

<style>
  .add-card {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3);
    min-width: 0;
    border: 1px dashed var(--border-strong);
    transition:
      border-color var(--transition-fast),
      background-color var(--transition-fast);
  }

  .add-card.add-compact {
    gap: 0;
    padding: var(--spacing-2) var(--spacing-3);
  }

  .add-card.add-dragging {
    border-color: var(--accent);
    background: var(--accent-soft);
  }

  .add-input-row {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .add-input-row.add-input-row-compact {
    flex-direction: row;
    align-items: center;
    gap: var(--spacing-2);
  }

  .add-input-row :global(.add-pick-compact) {
    flex-shrink: 0;
    white-space: nowrap;
  }

  .add-files-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2) var(--spacing-3);
  }

  .add-files-row.add-files-row-compact {
    flex-shrink: 0;
    flex-wrap: nowrap;
  }

  .add-amnezia-hint {
    margin: 0;
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-dim);
    overflow-wrap: anywhere;
  }

  .add-file-input {
    display: none;
  }

  .add-formats {
    margin-left: auto;
    min-width: 0;
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    color: var(--fg-dim);
    overflow-wrap: anywhere;
  }

  .add-card.add-dragging .add-formats {
    color: var(--fg-primary);
    font-weight: 600;
  }

  .add-files {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-1);
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .add-file {
    max-width: 100%;
  }

  .add-file-name {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .add-file-remove {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: var(--spacing-5);
    height: var(--spacing-5);
    padding: 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: inherit;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--transition-fast),
      color var(--transition-fast);
  }

  .add-file-remove:active:not(:disabled) {
    background: var(--surface-tint-strong);
    color: var(--fg-primary);
  }

  .add-file-remove:disabled {
    cursor: not-allowed;
    opacity: 0.5;
  }

  @media (hover: hover) {
    .add-file-remove:hover:not(:disabled) {
      background: var(--surface-tint);
      color: var(--fg-primary);
    }
  }

  .add-label {
    font-size: var(--font-size-xs);
    font-weight: 600;
    line-height: var(--leading-tight);
    color: var(--fg-secondary);
  }

  .add-input {
    height: auto;
    min-height: 72px;
    min-height: calc(3lh + var(--spacing-4));
    max-height: 180px;
    max-height: calc(8lh + var(--spacing-4));
    padding: var(--spacing-2) var(--spacing-3);
    line-height: var(--leading-normal);
    overflow-wrap: anywhere;
    resize: none;
    overflow-y: auto;
  }

  .add-input.add-input-compact {
    flex: 1 1 auto;
    min-width: 0;
    min-height: var(--input-h);
    max-height: var(--input-h);
    padding: var(--spacing-1-5) var(--spacing-3);
    overflow: hidden;
    white-space: nowrap;
  }

  .add-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
  }

  .add-done {
    display: flex;
    align-items: center;
    gap: var(--spacing-1);
    margin: 0;
    min-height: 0;
    font-size: var(--font-size-xs);
    line-height: var(--leading-normal);
    font-variant-numeric: tabular-nums;
    color: var(--success);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .add-input {
      min-height: 88px;
      min-height: calc(3lh + var(--spacing-4));
      max-height: 208px;
      max-height: calc(8lh + var(--spacing-4));
    }

    .add-input.add-input-compact {
      min-height: var(--input-h);
      max-height: var(--input-h);
    }

    .add-files {
      gap: var(--spacing-1-5);
    }

    .add-file-remove {
      width: 44px;
      height: 44px;
    }
  }

  @media (max-width: 480px) {
    .add-input-row.add-input-row-compact {
      flex-wrap: wrap;
    }

    .add-input-row :global(.add-pick-compact) {
      width: 100%;
    }
  }

  @media (max-width: 768px) {
    .add-formats {
      margin-left: 0;
    }
  }
</style>
